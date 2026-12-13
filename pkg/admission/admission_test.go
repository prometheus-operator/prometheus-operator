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

package admission

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/require"
	"gotest.tools/v3/golden"
	v1 "k8s.io/api/admission/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
	"github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1beta1"
	promoperator "github.com/prometheus-operator/prometheus-operator/pkg/operator"
)

func TestMutateRule(t *testing.T) {
	ts := server(api().servePrometheusRulesMutate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithAnnotations.golden"))

	if len(resp.Response.Patch) == 0 {
		t.Errorf("Expected a patch to be applied but found none")
	}
}

func TestMutateRuleNoAnnotations(t *testing.T) {
	ts := server(api().servePrometheusRulesMutate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "badRulesNoAnnotations.golden"))

	if len(resp.Response.Patch) == 0 {
		t.Errorf("Expected a patch to be applied but found none")
	}
}

func TestAdmitGoodRule(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithAnnotations.golden"))

	if !resp.Response.Allowed {
		t.Errorf("Expected admission to be allowed but it was not")
	}
}

func TestAdmitGoodRuleExternalLabels(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithExternalLabelsInAnnotations.golden"))

	if !resp.Response.Allowed {
		t.Errorf("Expected admission to be allowed but it was not")
	}
}

func TestAdmitBadRule(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "badRulesNoAnnotations.golden"))

	if resp.Response.Allowed {
		t.Errorf("Expected admission to not be allowed but it was")
	}
	{
		exp := 2
		act := len(resp.Response.Result.Details.Causes)
		if act != exp {
			t.Errorf("Expected %d errors but got %d\n", exp, act)
		}
	}
	{
		exp := `unexpected right parenthesis ')'`
		act := resp.Response.Result.Details.Causes[0].Message
		if !strings.Contains(act, exp) {
			t.Error("Expected error about inability to parse query")
		}
		require.Equal(t, "spec.groups[0].rules[0]", resp.Response.Result.Details.Causes[0].Field)

		exp = `unrecognized character in action: U+201C`
		act = resp.Response.Result.Details.Causes[1].Message
		if !strings.Contains(act, exp) {
			t.Error("Expected error about invalid character")
		}
		require.Equal(t, "spec.groups[0].rules[0]", resp.Response.Result.Details.Causes[1].Field)
	}
}

func TestAdmitBadRuleWithBooleanInAnnotations(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "badRulesWithBooleanInAnnotations.golden"))

	if resp.Response.Allowed {
		t.Errorf("Expected admission to not be allowed but it was")
		return
	}

	if resp.Response.Result.Details.Causes[0].Message !=
		`json: cannot unmarshal bool into Go struct field PrometheusRule.spec.groups.0.rules.0.annotations.badBoolean of type string` {
		t.Error("Expected error about inability to parse query")
	}
	require.Equal(t, "spec.groups.0.rules.0.annotations.badBoolean", resp.Response.Result.Details.Causes[0].Field)
}

func TestMutateNonStringsToStrings(t *testing.T) {
	request := golden.Get(t, "nonStringsInLabelsAnnotations.golden")
	ts := server(api().servePrometheusRulesMutate)
	resp := sendAdmissionReview(t, ts, request)
	if len(resp.Response.Patch) == 0 {
		t.Errorf("Expected a patch to be applied but found none")
	}

	// Apply patch to original request
	patchObj, err := jsonpatch.DecodePatch(resp.Response.Patch)
	require.NoError(t, err)

	rev := v1.AdmissionReview{}
	deserializer.Decode(golden.Get(t, "nonStringsInLabelsAnnotations.golden"), nil, &rev)
	rev.Request.Object.Raw, err = patchObj.Apply(rev.Request.Object.Raw)
	require.NoErrorf(t, err, string(resp.Response.Patch))
	request, _ = json.Marshal(rev)

	// Sent patched request to validation endpoint
	ts.Close()
	ts = server(api().servePrometheusRulesMutate)
	defer ts.Close()

	resp = sendAdmissionReview(t, ts, request)
	if !resp.Response.Allowed {
		t.Errorf("Expected admission to be allowed but it was not")
	}
}

// TestAlertmanagerConfigAdmission tests the admission controller
// validation of the AlertmanagerConfig but does not aim to cover
// all the edge cases of the Validate function in pkg/alertmanager.
func TestAlertmanagerConfigAdmission(t *testing.T) {
	ts := server(api().serveAlertmanagerConfigValidate)
	t.Cleanup(ts.Close)

	testCases := []struct {
		name                   string
		apiVersion             string
		golden                 string
		expectAdmissionAllowed bool
		expectedFields         []string
	}{
		{
			name:                   "Test reject on duplicate receiver",
			apiVersion:             "v1alpha1",
			golden:                 "Test_reject_on_duplicate_receiver_v1alpha1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.receivers[1].name"},
		},
		{
			name:                   "Test reject on duplicate receiver",
			apiVersion:             "v1beta1",
			golden:                 "Test_reject_on_duplicate_receiver_v1beta1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.receivers[1].name"},
		},
		{
			name:                   "Test reject on invalid receiver",
			apiVersion:             "v1alpha1",
			golden:                 "Test_reject_on_invalid_receiver_v1alpha1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.receivers[0].wechatConfigs[0].apiURL"},
		},
		{
			name:                   "Test reject on invalid receiver",
			apiVersion:             "v1beta1",
			golden:                 "Test_reject_on_invalid_receiver_v1beta1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.receivers[0].wechatConfigs[0].apiURL"},
		},
		{
			name:                   "Test reject on invalid mute time intervals",
			apiVersion:             "v1alpha1",
			golden:                 "Test_reject_on_invalid_mute_time_intervals_v1alpha1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.muteTimeIntervals[0]"},
		},
		{
			name:                   "Test reject on invalid time intervals",
			apiVersion:             "v1beta1",
			golden:                 "Test_reject_on_invalid_time_intervals_v1beta1.golden",
			expectAdmissionAllowed: false,
			expectedFields:         []string{"spec.timeIntervals[0]"},
		},
		{
			name:                   "Test happy path",
			apiVersion:             "v1alpha1",
			golden:                 "Test_happy_path_v1alpha1.golden",
			expectAdmissionAllowed: true,
		},
		{
			name:                   "Test happy path",
			apiVersion:             "v1beta1",
			golden:                 "Test_happy_path_v1beta1.golden",
			expectAdmissionAllowed: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name+","+tc.apiVersion, func(t *testing.T) {
			resp := sendAdmissionReview(t, ts, buildAdmissionReviewFromAlertmanagerConfigSpec(t, tc.apiVersion, string(golden.Get(t, tc.golden)[:])))
			if resp.Response.Allowed != tc.expectAdmissionAllowed {
				t.Errorf(
					"Unexpected admission result, wanted %v but got %v - (warnings=%v) - (details=%v)",
					tc.expectAdmissionAllowed, resp.Response.Allowed, resp.Response.Warnings, resp.Response.Result.Details)
			}
			if !tc.expectAdmissionAllowed {
				require.NotNil(t, resp.Response.Result)
				require.NotNil(t, resp.Response.Result.Details)
				require.Len(t, resp.Response.Result.Details.Causes, len(tc.expectedFields))
				for i, expectedField := range tc.expectedFields {
					require.Equal(t, expectedField, resp.Response.Result.Details.Causes[i].Field)
				}
			}
		})
	}
}

func TestAdmitBadRulesMultipleGroupsAndRules(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	for _, tc := range []struct {
		name           string
		specJSON       string
		expectedFields []string
	}{
		{
			name: "multiple groups and rules",
			specJSON: `{
				"groups": [
					{
						"name": "group-a",
						"rules": [
							{"alert": "ValidRule", "expr": "vector(1)"},
							{"alert": "InvalidExprRule", "expr": "vector(1))"}
						]
					},
					{
						"name": "group-b",
						"rules": [
							{"record": "invalid metric name!", "expr": "vector(1)"}
						]
					}
				]
			}`,
			expectedFields: []string{"spec.groups[0].rules[1]", "spec.groups[1].rules[0]"},
		},
		{
			name: "duplicate group names disambiguated by rule name",
			specJSON: `{
				"groups": [
					{
						"name": "dup-group",
						"rules": [
							{"alert": "ValidRule", "expr": "vector(1)"}
						]
					},
					{
						"name": "dup-group",
						"rules": [
							{"alert": "BrokenRule", "expr": "vector(1))"}
						]
					}
				]
			}`,
			expectedFields: []string{"", "spec.groups[1].rules[0]"},
		},
		{
			name: "ambiguous duplicate group and rule names",
			specJSON: `{
				"groups": [
					{
						"name": "dup-group",
						"rules": [
							{"alert": "SameBrokenRule", "expr": "vector(1))"}
						]
					},
					{
						"name": "dup-group",
						"rules": [
							{"alert": "SameBrokenRule", "expr": "vector(1))"}
						]
					}
				]
			}`,
			expectedFields: []string{"spec.groups", "", "spec.groups"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := fmt.Sprintf(`{
				"kind": "AdmissionReview",
				"apiVersion": "admission.k8s.io/v1",
				"request": {
					"uid": "87c5df7f-5090-11e9-b9b4-02425473f309",
					"kind": {"group": "monitoring.coreos.com", "version": "v1", "kind": "PrometheusRule"},
					"resource": {"group": "monitoring.coreos.com", "version": "v1", "resource": "prometheusrules"},
					"operation": "CREATE",
					"object": {
						"apiVersion": "monitoring.coreos.com/v1",
						"kind": "PrometheusRule",
						"metadata": {"name": "test", "namespace": "monitoring"},
						"spec": %s
					}
				}
			}`, tc.specJSON)

			resp := sendAdmissionReview(t, ts, []byte(req))
			require.False(t, resp.Response.Allowed)
			require.NotNil(t, resp.Response.Result)
			require.NotNil(t, resp.Response.Result.Details)
			require.Len(t, resp.Response.Result.Details.Causes, len(tc.expectedFields))
			for i, expectedField := range tc.expectedFields {
				require.Equal(t, expectedField, resp.Response.Result.Details.Causes[i].Field)
			}
		})
	}
}

func TestAdmitPrometheusRuleSizeLimit(t *testing.T) {
	origMax := promoperator.MaxConfigMapDataSize
	promoperator.MaxConfigMapDataSize = 10
	t.Cleanup(func() {
		promoperator.MaxConfigMapDataSize = origMax
	})

	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithAnnotations.golden"))
	require.False(t, resp.Response.Allowed)
	require.Len(t, resp.Response.Result.Details.Causes, 1)
	require.Equal(t, "spec", resp.Response.Result.Details.Causes[0].Field)
}

func TestMutateBadRuleField(t *testing.T) {
	ts := server(api().servePrometheusRulesMutate)
	defer ts.Close()

	req := []byte(`{
		"kind": "AdmissionReview",
		"apiVersion": "admission.k8s.io/v1",
		"request": {
			"uid": "87c5df7f-5090-11e9-b9b4-02425473f309",
			"kind": {"group": "monitoring.coreos.com", "version": "v1", "kind": "PrometheusRule"},
			"resource": {"group": "monitoring.coreos.com", "version": "v1", "resource": "prometheusrules"},
			"operation": "CREATE",
			"object": {
				"apiVersion": "monitoring.coreos.com/v1",
				"kind": "PrometheusRule",
				"metadata": {"name": "test", "namespace": "monitoring"},
				"spec": {"groups": "not-a-slice"}
			}
		}
	}`)

	resp := sendAdmissionReview(t, ts, req)
	require.False(t, resp.Response.Allowed)
	require.Len(t, resp.Response.Result.Details.Causes, 1)
	require.Equal(t, "spec.groups", resp.Response.Result.Details.Causes[0].Field)
}

func TestAlertmanagerConfigNestedRouteAdmissionField(t *testing.T) {
	ts := server(api().serveAlertmanagerConfigValidate)
	t.Cleanup(ts.Close)

	spec := `{
		"route": {
			"receiver": "valid",
			"routes": [
				{
					"receiver": "valid",
					"routes": [
						{
							"receiver": "missing"
						}
					]
				}
			]
		},
		"receivers": [
			{"name": "valid"}
		]
	}`

	for _, version := range []string{"v1alpha1", "v1beta1"} {
		t.Run(version, func(t *testing.T) {
			resp := sendAdmissionReview(t, ts, buildAdmissionReviewFromAlertmanagerConfigSpec(t, version, spec))
			require.False(t, resp.Response.Allowed)
			require.Len(t, resp.Response.Result.Details.Causes, 1)
			require.Equal(t, "spec.route.routes[0].routes[0].receiver", resp.Response.Result.Details.Causes[0].Field)
		})
	}
}

func TestAdmitFailureWithoutKnownField(t *testing.T) {
	ts := server(api().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, []byte(`{invalid-json`))
	require.False(t, resp.Response.Allowed)
	require.Len(t, resp.Response.Result.Details.Causes, 1)
	require.Empty(t, resp.Response.Result.Details.Causes[0].Field)
}

func TestAlertmanagerConfigConversion(t *testing.T) {
	ts := server(api().serveConvert)
	t.Cleanup(ts.Close)

	for _, tc := range []struct {
		name   string
		from   string
		to     string
		golden string

		checkFn func(converted []byte) error
	}{
		{
			name:   "happy path",
			from:   "v1alpha1",
			to:     "v1beta1",
			golden: "happy_path_v1alpha1_v1beta1.golden",
			checkFn: func(converted []byte) error {
				o := v1beta1.AlertmanagerConfig{}

				err := json.Unmarshal(converted, &o)
				if err != nil {
					return err
				}

				if len(o.Spec.TimeIntervals) != 1 {
					return fmt.Errorf("expecting 1 item in spec.timeIntervals, got %d", len(o.Spec.TimeIntervals))
				}

				if o.Spec.TimeIntervals[0].Name != "out-of-business-hours" {
					return fmt.Errorf("expecting spec.timeIntervals[0].name to be %q, got %q", "out-of-business-hours", o.Spec.TimeIntervals[0].Name)
				}

				return nil
			},
		},
		{
			name:   "happy path",
			from:   "v1beta1",
			to:     "v1alpha1",
			golden: "happy_path_v1beta1_v1alpha1.golden",
			checkFn: func(converted []byte) error {
				o := v1alpha1.AlertmanagerConfig{}

				err := json.Unmarshal(converted, &o)
				if err != nil {
					return err
				}

				if len(o.Spec.MuteTimeIntervals) != 1 {
					return fmt.Errorf("expecting 1 item in spec.muteTimeIntervals, got %d", len(o.Spec.MuteTimeIntervals))
				}

				if o.Spec.MuteTimeIntervals[0].Name != "out-of-business-hours" {
					return fmt.Errorf("expecting spec.muteTimeIntervals[0].name to be %q, got %q", "out-of-business-hours", o.Spec.MuteTimeIntervals[0].Name)
				}

				return nil
			},
		},
	} {
		t.Run(tc.name+","+tc.from+">"+tc.to, func(t *testing.T) {
			resp := sendConversionReview(t, ts, buildConversionReviewFromAlertmanagerConfigSpec(t, tc.from, tc.to, string(golden.Get(t, tc.golden)[:])))
			require.Equal(t, "Success", resp.Response.Result.Status, "Unexpected conversion result, wanted 'Success' but got %v - (result=%v)",
				resp.Response.Result.Status,
				resp.Response.Result)

			require.Len(t, resp.Response.ConvertedObjects, 1, "expected 1 converted object, got %d", len(resp.Response.ConvertedObjects))

			if tc.checkFn == nil {
				return
			}

			err := tc.checkFn(resp.Response.ConvertedObjects[0].Raw)
			require.NoError(t, err)
		})
	}
}

// api returns an Admission instance with legacy validation for backward compatibility.
func api() *Admission {
	return apiWithValidationScheme(model.LegacyValidation)
}

// apiWithUTF8Validation returns an Admission instance configured for UTF-8 validation.
func apiWithUTF8Validation() *Admission {
	return apiWithValidationScheme(model.UTF8Validation)
}

// apiWithValidationScheme returns an Admission instance with the specified validation scheme.
func apiWithValidationScheme(validationScheme model.ValidationScheme) *Admission {
	return New(
		slog.New(slog.DiscardHandler),
		validationScheme,
		parser.Options{},
	)
}

func server(h http.HandlerFunc) *httptest.Server {
	return httptest.NewServer(h)
}

func sendAdmissionReview(t *testing.T, ts *httptest.Server, b []byte) *v1.AdmissionReview {
	resp, err := http.Post(ts.URL, "application/json", bytes.NewReader(b))
	require.NoError(t, err)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	rev := &v1.AdmissionReview{}
	require.NoError(t, json.Unmarshal(body, rev))

	return rev
}

func sendConversionReview(t *testing.T, ts *httptest.Server, b []byte) *apiextensionsv1.ConversionReview {
	t.Helper()
	resp, err := http.Post(ts.URL, "application/json", bytes.NewReader(b))
	require.NoError(t, err)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	rev := &apiextensionsv1.ConversionReview{}
	require.NoError(t, json.Unmarshal(body, rev))

	return rev
}

func buildAdmissionReviewFromAlertmanagerConfigSpec(t *testing.T, version, spec string) []byte {
	t.Helper()
	tmpl := fmt.Sprintf(`
{
  "kind": "AdmissionReview",
  "apiVersion": "admission.k8s.io/v1",
  "request": {
    "uid": "87c5df7f-5090-11e9-b9b4-02425473f309",
    "kind": {
      "group": "%s",
      "version": "%s",
      "kind": "%s"
    },
    "resource": {
      "group": "monitoring.coreos.com",
      "version": "%s",
      "resource": "%s"
    },
    "namespace": "monitoring",
    "operation": "CREATE",
    "userInfo": {
      "username": "kubernetes-admin",
      "groups": [
        "system:masters",
        "system:authenticated"
      ]
    },
    "object": {
      "apiVersion": "monitoring.coreos.com/%s",
      "kind": "%s",
      "metadata": {
        "creationTimestamp": "2019-03-27T13:02:09Z",
        "generation": 1,
        "name": "test",
        "namespace": "monitoring",
        "uid": "87c5d31d-5090-11e9-b9b4-02425473f309"
      },
    "spec": %s,
    "oldObject": null,
    "dryRun": false
  }
 }
}
`,
		group,
		version,
		alertManagerConfigKind,
		version,
		alertManagerConfigResource,
		version,
		alertManagerConfigKind,
		spec)
	return []byte(tmpl)
}

func buildConversionReviewFromAlertmanagerConfigSpec(t *testing.T, from, to, spec string) []byte {
	t.Helper()
	tmpl := fmt.Sprintf(`
{
  "kind": "ConversionReview",
  "apiVersion": "apiextensions.k8s.io/v1",
  "request": {
    "uid": "87c5df7f-5090-11e9-b9b4-02425473f309",
    "desiredAPIVersion": "monitoring.coreos.com/%s",
    "objects": [{
      "apiVersion": "monitoring.coreos.com/%s",
      "kind": "%s",
      "metadata": {
        "creationTimestamp": "2019-03-27T13:02:09Z",
        "generation": 1,
        "name": "test",
        "namespace": "monitoring",
        "uid": "87c5d31d-5090-11e9-b9b4-02425473f309"
      },
      "spec": %s
    }]
  }
}
`,
		to,
		from,
		alertManagerConfigKind,
		spec)
	return []byte(tmpl)
}

func TestAdmitGoodRuleWithUTF8Validation(t *testing.T) {
	ts := server(apiWithUTF8Validation().servePrometheusRulesValidate)
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithUTF8.golden"))
	if !resp.Response.Allowed {
		t.Errorf("Expected admission to be allowed with UTF-8 validation")
	}
}

func TestAdmitUTF8RuleWithLegacyValidation(t *testing.T) {
	// This test verifies that UTF-8 rules are rejected with legacy validation
	ts := server(api().servePrometheusRulesValidate) // Uses legacy validation
	defer ts.Close()

	resp := sendAdmissionReview(t, ts, golden.Get(t, "goodRulesWithUTF8.golden"))
	if resp.Response.Allowed {
		t.Errorf("Expected admission to be rejected with legacy validation for UTF-8 characters")
	}

	// Verify that it's rejected for the right reason (validation error)
	if resp.Response.Result == nil || resp.Response.Result.Message == "" {
		t.Errorf("Expected validation error message, got empty result")
	}
}

func TestValidationSchemeComparison(t *testing.T) {
	tests := []struct {
		name        string
		admit       *Admission
		goldenFile  string
		shouldAllow bool
		description string
	}{
		{
			name:        "legacy_validation_with_ascii_rules",
			admit:       api(),
			goldenFile:  "goodRulesWithAnnotations.golden",
			shouldAllow: true,
			description: "ASCII rules should pass with legacy validation",
		},
		{
			name:        "utf8_validation_with_ascii_rules",
			admit:       apiWithUTF8Validation(),
			goldenFile:  "goodRulesWithAnnotations.golden",
			shouldAllow: true,
			description: "ASCII rules should pass with UTF-8 validation",
		},
		{
			name:        "legacy_validation_with_utf8_rules",
			admit:       api(),
			goldenFile:  "goodRulesWithUTF8.golden",
			shouldAllow: false,
			description: "UTF-8 rules should be rejected with legacy validation",
		},
		{
			name:        "utf8_validation_with_utf8_rules",
			admit:       apiWithUTF8Validation(),
			goldenFile:  "goodRulesWithUTF8.golden",
			shouldAllow: true,
			description: "UTF-8 rules should pass with UTF-8 validation",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := server(tt.admit.servePrometheusRulesValidate)
			defer ts.Close()

			resp := sendAdmissionReview(t, ts, golden.Get(t, tt.goldenFile))

			if tt.shouldAllow && !resp.Response.Allowed {
				t.Errorf("%s: Expected admission to be allowed, but it was rejected. Message: %s",
					tt.description,
					resp.Response.Result.Message)
			}

			if !tt.shouldAllow && resp.Response.Allowed {
				t.Errorf("%s: Expected admission to be rejected, but it was allowed", tt.description)
			}
		})
	}
}
