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

package alertmanager

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/prometheus/alertmanager/config/common"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	"github.com/prometheus-operator/prometheus-operator/pkg/assets"
	monitoringfake "github.com/prometheus-operator/prometheus-operator/pkg/client/versioned/fake"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
)

func TestCreateStatefulSetInputHash(t *testing.T) {
	falseVal := false

	for _, tc := range []struct {
		name string
		a, b monitoringv1.Alertmanager

		equal bool
	}{
		{
			name: "different generations",
			a: monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Generation: 1,
				},
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("200Mi"),
						},
					},
				},
			},
			b: monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Generation: 2,
				},
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("100Mi"),
						},
					},
				},
			},

			equal: false,
		},
		{
			// different resource.Quantity produce the same hash because the
			// struct contains private fields that aren't integrated into the
			// hash computation.
			name: "different specs but same hash",
			a: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("200Mi"),
						},
					},
				},
			},
			b: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("100Mi"),
						},
					},
				},
			},

			equal: true,
		},
		{
			name: "different labels",
			a: monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{"foo": "bar"},
				},
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
				},
			},
			b: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
				},
			},

			equal: false,
		},
		{
			name: "different annotations",
			a: monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{"foo": "bar"},
				},
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
				},
			},
			b: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
				},
			},

			equal: false,
		},
		{
			name: "different web http2",
			a: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
					Web: &monitoringv1.AlertmanagerWebSpec{
						WebConfigFileFields: monitoringv1.WebConfigFileFields{
							HTTPConfig: &monitoringv1.WebHTTPConfig{
								HTTP2: &falseVal,
							},
						},
					},
				},
			},
			b: monitoringv1.Alertmanager{
				Spec: monitoringv1.AlertmanagerSpec{
					Version: "v0.0.1",
				},
			},

			equal: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a1Hash, err := createSSetInputHash(tc.a, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{}, "")
			require.NoError(t, err)

			a2Hash, err := createSSetInputHash(tc.b, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{}, "")
			require.NoError(t, err)

			if !tc.equal {
				require.NotEqual(t, a1Hash, a2Hash, "expected two different Alertmanager CRDs to produce different hashes but got equal hash")
				return
			}

			require.Equal(t, a1Hash, a2Hash, "expected two Alertmanager CRDs to produce the same hash but got different hash")

			a2Hash, err = createSSetInputHash(tc.a, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{Replicas: new(int32(2))}, "")
			require.NoError(t, err)

			require.NotEqual(t, a1Hash, a2Hash, "expected same Alertmanager CRDs with different statefulset specs to produce different hashes but got equal hash")
		})
	}
}

func TestCreateStatefulSetInputHashClusterTLSConfig(t *testing.T) {
	am := monitoringv1.Alertmanager{}
	initialHash, err := createSSetInputHash(am, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{}, "123")
	require.NoError(t, err)

	sameHash, err := createSSetInputHash(am, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{}, "123")
	require.NoError(t, err)
	require.Equal(t, initialHash, sameHash)

	changedHash, err := createSSetInputHash(am, Config{}, &operator.ShardedSecret{}, appsv1.StatefulSetSpec{}, "456")
	require.NoError(t, err)
	require.NotEqual(t, initialHash, changedHash)
}

// allowAllFileSystemAM returns an Alertmanager object whose filesystem mode
// allows AlertmanagerConfig resources to reference the container's filesystem.
// It is used by tests focusing on version-based validation so that the
// filesystem access check doesn't interfere with them.
func allowAllFileSystemAM() *monitoringv1.Alertmanager {
	return &monitoringv1.Alertmanager{
		Spec: monitoringv1.AlertmanagerSpec{
			AlertmanagerConfigFileSystemMode: new(monitoringv1.AllowAllAlertmanagerConfigFileSystemMode),
		},
	}
}

// Test to exercise the function checkAlertmanagerConfigResource
// and validate that semantic validation is in place for all the fields in the
// AlertmanagerConfig CR. The validation is performed by the operator
// after selecting AlertmanagerConfig resources and before generating the
// Alertmanager configuration.
func TestCheckAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version25, err := semver.ParseTolerant("v0.25.0")
	require.NoError(t, err)

	version26, err := semver.ParseTolerant("v0.26.0")
	require.NoError(t, err)

	version29, err := semver.ParseTolerant("v0.29.0")
	require.NoError(t, err)

	version30, err := semver.ParseTolerant("v0.30.0")
	require.NoError(t, err)

	version31, err := semver.ParseTolerant("v0.31.0")
	require.NoError(t, err)

	version32, err := semver.ParseTolerant("v0.32.0")
	require.NoError(t, err)

	version33, err := semver.ParseTolerant("v0.33.0")
	require.NoError(t, err)

	version34, err := semver.ParseTolerant("v0.34.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "secret",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"key1":                 []byte("https://val1.com"),
				"template-url":         []byte("{{ .labels.url }}"),
				"invalid-url":          []byte("://foo"),
				"invalid-template-url": []byte("{{ .labels.url"),
				"token":                []byte("abc1243"),
				"empty":                []byte(""),
			},
		},
	)

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
	}{
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "empty",
					Namespace: "ns1",
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "route-with-valid-regexp-matcher",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Matchers: []monitoringv1alpha1.Matcher{
							{
								Name:      "severity",
								Value:     "critical|warning",
								MatchType: monitoringv1alpha1.MatchRegexp,
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "route-with-invalid-regexp-matcher",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Matchers: []monitoringv1alpha1.Matcher{
							{
								Name:      "severity",
								Value:     "(",
								MatchType: monitoringv1alpha1.MatchRegexp,
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "inhibit-rule-with-invalid-regexp-matcher",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					InhibitRules: []monitoringv1alpha1.InhibitRule{
						{
							SourceMatch: []monitoringv1alpha1.Matcher{
								{
									Name:      "alertname",
									Value:     "(",
									MatchType: monitoringv1alpha1.MatchRegexp,
								},
							},
							TargetMatch: []monitoringv1alpha1.Matcher{
								{
									Name:  "alertname",
									Value: "TargetDown",
								},
							},
						},
					},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "inhibitRulesOnly",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					InhibitRules: []monitoringv1alpha1.InhibitRule{
						{
							SourceMatch: []monitoringv1alpha1.Matcher{
								{
									Name:  "alertname",
									Value: "NodeNotReady",
								},
							},
							TargetMatch: []monitoringv1alpha1.Matcher{
								{
									Name:  "alertname",
									Value: "TargetDown",
								},
							},
							Equal: []string{"node"},
						},
					},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "missing-receiver",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "not-existing",
					},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-receivers",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{Raw: []byte(`{"receiver": "recv2"}`)},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "nested-routes-without-receiver",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{Raw: []byte(`{"routes": [{"receiver": "recv2"}]}`)},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "top-level-route-without-receiver",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "duplicate-receivers",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv1",
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pagerduty-without-routing-key-and-service-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name:             "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{}},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "missing-pagerduty-service-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							ServiceKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "not-existing",
							},
						}},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-pagerduty-service-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							ServiceKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "key1",
							},
						}},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "empty-pagerduty-service-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							ServiceKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "empty",
							},
						}},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "missing-pagerduty-routing-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							RoutingKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "not-existing",
							},
						}},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-pagerduty-routing-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							RoutingKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "key1",
							},
						}},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "empty-pagerduty-routing-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PagerDutyConfigs: []monitoringv1alpha1.PagerDutyConfig{{
							RoutingKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
								Key:                  "empty",
							},
						}},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "wechat-valid",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WeChatConfigs: []monitoringv1alpha1.WeChatConfig{
							{
								CorpID: new("testingCorpID"),
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "wechat-invalid-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WeChatConfigs: []monitoringv1alpha1.WeChatConfig{
							{
								CorpID: new("testingCorpID"),
								APIURL: new(monitoringv1alpha1.URL("http://::invalid-url")),
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "wechat-invalid-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WeChatConfigs: []monitoringv1alpha1.WeChatConfig{
							{
								CorpID: new("testingCorpID"),
								APISecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "not-existing",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "wechat-valid-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WeChatConfigs: []monitoringv1alpha1.WeChatConfig{
							{
								CorpID: new("testingCorpID"),
								APISecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-empty-slack",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-empty-action-type",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "",
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-empty-action-text",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "",
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-empty-action-url-and-name",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-valid-action-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
										URL:  "http://localhost",
									},
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-valid-action-name",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
										Name: new("my-action"),
									},
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-invalid-action-confirm-field",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
										Name: new("my-action"),
										ConfirmField: &monitoringv1alpha1.SlackConfirmationField{
											Text: "",
										},
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-vali-action-confirm-field",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
										Name: new("my-action"),
										ConfirmField: &monitoringv1alpha1.SlackConfirmationField{
											Text: "text",
										},
									},
								},
							},
						},
					}},
				},
			},
			ok: true,
		}, {
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-empty-field-title",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Fields: []monitoringv1alpha1.SlackField{
									{
										Title: "",
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-empty-field-value",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Fields: []monitoringv1alpha1.SlackField{
									{
										Title: "title",
										Value: "",
									},
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-valid-field",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Fields: []monitoringv1alpha1.SlackField{
									{
										Title: "title",
										Value: "value",
									},
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-valid-action-and-field",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								Actions: []monitoringv1alpha1.SlackAction{
									{
										Type: "type",
										Text: "text",
										Name: new("my-action"),
										ConfirmField: &monitoringv1alpha1.SlackConfirmationField{
											Text: "text",
										},
									},
								},
								Fields: []monitoringv1alpha1.SlackField{
									{
										Title: "title",
										Value: "value",
									},
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-message-text",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								MessageText: new("test message text"),
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "subroute-with-unknown-field",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{
								Raw: []byte(`{"receiver": "recv2", "matchers": [{"severity":"!=critical$"}]}`),
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-update-message",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								UpdateMessage: new(true),
							},
						},
					}},
				},
			},
			version: &version32,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-update-message-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								UpdateMessage: new(true),
							},
						},
					}},
				},
			},
			version: &version31,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-update-message-custom-api-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								APIURL: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								UpdateMessage: new(true),
							},
						},
					}},
				},
			},
			version: &version32,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "slack-with-invalid-url-in-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SlackConfigs: []monitoringv1alpha1.SlackConfig{
							{
								APIURL: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "invalid-url",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "subroute-with-invalid-matcher",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{
								Raw: []byte(`{"receiver": "recv2", "matchers": [{"name": "severity", "value": "critical", "matchType": "!!"}]}`),
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "subroute-with-empty-matcher-name",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{
								Raw: []byte(`{"receiver": "recv2", "matchers": [{"name": "", "value": "critical", "matchType": "!="}]}`),
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "subroute-with-missing-receiver",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{
								Raw: []byte(`{"receiver": "recv2", "matchers": [{"name": "severity", "value": "critical", "matchType": "!="}]}`),
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-subroute-definition",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Routes: []apiextensionsv1.JSON{
							{
								Raw: []byte(`{"receiver": "recv2", "matchers": [{"name": "severity", "value": "critical", "matchType": "!="}]}`),
							},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}, {
						Name: "recv2",
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteams-with-missing-webhook-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsConfigs: []monitoringv1alpha1.MSTeamsConfig{
							{
								WebhookURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "not-existing-secret"},
									Key:                  "url",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteams-with-missing-webhook-url-key",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsConfigs: []monitoringv1alpha1.MSTeamsConfig{
							{
								WebhookURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "not-existing",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteams-with-valid-webhook-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsConfigs: []monitoringv1alpha1.MSTeamsConfig{
							{
								WebhookURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteams-with-empty-webhook-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsConfigs: []monitoringv1alpha1.MSTeamsConfig{
							{
								WebhookURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "empty",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteamsv2-with-valid-webhook-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsV2Configs: []monitoringv1alpha1.MSTeamsV2Config{
							{
								WebhookURL: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "msteamsv2-with-empty-webhook-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						MSTeamsV2Configs: []monitoringv1alpha1.MSTeamsV2Config{
							{
								WebhookURL: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "empty",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "email-config-with-implicit-tls",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						EmailConfigs: []monitoringv1alpha1.EmailConfig{
							{
								Smarthost:        new("example.com:587"),
								From:             new("admin@example.com"),
								To:               new("customers@example.com"),
								ForceImplicitTLS: new(true),
							},
						},
					}},
				},
			},
			version: &version31,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "email-config-with-implicit-tls",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						EmailConfigs: []monitoringv1alpha1.EmailConfig{
							{
								Smarthost:        new("example.com:587"),
								From:             new("admin@example.com"),
								To:               new("customers@example.com"),
								ForceImplicitTLS: new(true),
							},
						},
					}},
				},
			},
			version: &version30,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "telegram-with-bottoken",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						TelegramConfigs: []monitoringv1alpha1.TelegramConfig{
							{
								BotToken: &corev1.SecretKeySelector{
									Key: "token",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret",
									},
								},
								ChatID: 1234,
							},
						},
					}},
				},
			},
			version: &version26,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "telegram-with-empty-bottoken",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						TelegramConfigs: []monitoringv1alpha1.TelegramConfig{
							{
								BotToken: &corev1.SecretKeySelector{
									Key: "empty",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret",
									},
								},
								ChatID: 1234,
							},
						},
					}},
				},
			},
			version: &version26,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "telegram-with-bottoken-and-bottokenfile",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						TelegramConfigs: []monitoringv1alpha1.TelegramConfig{
							{
								BotToken: &corev1.SecretKeySelector{
									Key: "token",
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret",
									},
								},
								BotTokenFile: new("/bot/token/file"),
								ChatID:       1234,
							},
						},
					}},
				},
			},
			version: &version26,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "telegram-with-unsupported-bottokenfile",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						TelegramConfigs: []monitoringv1alpha1.TelegramConfig{
							{
								BotTokenFile: new("/bot/token/file"),
							},
						},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "email-config-with-threading",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						EmailConfigs: []monitoringv1alpha1.EmailConfig{
							{
								Smarthost: new("example.com:587"),
								From:      new("admin@example.com"),
								To:        new("customers@example.com"),
								Threading: &monitoringv1alpha1.EmailThreadingConfig{
									ThreadByDate: monitoringv1alpha1.ThreadByDateTypeDaily,
								},
							},
						},
					}},
				},
			},
			version: &version30,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "email-config-with-threading",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						EmailConfigs: []monitoringv1alpha1.EmailConfig{
							{
								Smarthost: new("example.com:587"),
								From:      new("admin@example.com"),
								To:        new("customers@example.com"),
								Threading: &monitoringv1alpha1.EmailThreadingConfig{
									ThreadByDate: monitoringv1alpha1.ThreadByDateTypeDaily,
								},
							},
						},
					}},
				},
			},
			version: &version29,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-device-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKeyFile: new("/etc/pushover/user_key"),
							TokenFile:   new("/etc/pushover/token"),
							Device:      new("deviceone"),
						}},
					}},
				},
			},
			version: &version26,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-device-not-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKeyFile: new("/etc/pushover/user_key"),
							TokenFile:   new("/etc/pushover/token"),
							Device:      new("deviceone"),
						}},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-user-key-file-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKeyFile: new("/etc/pushover/user_key"),
							Token: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "secret",
								},
								Key: "token",
							},
						}},
					}},
				},
			},
			version: &version26,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-user-key-file-not-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKeyFile: new("/etc/pushover/user_key"),
							Token: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "secret",
								},
								Key: "token",
							},
						}},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-token-file-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "secret",
								},
								Key: "token",
							},
							TokenFile: new("/etc/pushover/token"),
						}},
					}},
				},
			},
			version: &version26,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pushover-config-token-file-not-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
							UserKey: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: "secret",
								},
								Key: "token",
							},
							TokenFile: new("/etc/pushover/token"),
						}},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "route-labels-not-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Labels: []monitoringv1alpha1.KeyValue{
							{Key: "env", Value: "production"},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
			version: &version33,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "route-labels-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
						Labels: []monitoringv1alpha1.KeyValue{
							{Key: "env", Value: "production"},
						},
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
					}},
				},
			},
			version: &version34,
			ok:      true,
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)
		})
	}
}

func TestCheckAlertmanagerConfigFileSystemAccess(t *testing.T) {
	version, err := semver.ParseTolerant("v0.26.0")
	require.NoError(t, err)

	store := assets.NewStoreBuilder(fake.NewClientset().CoreV1(), fake.NewClientset().CoreV1())

	// withFileRef is an otherwise valid AlertmanagerConfig which references the
	// Alertmanager container's filesystem (via the Telegram 'botTokenFile').
	withFileRef := &monitoringv1alpha1.AlertmanagerConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "with-file-ref",
			Namespace: "other-ns",
		},
		Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
			Route: &monitoringv1alpha1.Route{
				Receiver: "recv1",
			},
			Receivers: []monitoringv1alpha1.Receiver{{
				Name: "recv1",
				TelegramConfigs: []monitoringv1alpha1.TelegramConfig{{
					BotTokenFile: new("/etc/secrets/token"),
					ChatID:       1234,
				}},
			}},
		},
	}

	// withoutFileRef is a valid AlertmanagerConfig with no filesystem reference.
	withoutFileRef := &monitoringv1alpha1.AlertmanagerConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "without-file-ref",
			Namespace: "other-ns",
		},
		Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
			Route: &monitoringv1alpha1.Route{
				Receiver: "recv1",
			},
			Receivers: []monitoringv1alpha1.Receiver{{
				Name: "recv1",
			}},
		},
	}

	// withPushoverFileRef is an otherwise valid AlertmanagerConfig which
	// references the filesystem via the Pushover 'userKeyFile'/'tokenFile'.
	withPushoverFileRef := &monitoringv1alpha1.AlertmanagerConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "with-pushover-file-ref",
			Namespace: "other-ns",
		},
		Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
			Route: &monitoringv1alpha1.Route{
				Receiver: "recv1",
			},
			Receivers: []monitoringv1alpha1.Receiver{{
				Name: "recv1",
				PushoverConfigs: []monitoringv1alpha1.PushoverConfig{{
					UserKeyFile: new("/etc/pushover/user_key"),
					TokenFile:   new("/etc/pushover/token"),
				}},
			}},
		},
	}

	newAM := func(mode *monitoringv1.AlertmanagerConfigFileSystemMode, strategy monitoringv1.AlertmanagerConfigMatcherStrategyType) *monitoringv1.Alertmanager {
		return &monitoringv1.Alertmanager{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "am",
				Namespace: "am-ns",
			},
			Spec: monitoringv1.AlertmanagerSpec{
				AlertmanagerConfigFileSystemMode: mode,
				AlertmanagerConfigMatcherStrategy: monitoringv1.AlertmanagerConfigMatcherStrategy{
					Type: strategy,
				},
			},
		}
	}

	for _, tc := range []struct {
		name     string
		mode     *monitoringv1.AlertmanagerConfigFileSystemMode
		strategy monitoringv1.AlertmanagerConfigMatcherStrategyType
		amc      *monitoringv1alpha1.AlertmanagerConfig
		wantErr  bool
	}{
		{
			name:    "AllowAll allows telegram file reference",
			mode:    new(monitoringv1.AllowAllAlertmanagerConfigFileSystemMode),
			amc:     withFileRef,
			wantErr: false,
		},
		{
			name:    "AllowAll allows pushover file reference",
			mode:    new(monitoringv1.AllowAllAlertmanagerConfigFileSystemMode),
			amc:     withPushoverFileRef,
			wantErr: false,
		},
		{
			name:    "DenyAll denies telegram file reference",
			mode:    new(monitoringv1.DenyAllAlertmanagerConfigFileSystemMode),
			amc:     withFileRef,
			wantErr: true,
		},
		{
			name:    "DenyAll denies pushover file reference",
			mode:    new(monitoringv1.DenyAllAlertmanagerConfigFileSystemMode),
			amc:     withPushoverFileRef,
			wantErr: true,
		},
		{
			name:    "DenyAll accepts config without file reference",
			mode:    new(monitoringv1.DenyAllAlertmanagerConfigFileSystemMode),
			amc:     withoutFileRef,
			wantErr: false,
		},
		{
			name:     "FromAlertmanagerConfigMatcherStrategy with None allows",
			mode:     new(monitoringv1.FromAlertmanagerConfigMatcherStrategyAlertmanagerConfigFileSystemMode),
			strategy: monitoringv1.NoneConfigMatcherStrategyType,
			amc:      withFileRef,
			wantErr:  false,
		},
		{
			name:     "FromAlertmanagerConfigMatcherStrategy with OnNamespace denies non-global",
			mode:     new(monitoringv1.FromAlertmanagerConfigMatcherStrategyAlertmanagerConfigFileSystemMode),
			strategy: monitoringv1.OnNamespaceConfigMatcherStrategyType,
			amc:      withFileRef,
			wantErr:  true,
		},
		{
			name:     "FromAlertmanagerConfigMatcherStrategy with OnNamespaceExcept denies other namespaces",
			mode:     new(monitoringv1.FromAlertmanagerConfigMatcherStrategyAlertmanagerConfigFileSystemMode),
			strategy: monitoringv1.OnNamespaceExceptForAlertmanagerNamespaceConfigMatcherStrategyType,
			amc:      withFileRef,
			wantErr:  true,
		},
		{
			name:     "default mode is FromAlertmanagerConfigMatcherStrategy (OnNamespace) denying non-global",
			mode:     nil,
			strategy: monitoringv1.OnNamespaceConfigMatcherStrategyType,
			amc:      withFileRef,
			wantErr:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			am := newAM(tc.mode, tc.strategy)
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: am, amVersion: version, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amc)
			if tc.wantErr {
				require.Error(t, err)
				// The failure must wrap the filesystem denial sentinel error.
				require.ErrorIs(t, err, errFileSystemDenied)
				return
			}
			require.NoError(t, err)
		})
	}

	t.Run("OnNamespaceExcept allows Alertmanager namespace", func(t *testing.T) {
		am := newAM(new(monitoringv1.FromAlertmanagerConfigMatcherStrategyAlertmanagerConfigFileSystemMode), monitoringv1.OnNamespaceExceptForAlertmanagerNamespaceConfigMatcherStrategyType)
		amc := withFileRef.DeepCopy()
		amc.Namespace = am.Namespace
		require.NoError(t, checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: am, amVersion: version, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, amc))
	})
}

func TestCheckWebexAlertmanagerConfigEmptyCredentials(t *testing.T) {
	version, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	secret := corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "webex"},
		Key:                  "token",
	}
	emptySecret := secret
	emptySecret.Key = "empty"

	for _, tc := range []struct {
		name       string
		httpConfig *monitoringv1alpha1.HTTPConfig
		expectErr  bool
	}{
		{
			name: "authorization",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				Authorization: &monitoringv1.SafeAuthorization{Credentials: &secret},
			},
		},
		{
			name:       "bearerTokenSecret",
			httpConfig: &monitoringv1alpha1.HTTPConfig{BearerTokenSecret: &secret},
		},
		{
			name: "empty authorization credentials",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				Authorization: &monitoringv1.SafeAuthorization{Credentials: &emptySecret},
			},
			expectErr: true,
		},
		{
			name:       "empty bearerTokenSecret",
			httpConfig: &monitoringv1alpha1.HTTPConfig{BearerTokenSecret: &emptySecret},
			expectErr:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "webex", Namespace: "ns1"},
				Data:       map[string][]byte{"token": []byte("webex-token"), "empty": {}},
			})
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			config := &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{Namespace: "ns1"},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name:         "webex",
						WebexConfigs: []monitoringv1alpha1.WebexConfig{{RoomID: "room-1", HTTPConfig: tc.httpConfig}},
					}},
				},
			}

			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: version, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, config)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestCheckOpsGenieAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version23, err := semver.ParseTolerant("v0.23.0")
	require.NoError(t, err)

	version24, err := semver.ParseTolerant("v0.24.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "secret",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"token": []byte("abc1243"),
			},
		},
	)

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
	}{
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "opsgenie-responder-type-teams",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{
							{
								Responders: []monitoringv1alpha1.OpsGenieConfigResponder{
									{
										ID:   new("abcde12345"),
										Type: "teams",
									},
								},
							},
						},
					}},
				},
			},
			version: &version24,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "opsgenie-responder-type-teams-version-not-supported",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{
							{
								Responders: []monitoringv1alpha1.OpsGenieConfigResponder{
									{
										ID:   new("abcde12345"),
										Type: "teams",
									},
								},
							},
						},
					}},
				},
			},
			version: &version23,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "opsgenie-getting-api-key-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{
							{
								APIKey: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "secret",
									},
									Key: "token",
								},
							},
						},
					}},
				},
			},
			version: &version23,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "opsgenie-error-getting-api-key-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{
							{
								APIKey: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: "invalid",
									},
									Key: "token",
								},
							},
						},
					}},
				},
			},
			version: &version23,
			ok:      false,
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)
		})
	}
}

func TestCheckDiscordAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version24, err := semver.ParseTolerant("v0.24.0")
	require.NoError(t, err)

	version25, err := semver.ParseTolerant("v0.25.0")
	require.NoError(t, err)

	version27, err := semver.ParseTolerant("v0.27.0")
	require.NoError(t, err)

	version28, err := semver.ParseTolerant("v0.28.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "secret",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"key1":                 []byte("https://val1.com"),
				"template-url":         []byte("{{ .labels.url }}"),
				"invalid-url":          []byte("://foo"),
				"invalid-template-url": []byte("{{ .labels.url"),
				"token":                []byte("abc1243"),
			},
		},
	)

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
	}{
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			version: &version24,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-supported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			version: &version25,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-with-invalid-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "invalid-secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-with-invalid-url-in-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "invalid-url",
								},
							},
						},
					}},
				},
			},
			version: &version25,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-content-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Content: new("content"),
							},
						},
					}},
				},
			},
			version: &version27,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-content-supported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Content: new("content"),
							},
						},
					}},
				},
			},
			version: &version28,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-username-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Username: new("username"),
							},
						},
					}},
				},
			},
			version: &version27,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-username-supported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Username: new("username"),
							},
						},
					}},
				},
			},
			version: &version28,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-avatar-url-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								AvatarURL: new(monitoringv1alpha1.URL("https://example.com/avatar.png")),
							},
						},
					}},
				},
			},
			version: &version27,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "discord-avatar-url-supported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						DiscordConfigs: []monitoringv1alpha1.DiscordConfig{
							{
								APIURL: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								AvatarURL: new(monitoringv1alpha1.URL("https://example.com/avatar.png")),
							},
						},
					}},
				},
			},
			version: &version28,
			ok:      true,
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)
		})
	}
}

func TestCheckRocketChatAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version34, err := semver.ParseTolerant("v0.34.0")
	require.NoError(t, err)

	version35, err := semver.ParseTolerant("v0.35.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "rocketchat",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"token":    []byte("abcdef"),
				"token-id": []byte("abcdef12345"),
			},
		},
	)

	newAMConfig := func(name string, rc monitoringv1alpha1.RocketChatConfig) *monitoringv1alpha1.AlertmanagerConfig {
		return &monitoringv1alpha1.AlertmanagerConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: "ns1",
			},
			Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
				Receivers: []monitoringv1alpha1.Receiver{{
					Name:              "recv1",
					RocketChatConfigs: []monitoringv1alpha1.RocketChatConfig{rc},
				}},
			},
		}
	}

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
		errMsg   *string
	}{
		{
			amConfig: newAMConfig("rocketchat-message-text-unsupported-version", monitoringv1alpha1.RocketChatConfig{
				Token: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "rocketchat"},
					Key:                  "token",
				},
				TokenID: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "rocketchat"},
					Key:                  "token-id",
				},
				MessageText: new("{{ .CommonAnnotations.summary }}"),
			}),
			version: &version34,
			ok:      false,
			errMsg:  new("field 'messageText' requires Alertmanager version greater than or equal to 0.35.0, current version 0.34.0"),
		},
		{
			amConfig: newAMConfig("rocketchat-message-text-supported-version", monitoringv1alpha1.RocketChatConfig{
				Token: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "rocketchat"},
					Key:                  "token",
				},
				TokenID: corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "rocketchat"},
					Key:                  "token-id",
				},
				MessageText: new("{{ .CommonAnnotations.summary }}"),
			}),
			version: &version35,
			ok:      true,
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}

			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)

			if tc.errMsg != nil {
				assert.EqualError(t, err, *tc.errMsg)
				return
			}
		})
	}
}

func TestCheckWebhookAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version31, err := semver.ParseTolerant("v0.31.0")
	require.NoError(t, err)

	version32, err := semver.ParseTolerant("v0.32.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "secret",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"key1":                 []byte("https://val1.com"),
				"template-url":         []byte("{{ .labels.url }}"),
				"invalid-url":          []byte("://foo"),
				"invalid-template-url": []byte("{{ .labels.url"),
			},
		},
	)

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
	}{

		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-without-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URL: new("http://test.example.com"),
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-invalid-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URL: new("http:test.example.com"),
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-template-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URL: new("{{ .labels.url }}"),
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-invalid-template-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URL: new("{{ .labels.value "),
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-url-secret-invalid-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "invalid-url",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-template-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "template-url",
								},
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-wrong-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "not-existing",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-invalid-template-url-secret",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "invalid-template-url",
								},
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-payload-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Payload: new(`{"foo":"bar}`),
							},
						},
					}},
				},
			},
			version: &version31,
			ok:      false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "webhook-with-payload",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Route: &monitoringv1alpha1.Route{
						Receiver: "recv1",
					},
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						WebhookConfigs: []monitoringv1alpha1.WebhookConfig{
							{
								URLSecret: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "secret"},
									Key:                  "key1",
								},
								Payload: new(`{"foo":"bar}`),
							},
						},
					}},
				},
			},
			version: &version32,
			ok:      true,
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)
		})
	}
}

func TestCheckSNSAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version32, err := semver.ParseTolerant("v0.32.0")
	require.NoError(t, err)

	version33, err := semver.ParseTolerant("v0.33.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "secret",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"key1":                 []byte("https://val1.com"),
				"template-url":         []byte("{{ .labels.url }}"),
				"invalid-url":          []byte("://foo"),
				"invalid-template-url": []byte("{{ .labels.url"),
			},
		},
	)

	for _, tc := range []struct {
		amConfig *monitoringv1alpha1.AlertmanagerConfig
		version  *semver.Version
		ok       bool
		errMsg   *string
	}{
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-sns-config",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SNSConfigs: []monitoringv1alpha1.SNSConfig{
							{
								ApiURL: new("https://sns.us-east-2.amazonaws.com"),
								Sigv4: &monitoringv1.Sigv4{
									Region:  "us-east-2",
									RoleArn: "test-roleARN",
								},
								TopicARN: new("test-topicARN"),
							},
						},
					}},
				},
			},
			ok: true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "sns-with-invalid-api-url",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SNSConfigs: []monitoringv1alpha1.SNSConfig{
							{
								ApiURL: new("https:://sns.us-east-2.amazonaws.com"),
								Sigv4: &monitoringv1.Sigv4{
									Region:  "us-east-2",
									RoleArn: "test-roleARN",
								},
								TopicARN: new("test-topicARN"),
							},
						},
					}},
				},
			},
			ok: false,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-sns-config-aws-http-client",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SNSConfigs: []monitoringv1alpha1.SNSConfig{
							{
								ApiURL: new("https://sns.us-east-2.amazonaws.com"),
								Sigv4: &monitoringv1.Sigv4{
									Region:  "us-east-2",
									RoleArn: "test-roleARN",
								},
								TopicARN:         new("test-topicARN"),
								UseAWSHTTPClient: new(true),
							},
						},
					}},
				},
			},
			version: &version33,
			ok:      true,
		},
		{
			amConfig: &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "invalid-sns-config-aws-http-client-unsupported-version",
					Namespace: "ns1",
				},
				Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1alpha1.Receiver{{
						Name: "recv1",
						SNSConfigs: []monitoringv1alpha1.SNSConfig{
							{
								ApiURL: new("https://sns.us-east-2.amazonaws.com"),
								Sigv4: &monitoringv1.Sigv4{
									Region:  "us-east-2",
									RoleArn: "test-roleARN",
								},
								TopicARN:         new("test-topicARN"),
								UseAWSHTTPClient: new(true),
							},
						},
					}},
				},
			},
			version: &version32,
			ok:      false,
			errMsg:  new("field 'useAWSHTTPClient' requires Alertmanager version greater than or equal to 0.33.0, current version 0.32.0"),
		},
	} {
		t.Run(tc.amConfig.Name, func(t *testing.T) {
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			err := checkAlertmanagerConfigResource(context.Background(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: amVersion, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, tc.amConfig)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			if tc.errMsg != nil {
				assert.EqualError(t, err, *tc.errMsg)
				return
			}
			require.Error(t, err)
		})
	}
}

// globalWithDefaults returns a global configuration that provides every
// default a receiver may leave unset, so that tests of the other checks don't
// depend on it.
func globalWithDefaults() *globalConfig {
	return &globalConfig{
		SMTPFrom:         "a@example.com",
		SMTPSmarthost:    common.HostPort{Host: "smtp.example.com", Port: "25"},
		SlackAPIURLFile:  "/etc/slack",
		OpsGenieAPIKey:   "key",
		VictorOpsAPIKey:  "key",
		WeChatAPISecret:  "secret",
		TelegramBotToken: "token",
		WeChatAPICorpID:  "corp",
	}
}

func TestCheckAlertmanagerConfigResourceGlobalFields(t *testing.T) {
	amc := &monitoringv1alpha1.AlertmanagerConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "amc", Namespace: "ns"},
		Spec: monitoringv1alpha1.AlertmanagerConfigSpec{
			Receivers: []monitoringv1alpha1.Receiver{{
				Name:         "r",
				SlackConfigs: []monitoringv1alpha1.SlackConfig{{}},
			}},
		},
	}

	c := fake.NewSimpleClientset()
	store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())
	version, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	cb := &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: version, store: store}
	require.ErrorContains(t, checkAlertmanagerConfigResource(t.Context(), cb, amc), "slackConfigs[0]: apiURL")

	cb.cfg = &alertmanagerConfig{Global: &globalConfig{SlackAPIURLFile: "/etc/slack"}}
	require.NoError(t, checkAlertmanagerConfigResource(t.Context(), cb, amc))
}

func TestCheckGlobalConfigFields(t *testing.T) {
	secret := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "s"}, Key: "k"}

	for _, tc := range []struct {
		name     string
		receiver monitoringv1alpha1.Receiver
		global   *globalConfig
		err      string
	}{
		{
			name:     "slack without apiURL and without global",
			receiver: monitoringv1alpha1.Receiver{SlackConfigs: []monitoringv1alpha1.SlackConfig{{}}},
			err:      "slackConfigs[0]: apiURL",
		},
		{
			name:     "slack with apiURL",
			receiver: monitoringv1alpha1.Receiver{SlackConfigs: []monitoringv1alpha1.SlackConfig{{APIURL: secret}}},
		},
		{
			name:     "slack with global api url file",
			receiver: monitoringv1alpha1.Receiver{SlackConfigs: []monitoringv1alpha1.SlackConfig{{}}},
			global:   &globalConfig{SlackAPIURLFile: "/etc/slack"},
		},
		{
			name:     "opsgenie without apiKey and without global",
			receiver: monitoringv1alpha1.Receiver{OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{{}}},
			err:      "opsGenieConfigs[0]: apiKey",
		},
		{
			name:     "opsgenie with global api key",
			receiver: monitoringv1alpha1.Receiver{OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{{}}},
			global:   &globalConfig{OpsGenieAPIKey: "key"},
		},
		{
			name:     "victorops without apiKey and without global",
			receiver: monitoringv1alpha1.Receiver{VictorOpsConfigs: []monitoringv1alpha1.VictorOpsConfig{{}}},
			err:      "victorOpsConfigs[0]: apiKey",
		},
		{
			name:     "victorops with global api key",
			receiver: monitoringv1alpha1.Receiver{VictorOpsConfigs: []monitoringv1alpha1.VictorOpsConfig{{}}},
			global:   &globalConfig{VictorOpsAPIKey: "key"},
		},
		{
			name:     "wechat without apiSecret and without global",
			receiver: monitoringv1alpha1.Receiver{WeChatConfigs: []monitoringv1alpha1.WeChatConfig{{CorpID: new("corp")}}},
			err:      "weChatConfigs[0]: apiSecret",
		},
		{
			name:     "wechat without corpID and without global",
			receiver: monitoringv1alpha1.Receiver{WeChatConfigs: []monitoringv1alpha1.WeChatConfig{{APISecret: secret}}},
			err:      "weChatConfigs[0]: corpID",
		},
		{
			name:     "wechat with global secret and corp id",
			receiver: monitoringv1alpha1.Receiver{WeChatConfigs: []monitoringv1alpha1.WeChatConfig{{}}},
			global:   &globalConfig{WeChatAPISecret: "secret", WeChatAPICorpID: "corp"},
		},
		{
			name:     "telegram without botToken and without global",
			receiver: monitoringv1alpha1.Receiver{TelegramConfigs: []monitoringv1alpha1.TelegramConfig{{ChatID: 1}}},
			err:      "telegramConfigs[0]: botToken or botTokenFile",
		},
		{
			name:     "telegram with botToken",
			receiver: monitoringv1alpha1.Receiver{TelegramConfigs: []monitoringv1alpha1.TelegramConfig{{ChatID: 1, BotToken: secret}}},
		},
		{
			name:     "telegram with botTokenFile",
			receiver: monitoringv1alpha1.Receiver{TelegramConfigs: []monitoringv1alpha1.TelegramConfig{{ChatID: 1, BotTokenFile: new("/etc/token")}}},
		},
		{
			name:     "telegram with global bot token file",
			receiver: monitoringv1alpha1.Receiver{TelegramConfigs: []monitoringv1alpha1.TelegramConfig{{ChatID: 1}}},
			global:   &globalConfig{TelegramBotTokenFile: "/etc/token"},
		},
		{
			name:     "email without smarthost and without global",
			receiver: monitoringv1alpha1.Receiver{EmailConfigs: []monitoringv1alpha1.EmailConfig{{From: new("a@example.com")}}},
			err:      "emailConfigs[0]: smarthost",
		},
		{
			name:     "email without from and without global",
			receiver: monitoringv1alpha1.Receiver{EmailConfigs: []monitoringv1alpha1.EmailConfig{{Smarthost: new("smtp.example.com:25")}}},
			err:      "emailConfigs[0]: from",
		},
		{
			name:     "email with global smarthost and from",
			receiver: monitoringv1alpha1.Receiver{EmailConfigs: []monitoringv1alpha1.EmailConfig{{}}},
			global:   &globalConfig{SMTPFrom: "a@example.com", SMTPSmarthost: common.HostPort{Host: "smtp.example.com", Port: "25"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.receiver.Name = "r"
			amc := &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "amc", Namespace: "ns"},
				Spec:       monitoringv1alpha1.AlertmanagerConfigSpec{Receivers: []monitoringv1alpha1.Receiver{tc.receiver}},
			}

			cb := &ConfigBuilder{cfg: &alertmanagerConfig{Global: tc.global}}

			err := checkGlobalConfigFields(cb, amc)
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestCheckAlertmanagerConfigEmptySecrets(t *testing.T) {
	version, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	secret := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "s"},
		Key:                  "k",
	}
	emptySecret := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "s"},
		Key:                  "empty",
	}

	for _, tc := range []struct {
		name      string
		receiver  monitoringv1alpha1.Receiver
		expectErr bool
	}{
		{
			name:     "slack apiURL",
			receiver: monitoringv1alpha1.Receiver{SlackConfigs: []monitoringv1alpha1.SlackConfig{{APIURL: secret}}},
		},
		{
			name:      "slack empty apiURL",
			receiver:  monitoringv1alpha1.Receiver{SlackConfigs: []monitoringv1alpha1.SlackConfig{{APIURL: emptySecret}}},
			expectErr: true,
		},
		{
			name:     "opsgenie apiKey",
			receiver: monitoringv1alpha1.Receiver{OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{{APIKey: secret}}},
		},
		{
			name:      "opsgenie empty apiKey",
			receiver:  monitoringv1alpha1.Receiver{OpsGenieConfigs: []monitoringv1alpha1.OpsGenieConfig{{APIKey: emptySecret}}},
			expectErr: true,
		},
		{
			name:     "victorops apiKey",
			receiver: monitoringv1alpha1.Receiver{VictorOpsConfigs: []monitoringv1alpha1.VictorOpsConfig{{APIKey: secret, RoutingKey: "rk"}}},
		},
		{
			name:      "victorops empty apiKey",
			receiver:  monitoringv1alpha1.Receiver{VictorOpsConfigs: []monitoringv1alpha1.VictorOpsConfig{{APIKey: emptySecret, RoutingKey: "rk"}}},
			expectErr: true,
		},
		{
			name:     "wechat apiSecret",
			receiver: monitoringv1alpha1.Receiver{WeChatConfigs: []monitoringv1alpha1.WeChatConfig{{APISecret: secret}}},
		},
		{
			name:      "wechat empty apiSecret",
			receiver:  monitoringv1alpha1.Receiver{WeChatConfigs: []monitoringv1alpha1.WeChatConfig{{APISecret: emptySecret}}},
			expectErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "ns"},
				Data:       map[string][]byte{"k": []byte("https://example.com/value"), "empty": {}},
			})
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			tc.receiver.Name = "r"
			amc := &monitoringv1alpha1.AlertmanagerConfig{
				ObjectMeta: metav1.ObjectMeta{Namespace: "ns"},
				Spec:       monitoringv1alpha1.AlertmanagerConfigSpec{Receivers: []monitoringv1alpha1.Receiver{tc.receiver}},
			}

			err := checkAlertmanagerConfigResource(t.Context(), &ConfigBuilder{am: allowAllFileSystemAM(), amVersion: version, store: store, cfg: &alertmanagerConfig{Global: globalWithDefaults()}}, amc)
			if tc.expectErr {
				require.ErrorContains(t, err, "value cannot be empty")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestCheckHTTPConfigAlertmanagerConfig(t *testing.T) {
	defaultVersion, err := semver.ParseTolerant(operator.DefaultAlertmanagerVersion)
	require.NoError(t, err)

	version27, err := semver.ParseTolerant("v0.27.0")
	require.NoError(t, err)

	version28, err := semver.ParseTolerant("v0.28.0")
	require.NoError(t, err)

	c := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "header",
				Namespace: "ns1",
			},
			Data: map[string][]byte{
				"secret": []byte("value"),
				"other":  []byte("value"),
				"empty":  []byte(""),
			},
		},
	)

	for _, tc := range []struct {
		name       string
		httpConfig *monitoringv1alpha1.HTTPConfig
		version    *semver.Version
		ok         bool
		errMsg     string
	}{
		{
			name: "http-headers-unsupported-version",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version27,
			ok:      false,
		},
		{
			name: "http-headers-supported-version",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      true,
		},
		{
			name: "http-headers-empty-unsupported-version",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{},
			},
			version: &version27,
			ok:      true,
		},
		{
			name: "http-headers-multiple-headers-and-secrets",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
							{
								Key:                  "other",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
					{
						Name: "bar",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      true,
		},
		{
			name: "http-headers-missing-secret",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "missing"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      false,
			errMsg:  `httpHeaders['foo'][0]`,
		},
		{
			name: "http-headers-missing-key",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "missing",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      false,
			errMsg:  `httpHeaders['foo'][0]`,
		},
		{
			name: "http-headers-empty-secret-value",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "empty",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      false,
			errMsg:  `httpHeaders['foo'][0]`,
		},
		{
			name: "http-headers-second-secret-missing",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
							{
								Key:                  "missing",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      false,
			errMsg:  `httpHeaders['foo'][1]`,
		},
		{
			name: "http-headers-second-header-missing-secret",
			httpConfig: &monitoringv1alpha1.HTTPConfig{
				HTTPHeaders: monitoringv1.HTTPHeaders{
					{
						Name: "foo",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "header"},
							},
						},
					},
					{
						Name: "bar",
						Secrets: []corev1.SecretKeySelector{
							{
								Key:                  "secret",
								LocalObjectReference: corev1.LocalObjectReference{Name: "missing"},
							},
						},
					},
				},
			},
			version: &version28,
			ok:      false,
			errMsg:  `httpHeaders['bar'][0]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			amVersion := defaultVersion
			if tc.version != nil {
				amVersion = *tc.version
			}
			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())
			err := checkHTTPConfig(context.Background(), tc.httpConfig, "ns1", store, amVersion)
			if tc.ok {
				require.NoError(t, err)
				return
			}

			t.Logf("err: %s", err)
			require.Error(t, err)
			if tc.errMsg != "" {
				require.ErrorContains(t, err, tc.errMsg)
			}
		})
	}
}

// Test to exercise the function provisionAlertmanagerConfiguration
// and validate that the operator is able to generate an Alertmanager
// configuration depending on the method chosen by the user.
// Alertmanager can be configured using either the AlertmanagerConfig resource
// or a Kubernetes secret.
func TestProvisionAlertmanagerConfiguration(t *testing.T) {
	for _, tc := range []struct {
		am      *monitoringv1.Alertmanager
		objects []runtime.Object

		ok           bool
		expectedKeys []string
	}{
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "empty",
					Namespace: "test",
				},
			},
			ok: true,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "empty-with-selector",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					AlertmanagerConfigSelector: &metav1.LabelSelector{},
				},
			},
			ok: true,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "invalid-user-config-in-secret-with-no-config-selector",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret: "amconfig",
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`invalid`),
					},
				},
			},
			ok: true,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "invalid-user-config-provided-to-operator",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret: "amconfig",
					AlertmanagerConfigSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"test": "test"},
					},
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`invalid`),
					},
				},
			},
			ok: false,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-user-config",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret: "amconfig",
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`{route: {receiver: empty}, receivers: [{name: empty}]}`),
					},
				},
			},
			ok: true,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-user-config-with-selector",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret:               "amconfig",
					AlertmanagerConfigSelector: &metav1.LabelSelector{},
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`{route: {receiver: empty}, receivers: [{name: empty}]}`),
					},
				},
			},
			ok: true,
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-user-config-and-additional-secret",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret: "amconfig",
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`{route: {receiver: empty}, receivers: [{name: empty}]}`),
						"key1":              []byte(`val1`),
					},
				},
			},
			ok:           true,
			expectedKeys: []string{"key1"},
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "valid-user-config-and-additional-secret-with-selectors",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret:               "amconfig",
					AlertmanagerConfigSelector: &metav1.LabelSelector{},
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"alertmanager.yaml": []byte(`{route: {receiver: empty}, receivers: [{name: empty}]}`),
						"key1":              []byte(`val1`),
					},
				},
			},
			ok:           true,
			expectedKeys: []string{"key1"},
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "no-user-config-but-additional-secret",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret: "amconfig",
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"key1": []byte(`val1`),
					},
				},
			},
			ok:           true,
			expectedKeys: []string{"key1"},
		},
		{
			am: &monitoringv1.Alertmanager{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "no-user-config-but-additional-secret-with-selectors",
					Namespace: "test",
				},
				Spec: monitoringv1.AlertmanagerSpec{
					ConfigSecret:               "amconfig",
					AlertmanagerConfigSelector: &metav1.LabelSelector{},
				},
			},
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "amconfig",
						Namespace: "test",
					},
					Data: map[string][]byte{
						"key1": []byte(`val1`),
					},
				},
			},
			ok:           true,
			expectedKeys: []string{"key1"},
		},
	} {
		t.Run(tc.am.Name, func(t *testing.T) {
			c := fake.NewClientset(tc.objects...)

			o := &Operator{
				kclient:          c,
				mclient:          monitoringfake.NewClientset(),
				ssarClient:       &alwaysAllowed{},
				logger:           slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})),
				metrics:          operator.NewMetrics(prometheus.NewRegistry()),
				newEventRecorder: func(related runtime.Object) *operator.EventRecorder { return operator.NewFakeRecorder(1, related) },
			}

			err := o.bootstrap(
				context.Background(),
				operator.Config{
					Namespaces: operator.Namespaces{
						AlertmanagerConfigAllowList: map[string]struct{}{
							corev1.NamespaceAll: {},
						},
						AlertmanagerAllowList: map[string]struct{}{
							"foo": {},
						},
					},
				},
			)
			require.NoError(t, err)

			store := assets.NewStoreBuilder(c.CoreV1(), c.CoreV1())

			_, err = o.provisionAlertmanagerConfiguration(context.Background(), tc.am, store)

			if !tc.ok {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			secret, err := c.CoreV1().Secrets(tc.am.Namespace).Get(context.Background(), generatedConfigSecretName(tc.am.Name), metav1.GetOptions{})
			require.NoError(t, err)

			expected := append(tc.expectedKeys, alertmanagerConfigFileCompressed)
			require.Equal(t, len(secret.Data), len(expected), "expecting %d items to be present in the generated secret but got %d", len(expected), len(secret.Data))

			for _, k := range expected {
				_, found := secret.Data[k]
				require.True(t, found, "expecting key %q to be present in the generated secret but got nothing", k)
			}
		})
	}
}

// alwaysAllowed implements SelfSubjectAccessReviewInterface.
type alwaysAllowed struct{}

func (*alwaysAllowed) Create(_ context.Context, _ *authv1.SelfSubjectAccessReview, _ metav1.CreateOptions) (*authv1.SelfSubjectAccessReview, error) {
	return &authv1.SelfSubjectAccessReview{
		Status: authv1.SubjectAccessReviewStatus{
			Allowed: true,
		},
	}, nil
}
