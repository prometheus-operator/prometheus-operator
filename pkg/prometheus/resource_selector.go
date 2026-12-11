// Copyright The prometheus-operator Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package prometheus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/asaskevich/govalidator"
	"github.com/blang/semver/v4"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	"github.com/prometheus-operator/prometheus-operator/pkg/assets"
	"github.com/prometheus-operator/prometheus-operator/pkg/k8s"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
	"github.com/prometheus-operator/prometheus-operator/pkg/prometheus/validation"
)

const (
	selectingConfigurationResourcesAction = "SelectingConfigurationResources"
)

// isValidLabelName validates a label name using version-aware validation scheme.
func isValidLabelName(labelName string, version semver.Version) bool {
	scheme := operator.ValidationSchemeForPrometheus(version)
	return scheme.IsValidLabelName(labelName)
}

// ResourceSelector knows how to select and verify scrape configuration
// resources that are matched by a Prometheus or PrometheusAgent object.
type ResourceSelector struct {
	l                  *slog.Logger
	p                  monitoringv1.PrometheusInterface
	version            semver.Version
	store              *assets.StoreBuilder
	namespaceInformers cache.SharedIndexInformer
	metrics            *operator.Metrics
	accessor           *operator.Accessor

	eventRecorder *operator.EventRecorder
}

type ListAllByNamespaceFn func(namespace string, selector labels.Selector, appendFn cache.AppendFunc) error

func NewResourceSelector(
	l *slog.Logger,
	p monitoringv1.PrometheusInterface,
	store *assets.StoreBuilder,
	namespaceInformers cache.SharedIndexInformer,
	metrics *operator.Metrics,
	eventRecorder *operator.EventRecorder,
) (*ResourceSelector, error) {
	promVersion := operator.StringValOrDefault(p.GetCommonPrometheusFields().Version, operator.DefaultPrometheusVersion)
	version, err := semver.ParseTolerant(promVersion)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Prometheus version: %w", err)
	}

	return &ResourceSelector{
		l:                  l,
		p:                  p,
		version:            version,
		store:              store,
		namespaceInformers: namespaceInformers,
		metrics:            metrics,
		eventRecorder:      eventRecorder,
		accessor:           operator.NewAccessor(l),
	}, nil
}

func selectObjects[T operator.ConfigurationResource](
	ctx context.Context,
	logger *slog.Logger,
	rs *ResourceSelector,
	kind string,
	selector *metav1.LabelSelector,
	nsSelector *metav1.LabelSelector,
	listFn ListAllByNamespaceFn,
	checkFn func(context.Context, T) error,
) (operator.TypedResourcesSelection[T], error) {
	// Selectors (<namespace>/<name>) might overlap. Deduplicate them along the keyFunc.
	objects := make(map[string]runtime.Object)

	namespaces, err := operator.SelectNamespacesFromCache(rs.p.GetObjectMeta(), nsSelector, rs.namespaceInformers)
	if err != nil {
		return nil, err
	}
	logger.Debug("selecting objects", "namespaces", strings.Join(namespaces, ","))

	labelSelector, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return nil, err
	}
	for _, ns := range namespaces {
		err := listFn(ns, labelSelector, func(o any) {
			k, ok := rs.accessor.MetaNamespaceKey(o)
			if !ok {
				return
			}

			obj := o.(runtime.Object)
			obj = obj.DeepCopyObject()
			if err := k8s.AddTypeInformationToObject(obj); err != nil {
				logger.Error("failed to set type information", "namespace", ns, "err", err)
				return
			}
			objects[k] = obj
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list objects in namespace %s: %w", ns, err)
		}
	}

	var (
		rejected int
		valid    []string
		res      = make(operator.TypedResourcesSelection[T], len(objects))
	)

	for namespaceAndName, obj := range objects {
		var reason string
		o := obj.(T)
		err := checkFn(ctx, o)
		if err != nil {
			rejected++
			reason = operator.InvalidConfiguration
			logger.Warn("skipping object", "error", err.Error(), "object", namespaceAndName)
			rs.eventRecorder.Eventf(obj, corev1.EventTypeWarning, operator.InvalidConfigurationEvent, selectingConfigurationResourcesAction, "%q was rejected due to invalid configuration: %v", namespaceAndName, err)
		} else {
			valid = append(valid, namespaceAndName)
		}

		res[namespaceAndName] = operator.NewTypedConfigurationResource(o, err, reason, obj.(metav1.Object).GetGeneration())
	}

	logger.Debug("valid objects selected", "objects", strings.Join(valid, ","))

	if pKey, ok := rs.accessor.MetaNamespaceKey(rs.p); ok {
		rs.metrics.SetSelectedResources(pKey, kind, len(res))
		rs.metrics.SetRejectedResources(pKey, kind, rejected)
	}

	return res, nil
}

// SelectServiceMonitors returns the ServiceMonitors that match the selectors in the Prometheus custom resource.
// This function also populates authentication stores and
// performs validations against scrape intervals and relabel configs.
func (rs *ResourceSelector) SelectServiceMonitors(ctx context.Context, listFn ListAllByNamespaceFn) (operator.TypedResourcesSelection[*monitoringv1.ServiceMonitor], error) {
	cpf := rs.p.GetCommonPrometheusFields()

	return selectObjects(
		ctx,
		rs.l.With("kind", monitoringv1.ServiceMonitorsKind),
		rs,
		monitoringv1.ServiceMonitorsKind,
		cpf.ServiceMonitorSelector,
		cpf.ServiceMonitorNamespaceSelector,
		listFn,
		rs.checkServiceMonitor,
	)
}

// checkServiceMonitor verifies that the ServiceMonitor object is valid.
func (rs *ResourceSelector) checkServiceMonitor(ctx context.Context, sm *monitoringv1.ServiceMonitor) error {
	cpf := rs.p.GetCommonPrometheusFields()

	if _, err := metav1.LabelSelectorAsSelector(&sm.Spec.Selector); err != nil {
		return err
	}

	if err := rs.validateMonitorSelectorMechanism(sm.Spec.SelectorMechanism); err != nil {
		return err
	}

	for i, endpoint := range sm.Spec.Endpoints {
		epErr := fmt.Errorf("endpoints[%d]", i)

		// If denied by the Prometheus spec, filter out all service monitors
		// that access the file system.
		if cpf.ArbitraryFSAccessThroughSMs.Deny {
			if err := testForArbitraryFSAccess(endpoint); err != nil {
				return fmt.Errorf("%w: %w", epErr, err)
			}
		}

		if err := endpoint.Validate(); err != nil {
			return fmt.Errorf("%w: %w", epErr, err)
		}

		//nolint:staticcheck // Ignore SA1019 this field is marked as deprecated.
		if endpoint.BearerTokenSecret != nil && endpoint.BearerTokenSecret.Name != "" {
			if _, err := rs.store.GetSecretKey(ctx, sm.GetNamespace(), *endpoint.BearerTokenSecret); err != nil {
				return fmt.Errorf("%w: bearerTokenSecret: %w", epErr, err)
			}
		}

		if err := rs.store.AddBasicAuth(ctx, sm.GetNamespace(), endpoint.BasicAuth); err != nil {
			return fmt.Errorf("%w: basicAuth: %w", epErr, err)
		}

		if err := rs.store.AddTLSConfig(ctx, sm.GetNamespace(), endpoint.TLSConfig); err != nil {
			return fmt.Errorf("%w: tlsConfig: %w", epErr, err)
		}

		if err := rs.store.AddOAuth2(ctx, sm.GetNamespace(), endpoint.OAuth2); err != nil {
			return fmt.Errorf("%w: oauth2: %w", epErr, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sm.GetNamespace(), endpoint.Authorization); err != nil {
			return fmt.Errorf("%w: authorization: %w", epErr, err)
		}

		if err := validateScrapeIntervalAndTimeout(rs.p, endpoint.Interval, endpoint.ScrapeTimeout); err != nil {
			return fmt.Errorf("%w: %w", epErr, err)
		}

		if err := rs.ValidateRelabelConfigs(endpoint.RelabelConfigs); err != nil {
			return fmt.Errorf("%w: relabelConfigs: %w", epErr, err)
		}

		if err := rs.ValidateRelabelConfigs(endpoint.MetricRelabelConfigs); err != nil {
			return fmt.Errorf("%w: metricRelabelConfigs: %w", epErr, err)
		}

		if err := addProxyConfigToStore(ctx, endpoint.ProxyConfig, rs.store, sm.GetNamespace()); err != nil {
			return err
		}
	}

	if err := validateScrapeClass(rs.p, sm.Spec.ScrapeClassName); err != nil {
		return fmt.Errorf("scrapeClassName: %w", err)
	}

	return nil
}

func (rs *ResourceSelector) ValidateRelabelConfigs(rcs []monitoringv1.RelabelConfig) error {
	lcv, err := validation.NewLabelConfigValidatorFromVersion(rs.version)
	if err != nil {
		return err
	}
	return lcv.Validate(rcs)
}

func testForArbitraryFSAccess(e monitoringv1.Endpoint) error {
	//nolint:staticcheck // Ignore SA1019 this field is marked as deprecated.
	if e.BearerTokenFile != "" {
		return errors.New("it accesses file system via bearer token file which Prometheus specification prohibits")
	}

	tlsConf := e.TLSConfig
	if tlsConf == nil {
		return nil
	}

	if tlsConf.CAFile != "" || tlsConf.CertFile != "" || tlsConf.KeyFile != "" {
		return errors.New("it accesses file system via tls config which Prometheus specification prohibits")
	}

	return nil
}

func validateScrapeIntervalAndTimeout(p monitoringv1.PrometheusInterface, scrapeInterval, scrapeTimeout monitoringv1.Duration) error {
	if scrapeTimeout == "" {
		return nil
	}
	if scrapeInterval == "" {
		scrapeInterval = p.GetCommonPrometheusFields().ScrapeInterval
	}
	return CompareScrapeTimeoutToScrapeInterval(scrapeTimeout, scrapeInterval)
}

func validateScrapeClass(p monitoringv1.PrometheusInterface, sc *string) error {
	if ptr.Deref(sc, "") == "" {
		return nil
	}

	for _, c := range p.GetCommonPrometheusFields().ScrapeClasses {
		if c.Name == *sc {
			return nil
		}
	}

	return fmt.Errorf("scrapeClass %q not found in Prometheus scrapeClasses", *sc)
}

func (rs *ResourceSelector) validateMonitorSelectorMechanism(selectorMechanism *monitoringv1.SelectorMechanism) error {
	if ptr.Deref(selectorMechanism, monitoringv1.SelectorMechanismRelabel) == monitoringv1.SelectorMechanismRole && !rs.version.GTE(semver.MustParse("2.17.0")) {
		return fmt.Errorf("RoleSelector selectorMechanism is only supported in Prometheus 2.17.0 and newer")
	}

	return nil
}

// SelectPodMonitors returns the PodMonitors that match the selectors in the Prometheus custom resource.
// This function also populates authentication stores and
// performs validations against scrape intervals and relabel configs.
func (rs *ResourceSelector) SelectPodMonitors(ctx context.Context, listFn ListAllByNamespaceFn) (operator.TypedResourcesSelection[*monitoringv1.PodMonitor], error) {
	cpf := rs.p.GetCommonPrometheusFields()

	return selectObjects(
		ctx,
		rs.l.With("kind", monitoringv1.PodMonitorsKind),
		rs,
		monitoringv1.PodMonitorsKind,
		cpf.PodMonitorSelector,
		cpf.PodMonitorNamespaceSelector,
		listFn,
		rs.checkPodMonitor,
	)
}

// checkPodMonitor verifies that the PodMonitor object is valid.
func (rs *ResourceSelector) checkPodMonitor(ctx context.Context, pm *monitoringv1.PodMonitor) error {
	if _, err := metav1.LabelSelectorAsSelector(&pm.Spec.Selector); err != nil {
		return fmt.Errorf("failed to parse label selector: %w", err)
	}

	if err := rs.validateMonitorSelectorMechanism(pm.Spec.SelectorMechanism); err != nil {
		return err
	}

	for i, endpoint := range pm.Spec.PodMetricsEndpoints {
		epErr := fmt.Errorf("endpoint[%d]", i)
		if err := validateScrapeIntervalAndTimeout(rs.p, endpoint.Interval, endpoint.ScrapeTimeout); err != nil {
			return fmt.Errorf("%w: %w", epErr, err)
		}

		if err := rs.ValidateRelabelConfigs(endpoint.RelabelConfigs); err != nil {
			return fmt.Errorf("%w: relabelConfigs: %w", epErr, err)
		}

		if err := rs.ValidateRelabelConfigs(endpoint.MetricRelabelConfigs); err != nil {
			return fmt.Errorf("%w: metricRelabelConfigs: %w", epErr, err)
		}

		if err := rs.addHTTPConfigToStore(ctx, endpoint.HTTPConfigWithProxy, pm.GetNamespace()); err != nil {
			return fmt.Errorf("%w: %w", epErr, err)
		}
	}

	if err := validateScrapeClass(rs.p, pm.Spec.ScrapeClassName); err != nil {
		return fmt.Errorf("scrapeClassName: %w", err)
	}

	return nil
}

func (rs *ResourceSelector) addHTTPConfigToStore(
	ctx context.Context,
	httpConfig monitoringv1.HTTPConfigWithProxy,
	namespace string) error {
	if err := httpConfig.Validate(); err != nil {
		return err
	}

	//nolint:staticcheck // Ignore SA1019 this field is marked as deprecated.
	if httpConfig.BearerTokenSecret != nil && httpConfig.BearerTokenSecret.Name != "" && httpConfig.BearerTokenSecret.Key != "" {
		if _, err := rs.store.GetSecretKey(ctx, namespace, *httpConfig.BearerTokenSecret); err != nil {
			return fmt.Errorf("bearerTokenSecret: %w", err)
		}
	}

	if err := rs.store.AddBasicAuth(ctx, namespace, httpConfig.BasicAuth); err != nil {
		return fmt.Errorf("basicAuth: %w", err)
	}

	if err := rs.store.AddSafeTLSConfig(ctx, namespace, httpConfig.TLSConfig); err != nil {
		return fmt.Errorf("tlsConfig: %w", err)
	}

	if err := rs.store.AddOAuth2(ctx, namespace, httpConfig.OAuth2); err != nil {
		return fmt.Errorf("oauth2: %w", err)
	}

	if err := rs.store.AddSafeAuthorizationCredentials(ctx, namespace, httpConfig.Authorization); err != nil {
		return fmt.Errorf("authorization: %w", err)
	}

	if err := addProxyConfigToStore(ctx, httpConfig.ProxyConfig, rs.store, namespace); err != nil {
		return fmt.Errorf("proxyConfig: %w", err)
	}

	return nil
}

// SelectProbes returns the probes matching the selectors specified in the Prometheus CR.
// This function also populates authentication stores and performs
// validations against scrape intervals, relabel configs and Probe URLs.
func (rs *ResourceSelector) SelectProbes(ctx context.Context, listFn ListAllByNamespaceFn) (operator.TypedResourcesSelection[*monitoringv1.Probe], error) {
	cpf := rs.p.GetCommonPrometheusFields()

	return selectObjects(
		ctx,
		rs.l.With("kind", monitoringv1.ProbesKind),
		rs,
		monitoringv1.ProbesKind,
		cpf.ProbeSelector,
		cpf.ProbeNamespaceSelector,
		listFn,
		rs.checkProbe,
	)
}

// checkProbe verifies that the Probe object is valid.
func (rs *ResourceSelector) checkProbe(ctx context.Context, probe *monitoringv1.Probe) error {
	if err := validateScrapeClass(rs.p, probe.Spec.ScrapeClassName); err != nil {
		return fmt.Errorf("scrapeClassName: %w", err)
	}

	if err := probe.Spec.Targets.Validate(); err != nil {
		return err
	}

	if probe.Spec.BearerTokenSecret != nil { //nolint:staticcheck // Ignore SA1019 this field is marked as deprecated.
		if _, err := rs.store.GetSecretKey(ctx, probe.GetNamespace(), *probe.Spec.BearerTokenSecret); err != nil { //nolint:staticcheck // Ignore SA1019 this field is marked as deprecated.
			return fmt.Errorf("bearerTokenSecret: %w", err)
		}
	}

	if err := rs.store.AddBasicAuth(ctx, probe.GetNamespace(), probe.Spec.BasicAuth); err != nil {
		return fmt.Errorf("basicAuth: %w", err)
	}

	if err := rs.store.AddSafeTLSConfig(ctx, probe.GetNamespace(), probe.Spec.TLSConfig); err != nil {
		return fmt.Errorf("tlsConfig: %w", err)
	}

	if err := rs.store.AddSafeAuthorizationCredentials(ctx, probe.GetNamespace(), probe.Spec.Authorization); err != nil {
		return fmt.Errorf("authorization: %w", err)
	}

	if err := rs.store.AddOAuth2(ctx, probe.GetNamespace(), probe.Spec.OAuth2); err != nil {
		return fmt.Errorf("oauth2: %w", err)
	}

	if err := validateScrapeIntervalAndTimeout(rs.p, probe.Spec.Interval, probe.Spec.ScrapeTimeout); err != nil {
		return err
	}

	if err := rs.ValidateRelabelConfigs(probe.Spec.MetricRelabelConfigs); err != nil {
		return fmt.Errorf("metricRelabelConfigs: %w", err)
	}

	if probe.Spec.Targets.StaticConfig != nil {
		if err := rs.validateStaticConfigLabels(probe.Spec.Targets.StaticConfig.Labels); err != nil {
			return fmt.Errorf("targets.staticConfig.labels: %w", err)
		}
		if err := rs.ValidateRelabelConfigs(probe.Spec.Targets.StaticConfig.RelabelConfigs); err != nil {
			return fmt.Errorf("targets.staticConfig.relabelConfigs: %w", err)
		}
	}

	if probe.Spec.Targets.Ingress != nil {
		if err := rs.ValidateRelabelConfigs(probe.Spec.Targets.Ingress.RelabelConfigs); err != nil {
			return fmt.Errorf("targets.ingress.relabelConfigs: %w", err)
		}
	}

	if err := addProxyConfigToStore(ctx, probe.Spec.ProberSpec.ProxyConfig, rs.store, probe.GetNamespace()); err != nil {
		return fmt.Errorf("proxy configuration: %w", err)
	}

	if err := validateProberURL(probe.Spec.ProberSpec.URL); err != nil {
		return fmt.Errorf("%q url specified in proberSpec is invalid, it should be of the format `hostname` or `hostname:port`: %w", probe.Spec.ProberSpec.URL, err)
	}

	return nil
}

func (rs *ResourceSelector) validateStaticConfigLabels(labels map[string]string) error {
	keys := slices.Collect(maps.Keys(labels))
	slices.Sort(keys)
	for _, labelName := range keys {
		if !isValidLabelName(labelName, rs.version) {
			return fmt.Errorf("invalid label %q", labelName)
		}
	}
	return nil
}

// validateProberURL checks that the prober URL is a valid host or host:port.
// We use govalidator.IsHost() because the standard library doesn't offer a
// single function that validates a string as an IP (v4/v6) or DNS hostname.
// Similarly, govalidator.IsPort() validates that a string is a numeric port
// in the valid range (1-65535), which has no stdlib equivalent.
func validateProberURL(proberURL string) error {
	// Try to parse as host:port (handles IPv6 in [bracket]:port format correctly)
	host, port, err := net.SplitHostPort(proberURL)
	if err != nil {
		// No port specified - validate the entire input as a host.
		// This handles bare hostnames, IPv4, and IPv6 addresses without ports.
		if !govalidator.IsHost(proberURL) {
			return fmt.Errorf("invalid host: %q", proberURL)
		}
		return nil
	}

	// Validate the extracted host and port
	if !govalidator.IsHost(host) {
		return fmt.Errorf("invalid host: %q", host)
	}
	if !govalidator.IsPort(port) {
		return fmt.Errorf("invalid port: %q", port)
	}

	return nil
}

func validateServer(server string) error {
	parsedURL, err := url.Parse(server)
	if err != nil {
		return fmt.Errorf("cannot parse server: %s", err.Error())
	}

	if len(parsedURL.Scheme) == 0 || len(parsedURL.Host) == 0 {
		return fmt.Errorf("must not be empty and have a scheme: %s", server)
	}

	return nil
}

// SelectScrapeConfigs returns the ScrapeConfigs which match the selectors in the
// Prometheus CR and filters them returning all the configuration.
func (rs *ResourceSelector) SelectScrapeConfigs(ctx context.Context, listFn ListAllByNamespaceFn) (operator.TypedResourcesSelection[*monitoringv1alpha1.ScrapeConfig], error) {
	cpf := rs.p.GetCommonPrometheusFields()

	return selectObjects(
		ctx,
		rs.l.With("kind", monitoringv1alpha1.ScrapeConfigsKind),
		rs,
		monitoringv1alpha1.ScrapeConfigsKind,
		cpf.ScrapeConfigSelector,
		cpf.ScrapeConfigNamespaceSelector,
		listFn,
		rs.checkScrapeConfig,
	)
}

// checkScrapeConfig verifies that the ScrapeConfig object is valid.
func (rs *ResourceSelector) checkScrapeConfig(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if err := validateScrapeClass(rs.p, sc.Spec.ScrapeClassName); err != nil {
		return err
	}

	if err := rs.ValidateRelabelConfigs(sc.Spec.RelabelConfigs); err != nil {
		return fmt.Errorf("relabelConfigs: %w", err)
	}

	if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), sc.Spec.BasicAuth); err != nil {
		return fmt.Errorf("basicAuth: %w", err)
	}

	if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), sc.Spec.Authorization); err != nil {
		return fmt.Errorf("authorization: %w", err)
	}

	if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), sc.Spec.OAuth2); err != nil {
		return fmt.Errorf("oauth2: %w", err)
	}

	if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), sc.Spec.TLSConfig); err != nil {
		return fmt.Errorf("tlsConfig: %w", err)
	}

	var scrapeInterval, scrapeTimeout monitoringv1.Duration = "", ""
	if sc.Spec.ScrapeInterval != nil {
		scrapeInterval = *sc.Spec.ScrapeInterval
	}

	if sc.Spec.ScrapeTimeout != nil {
		scrapeTimeout = *sc.Spec.ScrapeTimeout
	}

	if err := validateScrapeIntervalAndTimeout(rs.p, scrapeInterval, scrapeTimeout); err != nil {
		return err
	}

	if err := addProxyConfigToStore(ctx, sc.Spec.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
		return err
	}

	if err := rs.ValidateRelabelConfigs(sc.Spec.MetricRelabelConfigs); err != nil {
		return fmt.Errorf("metricRelabelConfigs: %w", err)
	}

	// The Kubernetes API can't do the validation (for now) because kubebuilder validation markers don't work on map keys with custom type.
	// https://github.com/prometheus-operator/prometheus-operator/issues/6889
	if err := rs.validateStaticConfig(sc); err != nil {
		return fmt.Errorf("staticConfigs: %w", err)
	}

	if err := rs.validateHTTPSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("httpSDConfigs: %w", err)
	}

	if err := rs.validateKubernetesSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("kubernetesSDConfigs: %w", err)
	}

	if err := rs.validateConsulSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("consulSDConfigs: %w", err)
	}

	if err := rs.validateDNSSDConfigs(sc); err != nil {
		return fmt.Errorf("dnsSDConfigs: %w", err)
	}

	if err := rs.validateEC2SDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("ec2SDConfigs: %w", err)
	}

	if err := rs.validateAzureSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("azureSDConfigs: %w", err)
	}

	if err := rs.validateOpenStackSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("openstackSDConfigs: %w", err)
	}

	if err := rs.validateDigitalOceanSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("digitalOceanSDConfigs: %w", err)
	}

	if err := rs.validateKumaSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("kumaSDConfigs: %w", err)
	}

	if err := rs.validateEurekaSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("eurekaSDConfigs: %w", err)
	}

	if err := rs.validateDockerSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("dockerSDConfigs: %w", err)
	}

	if err := rs.validateLinodeSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("linodeSDConfigs: %w", err)
	}

	if err := rs.validateHetznerSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("hetznerSDConfigs: %w", err)
	}

	if err := rs.validateNomadSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("nomadSDConfigs: %w", err)
	}

	if err := rs.validateDockerSwarmSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("dockerswarmSDConfigs: %w", err)
	}

	if err := rs.validatePuppetDBSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("puppetDBSDConfigs: %w", err)
	}

	if err := rs.validateLightSailSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("lightSailSDConfigs: %w", err)
	}

	if err := rs.validateOVHCloudSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("ovhcloudSDConfigs: %w", err)
	}

	if err := rs.validateScalewaySDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("scalewaySDConfigs: %w", err)
	}

	if err := rs.validateIonosSDConfigs(ctx, sc); err != nil {
		return fmt.Errorf("ionosSDConfigs: %w", err)
	}

	return nil
}

func (rs *ResourceSelector) validateKubernetesSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.KubernetesSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if config.Role == monitoringv1alpha1.KubernetesRoleEndpointSlice && rs.version.LT(semver.MustParse("2.21.0")) {
			return fmt.Errorf("[%d]: EndpointSlice role is only supported for Prometheus version >= 2.21.0", i)
		}

		if config.APIServer != nil && config.Namespaces != nil {
			if ptr.Deref(config.Namespaces.IncludeOwnNamespace, false) {
				return fmt.Errorf("[%d]: %w", i, errors.New("cannot use 'apiServer' and 'namespaces.ownNamespace' simultaneously"))
			}
		}

		allowedSelectors := map[string][]string{
			monitoringv1.RolePod:           {string(monitoringv1.RolePod)},
			monitoringv1.RoleService:       {string(monitoringv1.RoleService)},
			monitoringv1.RoleEndpointSlice: {string(monitoringv1.RolePod), string(monitoringv1.RoleService), string(monitoringv1.RoleEndpointSlice)},
			monitoringv1.RoleEndpoint:      {string(monitoringv1.RolePod), string(monitoringv1.RoleService), string(monitoringv1.RoleEndpoint)},
			monitoringv1.RoleNode:          {string(monitoringv1.RoleNode)},
			monitoringv1.RoleIngress:       {string(monitoringv1.RoleIngress)},
		}

		for _, s := range config.Selectors {
			configRole := strings.ToLower(string(config.Role))
			if _, ok := allowedSelectors[configRole]; !ok {
				return fmt.Errorf("[%d]: invalid role: %q, expecting one of: pod, service, endpoints, endpointslice, node or ingress", i, s.Role)
			}

			if !slices.Contains(allowedSelectors[configRole], strings.ToLower(string(s.Role))) {
				return fmt.Errorf("[%d] : %s role supports only %s selectors", i, config.Role, strings.Join(allowedSelectors[configRole], ", "))
			}
		}

		for _, s := range config.Selectors {
			if s.Field != nil {
				if _, err := fields.ParseSelector(*s.Field); err != nil {
					return fmt.Errorf("[%d]: %w", i, err)
				}
			}

			if s.Label != nil {
				if _, err := labels.Parse(*s.Label); err != nil {
					return fmt.Errorf("[%d]: %w", i, err)
				}
			}
		}
	}

	return nil
}

func (rs *ResourceSelector) validateConsulSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.ConsulSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		version2_45 := semver.MustParse("2.45.0")
		if config.PathPrefix != nil && rs.version.LT(version2_45) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("pathPrefix", version2_45))
		}

		version2_28 := semver.MustParse("2.28.0")
		if config.Namespace != nil && rs.version.LT(version2_28) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("namespace", version2_28))
		}

		if config.Filter != nil && rs.version.Major < 3 {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("filter", semver.Version{Major: 3}))
		}

		version3_11_2 := semver.MustParse("3.11.2")
		if config.HealthFilter != nil && rs.version.LT(version3_11_2) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("healthFilter", version3_11_2))
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if config.TokenRef != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.TokenRef); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateHTTPSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.HTTPSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.28.0")) {
		return errSDNotSupported(semver.MustParse("2.28.0"))
	}

	for i, config := range sc.Spec.HTTPSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if _, err := url.Parse(string(config.URL)); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateDNSSDConfigs(sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.DNSSDConfigs {
		if config.Type != nil {
			if *config.Type != "SRV" && config.Port == nil {
				return fmt.Errorf("[%d]: %s %q", i, "port required for record type", *config.Type)
			}
		}
	}

	return nil
}

func (rs *ResourceSelector) validateEC2SDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.EC2SDConfigs {
		if config.AccessKey != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.AccessKey); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if config.SecretKey != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.SecretKey); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateAzureSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.AzureSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		authMethod := ptr.Deref(config.AuthenticationMethod, "")
		if authMethod == "SDK" && rs.version.LT(semver.MustParse("2.52.0")) {
			return fmt.Errorf("[%d]: SDK authentication is only supported from Prometheus version 2.52.0", i)
		}

		if authMethod == "WorkloadIdentity" && rs.version.LT(semver.MustParse("3.11.0")) {
			return fmt.Errorf("[%d]: WorkloadIdentity authentication is only supported from Prometheus version 3.11.0", i)
		}

		version2_35 := semver.MustParse("2.35.0")
		if config.ResourceGroup != nil && rs.version.LT(version2_35) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("resourceGroup", version2_35))
		}

		// Since Prometheus uses default authentication method as "OAuth"
		if authMethod == "ManagedIdentity" || authMethod == "SDK" || authMethod == "WorkloadIdentity" {
			continue
		}

		if len(ptr.Deref(config.TenantID, "")) == 0 {
			return fmt.Errorf("[%d]: configuration requires a tenantID", i)
		}

		if len(ptr.Deref(config.ClientID, "")) == 0 {
			return fmt.Errorf("[%d]: configuration requires a clientID", i)
		}

		if config.ClientSecret == nil {
			return fmt.Errorf("[%d]: configuration requires a clientSecret", i)
		}

		if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.ClientSecret); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateOpenStackSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.OpenStackSDConfigs {
		if config.Role == monitoringv1alpha1.OpenStackRoleLoadBalancer && rs.version.LT(semver.MustParse("3.2.0")) {
			return fmt.Errorf("[%d]: The %s role is only supported from Prometheus version 3.2.0", i, string(config.Role))
		}
		if config.Password != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.Password); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if config.ApplicationCredentialSecret != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.ApplicationCredentialSecret); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}
	return nil
}

func (rs *ResourceSelector) validateDigitalOceanSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.DigitalOceanSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.20.0")) {
		return errSDNotSupported(semver.MustParse("2.20.0"))
	}

	for i, config := range sc.Spec.DigitalOceanSDConfigs {
		if err := validateSDAuthentication(nil, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateDockerSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.DockerSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		version2_54_1 := semver.MustParse("2.54.1")
		if config.MatchFirstNetwork != nil && rs.version.LT(version2_54_1) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("matchFirstNetwork", version2_54_1))
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		// Validate the host daemon address url
		if _, err := url.Parse(config.Host); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}
func (rs *ResourceSelector) validateLinodeSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.LinodeSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.28.0")) {
		return errSDNotSupported(semver.MustParse("2.28.0"))
	}

	for i, config := range sc.Spec.LinodeSDConfigs {
		if err := validateSDAuthentication(nil, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}
func (rs *ResourceSelector) validateKumaSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.KumaSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		version2_50 := semver.MustParse("2.50.0")
		if config.ClientID != nil && rs.version.LT(version2_50) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("clientID", version2_50))
		}

		if err := validateServer(string(config.Server)); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateEurekaSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.EurekaSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateHetznerSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.HetznerSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		version3_5 := semver.MustParse("3.5.0")
		if config.LabelSelector != nil && rs.version.LT(version3_5) {
			return fmt.Errorf("[%d]: %w", i, errSDFieldNotSupported("labelSelector", version3_5))
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateNomadSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.NomadSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := validateServer(string(config.Server)); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateDockerSwarmSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.DockerSwarmSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.20.0")) {
		return errSDNotSupported(semver.MustParse("2.20.0"))
	}

	for i, config := range sc.Spec.DockerSwarmSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if _, err := url.Parse(config.Host); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validatePuppetDBSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.PuppetDBSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.31.0")) {
		return errSDNotSupported(semver.MustParse("2.31.0"))
	}

	for i, config := range sc.Spec.PuppetDBSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		parsedURL, err := url.Parse(string(config.URL))
		if err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
		if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
			return fmt.Errorf("[%d]: URL scheme must be 'http' or 'https'", i)
		}
		if parsedURL.Host == "" {
			return fmt.Errorf("[%d]: host is missing in URL", i)
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateLightSailSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.LightSailSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.27.0")) {
		return errSDNotSupported(semver.MustParse("2.27.0"))
	}

	for i, config := range sc.Spec.LightSailSDConfigs {
		if err := validateSDAuthentication(config.BasicAuth, config.Authorization, config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if config.AccessKey != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.AccessKey); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		if config.SecretKey != nil {
			if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), *config.SecretKey); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}

		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddBasicAuth(ctx, sc.GetNamespace(), config.BasicAuth); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateOVHCloudSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.OVHCloudSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.40.0")) {
		return errSDNotSupported(semver.MustParse("2.40.0"))
	}

	for i, config := range sc.Spec.OVHCloudSDConfigs {
		if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), config.ApplicationSecret); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
		if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), config.ConsumerKey); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateScalewaySDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.ScalewaySDConfigs) > 0 && rs.version.LT(semver.MustParse("2.26.0")) {
		return errSDNotSupported(semver.MustParse("2.26.0"))
	}

	for i, config := range sc.Spec.ScalewaySDConfigs {
		if _, err := rs.store.GetSecretKey(ctx, sc.GetNamespace(), config.SecretKey); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateStaticConfig(sc *monitoringv1alpha1.ScrapeConfig) error {
	for i, config := range sc.Spec.StaticConfigs {
		if err := rs.validateStaticConfigLabels(config.Labels); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}

	return nil
}

func (rs *ResourceSelector) validateIonosSDConfigs(ctx context.Context, sc *monitoringv1alpha1.ScrapeConfig) error {
	if len(sc.Spec.IonosSDConfigs) > 0 && rs.version.LT(semver.MustParse("2.36.0")) {
		return errSDNotSupported(semver.MustParse("2.36.0"))
	}

	for i, config := range sc.Spec.IonosSDConfigs {
		if err := rs.store.AddSafeAuthorizationCredentials(ctx, sc.GetNamespace(), &config.Authorization); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := addProxyConfigToStore(ctx, config.ProxyConfig, rs.store, sc.GetNamespace()); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}

		if err := rs.store.AddSafeTLSConfig(ctx, sc.GetNamespace(), config.TLSConfig); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
		if err := rs.store.AddOAuth2(ctx, sc.GetNamespace(), config.OAuth2); err != nil {
			return fmt.Errorf("[%d]: %w", i, err)
		}
	}
	return nil
}

// validateSDAuthentication checks that a service discovery config sets at
// most one authentication method, as Prometheus rejects the configuration
// otherwise.
func validateSDAuthentication(basicAuth *monitoringv1.BasicAuth, authorization *monitoringv1.SafeAuthorization, oauth2 *monitoringv1.OAuth2) error {
	var configured []string
	if basicAuth != nil {
		configured = append(configured, "basicAuth")
	}
	if authorization != nil {
		configured = append(configured, "authorization")
	}
	if oauth2 != nil {
		configured = append(configured, "oauth2")
	}

	if len(configured) > 1 {
		return fmt.Errorf("at most one of basicAuth, authorization and oauth2 can be configured, got %s", strings.Join(configured, " and "))
	}

	return nil
}

func errSDNotSupported(supportedVersion semver.Version) error {
	return fmt.Errorf("supports Prometheus version >= %s", supportedVersion.String())
}

// errSDFieldNotSupported shows the error for field supports Prometheus version.
// fieldName must match the Kubernetes manifest field name.
func errSDFieldNotSupported(fieldName string, supportedVersion semver.Version) error {
	return fmt.Errorf("'%s' supports Prometheus version >= %s", fieldName, supportedVersion.String())
}
