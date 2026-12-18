<br>
<div class="alert alert-info" role="alert">
    <i class="fa fa-exclamation-triangle"></i><b> Note:</b> Starting with v0.39.0, Prometheus Operator requires use of Kubernetes v1.16.x and up.
</div>

**Deprecation Warning:** The *custom configuration* option of the Prometheus Operator is deprecated and will be removed in the next major version of the `Prometheus` custom resource definition. Use the [*additional scrape config*](additional-scrape-config.md) option or the [`ScrapeConfig`](developer/scrapeconfig.md) custom resource definition instead.

# Custom Configuration

There are a few reasons, why one may want to provide a custom configuration to Prometheus instances, instead of having the Prometheus Operator generate the configuration based on `ServiceMonitor` objects.

> Note that custom configurations are not the primary goal the Prometheus Operator is solving. Changes made in the Prometheus Operator, may affect custom configurations in a breaking way. Additionally the Prometheus Operator attempts to generate configurations in a forward and backward compatible way, with custom configurations, this is up to the user to manage gracefully.

Service discovery mechanisms other than Kubernetes (AWS, Azure, etc.) and blackbox probes don't need a custom configuration anymore: they are supported by the `ScrapeConfig` and `Probe` custom resource definitions.

Note that because the Prometheus Operator does not generate the Prometheus configuration in this case, any fields of the Prometheus resource, which influence the configuration will have no effect, and one has to specify this explicitly. The features that will not be supported, meaning they will have to be configured manually:

* `serviceMonitorSelector`: Auto-generating Prometheus configuration from `ServiceMonitor` objects. This means, that creating `ServiceMonitor` objects is not how a Prometheus instance is configured, but rather the raw configuration has to be written.
* `alerting`: Alertmanager discovery as available in the Prometheus object is translated to the Prometheus configuration, meaning this configuration has to be done manually.
* `scrapeInterval`
* `scrapeTimeout`
* `evaluationInterval`
* `externalLabels`

Custom configurations only work when the operator runs without the `--disable-unmanaged-prometheus-configuration` argument. The manifests provided by this repository (`bundle.yaml`) and by kube-prometheus set this argument to `true`, in which case the Prometheus Operator always generates the configuration. To use a custom configuration with these manifests, set `--disable-unmanaged-prometheus-configuration=false` in the operator's Deployment.

Then leave all of the following fields unset in the Prometheus resource:

* `serviceMonitorSelector`
* `podMonitorSelector`
* `probeSelector`
* `scrapeConfigSelector`

If any of them is set, even to an empty selector (`{}`), the Prometheus Operator generates the configuration and overwrites the content of the `Secret`.

When none of these fields is set, the Prometheus Operator creates the `Secret` if it doesn't exist and doesn't modify it afterwards. The `Secret` is called `prometheus-<name-of-prometheus-object>`, in the same namespace as the Prometheus object. Within this `Secret`, the key that contains the gzipped Prometheus configuration is called `prometheus.yaml.gz`.
