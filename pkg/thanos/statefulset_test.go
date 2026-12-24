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
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
)

const (
	containerName = "thanos-ruler"
)

var (
	defaultTestConfig = Config{
		ReloaderConfig:         operator.DefaultReloaderTestConfig.ReloaderConfig,
		ThanosDefaultBaseImage: operator.DefaultThanosBaseImage,
	}
	emptyQueryEndpoints = []string{""}
)

func TestStatefulSetLabelsAndAnnotations(t *testing.T) {
	expectedStsLabels := map[string]string{
		// operator managed labels.
		"managed-by":                   "prometheus-operator",
		"thanos-ruler":                 "test",
		"app.kubernetes.io/instance":   "test",
		"app.kubernetes.io/managed-by": "prometheus-operator",
		"app.kubernetes.io/name":       "thanos-ruler",
		// user-defined labels.
		"thanosrulerlabel": "testlabelvalue",
		"operatorlabel":    "operator-value",
		"podlabel":         "test-label",
	}
	expectedSelectorLabels := map[string]string{
		// operator managed labels.
		"thanos-ruler":                 "test",
		"app.kubernetes.io/instance":   "test",
		"app.kubernetes.io/managed-by": "prometheus-operator",
		"app.kubernetes.io/name":       "thanos-ruler",
		// user-defined labels.
		"operatorlabel": "operator-value",
		"podlabel":      "test-label",
	}
	expectedPodLabels := map[string]string{
		// operator managed labels.
		"thanos-ruler":                 "test",
		"app.kubernetes.io/instance":   "test",
		"app.kubernetes.io/managed-by": "prometheus-operator",
		"app.kubernetes.io/name":       "thanos-ruler",
		"app.kubernetes.io/version":    strings.TrimPrefix(operator.DefaultThanosVersion, "v"),
		// user-defined labels.
		"operatorlabel": "operator-value",
		"podlabel":      "test-label",
	}

	// kubectl annotations from the ThanosRuler resource must not propagated to
	// the statefulset and pods so kubectl does not manage the generated
	// object.
	expectedStsAnnotations := map[string]string{
		"operatorannotation":    "operator-value",
		"thanosrulerannotation": "testannotationvalue",
	}
	expectedPodAnnotations := map[string]string{
		"kubectl.kubernetes.io/default-container": "thanos-ruler",
		"podannotation": "test-annotation",
	}

	testConfig := Config{
		ReloaderConfig:         operator.DefaultReloaderTestConfig.ReloaderConfig,
		ThanosDefaultBaseImage: operator.DefaultThanosBaseImage,
		Labels: map[string]string{
			"operatorlabel": "operator-value",
		},
		Annotations: map[string]string{
			"operatorannotation": "operator-value",
		},
	}
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test",
			Namespace: "ns",
			Labels: map[string]string{
				"thanosrulerlabel": "testlabelvalue",
			},
			Annotations: map[string]string{
				"thanosrulerannotation":                            "testannotationvalue",
				"kubectl.kubernetes.io/last-applied-configuration": "something",
				"kubectl.kubernetes.io/something":                  "something",
			},
		},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			PodMetadata: &monitoringv1.EmbeddedObjectMetadata{
				Labels: map[string]string{
					"podlabel": "test-label",
				},
				Annotations: map[string]string{
					"podannotation": "test-annotation",
				},
			},
		},
	}, testConfig, nil, "abc", &operator.ShardedSecret{})

	require.NoError(t, err)

	require.Equal(t, expectedStsLabels, sset.Labels)
	require.Equal(t, expectedSelectorLabels, sset.Spec.Selector.MatchLabels)
	require.Equal(t, expectedPodLabels, sset.Spec.Template.ObjectMeta.Labels)

	require.Equal(t, expectedStsAnnotations, sset.Annotations)
	inputHash := sset.Spec.Template.Annotations[operator.InputHashAnnotationKey]
	require.NotEmpty(t, inputHash)
	expectedPodAnnotations[operator.InputHashAnnotationKey] = inputHash
	require.Equal(t, expectedPodAnnotations, sset.Spec.Template.ObjectMeta.Annotations)
}

func TestThanosDefaultBaseImageFlag(t *testing.T) {
	thanosBaseImageConfig := Config{
		ReloaderConfig:         defaultTestConfig.ReloaderConfig,
		ThanosDefaultBaseImage: "nondefaultuseflag/quay.io/thanos/thanos",
	}

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{QueryEndpoints: emptyQueryEndpoints},
	}, thanosBaseImageConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	image := sset.Spec.Template.Spec.Containers[0].Image
	expected := "nondefaultuseflag/quay.io/thanos/thanos" + ":" + operator.DefaultThanosVersion
	require.Equal(t, expected, image)
}

func TestStatefulSetVolumes(t *testing.T) {
	expected := &appsv1.StatefulSet{
		Spec: appsv1.StatefulSetSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							VolumeMounts: []corev1.VolumeMount{
								{
									Name:      "remote-write-config",
									ReadOnly:  true,
									MountPath: "/etc/thanos/config/remote-write-config",
								},
								{
									Name:      "tls-assets",
									ReadOnly:  true,
									MountPath: "/etc/thanos/certs",
								},
								{
									Name:      "web-config",
									ReadOnly:  true,
									MountPath: "/etc/thanos/web_config/web-config.yaml",
									SubPath:   "web-config.yaml",
								},
								{
									Name:      "thanos-ruler-foo-data",
									MountPath: "/thanos/data",
								},
								{
									Name:      "rules-configmap-one",
									MountPath: "/etc/thanos/rules/rules-configmap-one",
									ReadOnly:  true,
								},
								{
									Name:      "additional-volume",
									MountPath: "/thanos/additional-volume",
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "remote-write-config",
							VolumeSource: corev1.VolumeSource{
								Secret: &corev1.SecretVolumeSource{
									SecretName: "thanos-ruler-foo-config",
									Items: []corev1.KeyToPath{
										{
											Key:  "remote-write.yaml",
											Path: "remote-write.yaml",
										},
									},
								},
							},
						},
						{
							Name: "tls-assets",
							VolumeSource: corev1.VolumeSource{
								Projected: &corev1.ProjectedVolumeSource{
									Sources: []corev1.VolumeProjection{},
								},
							},
						},
						{
							Name: "web-config",
							VolumeSource: corev1.VolumeSource{
								Secret: &corev1.SecretVolumeSource{
									SecretName: "thanos-ruler-foo-web-config",
								},
							},
						},
						{
							Name: "rules-configmap-one",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "rules-configmap-one",
									},
									Optional: new(true),
								},
							},
						},
						{
							Name: "thanos-ruler-foo-data",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
						{
							Name: "additional-volume",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
					},
				},
			},
		},
	}

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{
			Name: "foo",
		},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Volumes: []corev1.Volume{
				{
					Name: "additional-volume",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{
							Medium: "",
						},
					},
				},
			},
			VolumeMounts: []corev1.VolumeMount{
				{
					Name:      "additional-volume",
					ReadOnly:  false,
					MountPath: "/thanos/additional-volume",
					SubPath:   "",
				},
			},
		},
	}, defaultTestConfig, []string{"rules-configmap-one"}, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, expected.Spec.Template.Spec.Volumes, sset.Spec.Template.Spec.Volumes)
	require.Equal(t, expected.Spec.Template.Spec.Containers[0].VolumeMounts, sset.Spec.Template.Spec.Containers[0].VolumeMounts)
}

func TestTracing(t *testing.T) {
	const (
		secretName = "thanos-tracing-config-secret"
		secretKey  = "config.yaml"
		volumeName = "tracing-config"
		mountPath  = "/etc/thanos/config/tracing-config"
		fullPath   = "/etc/thanos/config/tracing-config/config.yaml"
	)

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			TracingConfig: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secretName,
				},
				Key: secretKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, containerName, sset.Spec.Template.Spec.Containers[0].Name)
	{
		var containsVolume bool
		for _, volume := range sset.Spec.Template.Spec.Volumes {
			if volume.Name == volumeName {
				if volume.Secret.SecretName == secretName && volume.Secret.Items[0].Key == secretKey && volume.Secret.Items[0].Path == secretKey {
					containsVolume = true
					break
				}
			}
		}
		require.True(t, containsVolume)
	}
	{
		var containsVolumeMount bool
		for _, volumeMount := range sset.Spec.Template.Spec.Containers[0].VolumeMounts {
			if volumeMount.Name == volumeName && volumeMount.MountPath == mountPath {
				containsVolumeMount = true
			}
		}
		require.True(t, containsVolumeMount)
	}
	{
		const expectedArg = "--tracing.config-file=" + fullPath
		var containsArg bool
		if slices.Contains(sset.Spec.Template.Spec.Containers[0].Args, expectedArg) {
			containsArg = true
		}
		require.True(t, containsArg)
	}
}

func TestTracingFile(t *testing.T) {
	testPath := "/vault/secret/config.yaml"
	testKey := "thanos-tracing-config-secret"

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints:    emptyQueryEndpoints,
			TracingConfigFile: testPath,
			TracingConfig: &corev1.SecretKeySelector{
				Key: testKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	{
		var containsArgConfigFile, containsArgConfig bool
		expectedArgConfigFile := "--tracing.config-file=" + testPath
		expectedArgConfig := "--tracing.config=$(TRACING_CONFIG)"
		for _, container := range sset.Spec.Template.Spec.Containers {
			if container.Name == "thanos-ruler" {
				for _, arg := range container.Args {
					if arg == expectedArgConfigFile {
						containsArgConfigFile = true
					}
					if arg == expectedArgConfig {
						containsArgConfig = true
					}
				}
			}
		}
		require.True(t, containsArgConfigFile)
		require.False(t, containsArgConfig)
	}
}

func TestObjectStorage(t *testing.T) {
	const (
		secretName = "thanos-objstore-config-secret"
		secretKey  = "config.yaml"
		volumeName = "objstorage-config"
		mountPath  = "/etc/thanos/config/objstorage-config"
		fullPath   = "/etc/thanos/config/objstorage-config/config.yaml"
	)

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			ObjectStorageConfig: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secretName,
				},
				Key: secretKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, containerName, sset.Spec.Template.Spec.Containers[0].Name)
	{
		var containsVolume bool
		for _, volume := range sset.Spec.Template.Spec.Volumes {
			if volume.Name == volumeName {
				if volume.Secret.SecretName == secretName && volume.Secret.Items[0].Key == secretKey && volume.Secret.Items[0].Path == secretKey {
					containsVolume = true
					break
				}
			}
		}
		require.True(t, containsVolume)
	}
	{
		var containsVolumeMount bool
		for _, volumeMount := range sset.Spec.Template.Spec.Containers[0].VolumeMounts {
			if volumeMount.Name == volumeName && volumeMount.MountPath == mountPath {
				containsVolumeMount = true
			}
		}
		require.True(t, containsVolumeMount)
	}
	{
		const expectedArg = "--objstore.config-file=" + fullPath
		var containsArg bool
		if slices.Contains(sset.Spec.Template.Spec.Containers[0].Args, expectedArg) {
			containsArg = true
		}
		require.True(t, containsArg)
	}
}

func TestObjectStorageFile(t *testing.T) {
	testPath := "/vault/secret/config.yaml"
	testKey := "thanos-objstore-config-secret"

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints:          emptyQueryEndpoints,
			ObjectStorageConfigFile: &testPath,
			ObjectStorageConfig: &corev1.SecretKeySelector{
				Key: testKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	{
		var containsArgConfigFile, containsArgConfig bool
		expectedArgConfigFile := "--objstore.config-file=" + testPath
		expectedArgConfig := "--objstore.config=$(OBJSTORE_CONFIG)"
		for _, container := range sset.Spec.Template.Spec.Containers {
			if container.Name == "thanos-ruler" {
				for _, arg := range container.Args {
					if arg == expectedArgConfigFile {
						containsArgConfigFile = true
					}
					if arg == expectedArgConfig {
						containsArgConfig = true
					}
				}
			}
		}
		require.True(t, containsArgConfigFile)
		require.False(t, containsArgConfig)
	}
}

func TestAlertRelabel(t *testing.T) {
	const (
		secretName = "thanos-alertrelabel-config-secret"
		secretKey  = "config.yaml"
		volumeName = "alertrelabel-config"
		mountPath  = "/etc/thanos/config/alertrelabel-config"
		fullPath   = "/etc/thanos/config/alertrelabel-config/config.yaml"
	)

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			AlertRelabelConfigs: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: secretName,
				},
				Key: secretKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, containerName, sset.Spec.Template.Spec.Containers[0].Name)
	{
		var containsVolume bool
		for _, volume := range sset.Spec.Template.Spec.Volumes {
			if volume.Name == volumeName {
				if volume.Secret.SecretName == secretName && volume.Secret.Items[0].Key == secretKey && volume.Secret.Items[0].Path == secretKey {
					containsVolume = true
					break
				}
			}
		}
		require.True(t, containsVolume)
	}
	{
		var containsVolumeMount bool
		for _, volumeMount := range sset.Spec.Template.Spec.Containers[0].VolumeMounts {
			if volumeMount.Name == volumeName && volumeMount.MountPath == mountPath {
				containsVolumeMount = true
			}
		}
		require.True(t, containsVolumeMount)
	}
	{
		const expectedArg = "--alert.relabel-config-file=" + fullPath
		var containsArg bool
		if slices.Contains(sset.Spec.Template.Spec.Containers[0].Args, expectedArg) {
			containsArg = true
		}
		require.True(t, containsArg)
	}
}

func TestAlertRelabelFile(t *testing.T) {
	testPath := "/vault/secret/config.yaml"
	testKey := "thanos-alertrelabel-config-secret"

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints:         emptyQueryEndpoints,
			AlertRelabelConfigFile: &testPath,
			AlertRelabelConfigs: &corev1.SecretKeySelector{
				Key: testKey,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	{
		var containsArgConfigFile, containsArgConfigs bool
		expectedArgConfigFile := "--alert.relabel-config-file=" + testPath
		expectedArgConfigs := "--alert.relabel-config=$(ALERT_RELABEL_CONFIG)"
		for _, container := range sset.Spec.Template.Spec.Containers {
			if container.Name == "thanos-ruler" {
				for _, arg := range container.Args {
					if arg == expectedArgConfigFile {
						containsArgConfigFile = true
					}
					if arg == expectedArgConfigs {
						containsArgConfigs = true
					}
				}
			}
		}
		require.True(t, containsArgConfigFile)
		require.False(t, containsArgConfigs)
	}
}

func TestLabelsAndAlertDropLabels(t *testing.T) {
	labelPrefix := "--label="
	alertDropLabelPrefix := "--alert.label-drop="

	tests := []struct {
		Name                    string
		Labels                  map[string]string
		AlertDropLabels         []string
		ExpectedLabels          []string
		ExpectedAlertDropLabels []string
	}{
		{
			Name:                    "thanos_ruler_replica-is-set",
			Labels:                  nil,
			AlertDropLabels:         nil,
			ExpectedLabels:          []string{`thanos_ruler_replica="$(POD_NAME)"`},
			ExpectedAlertDropLabels: []string{"thanos_ruler_replica"},
		},
		{
			Name:                    "alert-drop-labels-are-set",
			Labels:                  nil,
			AlertDropLabels:         []string{"test"},
			ExpectedLabels:          []string{`thanos_ruler_replica="$(POD_NAME)"`},
			ExpectedAlertDropLabels: []string{"thanos_ruler_replica", "test"},
		},
		{
			Name: "labels-are-set",
			Labels: map[string]string{
				"test": "test",
			},
			AlertDropLabels:         nil,
			ExpectedLabels:          []string{`thanos_ruler_replica="$(POD_NAME)"`, `test="test"`},
			ExpectedAlertDropLabels: []string{"thanos_ruler_replica"},
		},
		{
			Name: "both-alert-drop-labels-and-labels-are-set",
			Labels: map[string]string{
				"test": "test",
			},
			AlertDropLabels:         []string{"test"},
			ExpectedLabels:          []string{`thanos_ruler_replica="$(POD_NAME)"`, `test="test"`},
			ExpectedAlertDropLabels: []string{"thanos_ruler_replica", "test"},
		},
		{
			Name: "assert-labels-order-is-constant",
			Labels: map[string]string{
				"thanos_ruler_replica": "$(POD_NAME)",
				"test":                 "test",
				"test4":                "test4",
				"test1":                "test1",
				"test2":                "test2",
				"test3":                "test3",
				"foo":                  "bar",
				"bob":                  "alice",
			},
			AlertDropLabels:         []string{"test", "aaa", "foo", "bar", "foo1", "foo2", "foo3"},
			ExpectedLabels:          []string{`thanos_ruler_replica="$(POD_NAME)"`, `bob="alice"`, `foo="bar"`, `test="test"`, `test1="test1"`, `test2="test2"`, `test3="test3"`, `test4="test4"`, `thanos_ruler_replica="$(POD_NAME)"`},
			ExpectedAlertDropLabels: []string{"thanos_ruler_replica", "test", "aaa", "foo", "bar", "foo1", "foo2", "foo3"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.Name, func(t *testing.T) {
			actualLabels := []string{}
			actualDropLabels := []string{}
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				ObjectMeta: metav1.ObjectMeta{},
				Spec: monitoringv1.ThanosRulerSpec{
					QueryEndpoints:  emptyQueryEndpoints,
					Labels:          tc.Labels,
					AlertDropLabels: tc.AlertDropLabels,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
			require.NoError(t, err)

			ruler := sset.Spec.Template.Spec.Containers[0]
			require.Equal(t, "thanos-ruler", ruler.Name)

			for _, arg := range ruler.Args {
				if after, ok := strings.CutPrefix(arg, labelPrefix); ok {
					actualLabels = append(actualLabels, after)
				} else if after, ok := strings.CutPrefix(arg, alertDropLabelPrefix); ok {
					actualDropLabels = append(actualDropLabels, after)
				}
			}
			require.Equal(t, tc.ExpectedLabels, actualLabels)
			require.Equal(t, tc.ExpectedAlertDropLabels, actualDropLabels)
		})
	}
}

func TestAdditionalContainers(t *testing.T) {
	// The base to compare everything against
	baseSet, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{QueryEndpoints: emptyQueryEndpoints},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	// Add an extra container
	addSset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Containers: []corev1.Container{
				{
					Name: "extra-container",
				},
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Len(t, addSset.Spec.Template.Spec.Containers, len(baseSet.Spec.Template.Spec.Containers)+1)

	// Adding a new container with the same name results in a merge and just one container
	const existingContainerName = "thanos-ruler"
	const containerImage = "madeUpContainerImage"
	modSset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Containers: []corev1.Container{
				{
					Name:  existingContainerName,
					Image: containerImage,
				},
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, len(baseSet.Spec.Template.Spec.Containers), len(modSset.Spec.Template.Spec.Containers))

	// Check that adding a container with an existing name results in a single patched container.
	for _, c := range modSset.Spec.Template.Spec.Containers {
		require.False(t, c.Name == existingContainerName && c.Image != containerImage)
	}
}

func TestRetention(t *testing.T) {
	for _, tc := range []struct {
		specRetention     monitoringv1.Duration
		expectedRetention monitoringv1.Duration
	}{
		{"1d", "1d"},
	} {
		t.Run(string(tc.specRetention), func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Retention:      tc.specRetention,
					QueryEndpoints: emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args
			require.True(t, slices.Contains(trArgs, fmt.Sprintf("--tsdb.retention=%s", tc.expectedRetention)))
		})
	}
}

func TestThanosGrpcArguments(t *testing.T) {
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			Version:        new("0.37.0"),
			QueryEndpoints: emptyQueryEndpoints,
			GRPCServerTLSConfig: &monitoringv1.GRPCServerTLSConfig{
				TLSConfig: monitoringv1.TLSConfig{
					SafeTLSConfig: monitoringv1.SafeTLSConfig{
						MinVersion: new(monitoringv1.TLSVersion13),
					},
					TLSFilesConfig: monitoringv1.TLSFilesConfig{
						CAFile:   "/tmp/ca",
						CertFile: "/tmp/cert",
						KeyFile:  "/tmp/key",
					},
				},
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

	require.NoError(t, err)

	trArgs := sset.Spec.Template.Spec.Containers[0].Args
	require.True(t, slices.Contains(trArgs, "--grpc-server-tls-cert=/tmp/cert"))
	require.True(t, slices.Contains(trArgs, "--grpc-server-tls-key=/tmp/key"))
	require.True(t, slices.Contains(trArgs, "--grpc-server-tls-client-ca=/tmp/ca"))
	require.True(t, slices.Contains(trArgs, "--grpc-server-tls-min-version=1.3"))
}

func TestGRPCServerTLSCipherSuites(t *testing.T) {
	ciphers := []string{"TLS_AES_128_GCM_SHA256", "TLS_AES_256_GCM_SHA384"}

	for _, tc := range []struct {
		scenario      string
		version       string
		cipherSuites  []string
		shouldHaveArg bool
	}{
		{
			scenario:      "version >= 0.42.0 with cipher suites",
			version:       "0.42.0",
			cipherSuites:  ciphers,
			shouldHaveArg: true,
		},
		{
			scenario:      "version < 0.42.0 with cipher suites",
			version:       "0.41.0",
			cipherSuites:  ciphers,
			shouldHaveArg: false,
		},
		{
			scenario:      "version >= 0.42.0 without cipher suites",
			version:       "0.42.0",
			cipherSuites:  nil,
			shouldHaveArg: false,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:        new(tc.version),
					QueryEndpoints: emptyQueryEndpoints,
					GRPCServerTLSConfig: &monitoringv1.GRPCServerTLSConfig{
						CipherSuites: tc.cipherSuites,
					},
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args
			expectedArgs := []string{
				"--grpc-server-tls-ciphers=TLS_AES_128_GCM_SHA256",
				"--grpc-server-tls-ciphers=TLS_AES_256_GCM_SHA384",
			}
			for _, expectedArg := range expectedArgs {
				require.Equal(t, tc.shouldHaveArg, slices.Contains(trArgs, expectedArg), "expected %q presence to be %v", expectedArg, tc.shouldHaveArg)
			}
		})
	}
}

func TestGRPCServerTLSCurves(t *testing.T) {
	curves := []string{"CurveP256", "X25519"}

	for _, tc := range []struct {
		scenario      string
		version       string
		curves        []string
		shouldHaveArg bool
	}{
		{
			scenario:      "version >= 0.42.0 with curve preferences",
			version:       "0.42.0",
			curves:        curves,
			shouldHaveArg: true,
		},
		{
			scenario:      "version < 0.42.0 with curve preferences",
			version:       "0.41.0",
			curves:        curves,
			shouldHaveArg: false,
		},
		{
			scenario:      "version >= 0.42.0 without curve preferences",
			version:       "0.42.0",
			curves:        nil,
			shouldHaveArg: false,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:        new(tc.version),
					QueryEndpoints: emptyQueryEndpoints,
					GRPCServerTLSConfig: &monitoringv1.GRPCServerTLSConfig{
						Curves: tc.curves,
					},
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args
			expectedArgs := []string{
				"--grpc-server-tls-curves=CurveP256",
				"--grpc-server-tls-curves=X25519",
			}
			for _, expectedArg := range expectedArgs {
				require.Equal(t, tc.shouldHaveArg, slices.Contains(trArgs, expectedArg), "expected %q presence to be %v", expectedArg, tc.shouldHaveArg)
			}
		})
	}
}

func TestPodTemplateConfig(t *testing.T) {
	nodeSelector := map[string]string{
		"foo": "bar",
	}
	affinity := corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{},
		PodAffinity: &corev1.PodAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{
				{
					PodAffinityTerm: corev1.PodAffinityTerm{
						Namespaces: []string{"foo"},
					},
					Weight: 100,
				},
			},
		},
		PodAntiAffinity: &corev1.PodAntiAffinity{},
	}

	tolerations := []corev1.Toleration{
		{
			Key: "key",
		},
	}
	userid := int64(1234)
	securityContext := corev1.PodSecurityContext{
		RunAsUser: &userid,
	}
	priorityClassName := "foo"
	serviceAccountName := "thanos-ruler-sa"
	hostAliases := []monitoringv1.HostAlias{
		{
			Hostnames: []string{"foo.com"},
			IP:        "1.1.1.1",
		},
	}
	imagePullSecrets := []corev1.LocalObjectReference{
		{
			Name: "registry-secret",
		},
	}
	imagePullPolicy := corev1.PullAlways

	additionalArgs := []monitoringv1.Argument{
		{Name: "additional.arg", Value: "additional-arg-value"},
	}

	schedulerName := "my-scheduler"
	hostUsers := true

	// thanos-ruler sset will only have a configReloader side car
	// if it has to mount a ConfigMap
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints:     emptyQueryEndpoints,
			NodeSelector:       nodeSelector,
			Affinity:           &affinity,
			Tolerations:        tolerations,
			SecurityContext:    &securityContext,
			PriorityClassName:  priorityClassName,
			ServiceAccountName: serviceAccountName,
			HostAliases:        hostAliases,
			ImagePullSecrets:   imagePullSecrets,
			ImagePullPolicy:    imagePullPolicy,
			AdditionalArgs:     additionalArgs,
			SchedulerName:      schedulerName,
			HostUsers:          new(true),
		},
	}, defaultTestConfig, []string{"my-configmap"}, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, nodeSelector, sset.Spec.Template.Spec.NodeSelector)
	require.Equal(t, affinity, *sset.Spec.Template.Spec.Affinity)
	require.Equal(t, tolerations, sset.Spec.Template.Spec.Tolerations)
	require.Equal(t, securityContext, *sset.Spec.Template.Spec.SecurityContext)
	require.Equal(t, priorityClassName, sset.Spec.Template.Spec.PriorityClassName)
	require.Equal(t, serviceAccountName, sset.Spec.Template.Spec.ServiceAccountName)
	require.Equal(t, schedulerName, sset.Spec.Template.Spec.SchedulerName)
	require.Equal(t, len(hostAliases), len(sset.Spec.Template.Spec.HostAliases))
	require.Equal(t, imagePullSecrets, sset.Spec.Template.Spec.ImagePullSecrets)
	require.Equal(t, hostUsers, *sset.Spec.Template.Spec.HostUsers)
	for _, initContainer := range sset.Spec.Template.Spec.InitContainers {
		require.Equal(t, imagePullPolicy, initContainer.ImagePullPolicy)
	}
	require.Len(t, sset.Spec.Template.Spec.Containers, 2)
	require.Equal(t, "config-reloader", sset.Spec.Template.Spec.Containers[1].Name)
	for _, container := range sset.Spec.Template.Spec.Containers {
		require.Equal(t, imagePullPolicy, container.ImagePullPolicy)
	}
	require.Contains(t, sset.Spec.Template.Spec.Containers[0].Args, "--additional.arg=additional-arg-value")
	require.Equal(t, "rule", sset.Spec.Template.Spec.Containers[0].Args[0])
}

func TestExternalQueryURL(t *testing.T) {
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			AlertQueryURL:  "https://example.com/",
			QueryEndpoints: emptyQueryEndpoints,
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, containerName, sset.Spec.Template.Spec.Containers[0].Name)

	const expectedArg = "--alert.query-url=https://example.com/"
	if slices.Contains(sset.Spec.Template.Spec.Containers[0].Args, expectedArg) {
		return
	}
	require.FailNow(t, "Thanos ruler is missing expected argument: %s", expectedArg)
}

func TestSidecarResources(t *testing.T) {
	operator.TestSidecarsResources(t, func(reloaderConfig operator.ContainerConfig) *appsv1.StatefulSet {
		testConfig := Config{
			ReloaderConfig:         reloaderConfig,
			ThanosDefaultBaseImage: operator.DefaultThanosBaseImage,
		}
		tr := &monitoringv1.ThanosRuler{
			Spec: monitoringv1.ThanosRulerSpec{
				QueryEndpoints: emptyQueryEndpoints,
			},
		}
		// thanos-ruler sset will only have a configReloader side car
		// if it has to mount a ConfigMap
		sset, err := makeStatefulSet(tr, testConfig, []string{"my-configmap"}, "", &operator.ShardedSecret{})
		require.NoError(t, err)
		return sset
	})
}

func TestLongRuleConfigMapVolumeName(t *testing.T) {
	long0 := "thanos-ruler-" + strings.Repeat("a", 50) + "-rulefiles-0"
	long1 := "thanos-ruler-" + strings.Repeat("a", 50) + "-rulefiles-1"
	dotted := "thanos-ruler-foo.bar-rulefiles-0"
	require.Greater(t, len(long0), validation.DNS1123LabelMaxLength)
	require.NotEmpty(t, validation.IsDNS1123Label(dotted))
	require.Empty(t, validation.IsDNS1123Subdomain(dotted))

	short := "my-configmap"
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "ruler"},
		Spec:       monitoringv1.ThanosRulerSpec{QueryEndpoints: emptyQueryEndpoints},
	}, defaultTestConfig, []string{long0, long1, dotted, short}, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	want := map[string]struct{}{long0: {}, long1: {}, dotted: {}, short: {}}
	names := map[string]string{}
	for _, vol := range sset.Spec.Template.Spec.Volumes {
		if vol.ConfigMap == nil {
			continue
		}
		configMapName := vol.ConfigMap.LocalObjectReference.Name
		if _, ok := want[configMapName]; !ok {
			continue
		}
		names[configMapName] = vol.Name
	}

	for _, tc := range []struct {
		name        string
		configMap   string
		passthrough bool
	}{
		{name: "long name", configMap: long0},
		{name: "second long name", configMap: long1},
		{name: "dotted name", configMap: dotted},
		{name: "short name", configMap: short, passthrough: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volumeName, ok := names[tc.configMap]
			require.Truef(t, ok, "volume for %s", tc.configMap)
			require.Empty(t, validation.IsDNS1123Label(volumeName))
			if tc.passthrough {
				require.Equal(t, tc.configMap, volumeName)
			} else {
				require.NotEqual(t, tc.configMap, volumeName)
			}
			if strings.Contains(tc.configMap, ".") {
				require.NotContains(t, volumeName, ".")
			}

			found := false
			check := func(mounts []corev1.VolumeMount) {
				for _, m := range mounts {
					if strings.HasSuffix(m.MountPath, "/"+tc.configMap) {
						found = true
						require.Equal(t, volumeName, m.Name)
					}
				}
			}
			for _, c := range sset.Spec.Template.Spec.Containers {
				check(c.VolumeMounts)
			}
			for _, c := range sset.Spec.Template.Spec.InitContainers {
				check(c.VolumeMounts)
			}
			require.Truef(t, found, "mount for %s", tc.configMap)
		})
	}

	require.Len(t, names, 4)
	require.NotEqual(t, names[long0], names[long1])
}

func TestStatefulSetMinReadySeconds(t *testing.T) {
	tr := monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			MinReadySeconds: nil,
			QueryEndpoints:  emptyQueryEndpoints,
		},
	}

	statefulSet, err := makeStatefulSetSpec(&tr, defaultTestConfig, nil, &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, int32(0), statefulSet.MinReadySeconds)

	// assert set correctly if not nil
	tr.Spec.MinReadySeconds = new(int32(5))
	statefulSet, err = makeStatefulSetSpec(&tr, defaultTestConfig, nil, &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, int32(5), statefulSet.MinReadySeconds)
}

func TestStatefulSetServiceName(t *testing.T) {
	tr := monitoringv1.ThanosRuler{
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
		},
	}

	// assert set correctly
	expect := governingServiceName
	spec, err := makeStatefulSetSpec(&tr, defaultTestConfig, nil, &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, expect, spec.ServiceName)
}

func TestStatefulSetPVC(t *testing.T) {
	labels := map[string]string{
		"testlabel": "testlabelvalue",
	}
	annotations := map[string]string{
		"testannotation": "testannotationvalue",
	}

	storageClass := "storageclass"

	pvc := monitoringv1.EmbeddedPersistentVolumeClaim{
		EmbeddedObjectMetadata: monitoringv1.EmbeddedObjectMetadata{
			Annotations: annotations,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &storageClass,
		},
	}

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Storage: &monitoringv1.StorageSpec{
				VolumeClaimTemplate: pvc,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

	require.NoError(t, err)
	ssetPvc := sset.Spec.VolumeClaimTemplates[0]
	require.Equal(t, *pvc.Spec.StorageClassName, *ssetPvc.Spec.StorageClassName)
}

func TestStatefulEmptyDir(t *testing.T) {
	labels := map[string]string{
		"testlabel": "testlabelvalue",
	}
	annotations := map[string]string{
		"testannotation": "testannotationvalue",
	}

	emptyDir := corev1.EmptyDirVolumeSource{
		Medium: corev1.StorageMediumMemory,
	}

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Storage: &monitoringv1.StorageSpec{
				EmptyDir: &emptyDir,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

	require.NoError(t, err)
	ssetVolumes := sset.Spec.Template.Spec.Volumes
	require.NotNil(t, ssetVolumes[len(ssetVolumes)-1].VolumeSource.EmptyDir)
	require.Equal(t, emptyDir.Medium, ssetVolumes[len(ssetVolumes)-1].VolumeSource.EmptyDir.Medium)
}

func TestStatefulSetEphemeral(t *testing.T) {
	labels := map[string]string{
		"testlabel": "testlabelvalue",
	}
	annotations := map[string]string{
		"testannotation": "testannotationvalue",
	}

	storageClass := "storageclass"

	ephemeral := corev1.EphemeralVolumeSource{
		VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: &storageClass,
			},
		},
	}

	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Storage: &monitoringv1.StorageSpec{
				Ephemeral: &ephemeral,
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

	require.NoError(t, err)
	ssetVolumes := sset.Spec.Template.Spec.Volumes
	require.NotNil(t, ssetVolumes[len(ssetVolumes)-1].VolumeSource.Ephemeral)
	require.Equal(t, ephemeral.VolumeClaimTemplate.Spec.StorageClassName, ssetVolumes[len(ssetVolumes)-1].VolumeSource.Ephemeral.VolumeClaimTemplate.Spec.StorageClassName)
}

func TestThanosVersion(t *testing.T) {
	thanosBaseImage := defaultTestConfig.ThanosDefaultBaseImage
	for _, tc := range []struct {
		version       string
		expectedImage string
		expectedError bool
	}{
		{"v0.29.0", thanosBaseImage + ":" + "v0.29.0", false},
		{"0.29.0", thanosBaseImage + ":" + "0.29.0", false},
		{"", thanosBaseImage + ":" + operator.DefaultThanosVersion, false},
		{"0.29.0-0123", "", true},
		{"0.29.0.DEV", "", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					QueryEndpoints: emptyQueryEndpoints,
					Version:        new(tc.version),
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			if tc.expectedError {
				require.Error(t, err)
			}

			if !tc.expectedError {
				image := sset.Spec.Template.Spec.Containers[0].Image
				require.Equal(t, tc.expectedImage, image)
			}
		})
	}
}

func TestStatefulSetDNSPolicyAndDNSConfig(t *testing.T) {
	sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			DNSPolicy:      new(monitoringv1.DNSClusterFirst),
			DNSConfig: &monitoringv1.PodDNSConfig{
				Nameservers: []string{"8.8.8.8"},
				Searches:    []string{"custom.search"},
				Options: []monitoringv1.PodDNSConfigOption{
					{
						Name:  "ndots",
						Value: new("5"),
					},
				},
			},
		},
	}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)

	require.Equal(t, corev1.DNSClusterFirst, sset.Spec.Template.Spec.DNSPolicy, "expected DNS policy to match")
	require.Equal(t, &corev1.PodDNSConfig{
		Nameservers: []string{"8.8.8.8"},
		Searches:    []string{"custom.search"},
		Options: []corev1.PodDNSConfigOption{
			{
				Name:  "ndots",
				Value: new("5"),
			},
		},
	}, sset.Spec.Template.Spec.DNSConfig, "expected DNS configuration to match")
}

func TestStatefulSetenableServiceLinks(t *testing.T) {
	tests := []struct {
		enableServiceLinks         *bool
		expectedEnableServiceLinks *bool
	}{
		{enableServiceLinks: new(false), expectedEnableServiceLinks: new(false)},
		{enableServiceLinks: new(true), expectedEnableServiceLinks: new(true)},
		{enableServiceLinks: nil, expectedEnableServiceLinks: nil},
	}

	for _, test := range tests {
		sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
			ObjectMeta: metav1.ObjectMeta{},
			Spec: monitoringv1.ThanosRulerSpec{
				QueryEndpoints:     emptyQueryEndpoints,
				EnableServiceLinks: test.enableServiceLinks,
			},
		}, defaultTestConfig, nil, "", &operator.ShardedSecret{})
		require.NoError(t, err)

		if test.expectedEnableServiceLinks != nil {
			require.NotNil(t, sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to be non-nil")
			require.Equal(t, *test.expectedEnableServiceLinks, *sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to match")
		} else {
			require.Nil(t, sset.Spec.Template.Spec.EnableServiceLinks, "expected enableServiceLinks to be nil")
		}
	}
}

func TestRuleQueryOffset(t *testing.T) {
	ruleQueryOffset := monitoringv1.Duration("5m")

	tt := []struct {
		scenario        string
		version         string
		ruleQueryOffset *monitoringv1.Duration
		shouldHaveArg   bool
	}{{
		scenario:        "version >= 0.38.0 with rule query offset",
		version:         "0.38.0",
		ruleQueryOffset: &ruleQueryOffset,
		shouldHaveArg:   true,
	}, {
		scenario:        "version < 0.38.0 with rule query offset",
		version:         "0.37.0",
		ruleQueryOffset: &ruleQueryOffset,
		shouldHaveArg:   false,
	}, {
		scenario:        "version >= 0.38.0 without rule query offset",
		version:         "0.38.0",
		ruleQueryOffset: nil,
		shouldHaveArg:   false,
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			version := ts.version

			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:         &version,
					RuleQueryOffset: ts.ruleQueryOffset,
					QueryEndpoints:  emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--rule-query-offset=") {
					found = true
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
		})
	}
}

func TestRuleConcurrentEval(t *testing.T) {
	ruleConcurrentEval := int32(5)

	tt := []struct {
		scenario           string
		version            string
		ruleConcurrentEval *int32
		shouldHaveArg      bool
	}{{
		scenario:           "version >= 0.37.0 with rule concurrent evaluation",
		version:            "0.37.0",
		ruleConcurrentEval: &ruleConcurrentEval,
		shouldHaveArg:      true,
	}, {
		scenario:           "version < 0.37.0 with rule concurrent evaluation",
		version:            "0.36.0",
		ruleConcurrentEval: &ruleConcurrentEval,
		shouldHaveArg:      false,
	}, {
		scenario:           "version >= 0.37.0 without rule concurrent evaluation",
		version:            "0.37.0",
		ruleConcurrentEval: nil,
		shouldHaveArg:      false,
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			version := ts.version

			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:            &version,
					RuleConcurrentEval: ts.ruleConcurrentEval,
					QueryEndpoints:     emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--rule-concurrent-evaluation=") {
					found = true
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
		})
	}
}

func TestRuleOutageTolerance(t *testing.T) {
	ruleOutageTolerance := monitoringv1.Duration("1h")

	tt := []struct {
		scenario            string
		version             string
		ruleOutageTolerance *monitoringv1.Duration
		shouldHaveArg       bool
	}{{
		scenario:            "version >= 0.30.0 with for outage tolerance",
		version:             "0.30.0",
		ruleOutageTolerance: &ruleOutageTolerance,
		shouldHaveArg:       true,
	}, {
		scenario:            "version < 0.30.0 with for outage tolerance",
		version:             "0.29.0",
		ruleOutageTolerance: &ruleOutageTolerance,
		shouldHaveArg:       false,
	}, {
		scenario:            "version > 0.30.0 without for outage tolerance",
		version:             "0.37.0",
		ruleOutageTolerance: nil,
		shouldHaveArg:       false,
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			version := ts.version

			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:             &version,
					RuleOutageTolerance: ts.ruleOutageTolerance,
					QueryEndpoints:      emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--for-outage-tolerance=") {
					found = true
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
		})
	}
}

func TestRuleGracePeriod(t *testing.T) {
	ruleGracePeriod := monitoringv1.Duration("10m")

	tt := []struct {
		scenario        string
		version         string
		ruleGracePeriod *monitoringv1.Duration
		shouldHaveArg   bool
	}{{
		scenario:        "version >= 0.30.0 with rule query offset",
		version:         "0.30.0",
		ruleGracePeriod: &ruleGracePeriod,
		shouldHaveArg:   true,
	}, {
		scenario:        "version < 0.30.0 with rule query offset",
		version:         "0.29.0",
		ruleGracePeriod: &ruleGracePeriod,
		shouldHaveArg:   false,
	}, {
		scenario:        "version >= 0.30.0 without rule query offset",
		version:         "0.30.0",
		ruleGracePeriod: nil,
		shouldHaveArg:   false,
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			version := ts.version

			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:         &version,
					RuleGracePeriod: ts.ruleGracePeriod,
					QueryEndpoints:  emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--for-grace-period=") {
					found = true
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
		})
	}
}

func TestRuleResendDelay(t *testing.T) {
	tt := []struct {
		scenario      string
		resendDelay   *monitoringv1.Duration
		shouldHaveArg bool
	}{{
		scenario:      "resend delay defined",
		resendDelay:   new(monitoringv1.Duration("1h")),
		shouldHaveArg: true,
	}, {
		scenario:      "resend-delay is nil",
		resendDelay:   nil,
		shouldHaveArg: false,
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					ResendDelay:    ts.resendDelay,
					QueryEndpoints: emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--resend-delay=") {
					found = true
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
		})
	}
}

func TestEnableFeatures(t *testing.T) {
	tt := []struct {
		scenario       string
		version        string
		enableFeatures []monitoringv1.EnableFeature
		shouldHaveArg  bool
		expectedValue  string
	}{{
		scenario:       "version >= 0.39.0 with single feature",
		version:        "0.39.0",
		enableFeatures: []monitoringv1.EnableFeature{"promql-experimental-functions"},
		shouldHaveArg:  true,
		expectedValue:  "promql-experimental-functions",
	}, {
		scenario:       "version < 0.39.0 with features",
		version:        "0.38.0",
		enableFeatures: []monitoringv1.EnableFeature{"promql-experimental-functions"},
		shouldHaveArg:  false,
		expectedValue:  "",
	}, {
		scenario:       "version >= 0.39.0 with empty features",
		version:        "0.39.0",
		enableFeatures: []monitoringv1.EnableFeature{},
		shouldHaveArg:  false,
		expectedValue:  "",
	}, {
		scenario:       "version >= 0.39.0 with nil features",
		version:        "0.39.0",
		enableFeatures: nil,
		shouldHaveArg:  false,
		expectedValue:  "",
	}}

	for _, ts := range tt {
		t.Run(ts.scenario, func(t *testing.T) {
			version := ts.version

			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:        &version,
					EnableFeatures: ts.enableFeatures,
					QueryEndpoints: emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)

			trArgs := sset.Spec.Template.Spec.Containers[0].Args

			found := false
			var actualValue string
			for _, flag := range trArgs {
				if strings.HasPrefix(flag, "--enable-feature=") {
					found = true
					actualValue = strings.TrimPrefix(flag, "--enable-feature=")
					break
				}
			}

			require.Equal(t, ts.shouldHaveArg, found)
			if ts.shouldHaveArg {
				require.Equal(t, ts.expectedValue, actualValue)
			}
		})
	}
}

func TestStatefulSetPodManagementPolicy(t *testing.T) {
	for _, tc := range []struct {
		podManagementPolicy *monitoringv1.PodManagementPolicyType
		exp                 appsv1.PodManagementPolicyType
	}{
		{
			podManagementPolicy: nil,
			exp:                 appsv1.ParallelPodManagement,
		},
		{
			podManagementPolicy: new(monitoringv1.ParallelPodManagement),
			exp:                 appsv1.ParallelPodManagement,
		},
		{
			podManagementPolicy: new(monitoringv1.OrderedReadyPodManagement),
			exp:                 appsv1.OrderedReadyPodManagement,
		},
	} {
		t.Run("", func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					PodManagementPolicy: tc.podManagementPolicy,
					QueryEndpoints:      emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)
			require.Equal(t, tc.exp, sset.Spec.PodManagementPolicy)
		})
	}
}

func TestStatefulSetUpdateStrategy(t *testing.T) {
	for _, tc := range []struct {
		updateStrategy *monitoringv1.StatefulSetUpdateStrategy
		exp            appsv1.StatefulSetUpdateStrategy
	}{
		{
			updateStrategy: nil,
			exp: appsv1.StatefulSetUpdateStrategy{
				Type:          appsv1.RollingUpdateStatefulSetStrategyType,
				RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{},
			},
		},
		{
			updateStrategy: &monitoringv1.StatefulSetUpdateStrategy{
				Type: monitoringv1.RollingUpdateStatefulSetStrategyType,
			},
			exp: appsv1.StatefulSetUpdateStrategy{
				Type:          appsv1.RollingUpdateStatefulSetStrategyType,
				RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{},
			},
		},
		{
			updateStrategy: &monitoringv1.StatefulSetUpdateStrategy{
				Type: monitoringv1.RollingUpdateStatefulSetStrategyType,
				RollingUpdate: &monitoringv1.RollingUpdateStatefulSetStrategy{
					MaxUnavailable: new(intstr.FromInt(1)),
				},
			},
			exp: appsv1.StatefulSetUpdateStrategy{
				Type: appsv1.RollingUpdateStatefulSetStrategyType,
				RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{
					MaxUnavailable: new(intstr.FromInt(1)),
				},
			},
		},
		{
			updateStrategy: &monitoringv1.StatefulSetUpdateStrategy{
				Type: monitoringv1.OnDeleteStatefulSetStrategyType,
			},
			exp: appsv1.StatefulSetUpdateStrategy{
				Type: appsv1.OnDeleteStatefulSetStrategyType,
			},
		},
	} {
		t.Run("", func(t *testing.T) {
			sset, err := makeStatefulSet(&monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					UpdateStrategy: tc.updateStrategy,
					QueryEndpoints: emptyQueryEndpoints,
				},
			}, defaultTestConfig, nil, "", &operator.ShardedSecret{})

			require.NoError(t, err)
			require.Equal(t, tc.exp, sset.Spec.UpdateStrategy)
		})
	}
}

func TestReadinessProbe(t *testing.T) {
	validTLS := &monitoringv1.WebTLSConfig{
		KeySecret: corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
			Key:                  "tls.key",
		},
		Cert: monitoringv1.SecretOrConfigMap{
			Secret: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
				Key:                  "tls.crt",
			},
		},
	}

	for _, tc := range []struct {
		scenario       string
		portName       string
		listenLocal    bool
		routePrefix    string
		tlsConfig      *monitoringv1.WebTLSConfig
		ruleConfigMaps []string
		expPortName    string
		expScheme      corev1.URIScheme
		expExecAction  *corev1.ExecAction
	}{
		{
			scenario:    "default port name",
			expPortName: defaultPortName,
		},
		{
			scenario:    "custom port name",
			portName:    "custom-web",
			expPortName: "custom-web",
		},
		{
			scenario:    "ignores routePrefix",
			routePrefix: "/thanos",
			expPortName: defaultPortName,
		},
		{
			scenario:    "HTTPS when the web TLS config is set",
			tlsConfig:   validTLS,
			expPortName: defaultPortName,
			expScheme:   corev1.URISchemeHTTPS,
		},
		{
			scenario:      "exec probe when listenLocal is set",
			listenLocal:   true,
			expPortName:   defaultPortName,
			expExecAction: operator.ExecAction("http://localhost:10902/-/ready"),
		},
		{
			scenario:      "https exec probe when listenLocal and web TLS are set",
			listenLocal:   true,
			tlsConfig:     validTLS,
			expPortName:   defaultPortName,
			expExecAction: operator.ExecAction("https://localhost:10902/-/ready"),
		},
		{
			scenario:       "https exec probe when listenLocal, web TLS, and rules are set",
			listenLocal:    true,
			tlsConfig:      validTLS,
			ruleConfigMaps: []string{"rules-configmap"},
			expPortName:    defaultPortName,
			expExecAction:  operator.ExecAction("https://localhost:10902/-/ready"),
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			tr := &monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					QueryEndpoints: emptyQueryEndpoints,
					PortName:       tc.portName,
					ListenLocal:    tc.listenLocal,
					RoutePrefix:    tc.routePrefix,
				},
			}
			if tc.tlsConfig != nil {
				tr.Spec.Web = &monitoringv1.ThanosRulerWebSpec{
					WebConfigFileFields: monitoringv1.WebConfigFileFields{TLSConfig: tc.tlsConfig},
				}
			}

			sset, err := makeStatefulSet(tr, defaultTestConfig, tc.ruleConfigMaps, "", &operator.ShardedSecret{})
			require.NoError(t, err)

			probe := sset.Spec.Template.Spec.Containers[0].ReadinessProbe
			require.NotNil(t, probe)
			require.Equal(t, probeTimeoutSeconds, probe.TimeoutSeconds)
			require.Equal(t, int32(5), probe.PeriodSeconds)
			require.Equal(t, int32(3), probe.FailureThreshold)

			if tc.expExecAction != nil {
				require.NotNil(t, probe.Exec)
				require.Equal(t, tc.expExecAction, probe.Exec)
				require.Nil(t, probe.HTTPGet)

				return
			}

			require.NotNil(t, probe.HTTPGet)
			require.Nil(t, probe.Exec)
			require.Equal(t, "/-/ready", probe.HTTPGet.Path)
			require.Equal(t, intstr.FromString(tc.expPortName), probe.HTTPGet.Port)
			require.Equal(t, tc.expScheme, probe.HTTPGet.Scheme)
		})
	}
}

func TestGoogleIAMCredentialsVolumes(t *testing.T) {
	remoteWrite := []monitoringv1.RemoteWriteSpec{
		{
			URL: "http://example.com/a",
			GoogleIAM: &monitoringv1.GoogleIAM{
				Credentials: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "gcp-sa"},
					Key:                  "key.json",
				},
			},
		},
		{
			URL:       "http://example.com/adc",
			GoogleIAM: &monitoringv1.GoogleIAM{},
		},
	}

	for _, tc := range []struct {
		name        string
		version     string
		expectMount bool
	}{
		{
			name:        "v0.37.0 mounts credentials secret",
			version:     "v0.37.0",
			expectMount: true,
		},
		{
			name:        "v0.36.0 omits credentials secret mount",
			version:     "v0.36.0",
			expectMount: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &monitoringv1.ThanosRuler{
				Spec: monitoringv1.ThanosRulerSpec{
					Version:        new(tc.version),
					QueryEndpoints: emptyQueryEndpoints,
					RemoteWrite:    remoteWrite,
				},
			}

			sset, err := makeStatefulSet(tr, defaultTestConfig, nil, "", &operator.ShardedSecret{})
			require.NoError(t, err)

			var foundVol *corev1.Volume
			for i := range sset.Spec.Template.Spec.Volumes {
				v := &sset.Spec.Template.Spec.Volumes[i]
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
			require.Contains(t, sset.Spec.Template.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
				Name:      foundVol.Name,
				ReadOnly:  true,
				MountPath: "/etc/thanos/google-iam/gcp-sa",
			})
		})
	}
}

func TestWebConfigMountedWithoutRules(t *testing.T) {
	const httpConfigArg = "--http.config=/etc/thanos/web_config/web-config.yaml"

	tr := &monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "foo"},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryEndpoints: emptyQueryEndpoints,
			Web: &monitoringv1.ThanosRulerWebSpec{
				WebConfigFileFields: monitoringv1.WebConfigFileFields{
					TLSConfig: &monitoringv1.WebTLSConfig{
						KeySecret: corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
							Key:                  "tls.key",
						},
						Cert: monitoringv1.SecretOrConfigMap{
							Secret: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "some-secret"},
								Key:                  "tls.crt",
							},
						},
					},
				},
			},
		},
	}

	sset, err := makeStatefulSet(tr, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Contains(t, sset.Spec.Template.Spec.Containers[0].Args, httpConfigArg)
	requireVolume(t, sset.Spec.Template.Spec.Volumes, "web-config", "thanos-ruler-foo-web-config")
	require.Len(t, sset.Spec.Template.Spec.Containers, 1)
	require.Equal(t, corev1.URISchemeHTTPS, sset.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Scheme)

	plain := tr.DeepCopy()
	plain.Spec.Web = nil
	sset, err = makeStatefulSet(plain, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Contains(t, sset.Spec.Template.Spec.Containers[0].Args, httpConfigArg)
	requireVolume(t, sset.Spec.Template.Spec.Volumes, "web-config", "thanos-ruler-foo-web-config")

	tr.Spec.ListenLocal = true
	sset, err = makeStatefulSet(tr, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Contains(t, sset.Spec.Template.Spec.Containers[0].Args, httpConfigArg)
	require.Equal(t, operator.ExecAction("https://localhost:10902/-/ready"), sset.Spec.Template.Spec.Containers[0].ReadinessProbe.Exec)

	tr.Spec.ListenLocal = false
	tr.Spec.Version = new("v0.20.0")
	sset, err = makeStatefulSet(tr, defaultTestConfig, nil, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.NotContains(t, sset.Spec.Template.Spec.Containers[0].Args, httpConfigArg)
	require.Equal(t, corev1.URIScheme(""), sset.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Scheme)

	tr.Spec.Version = nil
	sset, err = makeStatefulSet(tr, defaultTestConfig, []string{"rules-configmap"}, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	require.Equal(t, "config-reloader", sset.Spec.Template.Spec.Containers[1].Name)
	require.Contains(t, sset.Spec.Template.Spec.Containers[1].Args, "--web-config-file=/etc/thanos/web_config/web-config.yaml")
	requireVolumeMount(t, sset.Spec.Template.Spec.Containers[1].VolumeMounts, "web-config")
}

func requireVolume(t *testing.T, volumes []corev1.Volume, name, secretName string) {
	t.Helper()
	for _, volume := range volumes {
		if volume.Name == name && volume.Secret != nil && volume.Secret.SecretName == secretName {
			return
		}
	}
	require.Failf(t, "missing volume", "volume %s from secret %s not found", name, secretName)
}

func requireVolumeMount(t *testing.T, mounts []corev1.VolumeMount, name string) {
	t.Helper()
	for _, mount := range mounts {
		if mount.Name == name {
			return
		}
	}
	require.Failf(t, "missing volume mount", "volume mount %s not found", name)
}
