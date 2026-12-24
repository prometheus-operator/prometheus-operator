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
	"errors"
	"maps"
	"net/http"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestPropagateKubectlTemplateAnnotations(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name     string
		source   map[string]string
		dest     map[string]string
		expected map[string]string
	}{
		{
			name:     "no annotations",
			expected: map[string]string{},
		},
		{
			name: "add owned annotation",
			dest: map[string]string{
				"test-key": "test-value",
			},
			expected: map[string]string{
				"test-key": "test-value",
			},
		},
		{
			name: "change owned annotation",
			source: map[string]string{
				"test-key": "test-value",
			},
			dest: map[string]string{
				"test-key": "modified-test-value",
			},
			expected: map[string]string{
				"test-key": "modified-test-value",
			},
		},
		{
			name: "remove owned annotation",
			source: map[string]string{
				"test-key": "test-value",
			},
			dest:     map[string]string{},
			expected: map[string]string{},
		},
		{
			name: "add kubectl annotation",
			source: map[string]string{
				"test-key": "test-value",
			},
			dest: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "now",
			},
			expected: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "now",
			},
		},
		{
			name: "modify kubectl annotation",
			source: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "yesterday",
			},
			dest: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "now",
			},
			expected: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "yesterday",
			},
		},
		{
			name: "remove kubectl annotation",
			source: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "now",
			},
			dest: map[string]string{},
			expected: map[string]string{
				"kubectl.kubernetes.io/restartedAt": "now",
			},
		},
	}

	namespace := "ns-1"

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sset := &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus",
					Namespace: namespace,
				},
				Spec: appsv1.StatefulSetSpec{
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Annotations: tc.source,
						},
					},
				},
			}

			ssetClient := fake.NewClientset(sset).AppsV1().StatefulSets(namespace)

			modifiedSset := sset.DeepCopy()
			modifiedSset.Spec.Template.Annotations = tc.dest

			err := updateStatefulSet(ctx, ssetClient, modifiedSset)
			require.NoError(t, err)

			updatedSset, err := ssetClient.Get(ctx, "prometheus", metav1.GetOptions{})
			require.NoError(t, err)

			if !reflect.DeepEqual(tc.expected, updatedSset.Spec.Template.Annotations) {
				t.Errorf("expected annotations %q, got %q", tc.expected, updatedSset.Spec.Template.Annotations)
			}
		})
	}
}

func TestMergeMetadata_UpdateStatefulSet(t *testing.T) {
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
			name: "overridden label amd annotation",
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
	}

	namespace := "ns-1"

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sset := &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "prometheus",
					Namespace:   namespace,
					Labels:      map[string]string{"app.kubernetes.io/name": "kube-state-metrics"},
					Annotations: map[string]string{"app.kubernetes.io/name": "kube-state-metrics"},
				},
			}

			ssetClient := fake.NewClientset(sset).AppsV1().StatefulSets(namespace)

			modifiedSset := sset.DeepCopy()
			maps.Copy(modifiedSset.Labels, tc.modifiedLabels)
			maps.Copy(modifiedSset.Annotations, tc.modifiedAnnotations)
			_, err := ssetClient.Update(context.Background(), modifiedSset, metav1.UpdateOptions{})
			require.NoError(t, err)

			err = updateStatefulSet(context.Background(), ssetClient, sset)
			require.NoError(t, err)

			updatedSset, err := ssetClient.Get(context.Background(), "prometheus", metav1.GetOptions{})
			require.NoError(t, err)

			if !reflect.DeepEqual(tc.expectedAnnotations, updatedSset.Annotations) {
				t.Errorf("expected annotations %q, got %q", tc.expectedAnnotations, updatedSset.Annotations)
			}
			if !reflect.DeepEqual(tc.expectedLabels, updatedSset.Labels) {
				t.Errorf("expected labels %q, got %q", tc.expectedLabels, updatedSset.Labels)
			}
		})
	}
}

func TestForceUpdateStatefulSet(t *testing.T) {
	ctx := context.Background()
	namespace := "ns-1"

	// Mirrors the error produced by ValidatingAdmissionPolicy denials (see
	// kubernetes.io/apiserver/pkg/admission/plugin/policy/validating): a 422
	// Invalid status with cause(s) carrying only a message.
	admissionRejection := &apierrors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Code:    http.StatusUnprocessableEntity,
		Reason:  metav1.StatusReasonInvalid,
		Message: `StatefulSet.apps "prometheus" is invalid: ValidatingAdmissionPolicy 'require-memory-limits' with binding 'require-memory-limits' denied request: every container must set a memory limit`,
		Details: &metav1.StatusDetails{
			Group: "apps",
			Kind:  "StatefulSet",
			Name:  "prometheus",
			Causes: []metav1.StatusCause{
				{
					Message: "ValidatingAdmissionPolicy 'require-memory-limits' with binding 'require-memory-limits' denied request: every container must set a memory limit",
				},
			},
		},
	}}

	testCases := []struct {
		name          string
		updateErr     error
		expectErr     bool
		expectDeleted bool
	}{
		{
			name: "update succeeds",
		},
		{
			// Mirrors the error produced by ValidateStatefulSetUpdate() since
			// Kubernetes v1.37: one FieldValueInvalid cause per immutable field
			// under "spec" (e.g. "spec.volumeClaimTemplates") carrying the
			// "field is immutable" message.
			name: "immutable field update deletes the statefulset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("StatefulSet").GroupKind(),
				"prometheus",
				apivalidation.ValidateImmutableField(
					[]corev1.PersistentVolumeClaim{{}},
					[]corev1.PersistentVolumeClaim{},
					field.NewPath("spec").Child("volumeClaimTemplates"),
				),
			),
			expectDeleted: true,
		},
		{
			// Mirrors the error produced by ValidateStatefulSetUpdate() up to
			// Kubernetes v1.36: a single FieldValueForbidden cause on the
			// "spec" field.
			name: "immutable field update deletes the statefulset (pre-v1.37 API server)",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("StatefulSet").GroupKind(),
				"prometheus",
				field.ErrorList{
					field.Forbidden(field.NewPath("spec"), "updates to statefulset spec for fields other than 'replicas', 'ordinals', 'template', 'updateStrategy', 'revisionHistoryLimit', 'persistentVolumeClaimRetentionPolicy' and 'minReadySeconds' are forbidden"),
				},
			),
			expectDeleted: true,
		},
		{
			name:          "admission policy rejection keeps the statefulset",
			updateErr:     admissionRejection,
			expectErr:     true,
			expectDeleted: false,
		},
		{
			name: "invalid error without details keeps the statefulset",
			updateErr: &apierrors.StatusError{ErrStatus: metav1.Status{
				Status:  metav1.StatusFailure,
				Code:    http.StatusUnprocessableEntity,
				Reason:  metav1.StatusReasonInvalid,
				Message: `StatefulSet.apps "prometheus" is invalid`,
			}},
			expectErr: true,
		},
		{
			name: "forbidden cause on another field keeps the statefulset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("StatefulSet").GroupKind(),
				"prometheus",
				field.ErrorList{
					field.Forbidden(field.NewPath("spec").Child("selector"), "field is immutable"),
				},
			),
			expectErr: true,
		},
		{
			name: "invalid spec field without immutable message keeps the statefulset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("StatefulSet").GroupKind(),
				"prometheus",
				field.ErrorList{
					field.Invalid(field.NewPath("spec").Child("replicas"), -1, "must be greater than or equal to 0"),
				},
			),
			expectErr: true,
		},
		{
			name: "immutable message on a metadata field keeps the statefulset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("StatefulSet").GroupKind(),
				"prometheus",
				apivalidation.ValidateImmutableField(
					"prometheus-renamed",
					"prometheus",
					field.NewPath("metadata").Child("name"),
				),
			),
			expectErr: true,
		},
		{
			name: "forbidden error keeps the statefulset",
			updateErr: apierrors.NewForbidden(
				appsv1.Resource("statefulsets"),
				"prometheus",
				errors.New("denied by the API server"),
			),
			expectErr: true,
		},
		{
			// The 422 status code alone isn't enough: the status reason must
			// be Invalid as well, even when the causes look like an
			// immutable field update.
			name: "non-invalid reason keeps the statefulset",
			updateErr: &apierrors.StatusError{ErrStatus: metav1.Status{
				Status:  metav1.StatusFailure,
				Code:    http.StatusUnprocessableEntity,
				Reason:  metav1.StatusReasonForbidden,
				Message: `StatefulSet.apps "prometheus" is invalid`,
				Details: &metav1.StatusDetails{
					Group: "apps",
					Kind:  "StatefulSet",
					Name:  "prometheus",
					Causes: []metav1.StatusCause{
						{
							Type:    metav1.CauseTypeForbidden,
							Field:   "spec",
							Message: "updates to statefulset spec for fields other than 'replicas' are forbidden",
						},
					},
				},
			}},
			expectErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sset := &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus",
					Namespace: namespace,
				},
			}

			clientSet := fake.NewClientset(sset)
			if tc.updateErr != nil {
				clientSet.Fake.PrependReactor("update", "statefulsets", func(_ clienttesting.Action) (bool, k8sruntime.Object, error) {
					return true, nil, tc.updateErr
				})
			}

			ssetClient := clientSet.AppsV1().StatefulSets(namespace)

			var deleteReason string
			err := ForceUpdateStatefulSet(ctx, ssetClient, sset, func(reason string) {
				deleteReason = reason
			})

			if tc.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			_, err = ssetClient.Get(ctx, "prometheus", metav1.GetOptions{})
			if tc.expectDeleted {
				require.True(t, apierrors.IsNotFound(err))
				require.NotEmpty(t, deleteReason)
			} else {
				require.NoError(t, err)
				require.Empty(t, deleteReason)
			}
		})
	}
}

func TestCreateStatefulSetOrPatchLabels(t *testing.T) {
	testCases := []struct {
		name                string
		existingStatefulSet *appsv1.StatefulSet
		newStatefulSet      *appsv1.StatefulSet
		expectedLabels      map[string]string
	}{
		{
			name: "create new statefulset successfully",
			newStatefulSet: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus",
					Namespace: "default",
					Labels: map[string]string{
						"app": "prometheus",
						"env": "prod",
					},
				},
			},
			expectedLabels: map[string]string{
				"app": "prometheus",
				"env": "prod",
			},
		},
		{
			name: "statefulset already exists - patch labels",
			existingStatefulSet: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus",
					Namespace: "default",
					Labels: map[string]string{
						"app": "prometheus",
						"env": "dev",
					},
				},
			},
			newStatefulSet: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus",
					Namespace: "default",
					Labels: map[string]string{
						"app":     "prometheus",
						"env":     "prod",
						"version": "v2.0",
					},
				},
			},
			expectedLabels: map[string]string{
				"app":     "prometheus",
				"env":     "prod",
				"version": "v2.0",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			var clientSet *fake.Clientset
			if tc.existingStatefulSet != nil {
				clientSet = fake.NewClientset(tc.existingStatefulSet)
			} else {
				clientSet = fake.NewClientset()
			}

			ssetClient := clientSet.AppsV1().StatefulSets(tc.newStatefulSet.Namespace)

			_, err := CreateStatefulSetOrPatchLabels(ctx, ssetClient, tc.newStatefulSet)
			require.NoError(t, err)

			// Verify the statefulset in the cluster has the expected labels
			result, err := ssetClient.Get(ctx, tc.newStatefulSet.Name, metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, tc.expectedLabels, result.Labels)
		})
	}
}
