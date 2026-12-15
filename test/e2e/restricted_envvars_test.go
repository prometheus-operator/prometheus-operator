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

package e2e

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	operatorFramework "github.com/prometheus-operator/prometheus-operator/test/framework"
)

func TestRestrictedEnvironmentVariables(t *testing.T) {
	skipPrometheusTests(t)

	testCtx := framework.NewTestCtx(t)
	defer testCtx.Cleanup(t)

	ctx := context.Background()
	ns := framework.CreateNamespace(ctx, t, testCtx)
	framework.SetupPrometheusRBAC(ctx, t, testCtx, ns)

	// Deploy a Prometheus operator with --config-reloader-restrict-envvars.
	// The operator watches ServiceMonitors in the current namespace only.
	_, err := framework.CreateOrUpdatePrometheusOperatorWithOpts(
		ctx,
		operatorFramework.PrometheusOperatorOpts{
			Namespace:         ns,
			AllowedNamespaces: []string{ns},
			AdditionalArgs: []string{
				"--config-reloader-restrict-envvars",
			},
		},
	)
	require.NoError(t, err)

	const name = "restricted-envvars"

	// Deploy a dummy ServiceMonitor scraping the prometheus-operated service.
	// It has 3 relabel configs:
	// - the first one expands the APP_SERVICE variable into the `app_service` label.
	// - the second one tries to expand a non-existing APP_TEAM variable into the `app_team` label.
	// - the third one tries to expand the KUBERNETES_SERVICE_HOST variable into the `k8s_service_host` label.
	sm := framework.MakeBasicServiceMonitor(name)
	sm.Spec.Selector = metav1.LabelSelector{
		MatchLabels: map[string]string{
			"operated-prometheus": "true",
		},
	}
	sm.Spec.Endpoints = []monitoringv1.Endpoint{
		{
			Port:     "web",
			Interval: "5s",
			RelabelConfigs: []monitoringv1.RelabelConfig{
				{
					TargetLabel: "app_service",
					Replacement: new("$(APP_SERVICE)"),
				},
				{
					TargetLabel: "app_team",
					Replacement: new("$(APP_TEAM)"),
				},
				{
					TargetLabel: "k8s_service_host",
					Replacement: new("$(KUBERNETES_SERVICE_HOST)"),
				},
			},
		},
	}
	_, err = framework.MonClientV1.ServiceMonitors(ns).Create(ctx, sm, metav1.CreateOptions{})
	require.NoError(t, err)

	// Deploy a Prometheus resource selecting ServiceMonitors in the current namespace.
	// Add the APP_SERVICE=myapp environment variable to the init-config-reloader and
	// config-reloader containers using strategic merge patch. It will verify
	// later that the variable is expanded as expected.
	p := framework.MakeBasicPrometheus(ns, name, name, 1)
	env := []corev1.EnvVar{{Name: "APP_SERVICE", Value: "myapp"}}
	p.Spec.InitContainers = []corev1.Container{{
		Name: "init-config-reloader",
		Env:  env,
	}}
	p.Spec.Containers = []corev1.Container{{
		Name: "config-reloader",
		Env:  env,
	}}

	// Wait for the Prometheus resource to be ready.
	_, err = framework.CreatePrometheusAndWaitUntilReady(ctx, ns, p)
	require.NoError(t, err)

	// Check in the targets API that the expected target labels are found:
	// - app_service="myapp"
	// - app_team="$(APP_TEAM)"
	// - k8s_service_host="$(KUBERNETES_SERVICE_HOST)"
	err = framework.WaitForHealthyTargetsWithCondition(
		ctx,
		ns,
		"prometheus-operated",
		func(targets []*operatorFramework.Target) error {
			if len(targets) != 1 {
				return fmt.Errorf("expected 1 target, found %d", len(targets))
			}

			for k, expected := range map[string]string{
				"app_service":      "myapp",
				"app_team":         "$(APP_TEAM)",
				"k8s_service_host": "$(KUBERNETES_SERVICE_HOST)",
			} {
				got, found := targets[0].Labels[k]
				if !found {
					return fmt.Errorf("label %q not found in target labels %v", k, targets[0].Labels)
				}

				if got != expected {
					return fmt.Errorf("label %q: expected %q, got %q", k, expected, got)
				}
			}

			return nil
		},
	)
	require.NoError(t, err)
}
