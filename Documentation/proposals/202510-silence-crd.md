## Silence CRD

* **Owners:**
  * [coffeegoesincodecomesout](https://github.com/coffeegoesincodecomesout)
* **Based on prior work by:**
  * [mcbenjemaa](https://github.com/mcbenjemaa) — original proposal ([PR #5485](https://github.com/prometheus-operator/prometheus-operator/pull/5485))
  * [danielmellado](https://github.com/danielmellado) — follow-up proposal ([PR #7798](https://github.com/prometheus-operator/prometheus-operator/pull/7798)) and the initial API types ([PR #7806](https://github.com/prometheus-operator/prometheus-operator/pull/7806))
* **Status:**
  * `Draft`
* **Related Tickets:**
  * [#5452](https://github.com/prometheus-operator/prometheus-operator/issues/5452)
  * [#2398](https://github.com/prometheus-operator/prometheus-operator/issues/2398)
  * [#5836](https://github.com/prometheus-operator/prometheus-operator/issues/5836)
* **Other docs:**
  * Original proposal: [PR #5485](https://github.com/prometheus-operator/prometheus-operator/pull/5485)
  * Prior proposal: [PR #7798](https://github.com/prometheus-operator/prometheus-operator/pull/7798)
  * Prior API implementation: [PR #7806](https://github.com/prometheus-operator/prometheus-operator/pull/7806)

> TL;DR: This proposal defines a `Silence` CRD for prometheus-operator that enables declarative, GitOps-friendly management of Alertmanager silences as Kubernetes resources. It supersedes PR #7798, incorporating production experience from the [silence-operator](https://github.com/giantswarm/silence-operator).

## Why

Alertmanager silences are created through the Alertmanager UI or REST API. Both act directly on a running Alertmanager, so a silence exists as runtime state and nowhere else. There is no declared desired state for the cluster to converge on, and no artifact describing what should be silenced or why.

A first-class Kubernetes resource would give silences a declared source of truth: reviewable in pull requests, tracked in version control, authorized by Kubernetes RBAC alongside the alerting rules they suppress, and reconciled continuously rather than applied once.

### Pitfalls of the current solution

* **Attribution is self-reported.** `createdBy` and `comment` are free text supplied by the caller, tied to no authenticated identity.
* **Reconciling from a repository requires building a pipeline.** A CI job holding credentials for every Alertmanager, run on a schedule, blind to silences created outside it, converging on nothing between runs.
* **Authorization is all-or-nothing.** Anyone who can reach the API can silence any alert in the cluster. Restricting that today means putting a proxy in front of Alertmanager.
* **Durability depends on topology, not on intent.** Survival of a restart depends on the replica count and whether `spec.storage` is configured — a single-replica Alertmanager on the default `emptyDir` loses every silence when its pod is replaced. Persistent storage is recommended and gossip replicates silences between replicas, so in practice this mostly affects default single-replica deployments; the narrower point is that durability is a property of how Alertmanager was deployed rather than of the silence itself.

## Audience

Platform engineers and SREs operating Kubernetes clusters with prometheus-operator who want to manage Alertmanager silences declaratively, and teams that enforce GitOps practices for their observability configuration.

## Goals

* Enable GitOps-friendly silence management via a Kubernetes CRD.
* Integrate with Kubernetes RBAC for fine-grained authorization.
* Support deployments with multiple Alertmanager resources, reporting status separately for each resource that selects a Silence.
* Support multi-prometheus-operator deployments with per-operator silence scoping (see [Per-operator scoping](#per-operator-scoping)).
* Provide namespace isolation via automatic matcher injection.
* Track silence identity in a reliable fashion.
* Keep connection configuration at the Alertmanager level: the sidecar reaches its local Alertmanager using values the operator already derives from the Alertmanager resource, rather than taking secret references on individual Silence CRs, and `401`/`403` responses from the sidecar must be surfaced as a distinct metric from connectivity failures.

## Non-Goals

* Automatic cleanup of expired Silence resources — users manage their own lifecycle.
* Cross-cluster silence management.
* Real-time sync guarantees — eventual consistency is sufficient.
* Silences for Alertmanager instances not managed by prometheus-operator.
* Reporting status per Alertmanager replica. Propagating a silence between the replicas of a single Alertmanager is Alertmanager's own responsibility (see [Clustered Alertmanager](#clustered-alertmanager)).
* Reaping silences the controller did not create. Silences made through the UI, `amtool` or any other client are left alone; an enforcement mode in which Silence resources are the only permitted source of silences is out of scope here (see [Drift Detection](#drift-detection)).

## How

### API

A new namespace-scoped `Silence` resource under `monitoring.coreos.com/v1alpha1`:

```yaml
apiVersion: monitoring.coreos.com/v1alpha1
kind: Silence
metadata:
  name: high-latency-silence
  namespace: frontend
spec:
  matchers:
    - name: alertname
      value: HighLatency
      matchType: "="
    - name: severity
      value: critical
      matchType: "="
  startsAt: "2024-01-15T10:00:00Z"    # required; immutable after creation
  duration: 4h                        # required unless endsAt is set
  comment: "CHANGE-12345"             # required; passed through to Alertmanager
  createdBy: "platform-team"          # optional; defaults to prometheus-operator
status:
  bindings:
    - group: monitoring.coreos.com
      resource: alertmanagers
      name: main
      namespace: monitoring
      conditions:
        - type: Accepted
          status: "True"
          lastTransitionTime: "2024-01-15T10:01:00Z"
          observedGeneration: 1
```

**Spec fields:**

| Field                  | Type               | Required                             | Max length | Description                                                                                                                       |
|------------------------|--------------------|--------------------------------------|------------|-----------------------------------------------------------------------------------------------------------------------------------|
| `matchers`             | `[]SilenceMatcher` | Yes (min 1)                          | —          | Alert label matchers                                                                                                              |
| `matchers[].name`      | string             | Yes                                  | 256        | Label name                                                                                                                        |
| `matchers[].value`     | string             | No                                   | 1024       | Label value or regex; empty matches alerts where the label is absent or empty                                                     |
| `matchers[].matchType` | enum               | No (default `=`)                     | —          | One of `=`, `!=`, `=~`, `!~`                                                                                                      |
| `startsAt`             | RFC3339            | Yes                                  | —          | Start time; immutable after creation                                                                                              |
| `endsAt`               | RFC3339            | Exactly one of `endsAt` / `duration` | —          | Expiry time                                                                                                                       |
| `duration`             | `NonEmptyDuration` | Exactly one of `endsAt` / `duration` | —          | Expiry as an offset from the effective start time                                                                                 |
| `comment`              | string             | Yes                                  | 1024       | Human-readable annotation passed through to Alertmanager's `comment` field; useful for referencing change IDs or incident tickets |
| `createdBy`            | string             | No (default `prometheus-operator`)   | 256        | Passed through to Alertmanager's `createdBy` field                                                                                |

CEL validation: exactly one of `endsAt` or `duration` must be set; when both `startsAt` and `endsAt` are present, `startsAt` must precede `endsAt`; and `startsAt` is immutable once set.

**`startsAt` is required.** A silence always has an explicit, user-authored start time — there is no implicit "now". This keeps the field a pure part of the spec: nothing about it depends on when the resource happened to be created, or on the operator's clock at render time, which also means `kubectl get silences` always has a value to show (see Printer columns, below). Most silences do mean "suppress this now, for the next few hours", which costs the author one extra timestamp to write; see [Alertmanager API Translation](#alertmanager-api-translation) for what happens when that value has already elapsed by the time Alertmanager receives it.

**`startsAt` is immutable because Alertmanager will not move it.** An active silence cannot have its start time changed; Alertmanager expires it and stores a replacement under a fresh UUID instead. Rather than accept the edit and silently not apply it, the CEL rule rejects it outright. The rule is marginally stricter than Alertmanager, which would allow a *pending* silence to be rescheduled: CEL cannot read the clock, so "immutable once started" is not expressible, and a not-yet-active silence is cheap to delete and recreate.

**Printer columns.** `kubectl get silences` shows `StartsAt`, `EndsAt`, `Duration` and `Age`, declared with the same `kubebuilder` printer-column markers already used on `Prometheus`. `StartsAt` reads `spec.startsAt` directly and is never blank, since the field is required. `EndsAt` and `Duration` are mutually exclusive, so exactly one of the two is populated on any given row.

**Every silence has an end date.** Alertmanager requires one on every write, and a silence that never expires is a silence nobody revisits. A long bound is still a bound: `duration: 52w` covers an alerting rule that genuinely cannot be disabled, and forces a review a year later. The two earlier proposals disagreed here — [#5485](https://github.com/prometheus-operator/prometheus-operator/pull/5485) had a silence live as long as its resource, [#7798](https://github.com/prometheus-operator/prometheus-operator/pull/7798) made expiry mandatory — and this follows #7798; see [Alternatives](#alternatives).

`SilenceMatcher` is field-for-field identical to the `Matcher` type `AlertmanagerConfig` uses, as reviewers of the earlier proposal asked. It is declared separately rather than embedded because `v1alpha1.Matcher`, still the storage version for `AlertmanagerConfig`, carries the deprecated `regex` boolean, and importing the `v1beta1` type into a `v1alpha1` resource couples the two versions. The field sets are wire-compatible, so consolidating once `AlertmanagerConfig` graduates is mechanical.

`duration` reuses `monitoringv1.NonEmptyDuration`, already used by `AlertmanagerConfig` for `groupWait`, `groupInterval` and `repeatInterval` and parsed by Prometheus' `model.ParseDuration`. `NonEmptyDuration` rather than `Duration`, because the field is an optional pointer and `Duration` permits the empty string.

**`comment` and `createdBy` are passed through verbatim**, as Alertmanager requires both on every write. `comment` is required on the custom resource — a silence should always carry a reason — and `createdBy` defaults to `prometheus-operator`. Neither plays any role in identity tracking: identity is anchored to the Silence resource's UID, stored as an Alertmanager silence annotation (see [Drift Detection](#drift-detection)).

**Status fields.** `.status` reuses the convention from the [status subresource for config-based resources](accepted/202501-configuration-object-status-subresource.md) proposal — `ConfigResourceStatus` / `WorkloadBinding` / `ConfigResourceCondition`, as implemented for `ServiceMonitor`, `PodMonitor`, `Probe`, `PrometheusRule`, `ScrapeConfig` and `AlertmanagerConfig`. `.status.bindings[]` lists the Alertmanager resources for which the operator has written silence state:

| Field        | Description                                                        |
|--------------|--------------------------------------------------------------------|
| `group`      | API group of the bound workload resource (`monitoring.coreos.com`) |
| `resource`   | Resource type of the bound workload (`alertmanagers`)              |
| `name`       | Name of the Alertmanager resource                                  |
| `namespace`  | Namespace of the Alertmanager resource                             |
| `conditions` | Per-binding conditions, including `observedGeneration`             |

There is no top-level `conditions` or `observedGeneration`: a Silence may be selected by several Alertmanager resources and its state can legitimately differ between them, so both belong at the binding level.

This follows the same pattern as other configuration resources: the controller writes desired state to a Secret, and a sidecar reads it and applies it to the target service. The distinction from the config-reloader is that triggering a config file reload is passive — Alertmanager reads its own configuration — whereas the silence-sidecar must make active CRUD API calls to Alertmanager to create, update, and delete silences. The binding condition therefore reflects Secret-write success, consistent with how other binding conditions reflect inclusion in the rendered configuration — the sidecar's convergence is observable through its own instrumentation.

### Alertmanager CRD Extensions

Two new fields on the `Alertmanager` resource, mirroring the existing `alertmanagerConfigSelector` pattern:

```yaml
spec:
  silenceSelector:
    matchLabels:
      team: frontend
  silenceNamespaceSelector:
    matchLabels:
      environment: production
```

| Field                      | Value          | Meaning                                          |
|----------------------------|----------------|--------------------------------------------------|
| `silenceSelector`          | null (default) | No Silences are selected — the feature is opt-in |
| `silenceSelector`          | `{}`           | All Silences in the selected namespaces          |
| `silenceSelector`          | set            | Silences whose labels match                      |
| `silenceNamespaceSelector` | null (default) | The Alertmanager's own namespace only            |
| `silenceNamespaceSelector` | `{}`           | All namespaces the operator watches              |
| `silenceNamespaceSelector` | set            | Namespaces whose labels match                    |

This is the convention already used by `alertmanagerConfigSelector` / `alertmanagerConfigNamespaceSelector`. "All namespaces the operator watches" is bounded by `--namespaces` and the namespace allow/deny lists, not literally cluster-wide.

### Controller

The controller follows the **Secret-backed sidecar** pattern used by the existing config-reloader:

```
SilenceReconciler (operator)
  watches Silence CRs, Alertmanager CRs and Namespaces
  for each Alertmanager instance that selects a Silence:
    writes/updates a Secret in the Alertmanager's namespace

Secret  (one per Alertmanager instance)
  name: alertmanager-<alertmanager-name>-silences
  key:  silences.json

silence-sidecar  (one per Alertmanager pod, like config-reloader)
  waits for the local Alertmanager /-/ready before the first reconcile
  watches /etc/alertmanager/silences/silences.json (Secret mounted as a volume by the operator)
  calls local Alertmanager v2 API to create, update, or delete silences
  collapses duplicate silences sharing an annotation UID, keeping the lowest ID
  uses the Silence CR UID stored in an Alertmanager annotation to track identity
  uses the file's revision, also stored as an annotation, to recognize state newer than its own
  orphan pass: deletes any Alertmanager silence whose annotation UID is absent from the mounted
               file, unless its annotated revision is newer than the file's
```

A dedicated `SilenceReconciler`, separate from the existing Alertmanager controller:

**The unit of reconciliation is the Alertmanager resource, not the Silence.** This matches `AlertmanagerConfig`, `ServiceMonitor` and the other configuration resources: events on a Silence, on a Namespace, or on an Alertmanager are all mapped to the set of affected Alertmanager resources, and each is enqueued for a full rebuild of its Secret.

1. Watches Silence, Alertmanager and Namespace resources.
2. On Silence change: iterates Alertmanager resources and enqueues every one whose `silenceNamespaceSelector` covers the Silence's namespace. The enqueue decision deliberately ignores `silenceSelector`, which is applied later during the rebuild — see below.
3. For each target Alertmanager resource: rebuilds `silences.json` in full from the informer cache — all active, non-expired Silences that select this Alertmanager, with namespace matchers injected (see [Namespace Isolation](#namespace-isolation)) and timing resolved to absolute RFC3339 — and writes it as the Secret, stamped with a fresh `revision`. A full rebuild per reconcile avoids the read-modify-write race when two Silence CRs targeting the same Alertmanager are reconciled concurrently.
4. On Silence deletion: enqueues the same set as step 2, so the entry drops out of each affected Alertmanager's Secret on the next rebuild. The sidecar then detects the orphan and deletes it from Alertmanager. No finalizer is required.
5. On Namespace label change: enqueues every Alertmanager whose `silenceNamespaceSelector` selection changed as a result. Because that selector matches on namespace labels, relabelling a namespace silently alters which Silences an Alertmanager selects, and nothing else would notice. The Alertmanager controller already does this for `alertmanagerConfigNamespaceSelector` in `handleNamespaceUpdate`, comparing old and new labels with `k8s.LabelSelectionHasChanged` and enqueueing the affected resources; the Silence path adds the same check against `silenceNamespaceSelector`.

**Waking an Alertmanager and selecting a Silence are separate decisions.** The enqueue predicate in steps 2 and 4 is namespace-only; `silenceSelector` is evaluated in step 3, when the Secret is rebuilt. Filtering the enqueue by labels as well would be wrong, because a Silence's labels are mutable: when an edit takes a Silence out of an Alertmanager's selection, that Alertmanager no longer matches the predicate, is never woken, and keeps the stale entry in its Secret indefinitely. Enqueueing on namespace alone means every Alertmanager that could be affected re-evaluates its own selection, so a Silence moving in or out of selection is handled symmetrically.

No finalizer is needed on the Silence resource. When the Silence CR is deleted, the operator removes its entry from each Secret; when the Alertmanager CR changes or is deleted, the operator reconciles or removes the Secret accordingly. Cleanup of the actual Alertmanager API silence is delegated to the sidecar.

When the effective `endsAt` is in the past — computed locally, without an API call — the controller keeps `Accepted=True` but sets `reason: Expired` on each binding, and omits the Silence from the rebuild so its entry disappears from the Secret. An expired silence is ineffective, not invalid: nothing about it was rejected, so `Accepted=False` would misreport it. The resource persists until explicitly deleted; automatic cleanup is a [non-goal](#non-goals). Updating `spec.endsAt` or `spec.duration` to a future time re-activates it: the next reconcile clears the reason and writes the Secret again.

**Expiry is a scheduled event, not just a reaction to a change.** A Silence that simply reaches its `endsAt` produces no watch event, so nothing wakes the controller. On every reconcile it therefore requeues the affected Alertmanager resources at the Silence's effective `endsAt`, using the workqueue's `AddAfter`.

Nothing malfunctions without this. Alertmanager expires the silence itself when `endsAt` passes, and the sidecar independently skips entries whose `endsAt` has gone by ([Reconcile loop](#reconcile-loop)), so there is no risk of a rejected write. The requeue exists for two narrower reasons: without it the binding condition would report a silence as active indefinitely after it stopped being so, and expired entries would accumulate in a Secret with the capacity ceiling described below.

#### Per-operator scoping

Scoping for multi-operator deployments is **inherited rather than re-implemented**. The operator already honours the `operator.prometheus.io/controller-id` annotation on workload resources: an operator reconciles an `Alertmanager` only when that annotation matches its own `--controller-id`.

A Silence reaches an Alertmanager only through that Alertmanager's own selectors, so an operator that does not manage an Alertmanager never writes its silence Secret. Two operators sharing a cluster partition silences exactly as they already partition Alertmanagers, with no `controller-id` field on the `Silence` resource and no new API surface.

#### Secret Format

The Secret holds a JSON document under the key `silences.json`:

```json
{
  "revision": "2024-01-15T10:00:03.412083Z",
  "silences": [
    {
      "uid": "<Silence CR UID>",
      "name": "<Silence CR name>",
      "namespace": "<Silence CR namespace>",
      "matchers": [
        {"name": "namespace", "value": "frontend",     "isRegex": false, "isEqual": true},
        {"name": "alertname", "value": "HighLatency",  "isRegex": false, "isEqual": true}
      ],
      "startsAt":   "2024-01-15T10:00:00Z",
      "endsAt":     "2024-01-15T14:00:00Z",
      "comment":    "CHANGE-12345",
      "createdBy":  "platform-team"
    }
  ]
}
```

**The Secret holds silences in the shape Alertmanager's v2 API expects**, so the sidecar posts what it reads without transforming anything. The operator does all the rendering before writing: namespace matchers are injected, `matchType` is converted to the `isRegex` / `isEqual` pair (see [Alertmanager API Translation](#alertmanager-api-translation)), and timing fields are resolved to absolute RFC3339 timestamps.

**`revision` is a document-level stamp**, not a per-silence one. The operator sets it on every write to a value that increases monotonically across writes — the operator's own clock at write time, as RFC3339 with sub-second precision. A given Secret has a single writer: the operator assumes one instance manages a given resource, and where several operators run they partition work by `controller-id` (see [Per-operator scoping](#per-operator-scoping)). One writer means one clock, so no coordination is required.

**The Secret is only rewritten when its contents change.** Before writing, the operator compares the rendered silence list against the one already stored and skips the write entirely when they match — a hash makes that comparison cheap, but it is an implementation detail and not part of the format. An edit that leaves the rendered list untouched, such as relabelling a Silence, therefore produces no Secret update and no sidecar reconcile. `revision` advances only when a write actually happens, which is what keeps it usable as an ordering key rather than merely a change marker.

The revision is what lets a sidecar recognize desired state it has not yet seen. Replicas of the same Alertmanager receive a Secret update at different moments, so a sidecar must be able to tell "this silence should not exist" apart from "this silence comes from a newer revision than mine". It is used for that purpose in both the update check and the orphan pass — see [Reconcile loop](#reconcile-loop). A single document-level revision serves both, so individual entries carry no version of their own.

**Once created, the Secret is kept even when nothing is selected.** It is created on the first reconcile in which an Alertmanager selects at least one Silence, and when the last one goes away the operator writes `"silences": []` rather than deleting it. Deleting would remove the mounted file, leaving a sidecar with an empty list and no `revision` to compare against; the orphan pass could then not distinguish "everything should go" from "my mount has not caught up yet", which is precisely the race the revision exists to settle. An empty list stamped with a current revision keeps that distinction intact. An Alertmanager that has never selected a Silence has no Secret at all, which is why the volume is `optional` (see [Deployment](#deployment)).

The operator owns the Secret. The sidecar reads it but never writes back to it.

**Capacity.** A Kubernetes Secret is capped at 1 MiB (the etcd value size limit). At typical silence entry sizes of 400–800 bytes of JSON, a single Secret supports roughly 1,000–2,500 silences per Alertmanager instance before approaching the limit. This is unlikely to be reached in practice. Field-length limits on the CRD (see [API](#api)) protect against a single large `comment` or matcher value consuming a disproportionate share of the budget. Should the limit become a constraint, the natural mitigation is sharding across multiple indexed Secrets (`alertmanager-<am-name>-silences-0`, etc.) without changing the sidecar's design.

#### Controller observability

The `SilenceReconciler` registers no metrics of its own beyond those the operator already exports for every controller via `controller="silence"`: `prometheus_operator_reconcile_operations_total`, `prometheus_operator_reconcile_errors_total`, `prometheus_operator_reconcile_duration_seconds`, and the full workqueue family. Alerting on Secret-write failures is then `prometheus_operator_reconcile_errors_total{controller="silence"}`.

The sidecar requires its own instrumentation to detect convergence failures. The operator writes only to the Kubernetes API and has no visibility into whether the sidecar has successfully applied the Secret to Alertmanager, so sidecar health must be observable independently: metrics exposed by the sidecar and alerting rules that fire when it cannot converge. Sidecar metrics and alerting rules are defined as part of the sidecar implementation task.

#### Failure handling

The operator's write path reaches only the Kubernetes API (to read and write the Secret). The sidecar handles all Alertmanager API interactions.

**Operator (Secret write) failures:**

| Situation                                                                           | `reason`               | Retry               |
|-------------------------------------------------------------------------------------|------------------------|---------------------|
| Secret written successfully                                                         | — (empty)              | — (`Accepted=True`) |
| Any failure — Kubernetes API unreachable or 5xx, RBAC denied, Alertmanager < 0.32.0 | `InvalidConfiguration` | backoff             |
| Effective `endsAt` already passed                                                   | `Expired`              | — (`Accepted=True`) |

This follows the convention the other configuration resources already use. A successful reconciliation carries an **empty** reason; failures set `Accepted=False` with the generic `InvalidConfiguration` reason and put the specific error in the condition's `message` field. There is no attempt to distinguish a write that failed from a write that was denied — the distinction is in the message, not the reason — and every error is requeued with the workqueue's exponential backoff rather than being classified as permanent. A failure whose fix is a change to the Silence or Alertmanager resource will in any case be re-attempted on the resulting watch event.

**Sidecar (Alertmanager API) failures** are reported through sidecar metrics rather than Silence status conditions. See [Sidecar observability](#sidecar-observability).

### silence-sidecar

The `silence-sidecar` is a dedicated binary, one instance per Alertmanager pod, analogous to the existing `config-reloader`. It owns the entire Alertmanager API interaction: the operator writes desired state to a Secret; the sidecar reads it and converges the live Alertmanager instance.

#### Deployment

When the `SilenceCRD` feature gate is enabled, the operator injects the `silence-sidecar` container and its associated volume into **every** Alertmanager StatefulSet template — the same mechanism used by `config-reloader`. Specifically:

* A `silence-config` volume of type `Secret` is added, backed by the `alertmanager-<am-name>-silences` Secret, with `optional: true`.
* The volume is mounted at `/etc/alertmanager/silences` inside the `silence-sidecar` container.
* The container is added alongside the existing `alertmanager` and `config-reloader` containers.

No changes to existing containers are required.

**`optional: true` is what makes unconditional injection safe.** The operator writes the silence Secret only for Alertmanagers that actually select a Silence, so for everything else the volume refers to a Secret that does not exist. A mandatory `Secret` volume in that state blocks the kubelet from starting the pod; an optional one simply yields an empty directory, which the sidecar already treats as an empty silence list ([Reconcile loop](#reconcile-loop) step 1). The same property covers the window between the Secret write and the StatefulSet update, which are separate API calls.

Injection deliberately does **not** consult `silenceSelector` or the Alertmanager version. Conditioning on them would mean the pod template changed whenever either changed, and keeping the template in step with the Secret is more machinery than the problem warrants. The cost is an idle container on Alertmanagers that select no Silences, which is acceptable: it watches a file that never appears and does nothing. The same is true below Alertmanager 0.32.0, where the controller never writes the Secret — the sidecar idles rather than failing.

Because injection is unconditional, enabling the `SilenceCRD` gate changes the pod template of every Alertmanager the operator manages and rolls each of them once. Thereafter the template is stable: toggling `silenceSelector` and routine Silence changes only rewrite the Secret and never touch it.

#### Configuration

| Flag                 | Default | Description                                                         |
|----------------------|---------|---------------------------------------------------------------------|
| `--silence-file`     | —       | Path to the mounted silences JSON file                              |
| `--alertmanager-url` | —       | Local Alertmanager API endpoint                                     |
| `--listen-address`   | —       | Address on which to expose metrics; metrics are disabled when empty |
| `--web-config-file`  | —       | TLS and authentication for the sidecar's **own** metrics endpoint   |

**None of these carry a default.** The operator sets every one of them, and it owns the values: it creates the volume and chooses the mount path, and it composes the Alertmanager URL. A baked-in default would duplicate something the operator already controls and silently diverge if it ever changed. `--listen-address` and `--web-config-file` follow `prometheus-config-reloader`, which declares its listen address with no default and treats empty as "metrics disabled".

**The Alertmanager URL cannot be hardcoded.** `http://localhost:9093` is wrong in three independent cases, all of which the operator already handles for the `config-reloader` container and can reuse verbatim:

* **Scheme.** When `spec.web.tlsConfig` is set (and Alertmanager >= 0.22.0) the server speaks HTTPS, and the operator already resolves this into an Alertmanager URI scheme.
* **Host.** The operator's `LocalHost` setting is configurable and is not always the literal `localhost` — on IPv6-only clusters it differs.
* **Path.** `spec.routePrefix` prefixes every API path, including the silences endpoints.

The operator composes the sidecar's URL from exactly the same three values it already uses to build the config-reloader's reload URL, so the two containers cannot disagree about how to reach their own Alertmanager.

**The client the sidecar uses to reach Alertmanager is not configurable.** It is constructed the way `config-reloader` constructs its own — a default transport with certificate verification disabled — because the connection is to Alertmanager in the same pod over the loopback interface, where verifying a certificate buys little. The scheme still follows `spec.web.tlsConfig`, so the sidecar speaks HTTPS whenever Alertmanager does; it simply does not verify the peer. No client TLS flags are exposed.

`--web-config-file` is unrelated to that connection. It configures the sidecar's **own** metrics server, exactly as the identically named flag does for `config-reloader`, and is the mechanism by which that endpoint can be given TLS or authentication.

#### Reconcile loop

**The sidecar waits for Alertmanager to be ready before its first reconcile.** On startup it polls `/-/ready` — derived from `--alertmanager-url`, so `spec.routePrefix` is honoured — and does nothing until it returns `200`. In a clustered Alertmanager that endpoint does not succeed until the gossip cluster has settled, which is precisely the condition the sidecar needs: see [Clustered Alertmanager](#clustered-alertmanager) for why reconciling before then produces duplicates.

The sidecar reconciles on two triggers: process start (after the readiness gate above), and whenever the mounted `silences.json` file changes (via filesystem watch; polling every 30 seconds as a fallback). Each reconcile cycle:

1. Read and unmarshal `silences.json` from the mounted path, noting the document's `revision`. If the file is absent or empty, treat it as an empty list (all operator-managed silences should be deleted).
2. List all Alertmanager silences carrying the `operator.prometheus.io/silence-uid` annotation.
3. **Deduplicate**: group the listed silences by annotation UID and consider only those that have not expired. Where a UID has more than one, keep the silence whose ID sorts lowest and expire the others.
4. For each entry in the file, **skipping any whose `endsAt` has already passed**: look up the Alertmanager silence by annotation UID.
   - If **absent**: create a new silence, setting the annotations `operator.prometheus.io/silence-uid` to the entry's `uid` and `operator.prometheus.io/silence-revision` to the file's `revision`.
   - If **present but different**: if the live silence's `operator.prometheus.io/silence-revision` annotation is **newer** than the file's `revision`, skip the update — another replica has already applied a newer desired state than this pod has seen. Otherwise update the silence, sending back the `startsAt` the live silence already holds (see [Alertmanager API Translation](#alertmanager-api-translation)) and setting the revision annotation to the file's `revision`.
   - If **matching**: no write.
5. **Orphan pass**: delete any Alertmanager silence whose `operator.prometheus.io/silence-uid` annotation does not appear in the file **and** whose `operator.prometheus.io/silence-revision` annotation is not newer than the file's `revision`. This handles Silence CR deletion without requiring a finalizer on the Kubernetes resource.

**Why step 3 exists, and why it comes before the lookup.** Two sidecars that create the same silence at the same moment each receive a fresh Alertmanager-assigned ID, so gossip merges two distinct silences carrying the same annotation UID. Nothing else in the loop resolves that: the orphan pass keeps both, since both UIDs appear in the file, and the revision guard does not fire, since both replicas hold the same revision. Left alone the duplicates survive indefinitely and the user sees the silence twice.

Choosing the lowest-sorting ID makes the resolution deterministic, so every replica independently selects the same survivor and no coordination is needed — the same property the rest of the loop relies on. Expired silences are excluded from the grouping because the replacement-on-matcher-edit path legitimately leaves an expired copy behind carrying the same annotation ([Drift Detection](#drift-detection)); those are history, not duplicates. Running the pass before step 4 also means the lookup there always has at most one candidate.

**Why step 4 skips past-`endsAt` entries.** Alertmanager rejects a silence whose end time is in the past with `400`. Without this guard, a Silence that expired while nothing else changed would be re-posted on every cycle: the live silence is in `expired` state, so the lookup behaves as if it were missing, and the create is refused. The result is a permanent error loop inflating `silence_sidecar_sync_errors_total{reason="rejected"}`. The operator removes expired entries from the Secret ([Controller](#controller)), but the sidecar does not rely on that — the two clocks can differ, and a Secret write can lag.

**Why the orphan pass needs the revision guard.** Replicas of the same Alertmanager do not receive a Secret update at the same instant. Without the guard, this sequence loses a silence: the operator writes revision *N+1* adding silence `S`; replica A's mount updates first and its sidecar creates `S`; Alertmanager's gossip mesh replicates `S` to replica B; replica B's sidecar, still reading revision *N*, finds an annotated silence absent from its file and expires it. The alerts `S` covers resume firing until B's mount catches up. Comparing revisions makes the distinction the UID alone cannot: `S` carries revision *N+1*, which is newer than B's *N*, so B leaves it alone. A genuinely deleted silence is never newer than the file that omits it, so it is still reaped promptly.

The sidecar never writes back to the Secret. It is a consumer, not a co-owner.

#### Sidecar observability

The sidecar exposes a Prometheus metrics endpoint. Key metrics:

| Metric                                        | Labels                                                 | Description                                     |
|-----------------------------------------------|--------------------------------------------------------|-------------------------------------------------|
| `silence_sidecar_reconcile_total`             | —                                                      | Total reconcile attempts                        |
| `silence_sidecar_sync_errors_total`           | `reason="unauthorized"`, `"unreachable"`, `"rejected"` | Breakdown of Alertmanager API failures          |
| `silence_sidecar_last_sync_timestamp_seconds` | —                                                      | Unix timestamp of the last successful reconcile |

`silence_sidecar_sync_errors_total` fulfils the auth-classification goal: `reason="unauthorized"` covers `401`/`403` responses, `reason="unreachable"` covers connection failures, and `reason="rejected"` covers `400`/`422` responses where Alertmanager rejected the silence payload. Operators can alert on the `unauthorized` label independently of general connectivity failures.

`silence_sidecar_last_sync_timestamp_seconds` is a staleness gauge: an alerting rule of the form `time() - silence_sidecar_last_sync_timestamp_seconds > 300` fires when the sidecar has not successfully converged within five minutes, covering the case where the sidecar is running but unable to reach Alertmanager.

#### Shipping

The `silence-sidecar` is delivered as a separate binary within the prometheus-operator release, following the same packaging model as `config-reloader`. Whether it ships in the same container image or a dedicated one is an implementation decision made when the binary is introduced; the StatefulSet injection logic in the operator must be updated to reference whichever image is chosen.

### Drift Detection

Silence identity in Alertmanager is tracked via annotations, using the annotation support added in [alertmanager PR #4965](https://github.com/prometheus/alertmanager/pull/4965). This requires **Alertmanager >= 0.32.0**.

When the sidecar creates or updates a silence it sets four annotations:

```
operator.prometheus.io/silence-uid:       <Silence CR UID>
operator.prometheus.io/silence-revision:  <revision of the silences.json the write came from>
operator.prometheus.io/silence-namespace: <Silence CR namespace>
operator.prometheus.io/silence-name:      <Silence CR name>
```

The UID annotation is the key used by the reconcile loop (described in [silence-sidecar § Reconcile loop](#reconcile-loop)) to identify which Alertmanager silences were created by the operator. It answers "is this mine?".

The revision annotation answers a second question — "how current is it?" — and records which version of the desired state produced the silence. Sidecars in different replicas see a given Secret write at different moments, so a silence may legitimately be newer than the file a particular sidecar is holding. Comparing the two revisions lets a sidecar recognize that case and stand down, in both directions: it will not overwrite a silence written from a newer revision, and it will not expire one as an orphan. A single document-level revision covers both checks, which is why entries in the Secret carry no version of their own.

The namespace and name annotations answer neither question — they are **purely informational**, so that somebody looking at a silence in the Alertmanager UI or through `amtool` can see which resource produced it without resolving an opaque UID. Nothing in the reconcile loop reads them, which is what distinguishes this from using `<namespace>/<name>` as a correlation key: that was rejected (see [Alternatives](#use-createdby-as-the-correlation-key)) because it is not unique where several clusters share an Alertmanager. As a label rather than a key, those objections do not apply. The values cannot drift either — a Kubernetes object cannot be renamed in place, so for a given UID they are fixed for its lifetime. Both come straight from the Secret entry, which already carries them.

**The sidecar only touches silences it created.** Silences without the `operator.prometheus.io/silence-uid` annotation — created through the UI, `amtool`, or any other client — are never examined, modified or deleted. Declarative management and ad-hoc silences coexist on the same Alertmanager without interference.

Users who tamper with the annotation are on their own: removing it causes the sidecar to treat the silence as unmanaged and create a duplicate on the next reconcile; setting it to a foreign UID causes the sidecar to overwrite an unrelated silence.

**UUID replacement on matcher edits.** Alertmanager keeps the silence UUID only where the change cannot alter the historic view of silencing; otherwise it expires the existing silence and stores the replacement under a fresh UUID. The annotation-based approach handles this naturally: each POST includes the annotation in the request body, so the replacement silence carries the same annotation UID. The original expired silence also retains its annotation. The sidecar's list pass finds the active silence (by annotation) and reconciles against it; the expired one is left as history.

In practice matcher edits are the only change that triggers replacement. Edits to `comment`, `createdBy` or `endsAt` are applied in place and the silence keeps its UUID, because the sidecar preserves the live `startsAt` on update — see [Alertmanager API Translation](#alertmanager-api-translation). The one exception is an `endsAt` moved into the past, which Alertmanager also refuses to apply in place; that case never reaches it, because the controller drops an expired Silence from the Secret and the sidecar skips any entry whose `endsAt` has passed, so the silence ends through the orphan pass instead.

Alertmanager silence expiry is two-phased: once `endsAt` passes the silence enters `expired` state but remains accessible via the API; once `endsAt + spec.retention` passes (default 120h) it is purged. An expired silence reached by the list pass is treated the same as a missing one — the sidecar creates a new silence — **but only while the corresponding entry's own `endsAt` is still in the future**. Once the entry itself has expired the sidecar skips it entirely ([Reconcile loop](#reconcile-loop) step 4) rather than attempting a create that Alertmanager would reject. The operator independently drops expired entries from the Secret ([Controller](#controller)); the sidecar's check stands on its own so that neither clock skew nor a lagging Secret write can start an error loop.

### Alertmanager API Translation

The Alertmanager v2 API differs from the CRD spec in two ways. The **operator** bridges both, before the Secret is written, so the sidecar posts what it reads without transforming it.

**Matchers:** the API uses `isRegex` (required bool) and `isEqual` (optional bool, default `true`) rather than a `matchType` string:

| `matchType` | `isRegex` | `isEqual` |
|-------------|-----------|-----------|
| `=`         | `false`   | `true`    |
| `!=`        | `false`   | `false`   |
| `=~`        | `true`    | `true`    |
| `!~`        | `true`    | `false`   |

This matches the convention already used by `AlertmanagerConfig` matchers. The conversion is applied by the operator, so the Secret stores matchers in their v2 form (see [Secret Format](#secret-format)).

**Timing:** the API requires `startsAt` and `endsAt` as absolute RFC3339 timestamps; there is no `duration` at the API level. The operator computes `endsAt = startsAt + duration` where `duration` was given before writing to the Secret. The result is the **resolved** `endsAt`; the Secret carries `startsAt` as given in the spec. Because exactly one of `endsAt` or `duration` is always present, a concrete `endsAt` can always be computed and no synthetic far-future expiry is ever written.

**Alertmanager clamps a past start time when it creates the silence.** If `startsAt` has already elapsed when the sidecar posts it, Alertmanager rewrites it to the moment it received the request; a `startsAt` still in the future is stored as given. This is common in practice: most silences authors write a `startsAt` close to "now", and propagation through the Secret and the kubelet takes about a minute, so the value has often elapsed before the sidecar posts it. Because `startsAt` is immutable, the Secret holds the same value for the life of the resource — so for those silences the value Alertmanager stores and the value in the Secret differ permanently.

Two consequences follow.

**The sidecar must not compare `startsAt` when deciding whether an update is needed**, or a clamped silence would look changed on every reconcile cycle and be rewritten forever. Only `endsAt`, matchers, `comment` and `createdBy` are compared.

**On update the sidecar sends back the `startsAt` Alertmanager currently holds**, never the Secret's. Detecting the change correctly is not sufficient; the update must also be expressed in a way Alertmanager can apply in place. Alertmanager modifies a silence without replacing it only when the change cannot alter the historic view of silencing, and for an active silence that requires the submitted `startsAt` to equal the stored one. Sending the Secret's value instead would fail that test for every clamped silence, so each `comment` or `endsAt` edit would expire the silence, create a replacement under a fresh UUID, and leave the expired copy behind for the whole retention window — 120h by default — for no benefit.

Echoing the live value is correct whether the silence is active or pending, which is why no distinction is needed. A pending silence has a `startsAt` in the future by definition, so it was never clamped and the value Alertmanager holds already equals the Secret's.

This is also why `spec.startsAt` is immutable (see [API](#api)). Alertmanager cannot move the start time of a silence that is already in force, so an edit to the field would either be silently ignored or force a destroy-and-recreate. A CEL transition rule rejects it instead, which turns a confusing no-op into an error at admission time.

### Namespace Isolation

The existing `alertmanagerConfigMatcherStrategy` field controls whether a `namespace` matcher is injected into `AlertmanagerConfig` routes and inhibit rules. The Silence controller reads the **same field**, giving operators a single knob for namespace isolation across both config-based and silence-based resources.

| Strategy value                              | Behavior for Silence resources                                                         |
|---------------------------------------------|----------------------------------------------------------------------------------------|
| `OnNamespace` (default)                     | Prepends `namespace=<resource namespace>` to matchers before Secret write              |
| `OnNamespaceExceptForAlertmanagerNamespace` | Same, except Silences in the Alertmanager's own namespace receive no namespace matcher |
| `None`                                      | No namespace matcher is injected                                                       |

When injection applies, the operator prepends `namespace=<resource namespace>` before writing to the Secret: a Silence in namespace `frontend` with matcher `severity=critical` is written as `namespace="frontend" AND severity="critical"`. The sidecar posts the matchers verbatim; it applies no strategy logic of its own.

The API documentation for the `alertmanagerConfigMatcherStrategy` field will need updating to cover the `OnNamespaceExceptForAlertmanagerNamespace` and `None` behaviors for Silence resources.

**Matcher order is significant to update detection.** Which alerts a silence matches does not depend on the order of its matchers, but whether Alertmanager can apply an update *in place* does: it compares the submitted matchers against the stored ones as an ordered list rather than as a set. The controller therefore emits them in a stable order, with the injected `namespace` matcher always in the same position. Reordering alone would otherwise be read as a matcher change, expiring the silence and replacing it under a new UUID for no functional difference.

#### Namespace selection

The controller resolves `silenceNamespaceSelector` through the shared `operator.SelectNamespacesFromCache` helper, the same path the Prometheus and ThanosRuler controllers use. The helper encodes the null-selector convention directly:

```go
// If the selector is nil, return the object's namespace.
if sel == nil {
	return []string{obj.GetNamespace()}, nil
}
```

so Silence inherits the operator-wide semantics rather than reimplementing them. This requires a namespace informer and `get`, `list` and `watch` on `namespaces`, matching the RBAC the operator already needs for `AlertmanagerConfig` and ServiceMonitor namespace selection.

### Authentication

The operator's access to Alertmanager is mediated by the Secret, not by a direct API connection. The sidecar runs as a container in the Alertmanager pod and calls the local Alertmanager over the pod's loopback interface.

**There are no credentials to configure, because the operator does not expose authentication on Alertmanager's web server.** `spec.web` carries only `tlsConfig` and `httpConfig`, and `httpConfig` in turn carries only `http2` and `headers`; the generated web config file is built from those fields alone. An earlier revision of this proposal claimed the operator would inject credentials configured through `spec.web.httpConfig` — no such fields exist, so there is nothing to inject.

What the sidecar does have to handle is **transport**: when `spec.web.tlsConfig` is set, Alertmanager serves HTTPS, so the URL the operator composes uses the `https` scheme. The client itself is not configurable — it does not verify the peer, exactly as the `config-reloader`'s client does not, because the connection is to the same pod over loopback. See [Configuration](#configuration). Nothing here is referenced from a Silence resource, so connection configuration stays proportional to Alertmanager instances rather than to the number of silences.

**This gap is operator-wide, not specific to Alertmanager.** No workload managed by the operator can have authentication configured on its web server today; the long-standing request is [#4200](https://github.com/prometheus-operator/prometheus-operator/issues/4200), and the live design for it is [PR #8577](https://github.com/prometheus-operator/prometheus-operator/pull/8577), which proposes adding `basicAuthUsers` and `internalUser` to the same `WebConfigFileFields` struct discussed above, for `Prometheus`, `Alertmanager` and `ThanosRuler` alike.

That proposal is the right place to solve it, and this one neither duplicates nor blocks on it. Its `internalUser` field exists precisely to keep **in-pod callers** working once authentication is switched on, and it already enumerates three: the kubelet probes, `prometheus-config-reloader`, and the Thanos sidecar. The `silence-sidecar` is simply a fourth. If #8577 lands, the sidecar consumes the `internalUser` credential exactly as the `config-reloader` does — the Secret mounted into the container, the password read from a file and re-read per request so rotation needs no restart, and the username passed as a flag. Nothing in the `Silence` API changes, and nothing in this design has to be revisited.

**Auth failures must still be distinguishable from connectivity failures.** Even though the operator configures no authentication itself, a `401` or `403` remains a distinct and diagnosable outcome — deployments commonly front Alertmanager with an authenticating proxy, and a TLS configuration requiring client certificates can reject the sidecar outright. The sidecar must classify Alertmanager API responses and expose `401`/`403` under a distinct counter or metric label (e.g. `reason="unauthorized"`) so operators can tell it apart from a connectivity failure (`reason="unreachable"`). A refused request is not an outage.

**The sidecar reads a mounted file, not the Kubernetes API.** The operator mounts the silence Secret as a volume into the Alertmanager pod (alongside the generated config Secret, following the same pattern in `makeStatefulSetSpec`). The sidecar watches the file at `/etc/alertmanager/silences/silences.json`. The kubelet handles reading the Secret and updating the mounted file when the operator writes a new version — the Alertmanager service account requires no additional RBAC for this.

**Propagation is bounded by the kubelet, and that is accepted.** After the operator writes the Secret, the mounted file is refreshed on the kubelet's own schedule — in the usual configuration within about a minute. The sidecar's filesystem watch then reconciles within seconds. Note that the sidecar's 30-second poll does not shorten this: the latency is the kubelet updating the file, not the sidecar noticing that it changed.

An earlier revision closed that gap by having the operator patch an annotation onto each Alertmanager pod after every Secret write. That mechanism is not adopted; the reasoning is recorded under [Immediate propagation via pod nudge](#immediate-propagation-via-pod-nudge). Consequently the RBAC table in [Feature Gate](#feature-gate) needs no `pods` entry.

If propagation latency ever proves to be a real constraint, the remedy is the API-watching sidecar recorded under [Alternatives](#per-namespace-or-sharded-secrets), which removes the kubelet from the path entirely.

The operator's own RBAC to write the silence Secret in each Alertmanager's namespace is shown in [Feature Gate](#feature-gate).

### Clustered Alertmanager

Alertmanager replicates silences across replicas via its gossip mesh. In the sidecar model, each pod has its own sidecar instance and each independently reconciles the same Secret against its local Alertmanager API. When a silence has already been created and propagated from another replica, the sidecar finds it in the list-by-annotation pass and either updates it (if different) or leaves it alone (if matching). If cluster replication is dysfunctional, each sidecar still converges its local instance independently — the result is consistent even if gossip is not.

**Creating the same silence twice is possible, and is resolved rather than prevented.** Alertmanager assigns an ID on creation, so two sidecars that create the same silence before either has seen the other's work end up with two distinct silences carrying the same annotation UID once gossip merges them. Two mechanisms address this, in order:

* **Waiting for readiness** removes the common case. The sidecar does not reconcile until `/-/ready` succeeds, which in cluster mode means the gossip cluster has settled, so a starting pod sees the silences its peers already created rather than concluding that none exist. This matters most on a rolling update or on first enabling the feature gate, when every pod starts at once.
* **Deduplication** handles the remainder. Readiness does not prevent two settled sidecars from reacting to the same new Secret simultaneously, both finding the silence absent and both creating it. The reconcile loop therefore collapses duplicates on every cycle, keeping the lowest-sorting silence ID and expiring the rest ([Reconcile loop](#reconcile-loop) step 3).

The design accepts a brief duplicate over the coordination that preventing one entirely would require, on the same reasoning as [Distribute silences across Alertmanager pods](#distribute-silences-across-alertmanager-pods): the resolution is deterministic, so every replica reaches the same answer without talking to any other.

The operator treats an Alertmanager *resource* as the unit of Secret reconciliation, not an individual replica. Per-replica visibility can be added later without changing the status shape defined here.

### Feature Gate

A `SilenceCRD` feature gate (default `false` at `v1alpha1`) controls whether the controller runs, following the existing pattern (e.g. `PrometheusAgentDaemonSet`).

The gate is necessary but not sufficient. Even when enabled, the controller performs the same startup pre-flight as the other controllers: it verifies that the `Silence` CRD is installed and that the operator's service account holds the verbs below. It does not start if either check fails, and a failure is logged rather than fatal. This matters on upgrade, where the operator binary may roll out before the new CRD or the updated ClusterRole.

Enabling the `SilenceCRD` gate requires **Alertmanager >= 0.32.0**, which introduced annotation support for silences ([prometheus/alertmanager#4965](https://github.com/prometheus/alertmanager/pull/4965)). This requirement is recorded in the compatibility matrix (`Documentation/getting-started/compatibility.md`).

The version check is not part of the startup pre-flight. The operator manages the Alertmanager StatefulSet and always knows the version — resolved from `spec.version` exactly as `makeStatefulSetSpec` resolves it — so the check is performed per-Alertmanager during the reconcile loop: if the resolved version is below `0.32.0`, the controller sets `Accepted=False` with the generic `InvalidConfiguration` reason on the binding, records the specific cause in the condition's `message`, and skips the Secret write for that instance.

| Resource          | Verbs                                                         |
|-------------------|---------------------------------------------------------------|
| `silences`        | `get`, `list`, `watch`, `update`                              |
| `silences/status` | `update`                                                      |
| `secrets`         | `get`, `list`, `watch`, `create`, `update`, `patch`, `delete` |
| `namespaces`      | `get`, `list`, `watch`                                        |

`update` on `silences` is needed to write `.status`. `secrets` access is needed to read and write the silence Secret in each Alertmanager's namespace. `namespaces` access backs the namespace informer that resolves `silenceNamespaceSelector` and detects the label changes described in [Controller](#controller); the operator already holds it for `AlertmanagerConfig` and ServiceMonitor namespace selection, so in practice no ClusterRole change is needed — it is listed because the startup pre-flight checks every verb the controller depends on. No finalizer is required and the `silences/finalizers` verb is not needed.

The feature adds **no** verbs on `pods`. The operator's existing `list` access is untouched, because propagation relies on the kubelet refreshing the mounted Secret rather than on the operator patching pods — see [Authentication](#authentication).

### Testing and Verification

* Unit tests for helper functions: namespace matcher injection logic across all three `alertmanagerConfigMatcherStrategy` values, repeated renders of an unchanged Silence producing byte-identical output, resolution of `endsAt` from `startsAt` plus `duration`, and Secret JSON serialization.
* CEL validation tests: `startsAt` cannot be changed once set.
* Integration tests for the reconcile loop: the full controller logic (informer interactions, selector resolution, Secret write, status updates) is tested at the e2e level due to the many Kubernetes component interactions involved.
* E2e tests against a real Alertmanager >= 0.32.0: create a Silence → verify the silence appears in Alertmanager with the `operator.prometheus.io/silence-uid` annotation; delete the Silence → verify the silence is eventually deleted from Alertmanager.
* E2e test for namespace isolation: verify `namespace=<ns>` matcher is injected under `OnNamespace`, absent for a Silence in the AM namespace under `OnNamespaceExceptForAlertmanagerNamespace`, and absent under `None`.
* E2e tests for drift correction: edit a managed silence's `comment` through the Alertmanager API → verify the sidecar's next reconcile restores it; delete the silence through the UI → verify the sidecar recreates it.
* E2e test for orphan cleanup: delete a Silence CR → verify the sidecar removes the corresponding Alertmanager silence within one reconcile cycle.
* E2e test for coexistence: create a silence directly through the Alertmanager API without the annotation → verify the sidecar leaves it untouched across reconciles.
* E2e test for self-expiry: create a Silence with a short `duration` and change nothing → verify that when `endsAt` passes the entry leaves `silences.json`, the binding stays `Accepted=True` with `reason: Expired`, and the sidecar logs no further writes for it. This is the case that only the `endsAt` requeue catches, since no watch event is produced.
* E2e test for in-place update: edit a Silence's `comment` → verify the Alertmanager silence keeps its original ID and no expired duplicate is created. Repeat for `endsAt`. Then edit a matcher → verify a replacement silence *is* created and carries the same annotation UID.
* Unit tests for the revision guard, covering both directions: a sidecar holding an older revision must not update a silence stamped with a newer one, and must not expire it as an orphan. The lagging-replica race (peer creates a silence and gossip replicates it before this pod's file updates) is the motivating case and should be asserted explicitly.
* Unit tests for sidecar injection: the container and the `optional: true` volume appear for every Alertmanager when the gate is on and for none when it is off, independent of `silenceSelector` and of the Alertmanager version; and a pod whose silence Secret does not exist starts normally.
* Unit tests for the generated `--alertmanager-url`: plain HTTP, `spec.web.tlsConfig` set (https scheme), and `spec.routePrefix` set (path prefix).
* Unit tests for the Secret write being skipped when the rendered silence list is unchanged, including that `revision` does not advance.
* Unit test that a namespace label change enqueues exactly the Alertmanager resources whose `silenceNamespaceSelector` selection changed.
* Unit tests for deduplication: two non-expired silences sharing an annotation UID leave only the lowest-sorting ID, every replica picks the same survivor given the same input, and an expired silence sharing the UID is left untouched as history.
* E2e test for the readiness gate: start a sidecar against an Alertmanager that is not yet ready → verify it issues no API writes until `/-/ready` succeeds.
* E2e test for the clustered create race: with a multi-replica Alertmanager, create a Silence and verify exactly one silence survives once gossip has converged, regardless of how many replicas attempted the create.
* Sidecar convergence metrics and alerting rules verified in the e2e environment.

## Alternatives

### Per-namespace or sharded Secrets

The current design writes one Secret per Alertmanager instance, holding all Silences that target it regardless of source namespace. At large namespace counts this ceiling can become a constraint: 1,000–2,500 entries fit in a 1 MiB Secret, so a cluster with many simultaneously active Silences across many namespaces could exhaust a single Secret.

Two sharding approaches were considered:

**Per-namespace Secret** (`alertmanager-<am-name>-silences-<silence-namespace>`): each source namespace gets its own Secret. The per-namespace entry count is naturally small. The sidecar would watch a directory and merge all files before reconciling — the reconcile loop does not care whether entries came from one file or ten. The problem is the Alertmanager StatefulSet pod spec: Kubernetes volumes are declared statically, so the operator would have to update the StatefulSet (causing a pod restart) each time a new Silence namespace appears. At 10,000 namespaces this is not practical with the volume-mount approach.

**Index-based sharding** (`alertmanager-<am-name>-silences-0`, `-1`, ...): the operator fills shard 0 to a configurable threshold then spills to shard 1. The sidecar processes all shards in the mounted directory. Adding a new shard still requires a StatefulSet update and pod restart, though less frequently than per-namespace.

Both approaches are compatible with the sidecar's file-watching design — the sidecar union-merges all files in its directory before each reconcile. They were not adopted for the initial implementation because the 1 MiB limit is unlikely to be reached in practice, and deferring sharding keeps the operator and sidecar simpler. The shard-aware path can be added without changing the sidecar's reconcile contract.

The alternative to volume-mounting — having the sidecar watch Secrets via the Kubernetes API — removes the StatefulSet restart constraint entirely: the sidecar could list-watch any number of Secrets dynamically. This reintroduces RBAC on the Alertmanager service account (the volume-mount approach was chosen precisely to avoid it) but may be the right trade-off for deployments operating at that scale.

### Distribute silences across Alertmanager pods

In a clustered Alertmanager (multiple replicas), the current design has every sidecar reconcile every silence. All sidecars read the same Secret, all call their local Alertmanager API to create/update the same set of silences, and Alertmanager's gossip mesh replicates them across the cluster. When a sidecar finds a silence already present (created by another replica's sidecar and propagated via gossip), it checks whether an update is needed and either writes or skips.

An alternative is to **assign each silence to a specific pod** — for example, hashing the Silence CR UID modulo the replica count, so only one sidecar is responsible for reconciling a given silence. This would eliminate the redundant API calls and the brief window where multiple sidecars race to create the same silence.

**Why distribution was not adopted:**

1. **Gossip dependency.** Distribution relies on Alertmanager gossip working correctly to propagate the silence from the assigned pod to the others. If gossip is broken or a network partition isolates a pod, only the silences assigned to reachable pods would be present. A fallback mechanism — having another pod adopt orphaned silences after a timeout — adds complexity and still leaves a gap during the timeout window.

2. **Pod churn.** When replicas scale up or down, or a pod is evicted and replaced, the hash-to-pod mapping changes. Silences would need to be reassigned, which either requires coordination (complex) or results in temporarily duplicated work during the transition.

3. **Revision tracking is sufficient.** Replicas do receive a Secret update at measurably different times — propagation is bounded by the kubelet's refresh of the mounted file, on the order of a minute, and nothing in the design tries to shorten that ([Authentication](#authentication)). Skew is therefore expected rather than exceptional, and the design must be correct in its presence rather than merely unlikely to encounter it. The `revision` stamp on `silences.json` provides that: a sidecar holding an older revision will neither overwrite a silence written from a newer one nor expire it as an orphan, so a lagging replica is inert rather than destructive. Distribution would address the same skew by making only one pod responsible, at the cost of ownership, failure detection and handoff; the revision comparison achieves it with one field.

4. **Simplicity.** The brute-force approach has no special cases. Every sidecar does the same thing, and the outcome is correct whether zero, one, or all of them succeed. Distribution introduces conditional logic (am I the owner of this silence?), failure detection (is the owner pod healthy?), and handoff (reassign on scale or failure).

The redundant API calls are cheap relative to the operational complexity of distributed ownership. Alertmanager's silence API is designed for concurrent writes — the annotation UID is the natural deduplication key, and the gossip mesh ensures eventual consistency. The current design leans into this rather than fighting it.

### Immediate propagation via pod nudge

An earlier revision of this proposal shortened Secret propagation by having the operator patch an annotation (e.g. `operator.prometheus.io/silences-updated: <timestamp>`) onto each Alertmanager pod after every Secret write. The intent was to prompt the kubelet to reconcile the pod and remount its volumes at once, so the sidecar's filesystem watch would fire within seconds rather than waiting out the kubelet's sync period of roughly a minute.

It was not adopted:

1. **Cost disproportionate to benefit.** Patching pod annotations requires `patch` on `pods`, which the operator does not hold — its ClusterRole grants only `list`. RBAC is static, so the verb would be granted cluster-wide to every installation, including the majority that never enable the `SilenceCRD` gate. That is a permanent, broad privilege increase bought with a latency improvement measured in seconds.

2. **The benefit is not guaranteed.** The mechanism relies on the kubelet re-reconciling mounted volumes in response to an otherwise irrelevant pod update. That is observed behavior, not a documented contract, so the grant could be paid in full without the latency reliably improving.

3. **The property is already disclaimed.** [Non-Goals](#non-goals) states that real-time sync is not promised and eventual consistency is sufficient. The nudge purchases a guarantee the proposal explicitly does not make.

Dropping it widens the window in which replicas hold different revisions of `silences.json`, which is precisely why the `revision` guard described under [Drift Detection](#drift-detection) is load-bearing rather than merely defensive. Should propagation latency ever become a genuine constraint, the API-watching sidecar discussed under [Per-namespace or sharded Secrets](#per-namespace-or-sharded-secrets) removes the kubelet from the path altogether and offers an actual guarantee, at the cost of RBAC on the Alertmanager service account.

### Use `createdBy` as the correlation key

Writing `<namespace>/<name>` into the Alertmanager `createdBy` field, so a silence returned by the API can be matched back to its custom resource, was suggested during review of the earlier proposal. It removes the need to persist anything in `.status`.

It was not taken. `createdBy` is editable in the UI, so one edit detaches the silence and the next reconcile duplicates it; `<namespace>/<name>` is not unique where several clusters share an Alertmanager; the key is lost on rename; and it conflicts with exposing `createdBy` as a user-settable field, which operators asked for.

### Use `comment` as the primary key

The silence-operator (Giant Swarm) sets `comment` to `silence-operator-<namespace>-<name>` and does a list-and-filter on every reconcile. This makes reconciliation stateless, avoiding the optimistic-concurrency handling that writing back to `.status` requires — for example a finalizer update bumping the resource version and conflicting with a subsequent status write.

It was not taken for the same reason as `createdBy`: the field is user-editable, and comment collisions across operators let one controller adopt another's silence. This proposal keeps `comment` as a user-defined field for change IDs and incident references, and never reads it back.

### Store the Alertmanager-assigned UUID in `.status`

An earlier revision of this proposal stored the Alertmanager-assigned silence UUID in `.status.bindings[].silenceID`. This made the controller stateful in a way that adds operational surface: the UUID must survive operator restarts; status writes must be synchronized with the API calls that produce them; resource-version conflicts between other updates and a status write required care.

Annotation-based identity, using the support added in [alertmanager PR #4965](https://github.com/prometheus/alertmanager/pull/4965), resolves these issues. The sidecar discovers the UUID by querying Alertmanager directly — which is authoritative — rather than relying on a cached copy in Kubernetes. There is nothing to persist and nothing to go stale.

### Direct controller → Alertmanager API calls

An earlier revision had the `SilenceReconciler` call the Alertmanager REST API directly, without a sidecar. This raises several concerns:

* **Synchronous calls to a remote service** couple the operator's availability to Alertmanager's. A slow or flapping Alertmanager stalls the operator's workqueue.
* **Finalizers** were required to ensure deletion reached Alertmanager before the Kubernetes resource was removed. A stuck operator would block deletion indefinitely.
* **Clustered Alertmanager**: writing through the governing service rather than to each replica individually relies on gossip replication being healthy, which cannot be assumed.

The sidecar approach avoids all three: the operator writes only to the Kubernetes API; no finalizer is needed; each replica reconciles independently via its local sidecar.

### Extend the existing Alertmanager controller

The Alertmanager controller manages the deployment lifecycle; mixing silence management into it conflates two concerns and complicates ownership. A dedicated controller is easier to reason about, test, and eventually extract.

### Single `expiresAt` field instead of `startsAt` / `endsAt` / `duration`

PR #7798 used a single `expiresAt`. The three-field model is more expressive at the same validation cost: relative durations cover the common operational case, absolute timestamps cover scheduled maintenance windows, and `startsAt` allows a silence to be declared ahead of the window it applies to. Requiring exactly one of `endsAt` or `duration` keeps the guarantee `expiresAt` gave — every silence ends — without making the author compute a timestamp for "four hours from now".

### Make `startsAt` optional, defaulting to `metadata.creationTimestamp`

This was tried and reverted. Most silences mean "suppress this now", and requiring every such author to write out an explicit timestamp is friction for the common case — one that's already stale by the time Alertmanager receives it and gets clamped forward anyway (see [Alertmanager API Translation](#alertmanager-api-translation)). Making `startsAt` optional, defaulting to `metadata.creationTimestamp` when omitted, removed that friction: the substitution is a pure function of the resource, so it doesn't drift across reconciles the way a value derived from the operator's clock at render time would.

It was reverted because `kubectl get silences`'s `StartsAt` printer column reads `spec.startsAt` directly, and a kubebuilder printer-column marker can only read a stored field, not a computed one. With the field optional, the column would show blank for the common case — exactly the silences a user is most likely to run `kubectl get silences` to check on. Fixing that without making the field required would mean adding a `.status` field to carry the resolved value and pointing the column at status instead of spec, which reintroduces the kind of operational surface this proposal otherwise avoids (compare [Store the Alertmanager-assigned UUID in `.status`](#store-the-alertmanager-assigned-uuid-in-status), rejected for the same reason). Requiring `startsAt` costs the author one timestamp for the common case, but keeps the column always populated with no new status field and no controller-side substitution logic to keep correct.

### Silences that never expire

[#5485](https://github.com/prometheus-operator/prometheus-operator/pull/5485) had an omitted expiry mean the silence lives as long as its custom resource, matching the silence-operator. Alertmanager has no such concept — the API requires an end date — so implementing it means choosing a far-future one; the silence-operator used a thousand years, which one of its authors called a dirty hack in the same discussion.

It was not taken because it fails open: if the operator is removed, broken, or has its feature gate turned off, the silences it created keep suppressing alerts and nothing surfaces that. A bounded silence degrades the other way — it lapses, the alert fires, and somebody finds out.

A third option was raised and is worth recording: keep indefinite silences, but have the controller hold them open with a short rolling expiry renewed on each reconcile, so they lapse shortly after the operator stops running. That preserves both the use case and the fail-safe, at the cost of renewal machinery and a periodic write per silence. It is the natural way to add indefinite silences later should the bounded model prove too restrictive.

## Action Plan

The feature gate lands first so that every subsequent step can merge incrementally without affecting users.

* [ ] Add the `SilenceCRD` feature gate, disabled by default

  <gh issue="https://github.com/prometheus-operator/prometheus-operator/issues/9080">

* [ ] Add the `Silence` type to the operator's API group (`pkg/apis/monitoring/v1alpha1/`), including the CEL validation rules, and generate CRD manifests, deepcopy and clients (with unit tests)

  <gh issue="">

* [ ] Add `silenceSelector` / `silenceNamespaceSelector` to the `Alertmanager` type (with unit tests)

  <gh issue="">

* [ ] Add the Silence and Secret rules to the operator ClusterRole and the bundled RBAC manifests

  <gh issue="">

* [ ] Add the controller startup pre-flight: CRD presence and operator SA RBAC permission checks

  <gh issue="">

* [ ] Add per-Alertmanager version check to the reconcile loop: resolve version from `spec.version` or operator default, reusing the resolution `makeStatefulSetSpec` already performs; set `Accepted=False` with the generic `InvalidConfiguration` reason and skip the Secret write if below 0.32.0; update `Documentation/getting-started/compatibility.md` with the minimum AM version requirement (with unit tests)

  <gh issue="">

* [ ] Implement `SilenceReconciler`: reconcile Silence CRs into per-Alertmanager Secrets, stamp each write with a `revision`, skip the write when the rendered list is unchanged, requeue the affected Alertmanager resources at each Silence's effective `endsAt`, and handle selector resolution and namespace label changes via the namespace informer (with unit tests)

  <gh issue="">

* [ ] Implement namespace matcher injection for all three `alertmanagerConfigMatcherStrategy` values (with unit tests)

  <gh issue="">

* [ ] Implement status management: per-binding conditions and expiry handling (with unit tests)

  <gh issue="">

* [ ] Implement the `silence-sidecar` binary: Secret watcher, Alertmanager v2 API client, the `/-/ready` startup gate, annotation-based identity and revision tracking, duplicate collapsing, the past-`endsAt` skip, the live-`startsAt` update rule, revision-guarded orphan cleanup, and convergence metrics on a metrics endpoint configurable via `--web-config-file` (with unit and integration tests)

  <gh issue="">

* [ ] Wire the `silence-sidecar` into the Alertmanager StatefulSet template: inject the container and the `optional: true` Secret volume whenever the gate is enabled, and pass `--silence-file`, `--alertmanager-url` (scheme, local host and route prefix derived as for the `config-reloader` reload URL), `--listen-address` and `--web-config-file`

  <gh issue="">

* [ ] Documentation: API reference, getting started guide, and sidecar deployment notes

  <gh issue="">
