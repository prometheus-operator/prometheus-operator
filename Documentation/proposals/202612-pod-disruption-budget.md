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
* Keep operator upgrades non-breaking on clusters without `policy/poddisruptionbudgets` RBAC permissions or with existing external PDBs.
* Reconcile PDB lifecycle across shard scaling, `ShardRetentionPolicy`, StatefulSet recreation, `spec.paused`, and CR deletion.
* Document manual migration steps for end users moving from externally managed PDBs.

## Non-Goals

* Auto-creating PDBs when `spec.podDisruptionBudget` is unset.
* Managing pod placement (`podAntiAffinity`, `topologySpreadConstraints`, or a `spreadStrategy` abstraction). `CommonPrometheusFields.topologySpreadConstraints` already supports `additionalLabelSelectors` (`OnShard` / `OnResource`).
* Supporting PDBs for `PrometheusAgent` in `DaemonSet` mode, or cleaning up legacy StatefulSet resources during a mode change.
* Adding user-defined PDB `metadata` (`labels`/`annotations`) in the initial release.
* Changing the operator's overall minimum Kubernetes version; only this feature requires Kubernetes 1.31 or newer (where `policy/v1` `unhealthyPodEvictionPolicy` is GA).

## How

### Feature gate, Kubernetes version, and RBAC rollout

The operator's `ClusterRole` (`jsonnet/prometheus-operator/prometheus-operator.libsonnet` and generated manifests) does not currently grant permissions on `policy/poddisruptionbudgets`. To keep upgrades non-breaking on clusters with older RBAC or older Kubernetes versions:

* Introduce an alpha feature gate `PodDisruptionBudget` in `pkg/operator/feature_gates.go`, **disabled by default** (`--feature-gates=PodDisruptionBudget=true`).
* Add `apiGroups: ["policy"]`, `resources: ["poddisruptionbudgets"]`, `verbs: ["get", "list", "watch", "create", "update", "delete"]` to the operator's `ClusterRole` manifests.

Startup preflight when `PodDisruptionBudget=true`:

1. Verify that the cluster runs Kubernetes 1.31 or newer (`cfg.KubernetesVersion.GTE(semver.MustParse("1.31.0"))`), matching existing capability checks in `cmd/operator/main.go`.
2. Determine which workload controllers are enabled (CRDs present and accessible), then derive each enabled controller's PDB watch scope (`PrometheusAllowList` for `Prometheus`/`PrometheusAgent`, `AlertmanagerAllowList` for `Alertmanager`, `ThanosRulerAllowList` for `ThanosRuler`). Controllers whose CRDs are absent do not trigger RBAC checks.
3. Run discovery for `policy/v1` `poddisruptionbudgets` and `SelfSubjectAccessReviews` before starting informers and waiting for cache sync. When a controller watches all namespaces (including with `--deny-namespaces` and an empty allowlist), verify cluster-wide permissions; when an explicit allowlist is set, verify permissions in each allowed namespace. Distinguish API unavailable, RBAC `Forbidden`, and discovery errors, and fail startup fast when the gate is enabled without prerequisites.

Behavior when `PodDisruptionBudget=false` (default):

* No Kubernetes version check, PDB informer, or PDB API call is performed, so clusters on older Kubernetes versions or older RBAC upgrade normally.
* If a CR sets `spec.podDisruptionBudget`, workload reconciliation continues normally. The controller logs a warning, emits a `Warning` Event, and records `operator.IgnoredFieldsReason` in the CR's `Reconciled` status condition (via `SetReasonAndMessage`) when no higher-priority reason such as `NoSelectedResourcesReason` or `UnbalancedTopologyShardingReason` is already set. The message states that `spec.podDisruptionBudget` is not reconciled while the feature gate is disabled, without claiming pods are unprotected since an existing PDB may still be active. The ignored-field message clears automatically once the gate is enabled or the field is removed (retaining `IgnoredFieldsReason` only if another ignored field is present).

Disabling the feature gate safely:

* Before turning off `PodDisruptionBudget`, users must remove `spec.podDisruptionBudget` from all CRs and wait for the operator to delete the managed PDBs. Turning the gate off stops PDB reconciliation and leaves existing PDBs active.

### API changes

Add `PodDisruptionBudgetSpec` and `UnhealthyPodEvictionPolicyType` in `pkg/apis/monitoring/v1/types.go` (using the `Spec` suffix to distinguish from the Kubernetes `policy/v1` `PodDisruptionBudget` type) and expose an optional `PodDisruptionBudget *PodDisruptionBudgetSpec` field (`json:"podDisruptionBudget,omitempty"`) on `CommonPrometheusFields` (`Prometheus` and `PrometheusAgent`), `AlertmanagerSpec`, and `ThanosRulerSpec`.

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

* `CommonPrometheusFields.PodDisruptionBudget`: creates one `PodDisruptionBudget` per shard StatefulSet targeting the pods matched by that shard's selector (StatefulSet mode only; requires Kubernetes 1.31+ and the `PodDisruptionBudget` feature gate).
* `AlertmanagerSpec.PodDisruptionBudget` and `ThanosRulerSpec.PodDisruptionBudget`: creates one `PodDisruptionBudget` targeting the pods matched by the resource's StatefulSet selector (requires Kubernetes 1.31+ and the `PodDisruptionBudget` feature gate).

On `PrometheusAgentSpec` (`pkg/apis/monitoring/v1alpha1/prometheusagent_types.go`), reject PDB configuration in `DaemonSet` mode:

```go
// +kubebuilder:validation:XValidation:rule="!(has(self.mode) && self.mode == 'DaemonSet' && has(self.podDisruptionBudget))",message="podDisruptionBudget cannot be set when mode is DaemonSet"
```

Validation and budget semantics:

* **Presence and empty struct:** Omitting `spec.podDisruptionBudget` (`nil`) means the operator does not manage PDBs for that CR. An empty object (`podDisruptionBudget: {}`) is rejected by CRD validation so there is no implicit default. The XOR CEL rule applies strictly to `minAvailable` and `maxUnavailable`, independent of `unhealthyPodEvictionPolicy`.
* **Canonical percentage format:** String values must use canonical percentage syntax (`0%` through `100%`, matching `^(100|[1-9]?[0-9])%$`). Non-canonical forms such as `00%`, `01%`, `101%`, `"1"`, or whitespace are rejected.
* **Integer bounds:** Integer values are bounded to `[0, 2147483647]` to match `int32` (`intstr.IntOrString.IntVal`).
* **Zero and single-replica semantics:** `has(...)` distinguishes `0` from unset. `minAvailable: 0` requires zero healthy replicas to remain; `maxUnavailable: 0` forbids evicting any healthy replica via the Eviction API. Setting both fields (even if both are `0`) is rejected. The operator does not skip or delete an explicitly configured PDB when `spec.replicas` is `1` (or `0`): if a user sets `minAvailable: 1` on a single-replica workload, the operator honors it so voluntary eviction of that healthy pod is blocked, while `maxUnavailable: 1` or `maxUnavailable: "1%"` (which Kubernetes rounds up to `1` on a 1-replica workload) allows eviction.
* **`unhealthyPodEvictionPolicy`:** Validated by the CRD enum (`IfHealthyBudget` or `AlwaysAllow`). When `nil`, the field is omitted on the generated PDB so Kubernetes applies its own default (`IfHealthyBudget`).

Example on a sharded `Prometheus`:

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

### Naming, selector, metadata, and ownership

For each StatefulSet managed by a CR, the operator manages one `policy/v1` `PodDisruptionBudget` in the same namespace:

* **Name:** Reuses the StatefulSet name (`statefulSet.Name`), such as `prometheus-k8s`, `prometheus-k8s-shard-1`, `prometheus-agent-main`, `alertmanager-main`, or `thanos-ruler-main`.
* **Selector:** Deep copy of the StatefulSet's `spec.selector`, asserted non-empty before writing (an empty `{}` selector in `policy/v1` matches every pod in the namespace). Reusing the StatefulSet's selector guarantees exact pod targeting across all four CRDs, including `operator.prometheus.io/shard` and custom `--labels`.
* **Ownership:** Controller `OwnerReference` points to the CR (`operator.WithManagingOwner(cr)`), **not** the StatefulSet. When `k8s.ForceUpdateStatefulSet` deletes and recreates a StatefulSet after an HTTP 422 immutable-field update, CR ownership keeps the PDB object alive instead of triggering Kubernetes garbage collection. Deleting the CR garbage-collects all of its PDBs automatically.
* **Metadata ownership:** To avoid ambiguity between labels removed from the CR and labels added manually on the PDB, the operator does **not** mirror arbitrary CR labels or annotations onto the PDB. Instead, the operator owns and restores only a fixed set of keys:
  * Management labels (`managed-by: prometheus-operator`, `app.kubernetes.io/managed-by: prometheus-operator`)
  * Workload selector/identity labels (including `operator.prometheus.io/name`, `operator.prometheus.io/shard`, and `operator.prometheus.io/mode` for `Prometheus`/`PrometheusAgent`, taking precedence over `--labels` on key collision)
  * Operator-configured `--labels` and `--annotations`
  * All other user-added labels and annotations on the PDB are preserved across updates.

### Reconciliation, state transitions, and safety guards

Reconciliation follows the operator's fail-fast model: StatefulSet reconciliation runs first (with `IsStatefulSetUpToDate` ending only the StatefulSet step, not returning early out of `sync()`), followed by PDB reconciliation. If any step fails, `sync()` returns the error immediately and reports `Reconciled: False`.

Evaluation precedence: `spec.paused: true`, disabled feature gate, and `PrometheusAgent` in `DaemonSet` mode skip the PDB step entirely (no PDB reads, writes, or deletes) before checking whether `spec.podDisruptionBudget` is set. The active, `DeletionInProgress`, retained-shard, and foreign-collision rows below apply when the gate is enabled and `spec.podDisruptionBudget` is set.

#### State matrix

| State                                 | Workload action                  | PDB action                                                                                                                | User signal                                                                                  |
|:--------------------------------------|:---------------------------------|:--------------------------------------------------------------------------------------------------------------------------|:---------------------------------------------------------------------------------------------|
| `spec.paused: true`                   | Skip StatefulSet sync            | Skip all PDB reads/writes/deletes                                                                                         | `status.paused: true`                                                                        |
| `PrometheusAgent` in `DaemonSet` mode | Sync DaemonSet                   | Skip all PDB reads/writes/deletes (leave any legacy StatefulSet PDBs untouched)                                           | Normal `Reconciled: True`                                                                    |
| Gate disabled, field unset            | Normal sync                      | No PDB API calls                                                                                                          | Normal `Reconciled: True`                                                                    |
| Gate disabled, field set              | Normal sync                      | No PDB API calls (existing PDBs left untouched)                                                                           | Warning log + Warning Event + `IgnoredFieldsReason` in status (if no higher-priority reason) |
| Gate enabled, field unset (`nil`)     | Normal sync                      | Delete owned PDBs for this CR (skip any foreign PDB at the expected name)                                                 | Normal `Reconciled: True`                                                                    |
| Gate enabled, StatefulSet active      | Create/update StatefulSet        | Create/update PDB for each active StatefulSet (independently of `IsStatefulSetUpToDate`)                                  | Return error (`Reconciled: False`) if any step fails                                         |
| StatefulSet `DeletionInProgress`      | Wait for deletion to complete    | Keep existing PDB untouched (do not delete or rewrite selector while old pods may still run)                              | Reconcile selector after replacement exists                                                  |
| Retained shard (`whenScaled: Retain`) | Keep StatefulSet until deadline  | Create/update PDB to CR's current budget using retained StatefulSet's selector; delete PDB only after StatefulSet is gone | Normal                                                                                       |
| Foreign PDB name collision            | Stop reconciliation on PDB error | Refuse to adopt, update, or delete foreign PDB; abort creating remaining shard PDBs                                       | Return error (`Reconciled: False`) + Warning Event naming conflicting PDB                    |

Note on `ForceUpdateStatefulSet` selector changes: if a StatefulSet is recreated with the same selector, protection is continuous. If an immutable selector change alters pod labels between old and replacement StatefulSets, continuous simultaneous protection of both pod sets is not guaranteed; the PDB selector is updated once the replacement StatefulSet exists.

#### Informers and `ResourceReconciler`

* Each enabled controller starts a `PodDisruptionBudget` informer scoped with the same label selector as its StatefulSet informer, avoiding caching unrelated cluster PDBs.
* `operator.ResourceReconciler` adds `policy/v1` `PodDisruptionBudget` handling in `OnAdd`, `OnUpdate`, and `OnDelete` via `FindOwner(obj)`:
  * `OnUpdate` triggers reconciliation only when the PDB's `Spec`, operator-managed labels/annotations, `OwnerReferences`, or initial `DeletionTimestamp` transition (`old.GetDeletionTimestamp() == nil && cur.GetDeletionTimestamp() != nil`) changed. Status-only updates from the Kubernetes disruption controller (including on already-terminating PDBs) are ignored to avoid reconcile loops.
  * When the controller `ownerReference` changes (removed or replaced), `OnUpdate` resolves and enqueues both `FindOwner(old)` and `FindOwner(cur)` (deduplicated). Because `cur` no longer identifies the original CR, checking `old` ensures the original CR reconciles and detects the ownership conflict without force-reclaiming the object.

#### Ownership, updates, and cleanup

* **Ownership safety:** Never adopt, modify, or delete a PDB unless `metav1.IsControlledBy(existing, cr)` is true (re-verified on live `Get` after `AlreadyExists` and inside every `RetryOnConflict` attempt). For sharded CRs, reconcile shard 0 (`prometheus-<name>`) first so a name collision with an external PDB fails before creating budgets for shards `1..N-1`. If the existing PDB is terminating (`DeletionTimestamp != nil`) on cache lookup, after `AlreadyExists`, or inside `RetryOnConflict`, return a retryable error rather than updating it or relying on `OnDelete`.
* **Updates:** `policy/v1` PDB spec and selector fields are mutable via standard `Update`. Build `desired.Spec` cleanly on each update (clearing the previous `minAvailable`/`maxUnavailable` field when switching), never write or compare `PDB.Status`, and skip API writes when spec, operator-owned metadata, and owner reference match.
* **Race-safe deletes:** Guard every `Delete` with `Preconditions: &metav1.Preconditions{UID: &pdb.UID, ResourceVersion: &pdb.ResourceVersion}` so a stale delete cannot remove a foreign PDB recreated with the same name or changed owner. Treat `NotFound` as success.
* **Cleanup scope:** Only runs when `PodDisruptionBudget=true`, `spec.paused` is false, and (for `PrometheusAgent`) mode is `StatefulSet`. While `spec.podDisruptionBudget != nil`, retain PDBs for `expectedActiveShards ∪ existingStatefulSets` (covering active shards mid-recreation, retained shards under `ShardRetentionPolicy`, and scaled-down shards still in `DeletionInProgress`); delete an excess PDB only after its StatefulSet is confirmed gone and re-verify the shard is not back in `expectedActiveShards`. When `spec.podDisruptionBudget == nil`, delete matching owned PDBs from the scoped informer and also check each existing StatefulSet name of that CR via direct `Get` (skipping foreign PDBs, and guarding deletes with `IsControlledBy` and preconditions `Delete`). Manually stripping reserved `managed-by` labels from an orphaned PDB whose StatefulSet is already gone is outside operator recovery, matching StatefulSet informer semantics.

### End-user migration guidance

The operator does not adopt or migrate external PDBs automatically. The steps below are intended as manual migration guidance for end-user documentation when moving from static manifests (such as `kube-prometheus` or Helm charts):

* **Risks to document:** An external PDB with the same name (`prometheus-k8s`, `alertmanager-main`) causes a reconciliation error; an external PDB with a different name whose selector overlaps with workload pods causes Kubernetes eviction failures (`Multiple PodDisruptionBudgets match this pod`).
* **Migration steps:**
  1. Upgrade `prometheus-operator` on Kubernetes 1.31+, add `policy/poddisruptionbudgets` permissions to its `ClusterRole`, and enable `--feature-gates=PodDisruptionBudget=true`.
  2. Identify all existing PDBs in the namespace whose selector matches the workload's pods (regardless of name) and stop external tooling (Helm, Argo CD, Flux, or Jsonnet) from recreating them.
  3. Delete the overlapping unmanaged PDB(s) and add `spec.podDisruptionBudget` to the CR.
  4. Verify that every expected shard PDB exists, is owned by the CR, and reports `status.observedGeneration == metadata.generation` with the expected `status.expectedPods` and `status.disruptionsAllowed` before running any node drain.
* **Unprotected window:** Pods are without PDB protection from step 3 until step 4 completes; schedule migration outside active node drains or upgrades.

### Testing and verification

1. **CRD / CEL validation tests (against a real Kubernetes API server with raw JSON):**
   * Mutual exclusivity of `minAvailable`/`maxUnavailable` (with and without `unhealthyPodEvictionPolicy`) and empty `{}` rejection.
   * Valid/invalid integers including `0`, `-1`, `2147483647`, `2147483648`, and values exceeding int64 (assert request rejection for >int64 rather than a specific CEL error message).
   * Canonical percentages (`0%`, `9%`, `10%`, `100%`) vs rejected forms (`00%`, `01%`, `101%`, `"1"`, whitespace).
   * `unhealthyPodEvictionPolicy` enum validation (`IfHealthyBudget`, `AlwaysAllow`, and invalid values).
   * `PrometheusAgent` `DaemonSet` mode rejection.
2. **Controller unit tests (all four CRDs):**
   * Selector isolation: generated PDB matches its own StatefulSet's pods and does not match pods of an adjacent shard or another CR instance in the same namespace.
   * Startup preflight: reject Kubernetes < 1.31 or missing RBAC when `PodDisruptionBudget=true`; allow startup when `PodDisruptionBudget=false`.
   * Disabled feature gate: modifying `spec.podDisruptionBudget` and workload config simultaneously still reconciles the workload, emits a Warning Event, sets `IgnoredFieldsReason` in status without overwriting higher-priority reasons, makes zero PDB API calls, and clears the ignored-field message once the gate is enabled or the field is removed.
   * `AlreadyExists` cache lag (owned PDB updated cleanly), terminating PDB (requeued without updating across cache, `AlreadyExists`, and `RetryOnConflict` paths), and foreign PDB collision on shard 0 when `spec.podDisruptionBudget != nil` (reconciliation fails with error, foreign PDB untouched, no shard `1..N-1` PDBs created) vs foreign PDB skipped when `spec.podDisruptionBudget == nil`.
   * Race-safe `Delete` and label-strip cleanup: replacing a PDB with a foreign PDB of the same name (new UID) before a stale `Delete` runs leaves the foreign PDB intact; stripping the management label and unsetting `spec.podDisruptionBudget` still deletes the active StatefulSet's owned PDB via direct `Get`.
   * Update and drift healing: distinguish CR budget change (including switching `minAvailable` to `maxUnavailable` with old field cleared, and setting/clearing `unhealthyPodEvictionPolicy`), manual tampering with PDB spec (healed even when StatefulSet is up to date), controller `ownerReference` removal/replacement (re-enqueues previous CR), terminating transition (enqueues CR once while subsequent status-only updates are ignored), and PDB status-only update (ignored, zero API writes).
   * `ForceUpdateStatefulSet`: PDB stays alive and selector matches active pods before and after recreation.
   * Normal scale-down (without `Retain`) keeps the departing shard's PDB while the StatefulSet is in `DeletionInProgress`, deletes it only after the StatefulSet is confirmed gone, and skips deletion if the shard is scaled back up before cleanup completes.
   * `ShardRetentionPolicy` (`whenScaled: Retain`): retain shard, enable/change budget after scale-down, verify retained shard PDB updates and survives replica changes, verify cleanup both on removing `spec.podDisruptionBudget` and after StatefulSet deletion completes.
   * `PrometheusAgent` switch from `StatefulSet` to `DaemonSet` mode (with `spec.podDisruptionBudget` unset) skips PDB reconciliation and leaves existing StatefulSet PDBs untouched.
   * `spec.paused: true` leaves PDBs untouched.
3. **End-to-end tests (feature-gated e2e suite):**
   * Wait for Ready pods, `status.observedGeneration == metadata.generation`, and expected `status.disruptionsAllowed` on a multi-replica sharded `Prometheus` and `Alertmanager`.
   * Exercise the Kubernetes Eviction API directly: confirm first eviction in shard 0 succeeds, second concurrent eviction in shard 0 is rejected specifically due to disruption budget exhaustion (not a multiple-PDB conflict), and eviction in shard 1 remains allowed.
   * Verify drift healing after manual PDB deletion and cleanup on shard scale-down and field removal.

## Alternatives

1. **Auto-create PDBs whenever `replicas > 1` without a CRD field (original 2021 suggestion).** Rejected because upgrading the operator would collide with existing `kube-prometheus` and Helm PDBs, risk dual-PDB eviction errors, break clusters with older RBAC, and prevent configuring `minAvailable` vs `maxUnavailable` or protecting single-replica workloads.
2. **Make the `StatefulSet` the PDB owner instead of the CR.** Rejected because `ForceUpdateStatefulSet` deletes and recreates StatefulSets on HTTP 422 immutable-field updates, causing Kubernetes GC to drop the PDB during recreation.
3. **Add a suffix such as `<statefulset>-pdb` to avoid name collisions with `kube-prometheus`.** Rejected because `kube-prometheus`'s `prometheus-k8s` PDB selects pods across all shards; using a different name would still overlap on pod selectors and trigger `Multiple PodDisruptionBudgets match this pod`. Reusing the StatefulSet name surfaces the collision on shard 0 immediately.
4. **Combine pod placement (`spreadStrategy` / `topologySpreadConstraints`) into this proposal.** Rejected to keep scope focused, since `CommonPrometheusFields.topologySpreadConstraints` already provides `additionalLabelSelectors` for shard-aware spreading.
5. **Run an unfiltered PDB informer across all watched namespaces.** Rejected to avoid caching unrelated user PDBs in large multi-tenant clusters, staying consistent with the operator's scoped StatefulSet informers.

## Action Plan

* [ ] Approve design proposal ([#3917](https://github.com/prometheus-operator/prometheus-operator/issues/3917))
* [ ] Add `PodDisruptionBudget` feature gate, `ClusterRole` RBAC rules, startup preflight checks (Kubernetes 1.31+ and RBAC), `PodDisruptionBudgetSpec` CRD types with CEL validations, race-safe `pkg/k8s` PDB helpers, and `ResourceReconciler` PDB handlers
* [ ] Wire PDB reconciliation and cleanup into `Prometheus`, `PrometheusAgent`, `Alertmanager`, and `ThanosRuler` controllers with unit tests
* [ ] Add feature-gated e2e tests and end-user documentation (including manual migration guide)
* [ ] Graduate `PodDisruptionBudget` feature gate from Alpha to Beta and GA in subsequent releases
