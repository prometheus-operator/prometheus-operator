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

package k8s

import (
	"context"
	"maps"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestMergeMetadata_CreateOrUpdateSecret(t *testing.T) {
	testCases := []struct {
		name                string
		expectedLabels      map[string]string
		expectedAnnotations map[string]string
		modifiedLabels      map[string]string
		modifiedAnnotations map[string]string
	}{
		{
			name: "no change",
			expectedLabels: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
			expectedAnnotations: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
		},
		{
			name: "added label and annotation",
			expectedLabels: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
				"label":                  "value",
			},
			modifiedLabels: map[string]string{
				"label": "value",
			},
			expectedAnnotations: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
				"annotation":             "value",
			},
			modifiedAnnotations: map[string]string{
				"annotation": "value",
			},
		},
		{
			name: "overridden label and annotation",
			expectedLabels: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
			modifiedLabels: map[string]string{
				"app.kubernetes.io/name": "overridden-value",
			},
			expectedAnnotations: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
			modifiedAnnotations: map[string]string{
				"app.kubernetes.io/name": "overridden-value",
			},
		},
		{
			name: "labels and annotations with reserved prefix are dropped",
			expectedLabels: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
			modifiedLabels: map[string]string{
				"operator.prometheus.io/foo": "some value",
			},
			expectedAnnotations: map[string]string{
				"app.kubernetes.io/name": "kube-state-metrics",
			},
			modifiedAnnotations: map[string]string{
				"operator.prometheus.io/bar": "some value",
			},
		},
	}

	namespace := "ns-1"

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "prometheus-tls-assets",
					Namespace:   namespace,
					Labels:      map[string]string{"app.kubernetes.io/name": "kube-state-metrics"},
					Annotations: map[string]string{"app.kubernetes.io/name": "kube-state-metrics"},
				},
			}

			sClient := fake.NewClientset(secret).CoreV1().Secrets(namespace)

			modifiedSecret := secret.DeepCopy()
			maps.Copy(modifiedSecret.Labels, tc.modifiedLabels)
			maps.Copy(modifiedSecret.Annotations, tc.modifiedAnnotations)
			_, err := sClient.Update(context.Background(), modifiedSecret, metav1.UpdateOptions{})
			require.NoError(t, err)

			err = CreateOrUpdateSecret(context.Background(), sClient, secret)
			require.NoError(t, err)

			updatedSecret, err := sClient.Get(context.Background(), "prometheus-tls-assets", metav1.GetOptions{})
			require.NoError(t, err)

			if !reflect.DeepEqual(tc.expectedAnnotations, updatedSecret.Annotations) {
				t.Errorf("expected annotations %q, got %q", tc.expectedAnnotations, updatedSecret.Annotations)
			}
			if !reflect.DeepEqual(tc.expectedLabels, updatedSecret.Labels) {
				t.Errorf("expected labels %q, got %q", tc.expectedLabels, updatedSecret.Labels)
			}
		})
	}
}

func cpuRequest(cpu string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
	}
}

// podResourcesTestCases describe the update of a workload for which the
// operator wants cpu=1 while another actor has set cpu=2 (and cpu=10 at the
// pod level) on the existing object.
var podResourcesTestCases = []struct {
	name                 string
	preservePodResources bool

	expectedContainers     map[string]corev1.ResourceRequirements
	expectedInitContainers map[string]corev1.ResourceRequirements
	expectedPod            *corev1.ResourceRequirements
}{
	{
		name:                 "resources are enforced",
		preservePodResources: false,
		expectedContainers: map[string]corev1.ResourceRequirements{
			"prometheus":      cpuRequest("1"),
			"config-reloader": cpuRequest("1"),
			"new-sidecar":     cpuRequest("1"),
		},
		expectedInitContainers: map[string]corev1.ResourceRequirements{
			"init-config-reloader": cpuRequest("1"),
		},
	},
	{
		name:                 "resources are preserved",
		preservePodResources: true,
		expectedContainers: map[string]corev1.ResourceRequirements{
			"prometheus":      cpuRequest("2"),
			"config-reloader": {},
			// The container isn't in the existing object.
			"new-sidecar": cpuRequest("1"),
		},
		expectedInitContainers: map[string]corev1.ResourceRequirements{
			"init-config-reloader": cpuRequest("2"),
		},
		expectedPod: new(cpuRequest("10")),
	},
}

func existingPodTemplate() corev1.PodTemplateSpec {
	// The claim must not be kept because the desired pod doesn't define it.
	prometheusResources := cpuRequest("2")
	prometheusResources.Claims = []corev1.ResourceClaim{{Name: "gpu"}}

	return corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			ResourceClaims: []corev1.PodResourceClaim{{Name: "gpu", ResourceClaimTemplateName: new("gpu")}},
			Resources:      new(cpuRequest("10")),
			InitContainers: []corev1.Container{
				{Name: "init-config-reloader", Image: "reloader:v1", Resources: cpuRequest("2")},
			},
			Containers: []corev1.Container{
				{Name: "config-reloader", Image: "reloader:v1"},
				{Name: "removed-sidecar", Image: "sidecar:v1", Resources: cpuRequest("2")},
				{Name: "prometheus", Image: "prometheus:v1", Resources: prometheusResources},
			},
		},
	}
}

func desiredPodTemplate() corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{
				{Name: "init-config-reloader", Image: "reloader:v2", Resources: cpuRequest("1")},
			},
			Containers: []corev1.Container{
				{Name: "prometheus", Image: "prometheus:v2", Resources: cpuRequest("1")},
				{Name: "config-reloader", Image: "reloader:v2", Resources: cpuRequest("1")},
				{Name: "new-sidecar", Image: "sidecar:v2", Resources: cpuRequest("1")},
			},
		},
	}
}

// requireContainers checks the resources of the containers and that the other
// fields are always updated.
func requireContainers(t *testing.T, expected map[string]corev1.ResourceRequirements, containers []corev1.Container) {
	t.Helper()

	got := make(map[string]corev1.ResourceRequirements, len(containers))
	for _, c := range containers {
		require.Contains(t, c.Image, ":v2")
		got[c.Name] = c.Resources
	}
	require.Equal(t, expected, got)
}

func TestUpdateDaemonSetPodResources(t *testing.T) {
	for _, tc := range podResourcesTestCases {
		t.Run(tc.name, func(t *testing.T) {
			objMeta := metav1.ObjectMeta{Name: "prom-agent", Namespace: "ns-1"}
			dsetClient := fake.NewClientset(&appsv1.DaemonSet{
				ObjectMeta: objMeta,
				Spec:       appsv1.DaemonSetSpec{Template: existingPodTemplate()},
			}).AppsV1().DaemonSets(objMeta.Namespace)

			err := UpdateDaemonSet(t.Context(), dsetClient, &appsv1.DaemonSet{
				ObjectMeta: objMeta,
				Spec:       appsv1.DaemonSetSpec{Template: desiredPodTemplate()},
			}, tc.preservePodResources)
			require.NoError(t, err)

			dset, err := dsetClient.Get(t.Context(), objMeta.Name, metav1.GetOptions{})
			require.NoError(t, err)

			podSpec := dset.Spec.Template.Spec
			requireContainers(t, tc.expectedContainers, podSpec.Containers)
			requireContainers(t, tc.expectedInitContainers, podSpec.InitContainers)
			require.Equal(t, tc.expectedPod, podSpec.Resources)
		})
	}
}
