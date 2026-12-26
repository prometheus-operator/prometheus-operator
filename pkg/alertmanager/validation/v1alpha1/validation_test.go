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

package v1alpha1

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1alpha1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1alpha1"
)

func TestValidateMuteTimeIntervalsDuplicateName(t *testing.T) {
	period := func(day monitoringv1alpha1.WeekdayRange) []monitoringv1alpha1.TimeInterval {
		return []monitoringv1alpha1.TimeInterval{{Weekdays: []monitoringv1alpha1.WeekdayRange{day}}}
	}

	_, err := validateMuteTimeIntervals([]monitoringv1alpha1.MuteTimeInterval{
		{Name: "night", TimeIntervals: period("Saturday")},
		{Name: "night", TimeIntervals: period("Sunday")},
	})
	if err == nil || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("expected a duplicate name error, got %v", err)
	}

	if _, err := validateMuteTimeIntervals([]monitoringv1alpha1.MuteTimeInterval{
		{Name: "night", TimeIntervals: period("Saturday")},
		{Name: "day", TimeIntervals: period("Sunday")},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateWebexConfigsRequireAuthorization(t *testing.T) {
	withAuthorization := &monitoringv1alpha1.HTTPConfig{
		Authorization: &monitoringv1.SafeAuthorization{
			Credentials: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "webex"},
				Key:                  "token",
			},
		},
	}

	for _, tc := range []struct {
		name      string
		config    monitoringv1alpha1.WebexConfig
		expectErr bool
	}{
		{
			name:      "no httpConfig",
			config:    monitoringv1alpha1.WebexConfig{RoomID: "room-1"},
			expectErr: true,
		},
		{
			name:      "httpConfig without authorization",
			config:    monitoringv1alpha1.WebexConfig{RoomID: "room-1", HTTPConfig: &monitoringv1alpha1.HTTPConfig{}},
			expectErr: true,
		},
		{
			name:   "httpConfig with authorization",
			config: monitoringv1alpha1.WebexConfig{RoomID: "room-1", HTTPConfig: withAuthorization},
		},
		{
			name: "httpConfig with bearerTokenSecret",
			config: monitoringv1alpha1.WebexConfig{RoomID: "room-1", HTTPConfig: &monitoringv1alpha1.HTTPConfig{
				BearerTokenSecret: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "webex"},
					Key:                  "token",
				},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWebexConfigs([]monitoringv1alpha1.WebexConfig{tc.config})
			if tc.expectErr && err == nil {
				t.Fatal("expected error but got none")
			}
			if !tc.expectErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateMSTeamsV2ConfigsRequireWebhookURL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		config    monitoringv1alpha1.MSTeamsV2Config
		expectErr bool
	}{
		{
			name:      "no webhookURL",
			config:    monitoringv1alpha1.MSTeamsV2Config{},
			expectErr: true,
		},
		{
			name: "webhookURL",
			config: monitoringv1alpha1.MSTeamsV2Config{
				WebhookURL: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "msteams"},
					Key:                  "url",
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMSTeamsV2Configs([]monitoringv1alpha1.MSTeamsV2Config{tc.config})
			if tc.expectErr && err == nil {
				t.Fatal("expected error but got none")
			}
			if !tc.expectErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateEmailConfigThreadingHeaders(t *testing.T) {
	threading := &monitoringv1alpha1.EmailThreadingConfig{ThreadByDate: monitoringv1alpha1.ThreadByDateTypeDaily}

	for _, tc := range []struct {
		name      string
		config    monitoringv1alpha1.EmailConfig
		expectErr bool
	}{
		{
			name: "threading without conflicting headers",
			config: monitoringv1alpha1.EmailConfig{
				To:        new("a"),
				Threading: threading,
				Headers:   []monitoringv1alpha1.KeyValue{{Key: "Subject", Value: "foo"}},
			},
		},
		{
			name: "References header without threading",
			config: monitoringv1alpha1.EmailConfig{
				To:      new("a"),
				Headers: []monitoringv1alpha1.KeyValue{{Key: "References", Value: "foo"}},
			},
		},
		{
			name: "threading with References header",
			config: monitoringv1alpha1.EmailConfig{
				To:        new("a"),
				Threading: threading,
				Headers:   []monitoringv1alpha1.KeyValue{{Key: "References", Value: "foo"}},
			},
			expectErr: true,
		},
		{
			name: "threading with In-Reply-To header",
			config: monitoringv1alpha1.EmailConfig{
				To:        new("a"),
				Threading: threading,
				Headers:   []monitoringv1alpha1.KeyValue{{Key: "in-reply-to", Value: "foo"}},
			},
			expectErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateEmailConfig([]monitoringv1alpha1.EmailConfig{tc.config})
			if tc.expectErr && err == nil {
				t.Fatal("expected error but got none")
			}
			if !tc.expectErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateRouteDurations(t *testing.T) {
	for _, tc := range []struct {
		name  string
		route monitoringv1alpha1.Route
		err   string
	}{
		{
			name: "valid durations",
			route: monitoringv1alpha1.Route{
				GroupWait: new(monitoringv1.NonEmptyDuration("30s")),
				Routes: []apiextensionsv1.JSON{
					{Raw: []byte(`{"groupWait": "0s", "groupInterval": "1h30m", "repeatInterval": "1d"}`)},
				},
			},
		},
		{
			name: "empty duration in child route",
			route: monitoringv1alpha1.Route{
				Routes: []apiextensionsv1.JSON{{Raw: []byte(`{"groupInterval": ""}`)}},
			},
		},
		{
			name: "invalid groupWait in child route",
			route: monitoringv1alpha1.Route{
				Routes: []apiextensionsv1.JSON{{Raw: []byte(`{"groupWait": "foo"}`)}},
			},
			err: "route[0]: invalid 'groupWait'",
		},
		{
			name: "invalid groupInterval in child route",
			route: monitoringv1alpha1.Route{
				Routes: []apiextensionsv1.JSON{{Raw: []byte(`{}`)}, {Raw: []byte(`{"groupInterval": "1.5h"}`)}},
			},
			err: "route[1]: invalid 'groupInterval'",
		},
		{
			name: "invalid repeatInterval in grandchild route",
			route: monitoringv1alpha1.Route{
				Routes: []apiextensionsv1.JSON{{Raw: []byte(`{"routes": [{"repeatInterval": "5"}]}`)}},
			},
			err: "route[0]: route[0]: invalid 'repeatInterval'",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.route.Receiver = "recv"
			err := validateRoute(&tc.route, map[string]struct{}{"recv": {}}, nil, true)
			if tc.err == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("expected error containing %q, got %v", tc.err, err)
			}
		})
	}
}
