## Manage PodDisruptionBudget objects for workload resources

* **Owners:**
  * [@banlor](https://github.com/banlor)
* **Status:**
  * `Proposed`
* **Related Tickets:**
  * [#3917](https://github.com/prometheus-operator/prometheus-operator/issues/3917)
* **Other docs:**
  * [Kubernetes PodDisruptionBudget documentation](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/)
  * [kube-prometheus#1035](https://github.com/prometheus-operator/kube-prometheus/pull/1035)
  * [kube-prometheus#1036](https://github.com/prometheus-operator/kube-prometheus/pull/1036)

This proposal adds opt-in `policy/v1` `PodDisruptionBudget` management to `Prometheus`, `PrometheusAgent` (StatefulSet mode), `Alertmanager`, and `ThanosRuler`, creating one budget per StatefulSet so sharded workloads are protected per shard.

## Why

Node drains, upgrades, or autoscaler scale-downs can evict all replicas of a monitoring workload or shard at once, interrupting scraping, alerting, or rule evaluation.

Externally managed PDBs (`kube-prometheus`, Helm charts) typically omit `operator.prometheus.io/shard`, so a single `prometheus-k8s` PDB cannot protect individual shards when `shards > 1` and drifts as `.spec.shards` changes.

## Goals

* Add opt-in `spec.podDisruptionBudget` to `Prometheus`, `PrometheusAgent` (StatefulSet mode), `Alertmanager`, and `ThanosRuler`, creating one PDB per StatefulSet using its pod selector.
* Keep upgrades non-breaking when disabled (no extra PDB RBAC required, existing PDBs untouched) and manage the full PDB lifecycle once enabled.

## Non-goals

* Auto-creating PDBs when `spec.podDisruptionBudget` is unset.
* Adopting pre-existing external PDBs.
* Managing pod placement (`podAntiAffinity`, `topologySpreadConstraints`, `spreadStrategy`).
* Supporting `PrometheusAgent` in `DaemonSet` mode (or cleaning up legacy StatefulSet PDBs).
* Supporting custom PDB `labels`/`annotations` initially.
* Raising the operator's global minimum Kubernetes version (only this feature needs 1.31+).

## How

### Feature gate, Kubernetes version, and RBAC

* Introduce an alpha feature gate `PodDisruptionBudget` (disabled by default) and grant `policy/poddisruptionbudgets` (`get`, `list`, `watch`, `create`, `update`, `delete`) in the operator's `ClusterRole`.
* When enabled, startup fails fast unless Kubernetes is 1.31+ (where `unhealthyPodEvictionPolicy` is GA) and PDB RBAC is available in each enabled controller's watched namespaces.
* When disabled, skip all PDB checks, informers, and API calls. If `spec.podDisruptionBudget` is set, workload sync continues with a warning log, Warning Event, and `FeatureGateDisabled` (`FeatureGateDisabledReason`) on `Reconciled: True` unless a higher-priority reason is already set.

### API

Add `PodDisruptionBudgetSpec` and `UnhealthyPodEvictionPolicyType` in `pkg/apis/monitoring/v1/types.go`, exposed as `json:"podDisruptionBudget,omitempty"`:

* `CommonPrometheusFields.PodDisruptionBudgetForShards` on `Prometheus` and `PrometheusAgent` (StatefulSet mode): one PDB per shard StatefulSet.
* `AlertmanagerSpec.PodDisruptionBudget` and `ThanosRulerSpec.PodDisruptionBudget`: one PDB per StatefulSet.

```go
// +kubebuilder:validation:Enum=IfHealthyBudget;AlwaysAllow
type UnhealthyPodEvictionPolicyType string

const (
	IfHealthyBudgetPolicy UnhealthyPodEvictionPolicyType = "IfHealthyBudget"
	AlwaysAllowPolicy     UnhealthyPodEvictionPolicyType = "AlwaysAllow"
)

// PodDisruptionBudgetSpec defines operator-managed PDB settings (one PDB per StatefulSet/shard).
// +kubebuilder:validation:XValidation:rule="has(self.minAvailable) != has(self.maxUnavailable)",message="exactly one of minAvailable or maxUnavailable must be specified"
type PodDisruptionBudgetSpec struct {
	// +kubebuilder:validation:XIntOrString
	// +kubebuilder:validation:XValidation:rule="type(self) == int ? self >= 0 && self <= 2147483647 : self.matches('^(100|[1-9]?[0-9])%$')",message="minAvailable must be a non-negative 32-bit integer or a canonical percentage between 0% and 100%"
	// +optional
	MinAvailable *intstr.IntOrString `json:"minAvailable,omitempty"`

	// +kubebuilder:validation:XIntOrString
	// +kubebuilder:validation:XValidation:rule="type(self) == int ? self >= 0 && self <= 2147483647 : self.matches('^(100|[1-9]?[0-9])%$')",message="maxUnavailable must be a non-negative 32-bit integer or a canonical percentage between 0% and 100%"
	// +optional
	MaxUnavailable *intstr.IntOrString `json:"maxUnavailable,omitempty"`

	// Defaults to Kubernetes IfHealthyBudget when unset.
	// +optional
	UnhealthyPodEvictionPolicy *UnhealthyPodEvictionPolicyType `json:"unhealthyPodEvictionPolicy,omitempty"`
}
```

On `PrometheusAgentSpec` (`pkg/apis/monitoring/v1alpha1/prometheusagent_types.go`), reject PDBs in `DaemonSet` mode:

```go
// +kubebuilder:validation:XValidation:rule="!(has(self.mode) && self.mode == 'DaemonSet' && has(self.podDisruptionBudget))",message="podDisruptionBudget cannot be set when mode is DaemonSet"
```

When `spec.podDisruptionBudget` is `nil`, no PDB is created; `{}` is rejected by CEL so there is no implicit default. Restrictive budgets (e.g. `minAvailable: 1` with `replicas: 1`, `maxUnavailable: 0`) are still reconciled: when desired per-shard `replicas > 0` (`nil` defaults to `1`) and the scaled budget blocks evicting any healthy pod, log a warning and set `PodDisruptionBudgetBlocksEvictions` (`PodDisruptionBudgetBlocksEvictionsReason`) on `Reconciled: True` without overwriting errors or higher-priority reasons.

Example sharded `Prometheus` and resulting shard 0 `PodDisruptionBudget`:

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

### Reconciliation

* **Shape and ownership:** One `policy/v1` PDB per StatefulSet in the same namespace with the same name and `spec.selector`. The controller `OwnerReference` points to the CR so the PDB survives StatefulSet recreation and is garbage-collected on CR deletion. Metadata follows operator conventions without mirroring CR labels or annotations.
* **Sync and skips:** Reconcile StatefulSets first, then PDBs, failing (`Reconciled: False`) on error. Skip all PDB calls when `spec.paused: true`, the gate is disabled, or `PrometheusAgent` runs in `DaemonSet` mode.
* **Collisions:** Check ownership with `metav1.IsControlledBy(existing, cr)`. If a same-name PDB is not controlled by the CR, leave it untouched, emit a Warning Event, and fail reconciliation; sync shard 0 first so collisions fail before creating shards `1..N-1`.
* **Informers and cleanup:** Watch PDBs with the same scoped selector as StatefulSets and ignore status-only disruption-controller updates. When `spec.podDisruptionBudget` is `nil`, delete only CR-controlled PDBs. When set, reconcile active and retained shards (`whenScaled: Retain`), leave owned PDBs for terminating StatefulSets (`DeletionInProgress`) untouched, and delete excess owned PDBs only after their StatefulSet is gone.

### Migration

This proposal assumes no pre-existing PDB. Users moving off `kube-prometheus` or Helm PDBs should stop external tooling from managing the old PDB, delete it (overlapping PDBs break evictions; same-name foreign PDBs fail reconciliation), then set `spec.podDisruptionBudget` outside active drains.

## Alternatives

* **Auto-create PDBs when `replicas > 1`:** Collides with external PDBs on upgrade, requires PDB RBAC immediately, and prevents configuring `minAvailable`/`maxUnavailable` or protecting single-replica workloads.
* **Own PDBs by the `StatefulSet`:** StatefulSet recreation on immutable-field updates would garbage-collect the PDB.
* **Use a `-pdb` suffix:** Still overlaps `kube-prometheus`'s cross-shard selector; reusing the StatefulSet name surfaces shard 0 collisions immediately.
* **Bundle pod placement (`spreadStrategy`):** Out of scope; `topologySpreadConstraints` already covers shard-aware spreading.

## Action Plan

* [ ] Approve proposal ([#3917](https://github.com/prometheus-operator/prometheus-operator/issues/3917))
* [ ] Add feature gate, RBAC, startup preflight, CRD types/CEL, and status reasons
* [ ] Wire reconciliation, scoped informer, cleanup, and unit tests across all four controllers
* [ ] Add feature-gated e2e eviction tests and migration docs
* [ ] Graduate `PodDisruptionBudget` from Alpha to Beta and GA
