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

package thanos

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/blang/semver/v4"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus-operator/prometheus-operator/pkg/k8s"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
	prompkg "github.com/prometheus-operator/prometheus-operator/pkg/prometheus"
	"github.com/prometheus-operator/prometheus-operator/pkg/webconfig"
)

const (
	rulesDir                  = "/etc/thanos/rules"
	configDir                 = "/etc/thanos/config"
	storageDir                = "/thanos/data"
	webConfigDir              = "/etc/thanos/web_config"
	tlsAssetsDir              = "/etc/thanos/certs"
	googleIAMDir              = "/etc/thanos/google-iam"
	governingServiceName      = "thanos-ruler-operated"
	defaultPortName           = "web"
	defaultRetention          = "24h"
	defaultEvaluationInterval = "15s"
	defaultReplicaLabelName   = "thanos_ruler_replica"

	probeTimeoutSeconds int32 = 3

	readinessProbePath = "/-/ready"

	defaultTerminationGracePeriodSeconds = int64(120)
)

var (
	minReplicas int32 = 1
)

func makeStatefulSet(tr *monitoringv1.ThanosRuler, config Config, ruleConfigMapNames []string, configHash string, tlsSecrets *operator.ShardedSecret) (*appsv1.StatefulSet, error) {
	if tr.Spec.Resources.Requests == nil {
		tr.Spec.Resources.Requests = corev1.ResourceList{}
	}
	if _, ok := tr.Spec.Resources.Requests[corev1.ResourceMemory]; !ok {
		tr.Spec.Resources.Requests[corev1.ResourceMemory] = resource.MustParse("200Mi")
	}

	spec, err := makeStatefulSetSpec(tr, config, ruleConfigMapNames, tlsSecrets)
	if err != nil {
		return nil, err
	}

	statefulset := &appsv1.StatefulSet{Spec: *spec}
	operator.UpdateObject(
		statefulset,
		operator.WithName(prefixedName(tr.Name)),
		operator.WithAnnotations(tr.GetAnnotations()),
		operator.WithAnnotations(config.Annotations),
		operator.WithLabels(tr.GetLabels()),
		operator.WithSelectorLabels(spec.Selector),
		operator.WithLabels(config.Labels),
		operator.WithManagingOwner(tr),
		operator.WithoutKubectlAnnotations(),
	)

	if len(tr.Spec.ImagePullSecrets) > 0 {
		statefulset.Spec.Template.Spec.ImagePullSecrets = tr.Spec.ImagePullSecrets
	}

	storageSpec := tr.Spec.Storage
	switch {
	case storageSpec == nil:
		statefulset.Spec.Template.Spec.Volumes = append(statefulset.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: volumeName(tr.Name),
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})

	case storageSpec.EmptyDir != nil:
		emptyDir := storageSpec.EmptyDir
		statefulset.Spec.Template.Spec.Volumes = append(statefulset.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: volumeName(tr.Name),
			VolumeSource: corev1.VolumeSource{
				EmptyDir: emptyDir,
			},
		})

	case storageSpec.Ephemeral != nil:
		ephemeral := storageSpec.Ephemeral
		statefulset.Spec.Template.Spec.Volumes = append(statefulset.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: volumeName(tr.Name),
			VolumeSource: corev1.VolumeSource{
				Ephemeral: ephemeral,
			},
		})

	default: // storageSpec.VolumeClaimTemplate
		pvcTemplate := operator.MakeVolumeClaimTemplate(storageSpec.VolumeClaimTemplate)
		if pvcTemplate.Name == "" {
			pvcTemplate.Name = volumeName(tr.Name)
		}
		if storageSpec.VolumeClaimTemplate.Spec.AccessModes == nil {
			pvcTemplate.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		} else {
			pvcTemplate.Spec.AccessModes = storageSpec.VolumeClaimTemplate.Spec.AccessModes
		}
		pvcTemplate.Spec.Resources = storageSpec.VolumeClaimTemplate.Spec.Resources
		pvcTemplate.Spec.Selector = storageSpec.VolumeClaimTemplate.Spec.Selector
		statefulset.Spec.VolumeClaimTemplates = append(statefulset.Spec.VolumeClaimTemplates, *pvcTemplate)
	}

	statefulset.Spec.Template.Spec.Volumes = append(statefulset.Spec.Template.Spec.Volumes, tr.Spec.Volumes...)

	operator.SanitizeSTS(statefulset)
	delete(statefulset.Annotations, operator.InputHashAnnotationKey)
	delete(statefulset.Spec.Template.Annotations, operator.InputHashAnnotationKey)
	// Hash the desired spec before adding its annotation so live defaults and
	// the previously published hash cannot trigger a second rollout.
	inputHash, err := createSSetInputHash(*tr, config, tlsSecrets, ruleConfigMapNames, configHash, statefulset.Spec)
	if err != nil {
		return nil, err
	}
	operator.WithInputHashAnnotation(inputHash)(&statefulset.Spec.Template)

	return statefulset, nil
}

func makeStatefulSetSpec(tr *monitoringv1.ThanosRuler, config Config, ruleConfigMapNames []string, tlsSecrets *operator.ShardedSecret) (*appsv1.StatefulSetSpec, error) {
	if tr.Spec.QueryConfig == nil && len(tr.Spec.QueryEndpoints) < 1 {
		return nil, errors.New(tr.GetName() + ": thanos ruler requires query config or at least one query endpoint to be specified")
	}

	thanosVersion := operator.StringValOrDefault(ptr.Deref(tr.Spec.Version, ""), operator.DefaultThanosVersion)
	version, err := semver.ParseTolerant(thanosVersion)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Thanos Ruler version %q: %w", thanosVersion, err)
	}

	trImagePath, err := operator.BuildImagePath(
		tr.Spec.Image,
		operator.StringValOrDefault(config.ThanosDefaultBaseImage, operator.DefaultThanosBaseImage),
		thanosVersion,
		"",
		"",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to build image path: %w", err)
	}

	trCLIArgs := []monitoringv1.Argument{
		{Name: "data-dir", Value: storageDir},
		{Name: "eval-interval", Value: string(tr.Spec.EvaluationInterval)},
		{Name: "tsdb.retention", Value: string(tr.Spec.Retention)},
	}

	if version.GTE(semver.MustParse("0.38.0")) && tr.Spec.RuleQueryOffset != nil && len(*tr.Spec.RuleQueryOffset) > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "rule-query-offset", Value: string(*tr.Spec.RuleQueryOffset)})
	}

	if version.GTE(semver.MustParse("0.37.0")) && tr.Spec.RuleConcurrentEval != nil && *tr.Spec.RuleConcurrentEval > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "rule-concurrent-evaluation", Value: strconv.FormatInt(int64(*tr.Spec.RuleConcurrentEval), 10)})
	}

	if version.GTE(semver.MustParse("0.30.0")) && tr.Spec.RuleOutageTolerance != nil && len(*tr.Spec.RuleOutageTolerance) > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "for-outage-tolerance", Value: string(*tr.Spec.RuleOutageTolerance)})
	}

	if version.GTE(semver.MustParse("0.30.0")) && tr.Spec.RuleGracePeriod != nil && len(*tr.Spec.RuleGracePeriod) > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "for-grace-period", Value: string(*tr.Spec.RuleGracePeriod)})
	}

	if tr.Spec.ResendDelay != nil && len(*tr.Spec.ResendDelay) > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "resend-delay", Value: string(*tr.Spec.ResendDelay)})
	}

	if version.GTE(semver.MustParse("0.39.0")) && len(tr.Spec.EnableFeatures) > 0 {
		efs := make([]string, len(tr.Spec.EnableFeatures))
		for i := range tr.Spec.EnableFeatures {
			efs[i] = string(tr.Spec.EnableFeatures[i])
		}
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "enable-feature", Value: strings.Join(efs, ",")})
	}

	trEnvVars := []corev1.EnvVar{
		{
			Name: "POD_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
			},
		},
	}

	trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "label", Value: fmt.Sprintf(`%s="$(POD_NAME)"`, defaultReplicaLabelName)})
	labels := operator.Map(tr.Spec.Labels)
	for _, k := range labels.SortedKeys() {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "label", Value: fmt.Sprintf(`%s="%s"`, k, labels[k])})
	}

	trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alert.label-drop", Value: defaultReplicaLabelName})
	for _, lb := range tr.Spec.AlertDropLabels {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alert.label-drop", Value: lb})
	}

	portName := tr.Spec.PortName
	if portName == "" {
		portName = defaultPortName
	}

	ports := []corev1.ContainerPort{
		{
			Name:          "grpc",
			ContainerPort: 10901,
			Protocol:      corev1.ProtocolTCP,
		},
	}
	if tr.Spec.ListenLocal {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "http-address", Value: "localhost:10902"})
	} else {
		ports = append(ports,
			corev1.ContainerPort{
				Name:          portName,
				ContainerPort: 10902,
				Protocol:      corev1.ProtocolTCP,
			})
	}

	if tr.Spec.LogLevel != "" && tr.Spec.LogLevel != "info" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "log.level", Value: tr.Spec.LogLevel})
	}
	if tr.Spec.LogFormat != "" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "log.format", Value: tr.Spec.LogFormat})
	}

	trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "rule-file", Value: filepath.Join(rulesDir + "/*/*.yaml")})

	trVolumes, trVolumeMounts, fullPath := mountSecretKey(
		nil,
		nil,
		&corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{
				Name: rulerConfigSecretName(tr.Name),
			},
			Key: rwConfigFile,
		},
		"remote-write-config",
	)
	if version.GTE(minRemoteWriteVersion) && len(tr.Spec.RemoteWrite) > 0 {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "remote-write.config-file", Value: fullPath})
	}

	if tr.Spec.QueryConfig != nil {
		trVolumes, trVolumeMounts, fullPath = mountSecretKey(trVolumes, trVolumeMounts, tr.Spec.QueryConfig, "query-config")
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "query.config-file", Value: fullPath})
	} else if len(tr.Spec.QueryEndpoints) > 0 {
		for _, endpoint := range tr.Spec.QueryEndpoints {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "query", Value: endpoint})
		}
	}

	if tr.Spec.AlertManagersConfig != nil {
		trVolumes, trVolumeMounts, fullPath = mountSecretKey(trVolumes, trVolumeMounts, tr.Spec.AlertManagersConfig, "alertmanager-config")
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alertmanagers.config-file", Value: fullPath})
	} else if len(tr.Spec.AlertManagersURL) > 0 {
		for _, url := range tr.Spec.AlertManagersURL {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alertmanagers.url", Value: url})
		}
	}

	if tr.Spec.ObjectStorageConfigFile != nil {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "objstore.config-file", Value: *tr.Spec.ObjectStorageConfigFile})
	} else if tr.Spec.ObjectStorageConfig != nil {
		trVolumes, trVolumeMounts, fullPath = mountSecretKey(trVolumes, trVolumeMounts, tr.Spec.ObjectStorageConfig, "objstorage-config")
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "objstore.config-file", Value: fullPath})
	}

	if tr.Spec.TracingConfigFile != "" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "tracing.config-file", Value: tr.Spec.TracingConfigFile})
	} else if tr.Spec.TracingConfig != nil {
		trVolumes, trVolumeMounts, fullPath = mountSecretKey(trVolumes, trVolumeMounts, tr.Spec.TracingConfig, "tracing-config")
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "tracing.config-file", Value: fullPath})
	}

	if tr.Spec.AlertRelabelConfigFile != nil {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alert.relabel-config-file", Value: *tr.Spec.AlertRelabelConfigFile})
	} else if tr.Spec.AlertRelabelConfigs != nil {
		trVolumes, trVolumeMounts, fullPath = mountSecretKey(trVolumes, trVolumeMounts, tr.Spec.AlertRelabelConfigs, "alertrelabel-config")
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alert.relabel-config-file", Value: fullPath})
	}

	trVolumes = append(trVolumes, tlsSecrets.Volume("tls-assets"))
	trVolumeMounts = append(trVolumeMounts, corev1.VolumeMount{
		Name:      "tls-assets",
		ReadOnly:  true,
		MountPath: tlsAssetsDir,
	})

	if operator.PrometheusVersionForThanos(version).GTE(semver.MustParse(prompkg.GoogleIAMMinVersion)) {
		googleIAMVolumes, googleIAMMounts, err := prompkg.BuildGoogleIAMVolumes(tr.Spec.RemoteWrite, googleIAMDir)
		if err != nil {
			return nil, err
		}
		trVolumes = append(trVolumes, googleIAMVolumes...)
		trVolumeMounts = append(trVolumeMounts, googleIAMMounts...)
	}

	isHTTPS := tr.Spec.Web != nil && tr.Spec.Web.TLSConfig != nil && version.GTE(semver.MustParse("0.21.0"))

	thanosrulerURIScheme := "http"
	if isHTTPS {
		thanosrulerURIScheme = "https"
	}

	if tr.Spec.GRPCServerTLSConfig != nil {
		tls := tr.Spec.GRPCServerTLSConfig
		if tls.CertFile != "" {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-cert", Value: tls.CertFile})
		}
		if tls.KeyFile != "" {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-key", Value: tls.KeyFile})
		}
		if tls.CAFile != "" {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-client-ca", Value: tls.CAFile})
		}

		if tlsMinVersion := operator.TLSVersionForThanos(ptr.Deref(tls.MinVersion, "")); tlsMinVersion != "" && version.GTE(semver.MustParse("0.37.0")) {
			trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-min-version", Value: tlsMinVersion})
		}

		if len(tls.CipherSuites) > 0 && version.GTE(semver.MustParse("0.42.0")) {
			for _, cs := range tls.CipherSuites {
				trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-ciphers", Value: cs})
			}
		}

		if len(tls.Curves) > 0 && version.GTE(semver.MustParse("0.42.0")) {
			for _, c := range tls.Curves {
				trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "grpc-server-tls-curves", Value: c})
			}
		}
	}

	if tr.Spec.ExternalPrefix != "" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "web.external-prefix", Value: tr.Spec.ExternalPrefix})
	}

	if tr.Spec.RoutePrefix != "" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "web.route-prefix", Value: tr.Spec.RoutePrefix})
	}

	if tr.Spec.AlertQueryURL != "" {
		trCLIArgs = append(trCLIArgs, monitoringv1.Argument{Name: "alert.query-url", Value: tr.Spec.AlertQueryURL})
	}

	containerArgs, err := operator.BuildArgs(trCLIArgs, tr.Spec.AdditionalArgs)
	if err != nil {
		return nil, err
	}

	// The first argument to thanos must be "rule" to start thanos ruler, e.g. "thanos rule --data-dir..."
	containerArgs = append([]string{"rule"}, containerArgs...)

	var (
		configReloaderWebConfigFile string
		webConfigMounts             []corev1.VolumeMount
		additionalContainers        []corev1.Container
	)

	// Mount the web config for every Thanos version that supports it.
	// The readiness probe uses HTTPS whenever web TLS is set, including
	// when no rules are selected. Keeping the file mounted also avoids
	// a rollout when switching between HTTP and HTTPS.
	if version.GTE(semver.MustParse("0.21.0")) {
		var fields monitoringv1.WebConfigFileFields
		if tr.Spec.Web != nil {
			fields = tr.Spec.Web.WebConfigFileFields
		}

		webConfig, err := webconfig.New(webConfigDir, webConfigSecretName(tr.Name), fields, false)
		if err != nil {
			return nil, err
		}

		confArg, configVol, configMount, err := webConfig.GetMountParameters()
		if err != nil {
			return nil, err
		}
		containerArgs = append(containerArgs, fmt.Sprintf("--http.config=%s", confArg.Value))
		trVolumes = append(trVolumes, configVol...)
		trVolumeMounts = append(trVolumeMounts, configMount...)

		configReloaderWebConfigFile = confArg.Value
		webConfigMounts = configMount
	}

	if len(ruleConfigMapNames) != 0 {
		var (
			watchedDirectories         []string
			configReloaderVolumeMounts []corev1.VolumeMount
		)

		for _, name := range ruleConfigMapNames {
			volName, err := k8s.DNS1123VolumeName(name)
			if err != nil {
				return nil, err
			}
			mountPath := rulesDir + "/" + name
			configReloaderVolumeMounts = append(configReloaderVolumeMounts, corev1.VolumeMount{
				Name:      volName,
				MountPath: mountPath,
			})
			watchedDirectories = append(watchedDirectories, mountPath)
		}
		configReloaderVolumeMounts = append(configReloaderVolumeMounts, webConfigMounts...)

		additionalContainers = append(
			additionalContainers,
			operator.CreateConfigReloader(
				"config-reloader",
				operator.ReloaderConfig(config.ReloaderConfig),
				operator.WebConfigFile(configReloaderWebConfigFile),
				operator.ReloaderURL(url.URL{
					Scheme: thanosrulerURIScheme,
					Host:   config.LocalHost + ":10902",
					Path:   path.Clean(tr.Spec.RoutePrefix + "/-/reload"),
				}),
				operator.ListenLocal(tr.Spec.ListenLocal),
				operator.LocalHost(config.LocalHost),
				operator.LogFormat(tr.Spec.LogFormat),
				operator.LogLevel(tr.Spec.LogLevel),
				operator.WatchedDirectories(watchedDirectories),
				operator.VolumeMounts(configReloaderVolumeMounts),
				operator.Shard(-1),
				operator.ImagePullPolicy(tr.Spec.ImagePullPolicy),
			),
		)
	}

	podAnnotations := map[string]string{}
	podLabels := map[string]string{}
	if tr.Spec.PodMetadata != nil {
		maps.Copy(podLabels, tr.Spec.PodMetadata.Labels)
		maps.Copy(podAnnotations, tr.Spec.PodMetadata.Annotations)
	}
	// In cases where an existing selector label is modified, or a new one is
	// added, new sts cannot match existing pods.
	// We should try to avoid removing such immutable fields whenever possible
	// since doing so forces us to enter the 'recreate cycle' and can
	// potentially lead to downtime.
	// The requirement to make a change here should be carefully evaluated.
	podLabels = config.Labels.Merge(podLabels)
	maps.Copy(podLabels, makeSelectorLabels(tr.Name))
	selectorLabels := maps.Clone(podLabels)

	podLabels[operator.ApplicationVersionLabelKey] = version.String()
	podAnnotations[operator.DefaultContainerAnnotationKey] = "thanos-ruler"

	storageVolName := volumeName(tr.Name)
	if tr.Spec.Storage != nil {
		if tr.Spec.Storage.VolumeClaimTemplate.Name != "" {
			storageVolName = tr.Spec.Storage.VolumeClaimTemplate.Name
		}
	}
	trVolumeMounts = append(trVolumeMounts, corev1.VolumeMount{
		Name:      storageVolName,
		MountPath: storageDir,
	})

	for _, name := range ruleConfigMapNames {
		volName, err := k8s.DNS1123VolumeName(name)
		if err != nil {
			return nil, err
		}
		trVolumes = append(trVolumes, corev1.Volume{
			Name: volName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: name,
					},
					Optional: new(true),
				},
			},
		})
		trVolumeMounts = append(trVolumeMounts, corev1.VolumeMount{
			Name:      volName,
			MountPath: rulesDir + "/" + name,
			ReadOnly:  true,
		})
	}

	trVolumeMounts = append(trVolumeMounts, tr.Spec.VolumeMounts...)

	operatorContainers := append([]corev1.Container{
		{
			Name:            "thanos-ruler",
			Image:           trImagePath,
			ImagePullPolicy: tr.Spec.ImagePullPolicy,
			Args:            containerArgs,
			Env:             trEnvVars,
			VolumeMounts:    trVolumeMounts,
			Resources:       tr.Spec.Resources,
			Ports:           ports,
			// Add only a readiness probe, see https://github.com/prometheus-operator/prometheus-operator/issues/7096 for the rationale.
			ReadinessProbe:           makeReadinessProbe(tr.Spec.ListenLocal, portName, isHTTPS),
			TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: new(false),
				ReadOnlyRootFilesystem:   new(true),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{"ALL"},
				},
			},
		},
	}, additionalContainers...)

	containers, err := k8s.MergePatchContainers(operatorContainers, tr.Spec.Containers)
	if err != nil {
		return nil, fmt.Errorf("failed to merge containers spec: %w", err)
	}

	// By default, podManagementPolicy is set to Parallel to mitigate rollout
	// issues in Kubernetes (see https://github.com/kubernetes/kubernetes/issues/60164).
	// This is also mentioned as one of limitations of StatefulSets:
	// https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/#limitations
	podManagementPolicy := ptr.Deref(tr.Spec.PodManagementPolicy, monitoringv1.ParallelPodManagement)

	spec := appsv1.StatefulSetSpec{
		ServiceName:         ptr.Deref(tr.Spec.ServiceName, governingServiceName),
		Replicas:            tr.Spec.Replicas,
		MinReadySeconds:     ptr.Deref(tr.Spec.MinReadySeconds, 0),
		PodManagementPolicy: appsv1.PodManagementPolicyType(podManagementPolicy),
		UpdateStrategy:      operator.UpdateStrategyForStatefulSet(tr.Spec.UpdateStrategy),
		Selector: &metav1.LabelSelector{
			MatchLabels: selectorLabels,
		},
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      podLabels,
				Annotations: podAnnotations,
			},
			Spec: corev1.PodSpec{
				NodeSelector:                  tr.Spec.NodeSelector,
				SchedulerName:                 tr.Spec.SchedulerName,
				PriorityClassName:             tr.Spec.PriorityClassName,
				ServiceAccountName:            tr.Spec.ServiceAccountName,
				TerminationGracePeriodSeconds: new(ptr.Deref(tr.Spec.TerminationGracePeriodSeconds, defaultTerminationGracePeriodSeconds)),
				Containers:                    containers,
				InitContainers:                tr.Spec.InitContainers,
				Volumes:                       trVolumes,
				SecurityContext:               tr.Spec.SecurityContext,
				Tolerations:                   tr.Spec.Tolerations,
				Affinity:                      tr.Spec.Affinity,
				TopologySpreadConstraints:     tr.Spec.TopologySpreadConstraints,
				HostAliases:                   operator.MakeHostAliases(tr.Spec.HostAliases),
				EnableServiceLinks:            tr.Spec.EnableServiceLinks,
				HostUsers:                     tr.Spec.HostUsers,
			},
		},
	}

	k8s.UpdateDNSConfig(&spec.Template.Spec, tr.Spec.DNSConfig)
	k8s.UpdateDNSPolicy(&spec.Template.Spec, tr.Spec.DNSPolicy)

	return &spec, nil
}

func makeStatefulSetService(tr *monitoringv1.ThanosRuler, config Config) *corev1.Service {
	if tr.Spec.PortName == "" {
		tr.Spec.PortName = defaultPortName
	}

	svc := &corev1.Service{
		Spec: corev1.ServiceSpec{
			ClusterIP: "None",
			Ports: []corev1.ServicePort{
				{
					Name:       tr.Spec.PortName,
					Port:       10902,
					TargetPort: intstr.FromString(tr.Spec.PortName),
					Protocol:   corev1.ProtocolTCP,
				},
				{
					Name:       "grpc",
					Port:       10901,
					TargetPort: intstr.FromString("grpc"),
					Protocol:   corev1.ProtocolTCP,
				},
			},
			Selector: map[string]string{
				operator.ApplicationNameLabelKey: applicationNameLabelValue,
			},
		},
	}

	operator.UpdateObject(
		svc,
		operator.WithName(governingServiceName),
		operator.WithAnnotations(config.Annotations),
		operator.WithLabels(map[string]string{"operated-thanos-ruler": "true"}),
		operator.WithLabels(config.Labels),
		operator.WithOwner(tr),
	)

	return svc
}

func prefixedName(name string) string {
	return fmt.Sprintf("thanos-ruler-%s", name)
}

func volumeName(name string) string {
	return fmt.Sprintf("%s-data", prefixedName(name))
}

func tlsAssetsSecretName(name string) string {
	return fmt.Sprintf("%s-tls-assets", prefixedName(name))
}

func webConfigSecretName(name string) string {
	return fmt.Sprintf("%s-web-config", prefixedName(name))
}

// mountSecretKey adds the secret key to the mounted volumes and returns the
// full path of the file on disk.
func mountSecretKey(vols []corev1.Volume, vmounts []corev1.VolumeMount, secretSelector *corev1.SecretKeySelector, volumeName string) ([]corev1.Volume, []corev1.VolumeMount, string) {
	mountpath := filepath.Join(configDir, volumeName)

	return append(vols, corev1.Volume{
			Name: volumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: secretSelector.Name,
					Items: []corev1.KeyToPath{
						{
							Key:  secretSelector.Key,
							Path: secretSelector.Key,
						},
					},
				},
			},
		}),
		append(vmounts, corev1.VolumeMount{
			Name:      volumeName,
			MountPath: mountpath,
			ReadOnly:  true,
		}),
		filepath.Join(mountpath, secretSelector.Key)
}

func rulerConfigSecretName(name string) string {
	return fmt.Sprintf("%s-config", prefixedName(name))
}

func makeReadinessProbe(listenLocal bool, portName string, isHTTPS bool) *corev1.Probe {
	probe := &corev1.Probe{
		TimeoutSeconds:   probeTimeoutSeconds,
		PeriodSeconds:    5,
		FailureThreshold: 3,
	}

	if listenLocal {
		scheme := "http"
		if isHTTPS {
			scheme = "https"
		}
		probe.ProbeHandler = corev1.ProbeHandler{
			Exec: operator.ExecAction((&url.URL{
				Scheme: scheme,
				Host:   "localhost:10902",
				Path:   readinessProbePath,
			}).String()),
		}

		return probe
	}

	probe.ProbeHandler = corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path: readinessProbePath,
			Port: intstr.FromString(portName),
		},
	}

	if isHTTPS {
		probe.HTTPGet.Scheme = corev1.URISchemeHTTPS
	}

	return probe
}
