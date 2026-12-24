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

package operator

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/prometheus-operator/prometheus-operator/pkg/namespacelabeler"
)

func TestMakeRulesConfigMaps(t *testing.T) {
	// Basic validation
	t.Run("shouldAcceptValidRule", shouldAcceptValidRule)
	t.Run("shouldRejectRuleWithInvalidLabels", shouldRejectRuleWithInvalidLabels)
	t.Run("shouldRejectRuleWithInvalidExpression", shouldRejectRuleWithInvalidExpression)
	t.Run("shouldAcceptRulesWithEmptyDurations", shouldAcceptRulesWithEmptyDurations)
	t.Run("shouldErrorOnTooLargePrometheusRule", shouldErrorOnTooLargePrometheusRule)

	// Prometheus features
	t.Run("shouldAcceptRuleWithLimitPrometheus", shouldAcceptRuleWithLimitPrometheus)
	t.Run("shouldDropLimitFieldForUnsupportedPrometheusVersion", shouldDropLimitFieldForUnsupportedPrometheusVersion)
	t.Run("shouldAcceptRuleWithQueryOffsetPrometheus", shouldAcceptRuleWithQueryOffsetPrometheus)
	t.Run("shouldDropQueryOffsetFieldForUnsupportedPrometheusVersion", shouldDropQueryOffsetFieldForUnsupportedPrometheusVersion)
	t.Run("shouldAcceptRuleWithKeepFiringForPrometheus", shouldAcceptRuleWithKeepFiringForPrometheus)
	t.Run("shouldDropKeepFiringForFieldForUnsupportedPrometheusVersion", shouldDropKeepFiringForFieldForUnsupportedPrometheusVersion)
	t.Run("shouldDropGroupLabelsForUnsupportedPrometheusVersion", shouldDropGroupLabelsForUnsupportedPrometheusVersion)
	t.Run("shouldAcceptRuleWithGroupLabels", shouldAcceptRuleWithGroupLabels)
	t.Run("shouldAcceptRuleWithMetadataPrometheus", shouldAcceptRuleWithMetadataPrometheus)
	t.Run("shouldLowercaseMetadataType", shouldLowercaseMetadataType)
	t.Run("shouldDropMetadataForUnsupportedPrometheusVersion", shouldDropMetadataForUnsupportedPrometheusVersion)
	t.Run("shouldRejectRuleWithMetadataOnAlertingRule", shouldRejectRuleWithMetadataOnAlertingRule)

	// Thanos features
	t.Run("shouldAcceptRuleWithValidPartialResponseStrategyValue", shouldAcceptRuleWithValidPartialResponseStrategyValue)
	t.Run("shouldResetRuleWithPartialResponseStrategySet", shouldResetRuleWithPartialResponseStrategySet)
	t.Run("shouldAcceptRuleWithLimitThanos", shouldAcceptRuleWithLimitThanos)
	t.Run("shouldDropLimitFieldForUnsupportedThanosVersion", shouldDropLimitFieldForUnsupportedThanosVersion)
	t.Run("shouldDropRuleFiringForThanos", shouldDropRuleFiringForThanos)
	t.Run("shouldAcceptRuleFiringForThanos", shouldAcceptRuleFiringForThanos)
	t.Run("shouldAcceptRuleWithQueryOffsetThanos", shouldAcceptRuleWithQueryOffsetThanos)
	t.Run("shouldDropQueryOffsetFieldForUnsupportedThanosVersion", shouldDropQueryOffsetFieldForUnsupportedThanosVersion)
	t.Run("shouldDropGroupLabelsForUnsupportedThanosVersion", shouldDropGroupLabelsForUnsupportedThanosVersion)
	t.Run("shouldAcceptRuleWithGroupLabelsThanos", shouldAcceptRuleWithGroupLabelsThanos)
	t.Run("shouldDropMetadataForThanos", shouldDropMetadataForThanos)

	// UTF-8 validation.
	t.Run("UTF8Validation", TestUTF8Validation)

	// Experimental functions.
	t.Run("shouldRejectRuleWithExperimentalFunction", shouldRejectRuleWithExperimentalFunction)
	t.Run("shouldAcceptRuleWithExperimentalFunction", shouldAcceptRuleWithExperimentalFunction)
}

func newRuleSelectorForConfigGeneration(ruleFormat RuleConfigurationFormat, version semver.Version) PrometheusRuleSelector {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	return PrometheusRuleSelector{
		ruleFormat: ruleFormat,
		version:    version,
		nsLabeler:  namespacelabeler.New("", nil, false),
		logger:     logger,
	}
}

func shouldAcceptRuleWithValidPartialResponseStrategyValue(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:                    "group",
				PartialResponseStrategy: "warn",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.Contains(t, content, "partial_response_strategy: warn", "expected `partial_response_strategy` to be set in PrometheusRule as `warn`")
}

func shouldAcceptValidRule(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
						Labels: map[string]string{
							"valid_label": "valid_value",
						},
					},
				},
			},
		}},
	}
	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	_, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
}

func shouldAcceptRulesWithEmptyDurations(t *testing.T) {
	durationPtr := func(d string) *monitoringv1.Duration {
		v := monitoringv1.Duration(d)
		return &v
	}
	emptyOffset := monitoringv1.NonEmptyDuration("")

	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:        "group",
				Interval:    durationPtr(""),
				QueryOffset: &emptyOffset,
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
						Labels: map[string]string{
							"valid_label": "valid_value",
						},
						For: durationPtr(""),
					},
				},
			},
		}},
	}
	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	// Empty interval, query offset, and for must be omitted. Prometheus rejects duration "".
	require.NotContains(t, content, "interval:")
	require.NotContains(t, content, "query_offset:")
	require.NotContains(t, content, "for:")
}

func shouldRejectRuleWithInvalidLabels(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
						Labels: map[string]string{
							"invalid/label": "value",
						},
					},
				},
			},
		}},
	}
	promVersion, err := semver.ParseTolerant("2.55.0")
	require.NoError(t, err)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	_, err = pr.generateRulesConfiguration(rules)
	require.Error(t, err)
}

func shouldRejectRuleWithInvalidExpression(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("invalidfn(1)"),
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	_, err := pr.generateRulesConfiguration(rules)
	require.Error(t, err)
}

func shouldResetRuleWithPartialResponseStrategySet(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:                    "group",
				PartialResponseStrategy: "warn",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}
	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.NotContains(t, content, "partial_response_strategy", "expected `partial_response_strategy` removed from PrometheusRule")
}

func shouldAcceptRuleWithKeepFiringForPrometheus(t *testing.T) {
	duration := monitoringv1.NonEmptyDuration("5m")
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert:         "alert",
						Expr:          intstr.FromString("vector(1)"),
						KeepFiringFor: &duration,
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.Contains(t, content, "keep_firing_for", "expected `keep_firing_for` to be present in PrometheusRule")
}

func shouldDropRuleFiringForThanos(t *testing.T) {
	duration := monitoringv1.NonEmptyDuration("5m")
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert:         "alert",
						Expr:          intstr.FromString("vector(1)"),
						KeepFiringFor: &duration,
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant("v0.33.0")
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.NotContains(t, content, "keep_firing_for", "expected `keep_firing_for` not to be present in PrometheusRule")
}

func shouldAcceptRuleFiringForThanos(t *testing.T) {
	duration := monitoringv1.NonEmptyDuration("5m")
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert:         "alert",
						Expr:          intstr.FromString("vector(1)"),
						KeepFiringFor: &duration,
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.Contains(t, content, "keep_firing_for", "expected `keep_firing_for` to be present in PrometheusRule")
}

func shouldDropKeepFiringForFieldForUnsupportedPrometheusVersion(t *testing.T) {
	duration := monitoringv1.NonEmptyDuration("5m")
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert:         "alert",
						Expr:          intstr.FromString("vector(1)"),
						KeepFiringFor: &duration,
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant("v2.30.0")
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.NotContains(t, content, "keep_firing_for", "expected `keep_firing_for` not to be present in PrometheusRule")
}

func shouldAcceptRuleWithLimitPrometheus(t *testing.T) {
	limit := 50
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				Limit: &limit,
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.Contains(t, content, "limit", "expected `limit` to be present in PrometheusRule")
}

func shouldAcceptRuleWithLimitThanos(t *testing.T) {
	limit := 50
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				Limit: &limit,
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.Contains(t, content, "limit", "expected `limit` to be present in PrometheusRule")
}

func shouldAcceptRuleWithQueryOffsetThanos(t *testing.T) {
	var queryOffset monitoringv1.NonEmptyDuration = "30s"
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				QueryOffset: &queryOffset,
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.Contains(t, content, "query_offset", "expected `query_offset` to be present in PrometheusRule")
}

func shouldAcceptRuleWithQueryOffsetPrometheus(t *testing.T) {
	var queryOffset monitoringv1.NonEmptyDuration = "30s"
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				QueryOffset: &queryOffset,
			},
		}},
	}

	promVersion, err := semver.ParseTolerant(DefaultPrometheusVersion)
	require.NoError(t, err)

	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)

	require.Contains(t, content, "query_offset", "expected `query_offset` to be present in PrometheusRule")
}

func shouldDropLimitFieldForUnsupportedPrometheusVersion(t *testing.T) {
	limit := 50
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				Limit: &limit,
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant("v2.30.0")
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.NotContains(t, content, "limit", "expected `limit` not to be present in PrometheusRule")
}

func shouldDropLimitFieldForUnsupportedThanosVersion(t *testing.T) {
	limit := 50
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				Limit: &limit,
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant("v0.23.0")
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)
	require.NotContains(t, content, "limit", "expected `limit` not to be present in PrometheusRule")
}

func shouldDropQueryOffsetFieldForUnsupportedThanosVersion(t *testing.T) {
	var queryOffset monitoringv1.NonEmptyDuration = "30s"
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				QueryOffset: &queryOffset,
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant("0.37.0")
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)

	require.NotContains(t, content, "query_offset", "expected `query_offset` not to be present in PrometheusRule")
}

func shouldDropQueryOffsetFieldForUnsupportedPrometheusVersion(t *testing.T) {
	var queryOffset monitoringv1.NonEmptyDuration = "30s"
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
				QueryOffset: &queryOffset,
			},
		}},
	}

	promVersion, err := semver.ParseTolerant("v2.52.0")
	require.NoError(t, err)

	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)

	require.NotContains(t, content, "query_offset", "expected `query_offset` not to be present in PrometheusRule")
}

func shouldErrorOnTooLargePrometheusRule(t *testing.T) {
	ruleLbel := map[string]string{}
	ruleLbel["label"] = strings.Repeat("a", MaxConfigMapDataSize+1)

	ruleSpec := monitoringv1.PrometheusRuleSpec{
		Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "record",
						Expr:   intstr.FromString("vector(1)"),
						Alert:  "alert",
						Labels: ruleLbel,
					},
				},
			},
		},
	}

	err := ValidateRule(ruleSpec, model.UTF8Validation, parser.Options{})
	require.NotEmpty(t, err, "expected ValidateRule to return error of size limit with UTF8Validation")

	err = ValidateRule(ruleSpec, model.LegacyValidation, parser.Options{})
	require.NotEmpty(t, err, "expected ValidateRule to return error of size limit with LegacyValidation")
}

func shouldDropGroupLabelsForUnsupportedThanosVersion(t *testing.T) {
	labels := map[string]string{
		"key": "value",
	}
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:   "group",
				Labels: labels,
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant("0.38.0")
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, _ := pr.generateRulesConfiguration(rules)

	require.NotContains(t, content, "key", "expected group labels not to be present in PrometheusRule")
	require.NotContains(t, content, "value", "expected group labels not to be present in PrometheusRule")
}

func shouldDropGroupLabelsForUnsupportedPrometheusVersion(t *testing.T) {
	labels := map[string]string{
		"key": "value",
	}
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:   "group",
				Labels: labels,
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant("2.53.0")
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, _ := pr.generateRulesConfiguration(rules)

	require.NotContains(t, content, "key", "expected group labels not to be present in PrometheusRule")
	require.NotContains(t, content, "value", "expected group labels not to be present in PrometheusRule")
}

func shouldAcceptRuleWithGroupLabelsThanos(t *testing.T) {
	labels := map[string]string{
		"key": "value",
	}
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:   "group",
				Labels: labels,
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.Contains(t, content, "key", "expected group labels to be present in PrometheusRule")
	require.Contains(t, content, "value", "expected group labels to be present in PrometheusRule")
}

func shouldAcceptRuleWithGroupLabels(t *testing.T) {
	labels := map[string]string{
		"key": "value",
	}
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name:   "group",
				Labels: labels,
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.Contains(t, content, "key", "expected group labels to be present in PrometheusRule")
	require.Contains(t, content, "value", "expected group labels to be present in PrometheusRule")
}

func shouldAcceptRuleWithMetadataPrometheus(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "metric",
						Expr:   intstr.FromString("vector(1)"),
						Metadata: &monitoringv1.RuleMetadata{
							Help: "Number of things.",
							Type: "counter",
							Unit: "seconds",
						},
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.Contains(t, content, "metadata:", "expected `metadata` to be present in PrometheusRule")
	require.Contains(t, content, "help: Number of things.", "expected `help` to be present in PrometheusRule")
	require.Contains(t, content, "type: counter", "expected `type` to be present in PrometheusRule")
	require.Contains(t, content, "unit: seconds", "expected `unit` to be present in PrometheusRule")
}

func shouldLowercaseMetadataType(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "metric",
						Expr:   intstr.FromString("vector(1)"),
						Metadata: &monitoringv1.RuleMetadata{
							Type: "GaugeHistogram",
						},
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.Contains(t, content, "type: gaugehistogram", "expected `type` to be lowercased in PrometheusRule")
}

func shouldDropMetadataForUnsupportedPrometheusVersion(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "metric",
						Expr:   intstr.FromString("vector(1)"),
						Metadata: &monitoringv1.RuleMetadata{
							Help: "Number of things.",
							Type: "counter",
							Unit: "seconds",
						},
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant("v3.16.0")
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.NotContains(t, content, "metadata", "expected `metadata` not to be present in PrometheusRule")
}

func shouldDropMetadataForThanos(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "metric",
						Expr:   intstr.FromString("vector(1)"),
						Metadata: &monitoringv1.RuleMetadata{
							Help: "Number of things.",
							Type: "counter",
							Unit: "seconds",
						},
					},
				},
			},
		}},
	}

	thanosVersion, _ := semver.ParseTolerant(DefaultThanosVersion)
	pr := newRuleSelectorForConfigGeneration(ThanosFormat, thanosVersion)
	content, err := pr.generateRulesConfiguration(rules)
	require.NoError(t, err)
	require.NotContains(t, content, "metadata", "expected `metadata` not to be present in PrometheusRule")
}

func shouldRejectRuleWithMetadataOnAlertingRule(t *testing.T) {
	rules := &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
						Metadata: &monitoringv1.RuleMetadata{
							Help: "Number of things.",
						},
					},
				},
			},
		}},
	}

	promVersion, _ := semver.ParseTolerant(DefaultPrometheusVersion)
	pr := newRuleSelectorForConfigGeneration(PrometheusFormat, promVersion)
	_, err := pr.generateRulesConfiguration(rules)
	require.Error(t, err)
}

func TestUTF8Validation(t *testing.T) {
	rule := createUTF8Rule()

	tests := []struct {
		name          string
		format        RuleConfigurationFormat
		version       string
		shouldSucceed bool
	}{
		{"Prometheus 3.0.0 accepts UTF-8", PrometheusFormat, "3.0.0", true},
		{"Prometheus 2.55.0 rejects UTF-8", PrometheusFormat, "2.55.0", false},
		{"Thanos 0.38.0 accepts UTF-8", ThanosFormat, "0.38.0", true},
		{"Thanos 0.37.0 rejects UTF-8", ThanosFormat, "0.37.0", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, err := semver.ParseTolerant(tt.version)
			require.NoError(t, err)

			pr := newRuleSelectorForConfigGeneration(tt.format, version)
			_, err = pr.generateRulesConfiguration(rule)

			if tt.shouldSucceed {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func createUTF8Rule() *monitoringv1.PrometheusRule {
	return &monitoringv1.PrometheusRule{
		Spec: monitoringv1.PrometheusRuleSpec{Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Alert: "alert",
						Expr:  intstr.FromString("vector(1)"),
						Labels: map[string]string{
							"unicode_测试": "utf8_value",
						},
					},
				},
			},
		}},
	}
}

// mad_over_time is an experimental PromQL function gated by EnableExperimentalFunctions.
func ruleSpecWithExperimentalFunction() monitoringv1.PrometheusRuleSpec {
	return monitoringv1.PrometheusRuleSpec{
		Groups: []monitoringv1.RuleGroup{
			{
				Name: "group",
				Rules: []monitoringv1.Rule{
					{
						Record: "record",
						Expr:   intstr.FromString("mad_over_time(some_metric[5m])"),
					},
				},
			},
		},
	}
}

func shouldRejectRuleWithExperimentalFunction(t *testing.T) {
	errs := ValidateRule(ruleSpecWithExperimentalFunction(), model.LegacyValidation, parser.Options{})
	require.NotEmpty(t, errs, "expected ValidateRule to return an error when experimental functions are disabled")
}

func shouldAcceptRuleWithExperimentalFunction(t *testing.T) {
	errs := ValidateRule(ruleSpecWithExperimentalFunction(), model.LegacyValidation, parser.Options{EnableExperimentalFunctions: true})
	require.Empty(t, errs, "expected ValidateRule to succeed when experimental functions are enabled")
}

func TestPrometheusRuleSync(t *testing.T) {
	c := fake.NewClientset(
		// This configmap should be left untouched.
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "prometheus-bar-rulefiles-0",
				Namespace: "monitoring",
				Labels: map[string]string{
					"prometheus-name": "bar",
				},
				UID: "immutable",
			},
			Data: map[string]string{
				"key1": "xxx",
			},
		},
	)
	cmClient := c.CoreV1().ConfigMaps("monitoring")

	prs := NewPrometheusRuleSyncer(
		slog.New(slog.NewTextHandler(os.Stdout, nil)),
		"prometheus-foo",
		cmClient,
		map[string]string{"prometheus-name": "foo"},
		nil,
	)

	t.Run("should create configmap with no rules", func(t *testing.T) {
		configMaps, err := prs.Sync(context.Background(), map[string]string{})
		require.NoError(t, err)
		require.Equal(t, []string{"prometheus-foo-rulefiles-0"}, configMaps)

		cms, err := cmClient.List(context.Background(), metav1.ListOptions{LabelSelector: "prometheus-name=foo"})
		require.NoError(t, err)
		require.Len(t, cms.Items, 1)
		require.Equal(t, "prometheus-foo-rulefiles-0", cms.Items[0].Name)
		require.Len(t, cms.Items[0].Data, 0)
	})

	t.Run("should update configmap with 1 rule", func(t *testing.T) {
		configMaps, err := prs.Sync(context.Background(), map[string]string{"rule1.yaml": "xxx"})
		require.NoError(t, err)
		require.Equal(t, []string{"prometheus-foo-rulefiles-0"}, configMaps)

		cms, err := cmClient.List(context.Background(), metav1.ListOptions{LabelSelector: "prometheus-name=foo"})
		require.NoError(t, err)
		require.Len(t, cms.Items, 1)
		require.Equal(t, "prometheus-foo-rulefiles-0", cms.Items[0].Name)
		require.Equal(t, cms.Items[0].Data["rule1.yaml"], "xxx")
	})

	//t.Run("ShouldSplitUpLargeSmallIntoTwo", shouldSplitUpLargeSmallIntoTwo)
	t.Run("should split big rules into multiple configmaps", func(t *testing.T) {
		rules := map[string]string{
			"first.yaml":  strings.Repeat("a", MaxConfigMapDataSize),
			"second.yaml": "a",
		}
		configMaps, err := prs.Sync(context.Background(), rules)
		require.NoError(t, err)
		require.Equal(t, []string{"prometheus-foo-rulefiles-0", "prometheus-foo-rulefiles-1"}, configMaps)

		cms, err := cmClient.List(context.Background(), metav1.ListOptions{LabelSelector: "prometheus-name=foo"})
		require.NoError(t, err)
		require.Len(t, cms.Items, 2)
		for _, cm := range cms.Items {
			switch cm.Name {
			case "prometheus-foo-rulefiles-0":
				require.Len(t, cm.Data, 1)
				require.Equal(t, cm.Data["first.yaml"], rules["first.yaml"])
			case "prometheus-foo-rulefiles-1":
				require.Len(t, cm.Data, 1)
				require.Equal(t, cm.Data["second.yaml"], "a")
			default:
				t.Errorf("unexpected configmap: %s", cm.Name)
			}
		}
	})

	t.Run("should keep 1 configmap with no rules", func(t *testing.T) {
		configMaps, err := prs.Sync(context.Background(), map[string]string{})
		require.NoError(t, err)
		require.Equal(t, []string{"prometheus-foo-rulefiles-0"}, configMaps)

		cms, err := cmClient.List(context.Background(), metav1.ListOptions{LabelSelector: "prometheus-name=foo"})
		require.NoError(t, err)
		require.Len(t, cms.Items, 1)
		require.Equal(t, "prometheus-foo-rulefiles-0", cms.Items[0].Name)
		require.Len(t, cms.Items[0].Data, 0)
	})

	t.Run("should not update other configmaps", func(t *testing.T) {
		cms, err := cmClient.List(context.Background(), metav1.ListOptions{LabelSelector: "prometheus-name=bar"})
		require.NoError(t, err)
		require.Len(t, cms.Items, 1)
		require.Equal(t, "immutable", string(cms.Items[0].UID))
	})

	t.Run("should append virtual configmaps", func(t *testing.T) {
		require.Equal(t,
			[]string{"prometheus-foo-rulefiles-0", "prometheus-foo-rulefiles-1", "prometheus-foo-rulefiles-2"},
			prs.AppendConfigMapNames([]string{"prometheus-foo-rulefiles-0"}, 3),
		)

		require.Equal(t,
			[]string{"prometheus-foo-rulefiles-0", "prometheus-foo-rulefiles-1", "prometheus-foo-rulefiles-2"},
			prs.AppendConfigMapNames([]string{"prometheus-foo-rulefiles-0", "prometheus-foo-rulefiles-1", "prometheus-foo-rulefiles-2"}, 3),
		)
	})
}

func TestSelectRulesCountsRejectedRules(t *testing.T) {
	newRule := func(name, expr string) *monitoringv1.PrometheusRule {
		return &monitoringv1.PrometheusRule{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", UID: "uid-" + types.UID(name)},
			Spec: monitoringv1.PrometheusRuleSpec{
				Groups: []monitoringv1.RuleGroup{{
					Name:  "group",
					Rules: []monitoringv1.Rule{{Record: "rec", Expr: intstr.FromString(expr)}},
				}},
			},
		}
	}

	for _, tc := range []struct {
		name             string
		enforcedNsLabel  string
		parserOptions    parser.Options
		expectedAccepted []string
		expectedRejected []string
	}{
		{
			name:             "invalid expression without namespace enforcement",
			expectedAccepted: []string{"ns/valid"},
			expectedRejected: []string{"ns/experimental", "ns/invalid"},
		},
		{
			name:             "invalid expression with namespace enforcement",
			enforcedNsLabel:  "namespace",
			expectedAccepted: []string{"ns/valid"},
			expectedRejected: []string{"ns/experimental", "ns/invalid"},
		},
		{
			name:             "experimental function with namespace enforcement and parser option",
			enforcedNsLabel:  "namespace",
			parserOptions:    parser.Options{EnableExperimentalFunctions: true},
			expectedAccepted: []string{"ns/experimental", "ns/valid"},
			expectedRejected: []string{"ns/invalid"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prs := newRuleSelectorForConfigGeneration(PrometheusFormat, semver.MustParse("3.0.0"))
			prs.nsLabeler = namespacelabeler.New(tc.enforcedNsLabel, nil, true)
			prs.parserOptions = tc.parserOptions
			prs.eventRecorder = NewFakeRecorder(10, nil)

			promRules := map[string]*monitoringv1.PrometheusRule{}
			for _, r := range []*monitoringv1.PrometheusRule{
				newRule("valid", "up"),
				newRule("experimental", "limitk(5, up)"),
				newRule("invalid", "up{"),
			} {
				promRules[r.Name+".yaml"] = r
			}

			selection := prs.selectRules(promRules)

			require.Equal(t, len(promRules), selection.SelectedLen())
			require.Equal(t, len(tc.expectedRejected), selection.RejectedLen())

			var accepted, rejected []string
			for k, r := range selection.Selected() {
				if r.err != nil {
					require.Equal(t, InvalidConfigurationEvent, r.reason)
					rejected = append(rejected, k)
					continue
				}
				accepted = append(accepted, k)
			}
			slices.Sort(accepted)
			slices.Sort(rejected)
			require.Equal(t, tc.expectedAccepted, accepted)
			require.Equal(t, tc.expectedRejected, rejected)
		})
	}
}
