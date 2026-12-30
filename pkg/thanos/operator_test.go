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
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"gotest.tools/v3/golden"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus-operator/prometheus-operator/pkg/assets"
	"github.com/prometheus-operator/prometheus-operator/pkg/operator"
)

func TestCreateOrUpdateRulerConfigSecret(t *testing.T) {
	for _, tc := range []struct {
		name        string
		version     string
		remoteWrite []monitoringv1.RemoteWriteSpec
		golden      string
		expectErr   bool
	}{
		{
			name:    "empty config",
			version: operator.DefaultThanosVersion,
			golden:  "empty_remote_write_config.golden",
		},
		{
			name:    "default version",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					SendNativeHistograms: new(true),
					RoundRobinDNS:        new(true),
				},
			},
			golden: "default_remote_write_config.golden",
		},
		{
			name:    "with v0.24.0",
			version: "v0.24.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
				},
			},
			golden: "v0.24.0_remote_write_config.golden",
		},
		{
			name:    "with v0.24.0 dropping unsupported fields",
			version: "v0.24.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					SendNativeHistograms: new(true),
					RoundRobinDNS:        new(true),
				},
			},
			golden: "v0.24.0_remote_write_config_unsupported_fields.golden",
		},
		{
			name:    "with v0.30.0 dropping unsupported fields",
			version: "v0.30.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					SendNativeHistograms: new(true),
					RoundRobinDNS:        new(true),
					EnableHttp2:          new(true),
					TLSConfig: &monitoringv1.TLSConfig{
						SafeTLSConfig: monitoringv1.SafeTLSConfig{
							MinVersion: new(monitoringv1.TLSVersion12),
							MaxVersion: new(monitoringv1.TLSVersion13),
						},
					},
					ProxyConfig: monitoringv1.ProxyConfig{
						ProxyURL: new("http://proxy:3128"),
						NoProxy:  new(".internal"),
					},
					QueueConfig: &monitoringv1.QueueConfig{
						Capacity:       100,
						MaxRetries:     3,
						SampleAgeLimit: new(monitoringv1.Duration("30m")),
					},
					AzureAD: &monitoringv1.AzureAD{
						ManagedIdentity: &monitoringv1.ManagedIdentity{
							ClientID: new("client-id"),
						},
					},
				},
			},
			golden: "v0.30.0_remote_write_config_unsupported_fields.golden",
		},
		{
			name:    "with v0.31.0 dropping unsupported fields",
			version: "v0.31.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					TLSConfig: &monitoringv1.TLSConfig{
						SafeTLSConfig: monitoringv1.SafeTLSConfig{
							MaxVersion: new(monitoringv1.TLSVersion13),
						},
					},
					AzureAD: &monitoringv1.AzureAD{
						ManagedIdentity: &monitoringv1.ManagedIdentity{
							ClientID: new("client-id"),
						},
					},
				},
			},
			golden: "v0.31.0_remote_write_config_unsupported_fields.golden",
		},
		{
			name:    "remote write with azureAD.sdk not supported by the thanos version",
			version: "v0.31.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					AzureAD: &monitoringv1.AzureAD{
						SDK: &monitoringv1.AzureSDK{
							TenantID: new("tenant"),
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name:    "with v0.36.0 dropping unsupported fields",
			version: "v0.36.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					SendNativeHistograms: new(true),
					RoundRobinDNS:        new(true),
					EnableHttp2:          new(true),
					TLSConfig: &monitoringv1.TLSConfig{
						SafeTLSConfig: monitoringv1.SafeTLSConfig{
							MaxVersion: new(monitoringv1.TLSVersion13),
						},
					},
					ProxyConfig: monitoringv1.ProxyConfig{
						ProxyURL: new("http://proxy:3128"),
						NoProxy:  new(".internal"),
					},
					QueueConfig: &monitoringv1.QueueConfig{
						Capacity:       100,
						MaxRetries:     3,
						SampleAgeLimit: new(monitoringv1.Duration("30m")),
					},
					AzureAD: &monitoringv1.AzureAD{
						SDK: &monitoringv1.AzureSDK{
							TenantID: new("tenant"),
						},
					},
				},
			},
			golden: "v0.36.0_remote_write_config_unsupported_fields.golden",
		},
		{
			name:    "with v0.36.0 rejecting googleIAM",
			version: "v0.36.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:       "http://example.com",
					GoogleIAM: &monitoringv1.GoogleIAM{},
				},
			},
			expectErr: true,
		},
		{
			name:    "with v0.37.0 googleIAM",
			version: "v0.37.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:       "http://example.com",
					GoogleIAM: &monitoringv1.GoogleIAM{},
				},
				{
					URL: "http://example.com/with-credentials",
					GoogleIAM: &monitoringv1.GoogleIAM{
						Credentials: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "gcp-sa",
							},
							Key: "key.json",
						},
					},
				},
			},
			golden: "v0.37.0_google_iam_remote_write_config.golden",
		},
		{
			name:    "with v0.37.0 googleIAM missing secret",
			version: "v0.37.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com/missing-secret",
					GoogleIAM: &monitoringv1.GoogleIAM{
						Credentials: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "missing-gcp-sa",
							},
							Key: "key.json",
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name:    "remote write with invalid write relabel config regex",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					WriteRelabelConfigs: []monitoringv1.RelabelConfig{
						{
							SourceLabels: []monitoringv1.LabelName{"__name__"},
							Regex:        new("(ab"),
							TargetLabel:  "job",
							Action:       "replace",
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name:    "remote write with valid write relabel configs",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					WriteRelabelConfigs: []monitoringv1.RelabelConfig{
						{
							SourceLabels: []monitoringv1.LabelName{"__name__"},
							TargetLabel:  "job",
							Action:       "lowercase",
						},
					},
				},
			},
			golden: "write_relabel_configs_remote_write_config.golden",
		},
		{
			name:    "remote write with write relabel config action not supported by the thanos version",
			version: "v0.24.0",
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					WriteRelabelConfigs: []monitoringv1.RelabelConfig{
						{
							SourceLabels: []monitoringv1.LabelName{"__name__"},
							TargetLabel:  "job",
							Action:       "lowercase",
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name:    "sigv4 external_id not support in any thanos version",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					SendNativeHistograms: new(true),
					RoundRobinDNS:        new(true),
					Sigv4: &monitoringv1.Sigv4{
						Profile:    "profilename",
						RoleArn:    "arn:aws:iam::123456789012:instance-profile/prometheus",
						ExternalID: "myExternalID",
						AccessKey: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "sigv4-secret",
							},
							Key: "access-key",
						},
						SecretKey: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "sigv4-secret",
							},
							Key: "secret-key",
						},
						Region: "us-central-0",
					},
				},
			},
			golden: "sigv4_externalId_remote_write_config.golden",
		},
		{
			name:    "mode not supported in any thanos version",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL:                  "http://example.com",
					MessageVersion:       new(monitoringv1.RemoteWriteMessageVersion2_0),
					Mode:                 new(monitoringv1.RemoteWriteModeStatelessST),
					SendNativeHistograms: new(true),
				},
			},
			golden: "mode_remote_write_config.golden",
		},
		{
			name:    "shard_by_labels not supported in any thanos version",
			version: operator.DefaultThanosVersion,
			remoteWrite: []monitoringv1.RemoteWriteSpec{
				{
					URL: "http://example.com",
					QueueConfig: &monitoringv1.QueueConfig{
						ShardByLabels: []monitoringv1.LabelName{"job"},
					},
				},
			},
			golden: "shard_by_labels_remote_write_config.golden",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewClientset(
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "sigv4-secret",
						Namespace: "default",
					},
					Data: map[string][]byte{
						"access-key": []byte("access-key"),
						"secret-key": []byte("secret-key"),
					},
				},
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "gcp-sa",
						Namespace: "default",
					},
					Data: map[string][]byte{
						"key.json": []byte(`{"type":"service_account"}`),
					},
				},
			)
			o := &Operator{kclient: cs, logger: slog.Default()}
			tr := &monitoringv1.ThanosRuler{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "foo",
					Namespace: "default",
				},
				Spec: monitoringv1.ThanosRulerSpec{
					Version:     new(tc.version),
					RemoteWrite: tc.remoteWrite,
				},
			}
			sb := assets.NewStoreBuilder(cs.CoreV1(), cs.CoreV1())

			desired, err := o.createOrUpdateRulerConfigSecret(context.Background(), sb, tr)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			sec, err := cs.CoreV1().Secrets(tr.Namespace).Get(context.Background(), "thanos-ruler-foo-config", metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, sec.Data, desired.Data)
			golden.Assert(t, string(desired.Data[rwConfigFile]), tc.golden)
		})
	}
}

func TestCreateSSetInputHashChangesWhenReferencedSecretDataChanges(t *testing.T) {
	tr := monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "ruler", Namespace: "monitoring"},
		Spec: monitoringv1.ThanosRulerSpec{
			ObjectStorageConfig: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "object-storage"},
				Key:                  "config.yaml",
			},
		},
	}
	statefulSetSpec := appsv1.StatefulSetSpec{}

	// Model two reconciliations with the same ThanosRuler and StatefulSet inputs,
	// but a different value in the Secret mounted by objectStorageConfig.
	beforeSecret := &corev1.Secret{Data: map[string][]byte{"config.yaml": []byte("bucket: old")}}
	afterSecret := &corev1.Secret{Data: map[string][]byte{"config.yaml": []byte("bucket: new")}}
	require.NotEqual(t, beforeSecret.Data["config.yaml"], afterSecret.Data["config.yaml"])

	beforeConfigHash, err := rulerSecretConfigHash(nil, map[string][]byte{"object-storage/config.yaml": beforeSecret.Data["config.yaml"]})
	require.NoError(t, err)
	afterConfigHash, err := rulerSecretConfigHash(nil, map[string][]byte{"object-storage/config.yaml": afterSecret.Data["config.yaml"]})
	require.NoError(t, err)
	require.NotEqual(t, beforeConfigHash, afterConfigHash, "changing referenced Secret data must change the config hash")

	beforeHash, err := createSSetInputHash(tr, Config{}, &operator.ShardedSecret{}, nil, beforeConfigHash, statefulSetSpec)
	require.NoError(t, err)
	afterHash, err := createSSetInputHash(tr, Config{}, &operator.ShardedSecret{}, nil, afterConfigHash, statefulSetSpec)
	require.NoError(t, err)
	require.NotEqual(t, beforeHash, afterHash, "changing referenced Secret data must change the StatefulSet input hash")
}

func TestCreateSSetInputHashChangesWhenGeneratedConfigDataChanges(t *testing.T) {
	tr := monitoringv1.ThanosRuler{ObjectMeta: metav1.ObjectMeta{Name: "ruler", Namespace: "monitoring"}}
	generatedConfig := map[string][]byte{rwConfigFile: []byte("- url: http://old.example.com")}
	beforeConfigHash, err := rulerSecretConfigHash(generatedConfig, nil)
	require.NoError(t, err)
	beforeHash, err := createSSetInputHash(tr, Config{}, &operator.ShardedSecret{}, nil, beforeConfigHash, appsv1.StatefulSetSpec{})
	require.NoError(t, err)

	generatedConfig[rwConfigFile] = []byte("- url: http://new.example.com")
	afterConfigHash, err := rulerSecretConfigHash(generatedConfig, nil)
	require.NoError(t, err)
	afterHash, err := createSSetInputHash(tr, Config{}, &operator.ShardedSecret{}, nil, afterConfigHash, appsv1.StatefulSetSpec{})
	require.NoError(t, err)
	require.NotEqual(t, beforeHash, afterHash)
}

func TestCreateSSetInputHashIgnoresRuleConfigMapDataChanges(t *testing.T) {
	tr := &monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "ruler", Namespace: "monitoring"},
		Spec:       monitoringv1.ThanosRulerSpec{QueryEndpoints: emptyQueryEndpoints},
	}
	cmClient := fake.NewClientset().CoreV1().ConfigMaps(tr.Namespace)
	ruleSyncer := operator.NewPrometheusRuleSyncer(slog.Default(), "thanos-ruler-ruler", cmClient, nil, nil)

	beforeRuleFiles := map[string]string{"rule.yaml": "groups: [{name: before, rules: []}]"}
	beforeNames, err := ruleSyncer.Sync(t.Context(), beforeRuleFiles)
	require.NoError(t, err)
	require.Len(t, beforeNames, 1)
	beforeConfigMap, err := cmClient.Get(t.Context(), beforeNames[0], metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, beforeRuleFiles, beforeConfigMap.Data)
	before, err := makeStatefulSet(tr, defaultTestConfig, beforeNames, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	beforeHash := before.Spec.Template.Annotations[operator.InputHashAnnotationKey]
	require.NotEmpty(t, beforeHash)

	afterRuleFiles := map[string]string{"rule.yaml": "groups: [{name: after, rules: []}]"}
	afterNames, err := ruleSyncer.Sync(t.Context(), afterRuleFiles)
	require.NoError(t, err)
	require.Equal(t, beforeNames, afterNames)
	afterConfigMap, err := cmClient.Get(t.Context(), afterNames[0], metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, afterRuleFiles, afterConfigMap.Data)
	after, err := makeStatefulSet(tr, defaultTestConfig, afterNames, "", &operator.ShardedSecret{})
	require.NoError(t, err)
	afterHash := after.Spec.Template.Annotations[operator.InputHashAnnotationKey]
	require.Equal(t, beforeHash, afterHash, "editing a rule in the same ConfigMap must leave the input hash unchanged")
	require.Equal(t, before.Spec.Template, after.Spec.Template)
}

func TestGetThanosRulerSecretData(t *testing.T) {
	client := fake.NewClientset(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "config", Namespace: "monitoring"},
			Data: map[string][]byte{
				"query":          []byte("query config"),
				"alertmanager":   []byte("alertmanager config"),
				"object-storage": []byte("object storage config"),
				"tracing":        []byte("tracing config"),
				"alert-relabel":  []byte("alert relabel config"),
			},
		},
	)
	tr := &monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "ruler", Namespace: "monitoring"},
		Spec: monitoringv1.ThanosRulerSpec{
			QueryConfig:         &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "config"}, Key: "query"},
			AlertManagersConfig: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "config"}, Key: "alertmanager"},
			ObjectStorageConfig: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "config"}, Key: "object-storage"},
			TracingConfig:       &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "config"}, Key: "tracing"},
			AlertRelabelConfigs: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "config"}, Key: "alert-relabel"},
		},
	}

	operator := &Operator{kclient: client}
	secretData, err := operator.getThanosRulerSecretData(context.Background(), tr)
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{
		"config/query":          []byte("query config"),
		"config/alertmanager":   []byte("alertmanager config"),
		"config/object-storage": []byte("object storage config"),
		"config/tracing":        []byte("tracing config"),
		"config/alert-relabel":  []byte("alert relabel config"),
	}, secretData)

	tr.Spec.ObjectStorageConfigFile = new("/etc/thanos/object-storage.yaml")
	tr.Spec.TracingConfigFile = "/etc/thanos/tracing.yaml"
	tr.Spec.AlertRelabelConfigFile = new("/etc/thanos/alert-relabel.yaml")
	secretData, err = operator.getThanosRulerSecretData(context.Background(), tr)
	require.NoError(t, err)
	require.NotContains(t, secretData, "config/object-storage")
	require.NotContains(t, secretData, "config/tracing")
	require.NotContains(t, secretData, "config/alert-relabel")
}

func TestGetThanosRulerSecretDataMissingInput(t *testing.T) {
	tr := &monitoringv1.ThanosRuler{
		ObjectMeta: metav1.ObjectMeta{Name: "ruler", Namespace: "monitoring"},
		Spec: monitoringv1.ThanosRulerSpec{
			AlertRelabelConfigs: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "config"},
				Key:                  "alert-relabel",
			},
		},
	}
	o := &Operator{kclient: fake.NewClientset()}
	ctx := context.Background()

	data, err := o.getThanosRulerSecretData(ctx, tr)
	require.ErrorContains(t, err, `failed to get Secret "config" in namespace "monitoring" for key "alert-relabel"`)
	require.True(t, apierrors.IsNotFound(err))
	require.Nil(t, data)

	_, err = o.kclient.CoreV1().Secrets(tr.Namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "config"},
		Data:       map[string][]byte{"another-key": []byte("data")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	data, err = o.getThanosRulerSecretData(ctx, tr)
	require.EqualError(t, err, `key "alert-relabel" not found in Secret "config" in namespace "monitoring"`)
	require.Nil(t, data)
}
