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
* Keep PDB errors isolated so a PDB conflict or disabled feature gate never blocks StatefulSet, configuration, or rule reconciliation.
* Reconcile PDB lifecycle across shard scaling, `ShardRetentionPolicy`, StatefulSet recreation, `spec.paused`, `controller-id` handoff, `PrometheusAgent` mode switches, and CR deletion.
* Document a safe migration sequence from externally managed PDBs.

## Non-Goals

* Auto-creating PDBs when `spec.podDisruptionBudget` is unset.
* Managing pod placement (`podAntiAffinity`, `topologySpreadConstraints`, or a `spreadStrategy` abstraction). `CommonPrometheusFields.topologySpreadConstraints` already supports `additionalLabelSelectors` (`OnShard` / `OnResource`).
* Supporting PDBs for `PrometheusAgent` in `DaemonSet` mode.
* Adding user-defined PDB `metadata` (`labels`/`annotations`) in the initial release.
* Exposing `unhealthyPodEvictionPolicy` in the initial release. `policy/v1` PDBs require Kubernetes 1.21+, whereas `unhealthyPodEvictionPolicy` reached GA in Kubernetes 1.31; deferring it avoids accepting a CRD field that older clusters cannot enforce.
* Changing the operator's overall minimum Kubernetes version; only this feature requires Kubernetes 1.21+ (`policy/v1`).

## How

### Feature gate and RBAC rollout

The operator's `ClusterRole` (`jsonnet/prometheus-operator/prometheus-operator.libsonnet` and generated manifests) does not currently grant permissions on `policy/poddisruptionbudgets`. To avoid breaking upgrades on clusters with older RBAC:

* Introduce an alpha feature gate `PodDisruptionBudget` in `pkg/operator/feature_gates.go`, **disabled by default** (`--feature-gates=PodDisruptionBudget=true`).
* Add `apiGroups: ["policy"]`, `resources: ["poddisruptionbudgets"]`, `verbs: ["get", "list", "watch", "create", "update", "delete"]` to the operator's `ClusterRole` manifests.

Startup preflight when `PodDisruptionBudget=true`:

1. First determine which workload controllers are enabled (CRDs present and accessible), then derive each enabled controller's PDB watch scope (`PrometheusAllowList` for `Prometheus`/`PrometheusAgent`, `AlertmanagerAllowList` for `Alertmanager`, `ThanosRulerAllowList` for `ThanosRuler`). Controllers whose CRDs are absent do not trigger RBAC checks.
2. When a controller watches all namespaces (including when `--deny-namespaces` is set with an empty allowlist), `SelfSubjectAccessReviews` must verify cluster-wide `list`/`watch` (as well as `get`, `create`, `update`, `delete`), not just individual namespaces. When an explicit allowlist is set, verify permissions in each allowed namespace.
3. Run discovery for `policy/v1` `poddisruptionbudgets` and `SelfSubjectAccessReviews` before starting informers and waiting for cache sync. Distinguish and log API unavailable (`policy/v1` unsupported), RBAC `Forbidden`, and discovery errors, and fail startup fast when the gate is explicitly enabled without prerequisites (matching `PrometheusAgentDaemonSet` in `cmd/operator/main.go`).

Behavior when `PodDisruptionBudget=false` (default):

* No PDB informer is started and no PDB API calls are made.
* If a CR sets `spec.podDisruptionBudget`, workload reconciliation (StatefulSets, configuration Secrets, rule ConfigMaps) continues normally. The controller logs a warning and emits a `Warning` Event with reason `FeatureGateDisabled` stating that the operator is not reconciling `spec.podDisruptionBudget` while the `PodDisruptionBudget` feature gate is disabled (without claiming pods are unprotected, since an existing PDB may still be active if the gate was recently turned off).

Disabling the feature gate safely:

* Before turning off `PodDisruptionBudget`, users must remove `spec.podDisruptionBudget` from all CRs and wait for the operator to delete the managed PDBs. Turning the gate off stops PDB reconciliation and leaves existing PDBs active.

### API changes

Add `PodDisruptionBudgetSpec` in `pkg/apis/monitoring/v1/types.go` (named with the `Spec` suffix to distinguish it from the Kubernetes `policy/v1` `PodDisruptionBudget` type) and expose an optional `PodDisruptionBudget *PodDisruptionBudgetSpec` field (`json:"podDisruptionBudget,omitempty"`) on `CommonPrometheusFields` (`Prometheus` and `PrometheusAgent`), `AlertmanagerSpec`, and `ThanosRulerSpec`.

```go
// PodDisruptionBudgetSpec defines the PodDisruptionBudget managed by the operator.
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
}
```

On `PrometheusAgentSpec` (`pkg/apis/monitoring/v1alpha1/prometheusagent_types.go`), reject PDB configuration in `DaemonSet` mode:

```go
// +kubebuilder:validation:XValidation:rule="!(has(self.mode) && self.mode == 'DaemonSet' && has(self.podDisruptionBudget))",message="podDisruptionBudget cannot be set when mode is DaemonSet"
```

Validation and budget semantics:

* **Presence and empty struct:** Omitting `spec.podDisruptionBudget` (`nil`) means the operator does not manage PDBs for that CR. An empty object (`podDisruptionBudget: {}`) is rejected by CRD validation so there is no implicit default.
* **Canonical percentage format:** String values must use canonical percentage syntax (`0%` through `100%`, matching `^(100|[1-9]?[0-9])%$`). Non-canonical forms such as `00%`, `01%`, `101%`, `"1"`, or whitespace are intentionally rejected.
* **Integer bounds:** Integer values are bounded to `[0, 2147483647]` to match `int32` (`intstr.IntOrString.IntVal`).
* **Zero and single-replica semantics:** `has(...)` distinguishes `0` from unset. `minAvailable: 0` requires zero healthy replicas to remain; `maxUnavailable: 0` forbids evicting any healthy replica via the Eviction API. Setting both fields (even if both are `0`) is rejected. The operator does not skip or delete an explicitly configured PDB when `spec.replicas` is `1` (or `0`): if a user sets `minAvailable: 1` on a single-replica workload, the operator honors it so voluntary eviction of that healthy pod is blocked, while `maxUnavailable: 1` or `maxUnavailable: "1%"` (which Kubernetes rounds up to `1` on a 1-replica workload) allows eviction.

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
```

### Naming, selector, metadata, and ownership

For each StatefulSet managed by a CR, the operator manages one `policy/v1` `PodDisruptionBudget` in the same namespace:

* **Name:** Reuses the StatefulSet name (`statefulSet.Name`), such as `prometheus-k8s`, `prometheus-k8s-shard-1`, `prometheus-agent-main`, `alertmanager-main`, or `thanos-ruler-main`.
* **Selector:** Deep copy of the StatefulSet's `spec.selector`, asserted non-empty before writing (an empty `{}` selector in `policy/v1` matches every pod in the namespace). Reusing the StatefulSet's selector guarantees exact pod targeting across all four CRDs, including `operator.prometheus.io/shard` and custom `--labels`.
* **Ownership:** Controller `OwnerReference` points to the CR (`operator.WithManagingOwner(cr)`), **not** the StatefulSet. When `k8s.ForceUpdateStatefulSet` deletes and recreates a StatefulSet after an HTTP 422 immutable-field update, CR ownership keeps the PDB object alive instead of triggering Kubernetes garbage collection. Deleting the CR garbage-collects all of its PDBs automatically.
* **Metadata ownership:** To avoid ambiguity when labels are removed from the CR versus added manually on the PDB, the operator does **not** mirror arbitrary CR labels or annotations onto the PDB. Instead, the operator owns and restores only a fixed set of keys:
  * Management labels (`managed-by: prometheus-operator`, `app.kubernetes.io/managed-by: prometheus-operator`)
  * Workload selector/identity labels (including `operator.prometheus.io/name`, `operator.prometheus.io/shard`, and `operator.prometheus.io/mode` for `Prometheus`/`PrometheusAgent`, taking precedence over `--labels` on key collision)
  * Operator-configured `--labels` and `--annotations`
  * All other user-added labels and annotations on the PDB are preserved across updates.

### Reconciliation, state transitions, and safety guards

#### State matrix

| State                                       | Workload action                      | PDB action                                                                                                                | User signal                                                |
|:--------------------------------------------|:-------------------------------------|:--------------------------------------------------------------------------------------------------------------------------|:-----------------------------------------------------------|
| `spec.paused: true`                         | Skip StatefulSet sync                | Skip all PDB reads/writes/deletes                                                                                         | `status.paused: true`                                      |
| Gate disabled, field unset                  | Normal sync                          | No PDB API calls                                                                                                          | Normal `Reconciled: True`                                  |
| Gate disabled, field set                    | Normal sync (not blocked)            | No PDB API calls                                                                                                          | Warning log + `FeatureGateDisabled` Warning Event          |
| Gate enabled, field unset (`nil`)           | Normal sync                          | Delete managed PDBs for this CR (see cleanup below)                                                                       | Normal `Reconciled: True`                                  |
| Gate enabled, new StatefulSet               | Create StatefulSet                   | Create PDB first with validated desired selector; if PDB fails, still create StatefulSet                                  | Surface PDB error on `Reconciled: False` + Warning Event   |
| Gate enabled, existing StatefulSet          | Normal update/skip                   | Reconcile PDB independently of StatefulSet `IsStatefulSetUpToDate` early returns                                          | Normal or PDB error                                        |
| StatefulSet `DeletionInProgress`            | Wait for deletion to complete        | Keep existing PDB untouched (do not delete or rewrite selector while old pods may still run)                              | Reconcile selector after replacement exists                |
| Retained shard (`whenScaled: Retain`)       | Keep StatefulSet until deadline      | Create/update PDB to CR's current budget using retained StatefulSet's selector; delete PDB only after StatefulSet is gone | Normal                                                     |
| `PrometheusAgent` in `DaemonSet` mode       | Sync DaemonSet                       | Delete any remaining operator-managed PDBs owned by this `PrometheusAgent` (skipped if `paused`)                          | Normal                                                     |
| Foreign PDB name collision                  | Continue workload sync (not blocked) | Refuse to adopt, update, or delete foreign PDB; abort creating remaining shard PDBs                                       | `Reconciled: False` + Warning Event naming conflicting PDB |
| `controller-id` changed to another operator | Old operator ignores CR              | Old operator makes no writes/deletes; new operator adopts seamlessly (same CR UID)                                        | Normal                                                     |

Note on `ForceUpdateStatefulSet` selector changes: if a StatefulSet is recreated with the same selector, protection is continuous. If an immutable selector change alters pod labels between old and replacement StatefulSets, continuous simultaneous protection of both pod sets is not guaranteed; the PDB selector is updated once the replacement StatefulSet exists.

#### Informers, `ResourceReconciler`, and controller-id scoping

* Each enabled controller starts a `PodDisruptionBudget` informer scoped with the same label selector as its StatefulSet informer, avoiding caching unrelated cluster PDBs.
* `operator.ResourceReconciler` adds `policy/v1` `PodDisruptionBudget` handling in `OnAdd`, `OnUpdate`, and `OnDelete` via `FindOwner(obj)`:
  * Because `rr.hasStateChanged(old, cur)` checks only `Generation`, `Labels`, and `Annotations`, `OnUpdate` must **also** check for changes to `OwnerReferences` (using Kubernetes semantic equality on `old.GetOwnerReferences()` vs `cur.GetOwnerReferences()`) and the transition to terminating (`old.GetDeletionTimestamp() == nil && cur.GetDeletionTimestamp() != nil`). Checking the transition rather than `cur.GetDeletionTimestamp() != nil` ensures subsequent status-only updates on an already-terminating PDB do not trigger reconcile loops. If none of those changed, return immediately without enqueueing reconciliation or status updates.
  * When `OwnerReferences` changed, resolve and enqueue **both** the previous owner (`FindOwner(old)`) and the current owner (`FindOwner(cur)`).
  * On spec, managed-label, owner, terminating, or deletion drift, enqueue only the owning CR key(s). Before any write or delete, reconciliation validates the parent CR through the controller's normal namespace allowlist/denylist and `operator.prometheus.io/controller-id` check (never trusting annotations copied onto the PDB).

#### Safe Create, Update, and Delete helpers (`pkg/k8s`)

1. **Create and `AlreadyExists` race:**
   * Try reading from cache; if absent, call `Create`.
   * If `Create` returns `AlreadyExists`, perform a live `Get` by name.
   * If `Get` returns `NotFound`, requeue.
   * If the object is terminating (`DeletionTimestamp != nil`), do not update it and **explicitly requeue** the CR (returning a retryable error after workload sync completes). Do not rely solely on `OnDelete`, since an uncached or foreign terminating PDB will not deliver a delete event for this CR.
   * If `metav1.IsControlledBy(existing, cr)` is `false`, do not adopt, modify, or delete it; return an ownership conflict error.
   * If `metav1.IsControlledBy(existing, cr)` is `true` (normal informer cache lag), pass `existing` into the standard compare/update path using its `ResourceVersion`.
   * For sharded CRs, reconcile shard 0 (`prometheus-<name>`) before creating PDBs for shards `1..N-1`; abort remaining PDB creates if shard 0 hits an ownership conflict.
2. **Update:**
   * `policy/v1` PDB `spec.selector` and budget fields are mutable via standard `Update`; no delete-and-recreate path is needed.
   * Inside every `retry.RetryOnConflict` attempt, re-fetch the live PDB and re-verify `metav1.IsControlledBy(existing, cr)` before updating.
   * Build `desired.Spec` from scratch (setting only `MinAvailable` or `MaxUnavailable`, plus `Selector`) so switching between `minAvailable` and `maxUnavailable` clears the previous field.
   * Never copy or compare `PDB.Status` or server-managed metadata; skip `Update` when `Spec`, operator-owned labels/annotations, and `OwnerReferences` already match.
3. **Race-safe Delete:**
   * Before deleting any PDB, verify `metav1.IsControlledBy(pdb, cr)` and issue `Delete` with `Preconditions: &metav1.Preconditions{UID: &pdb.UID, ResourceVersion: &pdb.ResourceVersion}`.
   * `UID` prevents deleting a newly created foreign PDB that reused the same name; `ResourceVersion` prevents deleting a PDB whose ownership changed concurrently.
   * On `Conflict` (409), re-fetch, re-verify `IsControlledBy`, and retry; treat `NotFound` as success.
4. **Cleanup coverage without per-resync namespace scans:**
   * While `spec.podDisruptionBudget != nil`, retain PDBs for `expectedActiveShards ∪ existingStatefulSets` (covering active shards mid-recreation, retained shards under `ShardRetentionPolicy`, and scaled-down shards still in `DeletionInProgress`). Delete an excess managed PDB only after its StatefulSet is confirmed gone (absent from the StatefulSet informer and confirmed `NotFound` via `Get` if needed), and re-verify immediately before deleting that the shard is not back in `expectedActiveShards`.
   * When `spec.podDisruptionBudget == nil` (or when `PrometheusAgent` is in `DaemonSet` mode), delete all matching PDBs from the scoped informer for that CR **and** check each existing StatefulSet name of that CR via direct `Get` (guarded by `IsControlledBy` and preconditions `Delete`). This cleans up active-workload PDBs even if their management label was stripped before disabling the field, without requiring a namespace-wide `List` (and with zero API calls when the feature gate is disabled). Manually stripping reserved `managed-by` labels from an orphaned PDB whose StatefulSet is already gone remains outside operator recovery, matching existing StatefulSet informer semantics.

### Migration from `kube-prometheus` and Helm charts

Name collision detection on shard 0 catches conflicts with `kube-prometheus`'s `prometheus-k8s`, but the operator cannot detect arbitrary differently named PDBs whose selectors overlap with workload pods. Before enabling `spec.podDisruptionBudget`, inspect all PDBs in the namespace matching the workload's pods:

1. Upgrade `prometheus-operator`, add `policy/poddisruptionbudgets` permissions to its `ClusterRole`, and enable `--feature-gates=PodDisruptionBudget=true`.
2. Check for any existing PDB in the namespace whose selector matches the workload's pods (regardless of PDB name).
3. Stop external tooling (Helm, Argo CD, Flux, or Jsonnet) from recreating those static PDB manifests.
4. Delete the overlapping unmanaged PDB(s).
5. Add `spec.podDisruptionBudget` to the CR (`Prometheus`, `PrometheusAgent`, `Alertmanager`, or `ThanosRuler`).
6. Wait until every operator-managed PDB exists, is controlled by the CR, and reports `status.observedGeneration == metadata.generation` with the expected `status.expectedPods` and `status.disruptionsAllowed` before running any node drain.

The unprotected window starts at step 4 and ends only when step 6 completes (after the Kubernetes disruption controller has processed each new PDB's generation). Schedule migration outside active node drains or upgrades.

### Testing and verification

1. **CRD / CEL validation tests (against a real Kubernetes API server with raw JSON):**
   * Mutual exclusivity and empty `{}` rejection.
   * Valid/invalid integers including `0`, `-1`, `2147483647`, `2147483648`, and values exceeding int64 (assert request rejection for >int64 rather than a specific CEL error message).
   * Canonical percentages (`0%`, `9%`, `10%`, `100%`) vs rejected forms (`00%`, `01%`, `101%`, `"1"`, whitespace).
   * `PrometheusAgent` `DaemonSet` mode rejection.
2. **Controller unit tests (all four CRDs):**
   * Selector isolation: generated PDB matches its own StatefulSet's pods and does not match pods of an adjacent shard or another CR instance in the same namespace.
   * Disabled feature gate: modifying `spec.podDisruptionBudget` and workload config simultaneously still reconciles the workload and emits `FeatureGateDisabled` without making PDB API calls.
   * `AlreadyExists` cache lag (owned PDB updated cleanly), terminating PDB (not updated and CR explicitly requeued), and foreign PDB collision on shard 0 (foreign PDB untouched, no shard `1..N-1` PDBs created, workload sync still succeeds).
   * Race-safe `Delete` and label-strip cleanup: replacing a PDB with a foreign PDB of the same name (new UID) before a stale `Delete` runs leaves the foreign PDB intact; stripping the management label and then unsetting `spec.podDisruptionBudget` still deletes the active StatefulSet's owned PDB via direct `Get`.
   * Update & drift healing: distinguish CR budget change (including switching `minAvailable` to `maxUnavailable` with old field cleared), manual tampering with PDB spec, ownerReference change/removal (re-enqueues previous CR), terminating transition (enqueues CR once while subsequent status-only updates on the terminating PDB are ignored), and PDB status-only update (ignored, zero API writes).
   * Normal scale-down (without `Retain`) keeps the departing shard's PDB while the StatefulSet is in `DeletionInProgress`, deletes it only after the StatefulSet is confirmed gone, and skips deletion if the shard is scaled back up before cleanup completes.
   * `ForceUpdateStatefulSet`: PDB stays alive and selector matches active pods before and after recreation.
   * `ShardRetentionPolicy` (`whenScaled: Retain`): retain shard, enable/change budget after scale-down, verify retained shard PDB updates and survives replica changes, verify cleanup both on removing `spec.podDisruptionBudget` and after StatefulSet deletion completes.
   * `PrometheusAgent` transition from `StatefulSet` to `DaemonSet` mode removes prior PDB (unless `paused`).
   * Multi-operator `controller-id` handoff and `--deny-namespaces` isolation.
   * `spec.paused: true` leaves PDBs untouched.
3. **End-to-end tests (feature-gated e2e suite):**
   * Wait for Ready pods and `status.observedGeneration == metadata.generation` on a multi-replica sharded `Prometheus` and `Alertmanager`.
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
* [ ] Add `PodDisruptionBudget` feature gate, `ClusterRole` RBAC rules, startup preflight checks, `PodDisruptionBudgetSpec` CRD types with CEL validations, race-safe `pkg/k8s` PDB helpers, and `ResourceReconciler` PDB handlers
* [ ] Wire PDB reconciliation and cleanup into `Prometheus`, `PrometheusAgent`, `Alertmanager`, and `ThanosRuler` controllers with unit tests
* [ ] Add feature-gated e2e tests and user documentation (including migration guide from `kube-prometheus`)
* [ ] Graduate `PodDisruptionBudget` feature gate from Alpha to Beta and GA in subsequent releases
