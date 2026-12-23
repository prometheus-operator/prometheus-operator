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

func TestForceUpdateDaemonSet(t *testing.T) {
	ctx := context.Background()
	namespace := "ns-1"

	// Mirrors the error produced by ValidatingAdmissionPolicy denials (see
	// kubernetes.io/apiserver/pkg/admission/plugin/policy/validating): a 422
	// Invalid status with cause(s) carrying only a message.
	admissionRejection := &apierrors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Code:    http.StatusUnprocessableEntity,
		Reason:  metav1.StatusReasonInvalid,
		Message: `DaemonSet.apps "prometheus-agent" is invalid: ValidatingAdmissionPolicy 'require-memory-limits' with binding 'require-memory-limits' denied request: every container must set a memory limit`,
		Details: &metav1.StatusDetails{
			Group: "apps",
			Kind:  "DaemonSet",
			Name:  "prometheus-agent",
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
			// Mirrors the error produced by the DaemonSet update validation:
			// a FieldValueInvalid cause on "spec.selector" carrying the
			// "field is immutable" message
			// (daemonSetStrategy.ValidateUpdate()/ValidateDaemonSetSpecUpdate() ->
			// ValidateImmutableField()). Unlike StatefulSet, this shape is
			// produced by all supported API server versions.
			name: "immutable field update deletes the daemonset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("DaemonSet").GroupKind(),
				"prometheus-agent",
				apivalidation.ValidateImmutableField(
					metav1.LabelSelector{MatchLabels: map[string]string{"app": "prometheus-agent-2"}},
					metav1.LabelSelector{MatchLabels: map[string]string{"app": "prometheus-agent"}},
					field.NewPath("spec").Child("selector"),
				),
			),
			expectDeleted: true,
		},
		{
			// Not a shape produced by the DaemonSet update validation but
			// accepted by isImmutableFieldError() for API servers up to
			// Kubernetes v1.36 (see TestForceUpdateStatefulSet).
			name: "immutable field update deletes the daemonset (pre-v1.37 API server)",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("DaemonSet").GroupKind(),
				"prometheus-agent",
				field.ErrorList{
					field.Forbidden(field.NewPath("spec"), "updates to daemonset spec for fields other than 'template', 'updateStrategy', 'revisionHistoryLimit' and 'minReadySeconds' are forbidden"),
				},
			),
			expectDeleted: true,
		},
		{
			name:          "admission policy rejection keeps the daemonset",
			updateErr:     admissionRejection,
			expectErr:     true,
			expectDeleted: false,
		},
		{
			name: "invalid error without details keeps the daemonset",
			updateErr: &apierrors.StatusError{ErrStatus: metav1.Status{
				Status:  metav1.StatusFailure,
				Code:    http.StatusUnprocessableEntity,
				Reason:  metav1.StatusReasonInvalid,
				Message: `DaemonSet.apps "prometheus-agent" is invalid`,
			}},
			expectErr: true,
		},
		{
			name: "forbidden cause on another field keeps the daemonset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("DaemonSet").GroupKind(),
				"prometheus-agent",
				field.ErrorList{
					field.Forbidden(field.NewPath("spec").Child("selector"), "field is immutable"),
				},
			),
			expectErr: true,
		},
		{
			name: "invalid spec field without immutable message keeps the daemonset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("DaemonSet").GroupKind(),
				"prometheus-agent",
				field.ErrorList{
					field.Invalid(field.NewPath("spec").Child("minReadySeconds"), -1, "must be greater than or equal to 0"),
				},
			),
			expectErr: true,
		},
		{
			name: "immutable message on a metadata field keeps the daemonset",
			updateErr: apierrors.NewInvalid(
				appsv1.SchemeGroupVersion.WithKind("DaemonSet").GroupKind(),
				"prometheus-agent",
				apivalidation.ValidateImmutableField(
					"prometheus-agent-renamed",
					"prometheus-agent",
					field.NewPath("metadata").Child("name"),
				),
			),
			expectErr: true,
		},
		{
			name: "forbidden error keeps the daemonset",
			updateErr: apierrors.NewForbidden(
				appsv1.Resource("daemonsets"),
				"prometheus-agent",
				errors.New("denied by the API server"),
			),
			expectErr: true,
		},
		{
			// The 422 status code alone isn't enough: the status reason must
			// be Invalid as well, even when the causes look like an
			// immutable field update.
			name: "non-invalid reason keeps the daemonset",
			updateErr: &apierrors.StatusError{ErrStatus: metav1.Status{
				Status:  metav1.StatusFailure,
				Code:    http.StatusUnprocessableEntity,
				Reason:  metav1.StatusReasonForbidden,
				Message: `DaemonSet.apps "prometheus-agent" is invalid`,
				Details: &metav1.StatusDetails{
					Group: "apps",
					Kind:  "DaemonSet",
					Name:  "prometheus-agent",
					Causes: []metav1.StatusCause{
						{
							Type:    metav1.CauseTypeForbidden,
							Field:   "spec",
							Message: "updates to daemonset spec for fields other than 'template' are forbidden",
						},
					},
				},
			}},
			expectErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dset := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "prometheus-agent",
					Namespace: namespace,
				},
			}

			clientSet := fake.NewClientset(dset)
			if tc.updateErr != nil {
				clientSet.Fake.PrependReactor("update", "daemonsets", func(_ clienttesting.Action) (bool, k8sruntime.Object, error) {
					return true, nil, tc.updateErr
				})
			}

			dsetClient := clientSet.AppsV1().DaemonSets(namespace)

			var deleteReason string
			err := ForceUpdateDaemonSet(ctx, dsetClient, dset, func(reason string) {
				deleteReason = reason
			})

			if tc.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			_, err = dsetClient.Get(ctx, "prometheus-agent", metav1.GetOptions{})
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
