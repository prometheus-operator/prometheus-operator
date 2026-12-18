## Manage PodDisruptionBudget objects for workload resources

* **Owners:**
  * [@banlor](https://github.com/banlor)
* **Status:**
  * `Proposed`
* **Related Tickets:**
  * [#3917](https://github.com/prometheus-operator/prometheus-operator/issues/3917)
* **Other docs:**
  * [Kubernetes PodDisruptionBudget documentation](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/)
  * [Kubernetes API conventions](https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md)
  * [kube-prometheus#1035](https://github.com/prometheus-operator/kube-prometheus/pull/1035)
  * [kube-prometheus#1036](https://github.com/prometheus-operator/kube-prometheus/pull/1036)

> TL;DR: This proposal adds opt-in `policy/v1` `PodDisruptionBudget` management to `Prometheus`, `PrometheusAgent` (StatefulSet mode), `Alertmanager`, and `ThanosRuler`, creating one budget per StatefulSet so sharded workloads are protected per shard.

## Why

Voluntary disruptions that go through the Kubernetes Eviction API (such as node drains, cluster upgrades, and cluster autoscaler scale-downs) can evict multiple pods of a monitoring workload at once. For `Alertmanager`, evicting all replicas disrupts alert delivery and breaks high-availability gossip state propagation. For `Prometheus` and `PrometheusAgent`, evicting all replicas of a shard stops scraping for every target assigned to that shard. For `ThanosRuler`, evicting all replicas stops rule evaluation.

A `PodDisruptionBudget` (PDB) limits concurrent voluntary evictions through the Eviction API; it does not prevent direct pod deletion, StatefulSet rolling updates, or involuntary node failures.

### Pitfalls of the current solution

Users currently define PDB manifests outside the operator (for example in `kube-prometheus` or Helm charts). This breaks down in three ways:

1. **Sharded workloads are not protected per shard.** `kube-prometheus` ships a single `prometheus-k8s` PDB whose selector omits `operator.prometheus.io/shard`. With `shards: 4` and `replicas: 2`, a cross-shard `minAvailable: 1` budget lets Kubernetes evict both replicas of shard 0 while shards 1 to 3 remain running.
2. **Shard lifecycle drift.** Scaling `.spec.shards` up or down (including with `shardRetentionPolicy.whenScaled: Retain`) requires manually creating and removing per-shard PDBs.
3. **Overlapping PDB errors.** When two PDBs match the same pod, the Kubernetes Eviction API rejects eviction (`Multiple PodDisruptionBudgets match this pod`). Users need explicit opt-in configuration and ownership guards to avoid collisions with externally managed manifests.

## Audience

* Cluster administrators operating `Prometheus`, `PrometheusAgent`, `Alertmanager`, and `ThanosRuler` on Kubernetes clusters with automated upgrades or node drains.
* Maintainers of downstream distributions (`kube-prometheus`, `kube-prometheus-stack`) delegating PDB lifecycle management to the operator.

## Goals

* Add an opt-in `spec.podDisruptionBudget` field to `Prometheus`, `PrometheusAgent` (StatefulSet mode), `Alertmanager`, and `ThanosRuler`.
* Manage one `policy/v1` `PodDisruptionBudget` per StatefulSet, scoped to that StatefulSet's exact pod selector.
* With the feature gate disabled, upgrading the operator requires no additional PDB permissions for its service account and leaves existing PDBs untouched.
* Reconcile PDB lifecycle across shard scaling, `ShardRetentionPolicy`, StatefulSet recreation, `spec.paused`, and CR deletion.
* Document manual and in-place migration steps for end users moving from externally managed PDBs.

## Non-Goals

* Auto-creating PDBs when `spec.podDisruptionBudget` is unset.
* Managing pod placement (`podAntiAffinity`, `topologySpreadConstraints`, or a `spreadStrategy` abstraction). `CommonPrometheusFields.topologySpreadConstraints` already supports `additionalLabelSelectors` (`OnShard` / `OnResource`).
* Supporting PDBs for `PrometheusAgent` in `DaemonSet` mode, or cleaning up legacy StatefulSet resources during a mode change.
* Adding user-defined PDB `metadata` (`labels`/`annotations`) in the initial release.
* Changing the operator's overall minimum Kubernetes version; only this feature requires Kubernetes 1.31 or newer (where `policy/v1` `unhealthyPodEvictionPolicy` is GA).

## How

### Feature gate, Kubernetes version, and RBAC rollout

The operator's `ClusterRole` (`jsonnet/prometheus-operator/prometheus-operator.libsonnet` and generated manifests) does not currently grant permissions on `policy/poddisruptionbudgets`. To keep upgrades non-breaking when the operator's RBAC has not been updated or the cluster runs an older Kubernetes version:

* Introduce an alpha feature gate `PodDisruptionBudget` in `pkg/operator/feature_gates.go`, **disabled by default** (`--feature-gates=PodDisruptionBudget=true`).
* Add `apiGroups: ["policy"]`, `resources: ["poddisruptionbudgets"]`, `verbs: ["get", "list", "watch", "create", "update", "delete"]` to the operator's `ClusterRole` manifests.

Startup preflight when `PodDisruptionBudget=true`:

1. Verify that the cluster runs Kubernetes 1.31 or newer (`cfg.KubernetesVersion.GTE(semver.MustParse("1.31.0"))`), matching existing capability checks in `cmd/operator/main.go`.
2. Determine which workload controllers are enabled (CRDs present and accessible), then derive each enabled controller's PDB watch scope (`PrometheusAllowList` for `Prometheus`/`PrometheusAgent`, `AlertmanagerAllowList` for `Alertmanager`, `ThanosRulerAllowList` for `ThanosRuler`). Controllers whose CRDs are absent do not trigger RBAC checks.
3. Run discovery for `policy/v1` `poddisruptionbudgets` and `SelfSubjectAccessReviews` before starting informers and waiting for cache sync. When a controller watches all namespaces (including with `--deny-namespaces` and an empty allowlist), verify cluster-wide permissions; when an explicit allowlist is set, verify permissions in each allowed namespace. Distinguish API unavailable, RBAC `Forbidden`, and discovery errors, and fail startup fast when the gate is enabled without prerequisites.

Behavior when `PodDisruptionBudget=false` (default):

* No Kubernetes version check, PDB informer, or PDB API call is performed, so clusters with older RBAC or older Kubernetes versions upgrade normally.
* If a CR sets `spec.podDisruptionBudget`, workload reconciliation continues normally. The controller logs a warning, emits a `Warning` Event, and records a new `operator.FeatureGateDisabledReason` (`"FeatureGateDisabled"` in `pkg/operator/status.go`) in the CR's `Reconciled` status condition (via `SetReasonAndMessage`) when no higher-priority reason such as `NoSelectedResourcesReason` or `UnbalancedTopologyShardingReason` is already set. The message states that `spec.podDisruptionBudget` is not reconciled because the `PodDisruptionBudget` feature gate is disabled. Once the gate is enabled or the field is removed, normal status computation replaces the reason automatically.

Disabling the feature gate safely:

* Before turning off `PodDisruptionBudget`, remove `spec.podDisruptionBudget` from all CRs (unpausing any `spec.paused: true` CRs first) and wait for the operator to delete the managed PDBs. For a `PrometheusAgent` switched to `DaemonSet` mode, remove `spec.podDisruptionBudget` before switching modes or delete any leftover StatefulSet PDBs manually. Turning the gate off stops PDB reconciliation and leaves existing PDBs active.

### API changes

Add `PodDisruptionBudgetSpec` and `UnhealthyPodEvictionPolicyType` in `pkg/apis/monitoring/v1/types.go` (using the `Spec` suffix to distinguish from the Kubernetes `policy/v1` `PodDisruptionBudget` type). Expose it as an optional field with the `json:"podDisruptionBudget,omitempty"` tag across all four CRDs:

* `PodDisruptionBudgetForShards *PodDisruptionBudgetSpec` (`json:"podDisruptionBudget,omitempty"`) on `CommonPrometheusFields` (`Prometheus` and `PrometheusAgent`), making the per-shard scope explicit in the Go API while keeping the YAML/JSON field name uniform.
* `PodDisruptionBudget *PodDisruptionBudgetSpec` (`json:"podDisruptionBudget,omitempty"`) on `AlertmanagerSpec` and `ThanosRulerSpec`.

```go
// UnhealthyPodEvictionPolicyType defines the criteria for when unhealthy pods
// should be considered for eviction.
// +kubebuilder:validation:Enum=IfHealthyBudget;AlwaysAllow
type UnhealthyPodEvictionPolicyType string

const (
	// IfHealthyBudgetPolicy allows evicting running but unhealthy pods only when
	// the guarded application has at least its desired number of healthy pods.
	IfHealthyBudgetPolicy UnhealthyPodEvictionPolicyType = "IfHealthyBudget"

	// AlwaysAllowPolicy allows evicting unhealthy pods regardless of the disruption budget.
	AlwaysAllowPolicy UnhealthyPodEvictionPolicyType = "AlwaysAllow"
)

// PodDisruptionBudgetSpec defines the PodDisruptionBudget configuration managed by the operator.
// The operator creates one PodDisruptionBudget per StatefulSet using that StatefulSet's pod selector.
// For sharded Prometheus and PrometheusAgent resources, each shard has its own PodDisruptionBudget.
// +kubebuilder:validation:XValidation:rule="has(self.minAvailable) != has(self.maxUnavailable)",message="exactly one of minAvailable or maxUnavailable must be specified"
type PodDisruptionBudgetSpec struct {
	// minAvailable defines the minimum number or percentage of pods that must remain available after eviction.
	// Mutually exclusive with maxUnavailable.
	//
	// +kubebuilder:validation:XIntOrString
	// +kubebuilder:validation:XValidation:rule="type(self) == int ? self >= 0 && self <= 2147483647 : self.matches('^(100|[1-9]?[0-9])%$')",message="minAvailable must be a non-negative 32-bit integer or a canonical percentage between 0% and 100%"
	// +optional
	MinAvailable *intstr.IntOrString `json:"minAvailable,omitempty"`

	// maxUnavailable defines the maximum number or percentage of pods that can be unavailable after eviction.
	// Mutually exclusive with minAvailable.
	//
	// +kubebuilder:validation:XIntOrString
	// +kubebuilder:validation:XValidation:rule="type(self) == int ? self >= 0 && self <= 2147483647 : self.matches('^(100|[1-9]?[0-9])%$')",message="maxUnavailable must be a non-negative 32-bit integer or a canonical percentage between 0% and 100%"
	// +optional
	MaxUnavailable *intstr.IntOrString `json:"maxUnavailable,omitempty"`

	// unhealthyPodEvictionPolicy defines the criteria for when unhealthy pods should be considered for eviction.
	// When unset, Kubernetes defaults to `IfHealthyBudget`.
	//
	// +optional
	UnhealthyPodEvictionPolicy *UnhealthyPodEvictionPolicyType `json:"unhealthyPodEvictionPolicy,omitempty"`
}
```

Field doc comments on each CRD state the scope for that resource directly:

* `CommonPrometheusFields.PodDisruptionBudgetForShards` (`json:"podDisruptionBudget,omitempty"`): creates one `PodDisruptionBudget` per shard StatefulSet (one PDB when `shards` is unset), targeting the pods matched by that shard's selector (StatefulSet mode only; requires Kubernetes 1.31+ and the `PodDisruptionBudget` feature gate).
* `AlertmanagerSpec.PodDisruptionBudget` and `ThanosRulerSpec.PodDisruptionBudget`: creates one `PodDisruptionBudget` targeting the pods matched by the resource's StatefulSet selector (requires Kubernetes 1.31+ and the `PodDisruptionBudget` feature gate).

On `PrometheusAgentSpec` (`pkg/apis/monitoring/v1alpha1/prometheusagent_types.go`), reject PDB configuration in `DaemonSet` mode:

```go
// +kubebuilder:validation:XValidation:rule="!(has(self.mode) && self.mode == 'DaemonSet' && has(self.podDisruptionBudget))",message="podDisruptionBudget cannot be set when mode is DaemonSet"
```

Validation and budget semantics:

* **Presence and empty struct:** When `spec.podDisruptionBudget` is unset (`nil`), the operator creates no PDBs and deletes any PDBs it controls on the next eligible reconciliation. An empty object (`podDisruptionBudget: {}`) is rejected by CRD validation so there is no implicit default. The XOR CEL rule applies strictly to `minAvailable` and `maxUnavailable`, independent of `unhealthyPodEvictionPolicy`.
* **Canonical percentage format:** String values must use canonical percentage syntax (`0%` through `100%`, matching `^(100|[1-9]?[0-9])%$`). Non-canonical forms such as `00%`, `01%`, `101%`, `"1"`, or whitespace are rejected.
* **Integer bounds:** Integer values are bounded to `[0, 2147483647]` to match `int32` (`intstr.IntOrString.IntVal`).
* **Zero and single-replica semantics:** `has(...)` distinguishes `0` from unset. `minAvailable: 0` requires zero healthy replicas to remain; `maxUnavailable: 0` forbids evicting any healthy replica via the Eviction API. Setting both fields (even if both are `0`) is rejected. The operator does not reject, skip, or delete an explicitly configured PDB when `spec.replicas` is `1` (or `0`) or when `minAvailable >= replicas`: if a user sets `minAvailable: 1` on a single-replica workload, the operator honors it so voluntary eviction of that healthy pod is blocked, while `maxUnavailable: 1` or `maxUnavailable: "1%"` (which Kubernetes rounds up to `1` on a 1-replica workload) allows eviction. When the budget allows no healthy pod to be evicted at the desired per-shard replica count (`replicas > 0`), the operator still reconciles the PDB and surfaces a non-blocking warning in status (see below).
* **`unhealthyPodEvictionPolicy`:** Validated by the CRD enum (`IfHealthyBudget` or `AlwaysAllow`). When `nil`, the field is omitted on the generated PDB so Kubernetes applies its own default (`IfHealthyBudget`).

Example on a sharded `Prometheus` (creates three separate PDBs, one per shard, allowing up to 1 unavailable pod in each shard independently):

```yaml
apiVersion: monitoring.coreos.com/v1
kind: Prometheus
metadata:
  name: k8s
  namespace: monitoring
spec:
  replicas: 2
  shards: 3
  podDisruptionBudget:
    maxUnavailable: 1
    unhealthyPodEvictionPolicy: AlwaysAllow
```

Resulting `PodDisruptionBudget` managed by the operator for the first shard (`shard 0`):

```yaml
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: prometheus-k8s
  namespace: monitoring
  labels:
    app.kubernetes.io/instance: k8s
    app.kubernetes.io/managed-by: prometheus-operator
    app.kubernetes.io/name: prometheus
    managed-by: prometheus-operator
    operator.prometheus.io/mode: server
    operator.prometheus.io/name: k8s
    operator.prometheus.io/shard: "0"
    prometheus: k8s
  ownerReferences:
  - apiVersion: monitoring.coreos.com/v1
    blockOwnerDeletion: true
    controller: true
    kind: Prometheus
    name: k8s
    uid: <prometheus-uid>
spec:
  maxUnavailable: 1
  unhealthyPodEvictionPolicy: AlwaysAllow
  selector:
    matchLabels:
      app.kubernetes.io/instance: k8s
      app.kubernetes.io/managed-by: prometheus-operator
      app.kubernetes.io/name: prometheus
      operator.prometheus.io/name: k8s
      operator.prometheus.io/shard: "0"
      prometheus: k8s
```

### Naming, selector, metadata, and ownership

For each StatefulSet managed by a CR, the operator manages one `policy/v1` `PodDisruptionBudget` in the same namespace:

* **Name:** Reuses the StatefulSet name (`statefulSet.Name`), such as `prometheus-k8s`, `prometheus-k8s-shard-1`, `prometheus-agent-main`, `alertmanager-main`, or `thanos-ruler-main`.
* **Selector:** Deep copy of the StatefulSet's `spec.selector`, asserted non-empty before writing (an empty `{}` selector in `policy/v1` matches every pod in the namespace). Reusing the StatefulSet's selector guarantees exact pod targeting across all four CRDs, including `operator.prometheus.io/shard` and custom `--labels`.
* **Ownership:** Controller `OwnerReference` points to the CR (`operator.WithManagingOwner(cr)`), **not** the StatefulSet. When `k8s.ForceUpdateStatefulSet` deletes and recreates a StatefulSet after an HTTP 422 immutable-field update, CR ownership keeps the PDB object alive instead of triggering Kubernetes garbage collection. Deleting the CR garbage-collects all of its PDBs automatically.
* **Metadata ownership:** Following the operator's existing `mergeMetadata` helper, the operator does **not** mirror arbitrary CR labels or annotations onto the PDB. It sets management labels (`managed-by: prometheus-operator`, `app.kubernetes.io/managed-by: prometheus-operator`), workload selector/identity labels (`operator.prometheus.io/name`, `operator.prometheus.io/shard`, and `operator.prometheus.io/mode` for `Prometheus`/`PrometheusAgent`), and operator-configured `--labels`/`--annotations` (excluding `operator.prometheus.io/adopt` so adoption stays one-shot). User-added labels and annotations on the PDB are preserved across updates unless the key uses the reserved `operator.prometheus.io/` prefix or is explicitly managed by the operator.

### Reconciliation, ownership, and cleanup

Reconciliation follows the operator's fail-fast model: StatefulSet reconciliation runs first (with `IsStatefulSetUpToDate` ending only the StatefulSet step, not returning early out of `sync()`), followed by PDB reconciliation. If any step fails, `sync()` returns the error immediately and reports `Reconciled: False`.

Evaluation precedence: `spec.paused: true`, disabled feature gate, and `PrometheusAgent` in `DaemonSet` mode skip the PDB step entirely (no PDB reads, writes, or deletes) before checking whether `spec.podDisruptionBudget` is set. The active, `DeletionInProgress`, retained-shard, and foreign-collision rows below apply only when the gate is enabled and `spec.podDisruptionBudget` is set.

Ownership and opt-in adoption (when reconciling a desired PDB):

* If a PDB already exists at the expected namespace and name, the operator checks ownership via `metav1.IsControlledBy(existing, cr)` (controller `ownerReference` matching the CR's UID).
* If `metav1.IsControlledBy(existing, cr)` is `false`, the operator adopts the PDB **only** when `len(existing.OwnerReferences) == 0`, the PDB is not being deleted (`DeletionTimestamp == nil`), and it carries the opt-in annotation `operator.prometheus.io/adopt: "true"`. Adoption runs in a single `Update` that sets the CR's controller `ownerReference`, operator labels, and desired spec/selector while `mergeMetadata` drops the reserved `operator.prometheus.io/adopt` annotation automatically.
* In all other cases (including PDBs without the annotation, PDBs with any existing `ownerReference`, or terminating foreign PDBs), the operator leaves the foreign PDB untouched and fails reconciliation with `Reconciled: False` and a Warning Event naming the conflicting PDB.
* For sharded CRs, reconcile shard 0 (using the shard 0 StatefulSet name) first so a collision with an external PDB fails before creating budgets for shards `1..N-1`.

#### State matrix

| State                                            | Workload action                  | PDB action                                                                                                                | User signal                                                                                                   |
|:-------------------------------------------------|:---------------------------------|:--------------------------------------------------------------------------------------------------------------------------|:--------------------------------------------------------------------------------------------------------------|
| `spec.paused: true`                              | Skip StatefulSet sync            | Skip all PDB reads/writes/deletes                                                                                         | `status.paused: true`                                                                                         |
| `PrometheusAgent` in `DaemonSet` mode            | Sync DaemonSet                   | Skip all PDB reads/writes/deletes (leave any legacy StatefulSet PDBs untouched)                                           | Normal `Reconciled: True`                                                                                     |
| Gate disabled, field unset                       | Normal sync                      | No PDB API calls                                                                                                          | Normal `Reconciled: True`                                                                                     |
| Gate disabled, field set                         | Normal sync                      | No PDB API calls (existing PDBs left untouched)                                                                           | Warning log + Warning Event + `FeatureGateDisabledReason` in status (if no higher-priority reason)            |
| Gate enabled, field unset (`nil`)                | Normal sync                      | Delete only PDBs controlled by this CR (never adopt or modify foreign PDBs during cleanup)                                | Normal `Reconciled: True`                                                                                     |
| Gate enabled, StatefulSet active                 | Create/update StatefulSet        | Create/update owned PDB (or adopt if eligible) for each active StatefulSet                                                | Return error (`Reconciled: False`) if any step fails                                                          |
| Budget blocks healthy evictions (`replicas > 0`) | Normal sync                      | Reconcile PDB normally                                                                                                    | Warning log + `PodDisruptionBudgetBlocksEvictionsReason` on `Reconciled: True` (if no higher-priority reason) |
| StatefulSet `DeletionInProgress`                 | Wait for deletion to complete    | Keep existing owned PDB untouched while old pods may still run                                                            | Reconcile selector after replacement exists                                                                   |
| Retained shard (`whenScaled: Retain`)            | Keep StatefulSet until deadline  | Create/update PDB to CR's current budget using retained StatefulSet's selector; delete PDB only after StatefulSet is gone | Normal                                                                                                        |
| Foreign PDB collision (not adoptable)            | Stop reconciliation on PDB error | Leave foreign PDB untouched; fail before creating remaining shard PDBs                                                    | Return error (`Reconciled: False`) + Warning Event naming conflicting PDB                                     |

Non-blocking eviction-lockout warning: when `PodDisruptionBudget=true` and `spec.podDisruptionBudget` is set, evaluate the budget against the desired per-shard replica count (`spec.replicas`, defaulting `nil` to `1`; skip when `replicas == 0`) using Kubernetes percentage rounding (`intstr.GetScaledValueFromIntOrPercent` with `roundUp: true`). If `minAvailable` scales to `>= desiredReplicas` or `maxUnavailable` scales to `0` (meaning no healthy pod can be evicted at the desired replica count), log a warning and record `operator.PodDisruptionBudgetBlocksEvictionsReason` (`"PodDisruptionBudgetBlocksEvictions"` in `pkg/operator/status.go`) via `SetReasonAndMessage` on `Reconciled: True`, following `UnbalancedTopologyShardingReason` without overwriting errors or higher-priority reasons.

Note on `ForceUpdateStatefulSet` selector changes: if a StatefulSet is recreated with the same selector, protection is continuous. If an immutable selector change alters pod labels between old and replacement StatefulSets, continuous simultaneous protection of both pod sets is not guaranteed; the PDB selector is updated once the replacement StatefulSet exists.

#### Informers, updates, and cleanup

* **Scoped informer and `ResourceReconciler`:** Each enabled controller starts a `PodDisruptionBudget` informer scoped with the same label selector as its StatefulSet informer, avoiding caching unrelated cluster PDBs. `operator.ResourceReconciler` handles PDB add, update, and delete events using the same `FindOwner(cur)` pattern as StatefulSets, except status-only PDB updates from the Kubernetes disruption controller are ignored instead of triggering reconciliation.
* **Create and update:** Follow the existing `pkg/k8s` create/update pattern (checking ownership/adoption eligibility against the live object fetched during update). Build `desired.Spec` cleanly on each update so switching between `minAvailable` and `maxUnavailable` clears the previous field, and exclude `PDB.Status` from equality comparisons so status updates do not cause write loops.
* **Cleanup:** When `spec.podDisruptionBudget == nil`, delete only PDBs controlled by the CR (`metav1.IsControlledBy`) and never adopt foreign PDBs. When `spec.podDisruptionBudget != nil`, retain PDBs for active shards (including shards mid-recreation), retained StatefulSets (`whenScaled: Retain`), and StatefulSets in `DeletionInProgress`; delete an excess owned PDB only after the shard is no longer expected and its StatefulSet is gone.

### End-user migration guidance

The operator does not adopt external PDBs automatically, but supports explicit in-place adoption for same-name PDBs alongside manual delete-and-recreate migration. The steps below are intended for end-user documentation when moving from static manifests (such as `kube-prometheus` or Helm charts):

* **Risks to document:** An external PDB with the same name (`prometheus-k8s`, `alertmanager-main`) causes a reconciliation error unless eligible for adoption; an external PDB with a different name whose selector overlaps with workload pods causes Kubernetes eviction failures (`Multiple PodDisruptionBudgets match this pod`).
* **Prerequisites:**
  1. Upgrade `prometheus-operator` on Kubernetes 1.31+, add `policy/poddisruptionbudgets` permissions to its `ClusterRole`, and enable `--feature-gates=PodDisruptionBudget=true`.
  2. Identify all existing PDBs in the namespace whose selector matches the workload's pods (regardless of name) and stop external tooling (Helm, Argo CD, Flux, or Jsonnet) from managing or recreating them (ensuring prune does not delete a live PDB you plan to adopt).
* **Option A (in-place adoption for an unmanaged same-name PDB):**
  1. Annotate the existing ownerless PDB with `operator.prometheus.io/adopt: "true"`.
  2. Add `spec.podDisruptionBudget` to the CR (the CR update triggers reconciliation and adopts the PDB by name in a single update, removing the adopt annotation).
  3. Note for sharded workloads (`shards > 1`): adopting a broad `prometheus-k8s` PDB narrows its selector to shard 0 before shard `1..N-1` PDBs are created, so wait for all shard PDBs to become ready before running node drains.
* **Option B (manual replacement, required for differently named overlapping PDBs):**
  1. Delete the overlapping unmanaged PDB(s) and add `spec.podDisruptionBudget` to the CR.
  2. Pods are without PDB protection between deleting the old PDB and the new PDB becoming ready; schedule migration outside active node drains or upgrades.
* **Verification (both options):** Before running any node drain, confirm that no other unmanaged PDB matches the workload pods, and that every expected shard PDB exists, is controlled by the CR, and reports `status.observedGeneration == metadata.generation` with the expected `status.expectedPods` and `status.disruptionsAllowed`.

### Testing and verification

1. **CRD / CEL validation tests (against a real Kubernetes API server with raw JSON):**
   * Mutual exclusivity of `minAvailable`/`maxUnavailable` (with and without `unhealthyPodEvictionPolicy`) and empty `{}` rejection.
   * Valid and invalid integer bounds (`int32`, negative, and out-of-range values).
   * Canonical percentage format (`0%` to `100%`) vs non-canonical strings.
   * `unhealthyPodEvictionPolicy` enum validation (`IfHealthyBudget`, `AlwaysAllow`, invalid values).
   * `PrometheusAgent` `DaemonSet` mode rejection.
2. **Controller unit tests:**
   * Wiring and selector isolation across all four CRDs (`Prometheus`, `PrometheusAgent`, `Alertmanager`, `ThanosRuler`): generated PDB matches its own StatefulSet's pods and excludes adjacent shards or other CR instances in the same namespace.
   * Startup preflight: reject Kubernetes < 1.31 or missing RBAC when `PodDisruptionBudget=true`; allow startup when `PodDisruptionBudget=false`.
   * Disabled feature gate: setting `spec.podDisruptionBudget` still reconciles the workload, makes zero PDB API calls, emits a Warning Event, and sets `FeatureGateDisabledReason` without overwriting higher-priority reasons.
   * Eviction-lockout status warning: sets `PodDisruptionBudgetBlocksEvictionsReason` on `Reconciled: True` (while still reconciling the PDB) for `minAvailable >= replicas` (including omitted `replicas` defaulting to `1`), `minAvailable: "90%"` with 2 replicas, and `maxUnavailable: 0`/`"0%"`; does not warn for `replicas: 0` or `maxUnavailable: "1%"` with 1 replica; does not overwrite errors or higher-priority reasons.
   * Ownership and adoption matrix: owned PDB updated cleanly; foreign PDB without annotation fails reconciliation (and shard 0 fails before creating shards `1..N-1`); ownerless PDB with `operator.prometheus.io/adopt: "true"` is adopted in place (same UID, CR controller `ownerReference` added, adopt annotation removed); foreign PDB with any existing `ownerReference` is rejected even with the adopt annotation; `spec.podDisruptionBudget == nil` never adopts an annotated foreign PDB.
   * Updates and drift: switching `minAvailable` to `maxUnavailable` clears the old field, setting/clearing `unhealthyPodEvictionPolicy`, healing manual PDB spec drift even when the StatefulSet is up to date, and ignoring status-only PDB updates.
   * Lifecycle: `ForceUpdateStatefulSet` keeps the PDB alive, normal scale-down deletes the excess PDB only after its StatefulSet is gone, `ShardRetentionPolicy` (`whenScaled: Retain`) keeps and updates the retained shard's PDB until StatefulSet deletion completes, `spec.paused: true` and `PrometheusAgent` `DaemonSet` mode skip PDB reconciliation completely.
3. **End-to-end tests (feature-gated e2e suite):**
   * Wait for Ready pods, `status.observedGeneration == metadata.generation`, and expected `status.disruptionsAllowed` on a sharded `Prometheus` and a replicated `Alertmanager`.
   * Exercise the Kubernetes Eviction API directly: confirm evicting one healthy pod in shard 0 succeeds, requesting eviction of another healthy pod in shard 0 before the first pod recovers is rejected specifically due to disruption budget exhaustion (not a multiple-PDB conflict), and evicting a healthy pod in shard 1 remains allowed.

## Alternatives

1. **Auto-create PDBs whenever `replicas > 1` without a CRD field (original 2021 suggestion).** Rejected because upgrading the operator would collide with existing `kube-prometheus` and Helm PDBs, risk dual-PDB eviction errors, require new RBAC immediately, and prevent configuring `minAvailable` vs `maxUnavailable` or protecting single-replica workloads.
2. **Make the `StatefulSet` the PDB owner instead of the CR.** Rejected because `ForceUpdateStatefulSet` deletes and recreates StatefulSets on HTTP 422 immutable-field updates, causing Kubernetes GC to drop the PDB during recreation.
3. **Add a suffix such as `<statefulset>-pdb` to avoid name collisions with `kube-prometheus`.** Rejected because `kube-prometheus`'s `prometheus-k8s` PDB selects pods across all shards; using a different name would still overlap on pod selectors and trigger `Multiple PodDisruptionBudgets match this pod`. Reusing the StatefulSet name surfaces the collision on shard 0 immediately and enables opt-in in-place adoption.
4. **Put a force-adoption flag on the CR spec instead of an annotation on the PDB.** Rejected because a permanent CR field lingers after migration (allowing future unrelated collisions to be adopted silently), expands the CRD API for a one-time migration step, and grants adoption via CR edit permissions rather than write access to the target PDB itself.
5. **Combine pod placement (`spreadStrategy` / `topologySpreadConstraints`) into this proposal.** Rejected to keep scope focused, since `CommonPrometheusFields.topologySpreadConstraints` already provides `additionalLabelSelectors` for shard-aware spreading.
6. **Run an unfiltered PDB informer across all watched namespaces.** Rejected to avoid caching unrelated user PDBs in large multi-tenant clusters, staying consistent with the operator's scoped StatefulSet informers.

## Action Plan

* [ ] Approve design proposal ([#3917](https://github.com/prometheus-operator/prometheus-operator/issues/3917))
* [ ] Add `PodDisruptionBudget` feature gate, `FeatureGateDisabledReason` and `PodDisruptionBudgetBlocksEvictionsReason`, `ClusterRole` RBAC rules, startup preflight checks (Kubernetes 1.31+ and RBAC), `PodDisruptionBudgetSpec` CRD types with CEL validations, `pkg/k8s` PDB create/update helper following the existing pattern, and `ResourceReconciler` PDB handlers
* [ ] Wire PDB reconciliation and cleanup into `Prometheus`, `PrometheusAgent`, `Alertmanager`, and `ThanosRuler` controllers with unit tests
* [ ] Add feature-gated e2e tests and end-user documentation (including in-place adoption and manual migration guide)
* [ ] Graduate `PodDisruptionBudget` feature gate from Alpha to Beta and GA in subsequent releases
