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
	corev1 "k8s.io/api/core/v1"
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

			err := o.createOrUpdateRulerConfigSecret(context.Background(), sb, tr)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			sec, err := cs.CoreV1().Secrets(tr.Namespace).Get(context.Background(), "thanos-ruler-foo-config", metav1.GetOptions{})
			require.NoError(t, err)
			golden.Assert(t, string(sec.Data[rwConfigFile]), tc.golden)
		})
	}
}
