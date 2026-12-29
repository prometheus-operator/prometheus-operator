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
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
	prompkg "github.com/prometheus-operator/prometheus-operator/pkg/prometheus"
)

func TestListenTLSForDaemonSet(t *testing.T) {
	dset, err := makeDaemonSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
		Spec: makeSpecForTestListenTLS(),
	})
	require.NoError(t, err)

	actualStartupProbe := dset.Spec.Template.Spec.Containers[0].StartupProbe
	expectedStartupProbe := prompkg.MakeExpectedStartupProbe()
	require.Equal(t, expectedStartupProbe, actualStartupProbe)

	actualLivenessProbe := dset.Spec.Template.Spec.Containers[0].LivenessProbe
	expectedLivenessProbe := prompkg.MakeExpectedLivenessProbe()
	require.Equal(t, expectedLivenessProbe, actualLivenessProbe)

	actualReadinessProbe := dset.Spec.Template.Spec.Containers[0].ReadinessProbe
	expectedReadinessProbe := prompkg.MakeExpectedReadinessProbe()
	require.Equal(t, expectedReadinessProbe, actualReadinessProbe)

	testCorrectArgs(t, dset.Spec.Template.Spec.Containers[1].Args, dset.Spec.Template.Spec.Containers)
}

func TestPrometheusAgentCommandLineFlagForDaemonSet(t *testing.T) {
	tests := []struct {
		version       string
		expectedArg   string
		shouldContain bool
	}{
		{"v3.0.0", "--agent", true},
		{"v3.0.0-beta.0", "--agent", true},
		{"v2.53.0", "--agent", false},
	}

	for _, test := range tests {
		sset, err := makeStatefulSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
			Spec: monitoringv1alpha1.PrometheusAgentSpec{
				CommonPrometheusFields: monitoringv1.CommonPrometheusFields{
					Version: test.version,
				},
			},
		})
		require.NoError(t, err)

		promArgs := sset.Spec.Template.Spec.Containers[0].Args
		require.Equal(t, test.shouldContain, slices.Contains(promArgs, test.expectedArg))
	}
}

func TestStartupProbeTimeoutSecondsForDaemonSet(t *testing.T) {
	testcases := createTestCasesForTestStartupProbeTimeoutSeconds()

	for _, test := range testcases {
		dset, err := makeDaemonSetFromPrometheus(
			makePrometheusAgentForTestStartupProbeTimeoutSeconds(test.maximumStartupDurationSeconds))

		require.NoError(t, err)
		require.NotNil(t, dset.Spec.Template.Spec.Containers[0].StartupProbe)
		require.Equal(t, test.expectedStartupPeriodSeconds, dset.Spec.Template.Spec.Containers[0].StartupProbe.PeriodSeconds)
		require.Equal(t, test.expectedStartupFailureThreshold, dset.Spec.Template.Spec.Containers[0].StartupProbe.FailureThreshold)
	}
}

func makeDaemonSetFromPrometheus(p monitoringv1alpha1.PrometheusAgent) (*appsv1.DaemonSet, error) {
	logger := prompkg.NewLogger()
	cg, err := prompkg.NewConfigGenerator(logger, &p)
	if err != nil {
		return nil, err
	}

	return makeDaemonSet(
		&p,
		defaultTestConfig,
		cg,
		&operator.ShardedSecret{})
}

func TestPodTopologySpreadConstraintWithAdditionalLabelsForDaemonSet(t *testing.T) {
	testcases := createTestCasesForTestPodTopologySpreadConstraintWithAdditionalLabels()

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			dms, err := makeDaemonSetFromPrometheus(makePrometheusAgentForTestPodTopologySpreadConstraintWithAdditionalLabels(tc.spec))

			require.NoError(t, err)

			assert.NotEmpty(t, dms.Spec.Template.Spec.TopologySpreadConstraints)
			assert.Equal(t, tc.tsc, dms.Spec.Template.Spec.TopologySpreadConstraints[0])
		})
	}
}

func TestAutomountServiceAccountTokenForDaemonSet(t *testing.T) {
	testcases := createTestCasesForTestAutomountServiceAccountToken()

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			dset, err := makeDaemonSetFromPrometheus(makePrometheusAgentForTestAutomountServiceAccountToken(tc.automountServiceAccountToken))
			require.NoError(t, err)
			require.NotNil(t, dset.Spec.Template.Spec.AutomountServiceAccountToken)
			require.Equal(t, tc.expectedValue, *dset.Spec.Template.Spec.AutomountServiceAccountToken)
		})
	}
}

func TestSchedulerNameForDaemonSet(t *testing.T) {
	schedulerName := "my-scheduler"

	dset, err := makeDaemonSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
		Spec: monitoringv1alpha1.PrometheusAgentSpec{
			CommonPrometheusFields: monitoringv1.CommonPrometheusFields{
				SchedulerName: schedulerName,
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, schedulerName, dset.Spec.Template.Spec.SchedulerName)
}

func TestDaemonSetLabelingAndAnnotations(t *testing.T) {
	labels := map[string]string{
		"testlabel": "testlabelvalue",
	}
	annotations := map[string]string{
		"testannotation": "testannotationvalue",
		"kubectl.kubernetes.io/last-applied-configuration": "something",
		"kubectl.kubernetes.io/something":                  "something",
	}
	// kubectl annotations must not be on the daemonset so kubectl does
	// not manage the generated object
	expectedDaemonSetAnnotations := map[string]string{
		"testannotation": "testannotationvalue",
	}

	expectedDaemonSetLabels := map[string]string{
		"testlabel":                    "testlabelvalue",
		"operator.prometheus.io/name":  "test",
		"operator.prometheus.io/mode":  "agent",
		"managed-by":                   "prometheus-operator",
		"app.kubernetes.io/instance":   "test",
		"app.kubernetes.io/managed-by": "prometheus-operator",
		"app.kubernetes.io/name":       "prometheus-agent",
	}

	expectedPodLabels := map[string]string{
		"app.kubernetes.io/name":       "prometheus-agent",
		"app.kubernetes.io/version":    strings.TrimPrefix(operator.DefaultPrometheusVersion, "v"),
		"app.kubernetes.io/managed-by": "prometheus-operator",
		"app.kubernetes.io/instance":   "test",
		"operator.prometheus.io/name":  "test",
	}

	dset, err := makeDaemonSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "test",
			Namespace:   "ns",
			Labels:      labels,
			Annotations: annotations,
		},
	})
	require.NoError(t, err)
	require.Equal(t, expectedDaemonSetLabels, dset.Labels)
	require.Equal(t, expectedDaemonSetAnnotations, dset.Annotations)
	require.Equal(t, expectedPodLabels, dset.Spec.Template.ObjectMeta.Labels)
}

func TestDaemonSetenableServiceLinks(t *testing.T) {
	tests := []struct {
		enableServiceLinks         *bool
		expectedEnableServiceLinks *bool
	}{
		{enableServiceLinks: new(false), expectedEnableServiceLinks: new(false)},
		{enableServiceLinks: new(true), expectedEnableServiceLinks: new(true)},
		{enableServiceLinks: nil, expectedEnableServiceLinks: nil},
	}

	for _, test := range tests {
		sset, err := makeDaemonSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
			Spec: monitoringv1alpha1.PrometheusAgentSpec{
				CommonPrometheusFields: monitoringv1.CommonPrometheusFields{
					EnableServiceLinks: test.enableServiceLinks,
				},
			},
		})
		require.NoError(t, err)

		if test.expectedEnableServiceLinks != nil {
			require.NotNil(t, sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to be non-nil")
			require.Equal(t, *test.expectedEnableServiceLinks, *sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to match")
		} else {
			require.Nil(t, sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to be nil")
		}
	}
}

func TestHostUsersForDaemonSet(t *testing.T) {
	for _, tc := range []struct {
		hostUsers *bool
	}{
		{
			hostUsers: new(true),
		},
		{
			hostUsers: new(false),
		},
	} {
		t.Run("", func(t *testing.T) {
			dset, err := makeDaemonSetFromPrometheus(
				monitoringv1alpha1.PrometheusAgent{
					Spec: monitoringv1alpha1.PrometheusAgentSpec{
						CommonPrometheusFields: monitoringv1.CommonPrometheusFields{
							HostUsers: tc.hostUsers,
						},
					}},
			)
			require.NoError(t, err)
			require.Equal(t, tc.hostUsers, dset.Spec.Template.Spec.HostUsers)
		})
	}
}

func TestGoogleIAMCredentialsVolumesForDaemonSet(t *testing.T) {
	remoteWrite := []monitoringv1.RemoteWriteSpec{
		{
			URL: "http://example.com",
			GoogleIAM: &monitoringv1.GoogleIAM{
				Credentials: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "gcp-sa"},
					Key:                  "key.json",
				},
			},
		},
	}

	for _, tc := range []struct {
		name        string
		version     string
		expectMount bool
	}{
		{
			name:        "v2.55.0 mounts credentials secret and watches directory",
			version:     "v2.55.0",
			expectMount: true,
		},
		{
			name:        "v2.54.0 omits credentials secret mount",
			version:     "v2.54.0",
			expectMount: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dset, err := makeDaemonSetFromPrometheus(monitoringv1alpha1.PrometheusAgent{
				Spec: monitoringv1alpha1.PrometheusAgentSpec{
					CommonPrometheusFields: monitoringv1.CommonPrometheusFields{
						Version:     tc.version,
						RemoteWrite: remoteWrite,
					},
				},
			})
			require.NoError(t, err)

			expectedMountPath := "/etc/prometheus/google-iam/gcp-sa"
			var foundVol *corev1.Volume
			for i := range dset.Spec.Template.Spec.Volumes {
				v := &dset.Spec.Template.Spec.Volumes[i]
				if v.Secret != nil && v.Secret.SecretName == "gcp-sa" {
					foundVol = v
					break
				}
			}

			if !tc.expectMount {
				require.Nil(t, foundVol)
				return
			}

			require.NotNil(t, foundVol)
			require.Equal(t, []corev1.KeyToPath{{Key: "key.json", Path: "key.json"}}, foundVol.Secret.Items)

			expectedMount := corev1.VolumeMount{
				Name:      foundVol.Name,
				ReadOnly:  true,
				MountPath: expectedMountPath,
			}
			require.Contains(t, dset.Spec.Template.Spec.Containers[0].VolumeMounts, expectedMount)
			require.Contains(t, dset.Spec.Template.Spec.Containers[1].VolumeMounts, expectedMount)
			require.Contains(t, dset.Spec.Template.Spec.Containers[1].Args, "--watched-dir="+expectedMountPath)
		})
	}
}

func TestDaemonSetStorageVolumeMount(t *testing.T) {
	agent := monitoringv1alpha1.PrometheusAgent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent"},
	}
	dset, err := makeDaemonSetFromPrometheus(agent)
	require.NoError(t, err)

	pod := dset.Spec.Template.Spec
	name := prompkg.VolumeName(&agent)
	require.Contains(t, pod.Volumes, corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	})
	require.Contains(t, pod.Containers[0].VolumeMounts, corev1.VolumeMount{
		Name:      name,
		MountPath: prompkg.StorageDir,
	})
}

func TestDaemonSetExistingStorageMount(t *testing.T) {
	mount := corev1.VolumeMount{Name: operator.ConfigOutVolume().Name, MountPath: prompkg.StorageDir}
	agent := monitoringv1alpha1.PrometheusAgent{}
	agent.Spec.VolumeMounts = []corev1.VolumeMount{mount}

	dset, err := makeDaemonSetFromPrometheus(agent)
	require.NoError(t, err)

	var storageMounts []corev1.VolumeMount
	for _, m := range dset.Spec.Template.Spec.Containers[0].VolumeMounts {
		if m.MountPath == prompkg.StorageDir {
			storageMounts = append(storageMounts, m)
		}
	}
	require.Equal(t, []corev1.VolumeMount{mount}, storageMounts)
}
