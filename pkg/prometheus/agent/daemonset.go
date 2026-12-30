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

package prometheusagent

import (
	"fmt"
	"maps"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	"github.com/prometheus-operator/prometheus-operator/pkg/k8s"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
	prompkg "github.com/prometheus-operator/prometheus-operator/pkg/prometheus"
)

func makeDaemonSet(
	p *monitoringv1alpha1.PrometheusAgent,
	config prompkg.Config,
	cg *prompkg.ConfigGenerator,
	tlsSecrets *operator.ShardedSecret,
) (*appsv1.DaemonSet, error) {
	cpf := p.GetCommonPrometheusFields()
	objMeta := p.GetObjectMeta()

	if cpf.PortName == "" {
		cpf.PortName = prompkg.DefaultPortName
	}

	// We need to re-set the common fields because cpf is only a copy of the original object.
	// We set some defaults if some fields are not present, and we want those fields set in the original Prometheus object before building the DaemonSetSpec.
	p.SetCommonPrometheusFields(cpf)

	spec, err := makeDaemonSetSpec(p, config, cg, tlsSecrets)
	if err != nil {
		return nil, fmt.Errorf("make DaemonSet spec: %w", err)
	}
	daemonSet := &appsv1.DaemonSet{Spec: *spec}

	operator.UpdateObject(
		daemonSet,
		operator.WithName(prompkg.PrefixedName(p)),
		operator.WithAnnotations(objMeta.GetAnnotations()),
		operator.WithAnnotations(config.Annotations),
		operator.WithLabels(objMeta.GetLabels()),
		operator.WithLabels(map[string]string{
			prompkg.PrometheusModeLabelName: prometheusMode,
		}),
		operator.WithSelectorLabels(spec.Selector),
		operator.WithLabels(config.Labels),
		operator.WithManagingOwner(p),
		operator.WithoutKubectlAnnotations(),
	)

	if len(cpf.ImagePullSecrets) > 0 {
		daemonSet.Spec.Template.Spec.ImagePullSecrets = cpf.ImagePullSecrets
	}

	return daemonSet, nil
}

func makeDaemonSetSpec(
	p *monitoringv1alpha1.PrometheusAgent,
	c prompkg.Config,
	cg *prompkg.ConfigGenerator,
	tlsSecrets *operator.ShardedSecret,
) (*appsv1.DaemonSetSpec, error) {
	cpf := p.GetCommonPrometheusFields()

	pImagePath, err := operator.BuildImagePathForAgent(
		ptr.Deref(cpf.Image, ""),
		c.PrometheusDefaultBaseImage,
		"v"+cg.Version().String(),
	)
	if err != nil {
		return nil, err
	}

	promArgs := buildAgentArgs(cg, cpf.WALCompression)

	volumes, promVolumeMounts, err := prompkg.BuildCommonVolumes(p, tlsSecrets, false)
	if err != nil {
		return nil, err
	}

	// The agent needs writable WAL storage even when the runtime creates the
	// image's /prometheus directory on the read-only root filesystem.
	if !slices.ContainsFunc(cpf.VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.MountPath == prompkg.StorageDir
	}) {
		name := prompkg.VolumeName(p)
		volumes = append(volumes, corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})
		promVolumeMounts = append(promVolumeMounts, corev1.VolumeMount{
			Name:      name,
			MountPath: prompkg.StorageDir,
		})
	}

	configReloaderVolumeMounts := prompkg.CreateConfigReloaderVolumeMounts()

	var configReloaderWebConfigFile string

	confArg, configVol, configMount, err := prompkg.BuildWebconfig(cpf, p)
	if err != nil {
		return nil, err
	}

	promArgs = append(promArgs, confArg)
	volumes = append(volumes, configVol...)
	promVolumeMounts = append(promVolumeMounts, configMount...)

	configReloaderWebConfigFile = confArg.Value
	configReloaderVolumeMounts = append(configReloaderVolumeMounts, configMount...)

	startupProbe, readinessProbe, livenessProbe := cg.BuildProbes()

	podAnnotations, podLabels := cg.BuildPodMetadata()
	// In cases where an existing selector label is modified, or a new one is added, new daemonset cannot match existing pods.
	// We should try to avoid removing such immutable fields whenever possible since doing
	// so forces us to enter the 'recreate cycle' and can potentially lead to downtime.
	// The requirement to make a change here should be carefully evaluated.
	podSelectorLabels := makeSelectorLabels(p.GetObjectMeta().GetName())

	maps.Copy(podLabels, podSelectorLabels)

	finalSelectorLabels := c.Labels.Merge(podSelectorLabels)
	finalLabels := c.Labels.Merge(podLabels)

	var additionalContainers, operatorInitContainers []corev1.Container

	var watchedDirectories []string

	if cg.WithMinimumVersion(prompkg.GoogleIAMMinVersion).IsCompatible() {
		googleIAMVolumes, googleIAMMounts, err := prompkg.BuildGoogleIAMVolumes(cpf.RemoteWrite, prompkg.GoogleIAMDir)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, googleIAMVolumes...)
		promVolumeMounts = append(promVolumeMounts, googleIAMMounts...)
		configReloaderVolumeMounts = append(configReloaderVolumeMounts, googleIAMMounts...)
		for _, m := range googleIAMMounts {
			watchedDirectories = append(watchedDirectories, m.MountPath)
		}
	}

	operatorInitContainers = append(operatorInitContainers,
		prompkg.BuildConfigReloader(
			p,
			c,
			true,
			configReloaderVolumeMounts,
			watchedDirectories,
			operator.WithDaemonSetMode(),
		),
	)

	initContainers, err := k8s.MergePatchContainers(operatorInitContainers, cpf.InitContainers)
	if err != nil {
		return nil, fmt.Errorf("failed to merge init containers spec: %w", err)
	}

	containerArgs, err := operator.BuildArgs(promArgs, cpf.AdditionalArgs)
	if err != nil {
		return nil, err
	}

	operatorContainers := append([]corev1.Container{
		{
			Name:                     "prometheus",
			Image:                    pImagePath,
			ImagePullPolicy:          cpf.ImagePullPolicy,
			Ports:                    prompkg.MakeContainerPorts(cpf),
			Args:                     containerArgs,
			VolumeMounts:             promVolumeMounts,
			StartupProbe:             startupProbe,
			LivenessProbe:            livenessProbe,
			ReadinessProbe:           readinessProbe,
			Resources:                cpf.Resources,
			TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
			SecurityContext: &corev1.SecurityContext{
				ReadOnlyRootFilesystem:   new(true),
				AllowPrivilegeEscalation: new(false),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{"ALL"},
				},
			},
		},
		prompkg.BuildConfigReloader(
			p,
			c,
			false,
			configReloaderVolumeMounts,
			watchedDirectories,
			operator.WebConfigFile(configReloaderWebConfigFile),
			operator.WithDaemonSetMode(),
		),
	}, additionalContainers...)

	containers, err := k8s.MergePatchContainers(operatorContainers, cpf.Containers)
	if err != nil {
		return nil, fmt.Errorf("failed to merge containers spec: %w", err)
	}

	spec := appsv1.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: finalSelectorLabels,
		},
		MinReadySeconds: ptr.Deref(cpf.MinReadySeconds, 0),
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      finalLabels,
				Annotations: podAnnotations,
			},
			Spec: corev1.PodSpec{
				ShareProcessNamespace:         prompkg.ShareProcessNamespace(p),
				Containers:                    containers,
				InitContainers:                initContainers,
				SecurityContext:               cpf.SecurityContext,
				ServiceAccountName:            cpf.ServiceAccountName,
				AutomountServiceAccountToken:  new(ptr.Deref(cpf.AutomountServiceAccountToken, true)),
				NodeSelector:                  cpf.NodeSelector,
				SchedulerName:                 cpf.SchedulerName,
				PriorityClassName:             cpf.PriorityClassName,
				TerminationGracePeriodSeconds: new(ptr.Deref(cpf.TerminationGracePeriodSeconds, prompkg.DefaultTerminationGracePeriodSeconds)),
				Volumes:                       volumes,
				Tolerations:                   cpf.Tolerations,
				Affinity:                      cpf.Affinity,
				TopologySpreadConstraints:     prompkg.MakeK8sTopologySpreadConstraint(finalSelectorLabels, cpf.TopologySpreadConstraints),
				HostAliases:                   operator.MakeHostAliases(cpf.HostAliases),
				HostNetwork:                   cpf.HostNetwork,
				EnableServiceLinks:            cpf.EnableServiceLinks,
				HostUsers:                     cpf.HostUsers,
			},
		},
	}

	if cpf.HostNetwork {
		spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	}
	k8s.UpdateDNSPolicy(&spec.Template.Spec, cpf.DNSPolicy)
	k8s.UpdateDNSConfig(&spec.Template.Spec, cpf.DNSConfig)

	return &spec, nil
}
