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

package v1beta1

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	monitoringv1beta1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1beta1"
)

type amcfgTestCase struct {
	name      string
	in        *monitoringv1beta1.AlertmanagerConfig
	expectErr bool
}

func TestValidateAlertmanagerConfig(t *testing.T) {
	testCases := []struct {
		name      string
		in        *monitoringv1beta1.AlertmanagerConfig
		expectErr bool
	}{
		{
			name: "Test fail to validate on duplicate receiver",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
						{
							Name: "same",
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate routes - parent route has no receiver",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "will-not-be-found",
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate routes with duplicate groupBy",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "same",
						GroupBy:  []string{"job", "job"},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate routes with exclusive value and other in groupBy",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "same",
						GroupBy:  []string{"job", "..."},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate routes - named mute time interval does not exist",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver:          "same",
						MuteTimeIntervals: []string{"awol"},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate on duplicate time interval",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "same",
					},
					TimeIntervals: []monitoringv1beta1.TimeInterval{
						{
							Name: "night",
							TimeIntervals: []monitoringv1beta1.TimePeriod{
								{Weekdays: []monitoringv1beta1.WeekdayRange{"Saturday"}},
							},
						},
						{
							Name: "night",
							TimeIntervals: []monitoringv1beta1.TimePeriod{
								{Weekdays: []monitoringv1beta1.WeekdayRange{"Sunday"}},
							},
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test happy path",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "same",
						},
						{
							Name: "different",
							OpsGenieConfigs: []monitoringv1beta1.OpsGenieConfig{
								{
									Responders: []monitoringv1beta1.OpsGenieConfigResponder{
										{
											ID:       new("a"),
											Name:     new("b"),
											Username: new("c"),
											Type:     "user",
										},
									},
								},
							},
							SlackConfigs: []monitoringv1beta1.SlackConfig{
								{
									Actions: []monitoringv1beta1.SlackAction{
										{
											Type: "a",
											Text: "b",
											URL:  "https://www.test.com",
											Name: new("c"),
											ConfirmField: &monitoringv1beta1.SlackConfirmationField{
												Text: "d",
											},
										},
									},
									Fields: []monitoringv1beta1.SlackField{
										{
											Title: "a",
											Value: "b",
										},
									},
								},
							},
							WebhookConfigs: []monitoringv1beta1.WebhookConfig{
								{
									URL: new("https://www.test.com"),
									URLSecret: &monitoringv1beta1.SecretKeySelector{
										Name: "creds",
										Key:  "url",
									},
								},
							},
							WeChatConfigs: []monitoringv1beta1.WeChatConfig{
								{
									APIURL: new(monitoringv1beta1.URL("https://test.com")),
								},
							},
							EmailConfigs: []monitoringv1beta1.EmailConfig{
								{
									To:        new("a"),
									Smarthost: new("b:8080"),
									Headers: []monitoringv1beta1.KeyValue{
										{
											Key:   "c",
											Value: "d",
										},
									},
								},
							},
							VictorOpsConfigs: []monitoringv1beta1.VictorOpsConfig{
								{
									RoutingKey: "a",
									CustomFields: []monitoringv1beta1.KeyValue{
										{
											Key:   "b",
											Value: "c",
										},
									},
								},
							},
							PushoverConfigs: []monitoringv1beta1.PushoverConfig{
								{
									UserKey: &monitoringv1beta1.SecretKeySelector{
										Name: "creds",
										Key:  "user",
									},
									Token: &monitoringv1beta1.SecretKeySelector{
										Name: "creds",
										Key:  "token",
									},
									Retry:  new("10m"),
									Expire: new("5m"),
								},
							},
						},
					},
					Route: &monitoringv1beta1.Route{
						Receiver:          "same",
						GroupBy:           []string{"..."},
						MuteTimeIntervals: []string{"weekdays-only"},
					},
					TimeIntervals: []monitoringv1beta1.TimeInterval{
						{
							Name: "weekdays-only",
							TimeIntervals: []monitoringv1beta1.TimePeriod{
								{
									Weekdays: []monitoringv1beta1.WeekdayRange{
										monitoringv1beta1.WeekdayRange("Saturday"),
										monitoringv1beta1.WeekdayRange("Sunday"),
									},
								},
							},
						},
					},
				},
			},
			expectErr: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAlertmanagerConfig(tc.in)
			if tc.expectErr && err == nil {
				t.Error("expected error but got none")
			}

			if err != nil {
				if tc.expectErr {
					return
				}
				t.Errorf("got error but expected none -%s", err.Error())
			}
		})
	}
}

func TestValidateAlertmanagerConfigReceiver(t *testing.T) {
	validationTests := map[string]func() []amcfgTestCase{
		"opsGenie":   opsGenieTestCases,
		"pagerDuty":  pagerDutyTestCases,
		"slack":      slackTestCases,
		"webhook":    webhookTestCases,
		"wechat":     wechatTestCases,
		"email":      emailTestCases,
		"victorops":  victoropsTestCases,
		"pushover":   pushoverTestCases,
		"sns":        snsTestCases,
		"telegram":   telegramTestCases,
		"rocketchat": rocketChatTestCases,
	}

	for name, testCases := range validationTests {
		t.Run(name, runReceiverValidation(testCases()))
	}
}

func baseAlertmanagerConfig(additionalReceiver ...monitoringv1beta1.Receiver) *monitoringv1beta1.AlertmanagerConfig {
	return &monitoringv1beta1.AlertmanagerConfig{
		Spec: monitoringv1beta1.AlertmanagerConfigSpec{
			Receivers: append([]monitoringv1beta1.Receiver{
				{Name: "same"},
			},
				additionalReceiver...,
			),
		},
	}
}

func opsGenieTestCases() []amcfgTestCase {
	opsgenieBaseConfig := func(receeivers ...monitoringv1beta1.OpsGenieConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:            "different",
				OpsGenieConfigs: receeivers,
			},
		)
	}

	return []amcfgTestCase{
		{
			name: "validate opsgenie config - url validation failed",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					APIURL: new(monitoringv1beta1.URL("http://%><invalid.com")),
				},
			),
			expectErr: true,
		},
		{
			name: "validate opsgenie config - url validation success",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					APIURL: new(monitoringv1beta1.URL("https://www.test.com")),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate on opsgenie config - missing required fields in responders",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					Responders: []monitoringv1beta1.OpsGenieConfigResponder{
						{},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate on opsgenie config - responder with id",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					Responders: []monitoringv1beta1.OpsGenieConfigResponder{
						{Type: "team", ID: new("1234abcd")},
					},
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate on opsgenie config - responder with name",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					Responders: []monitoringv1beta1.OpsGenieConfigResponder{
						{Type: "team", Name: new("respondername")},
					},
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate on opsgenie config - responder with username",
			in: opsgenieBaseConfig(
				monitoringv1beta1.OpsGenieConfig{
					Responders: []monitoringv1beta1.OpsGenieConfigResponder{
						{Type: "team", Username: new("responderuser")},
					},
				},
			),
			expectErr: false,
		},
	}
}

func pagerDutyTestCases() []amcfgTestCase {
	pagerDutyBaseConfig := func(receivers ...monitoringv1beta1.PagerDutyConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:             "different",
				PagerDutyConfigs: receivers,
			},
		)
	}

	return []amcfgTestCase{
		{
			name: "validate pagerduty config - url validation failed",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:       new(monitoringv1beta1.URL("http://%><invalid.com")),
					ClientURL: new("http://test.com"),
				},
			),
			expectErr: true,
		},
		{
			name: "validate pagerduty config - client url validation failed",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:       new(monitoringv1beta1.URL("http://test.com")),
					ClientURL: new("http://%><invalid.com"),
				},
			),
			expectErr: true,
		},
		{
			name: "validate pagerduty config - missing routing key and service key",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:       new(monitoringv1beta1.URL("http://test.com")),
					ClientURL: new("http://test.com"),
				},
			),
			expectErr: true,
		},
		{
			name: "validate pagerduty config - service key specified",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:        new(monitoringv1beta1.URL("http://test.com")),
					ClientURL:  new("http://test.com"),
					ServiceKey: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
				},
			),
			expectErr: false,
		},
		{
			name: "validate pagerduty config - invalid link href",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:        new(monitoringv1beta1.URL("http://test.com")),
					ClientURL:  new("http://test.com"),
					ServiceKey: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
					PagerDutyLinkConfigs: []monitoringv1beta1.PagerDutyLinkConfig{
						{
							Href: new("http://%><invalid.com"),
							Text: new("this is a string"),
						},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "validate pagerduty config - invalid image href",
			in: pagerDutyBaseConfig(
				monitoringv1beta1.PagerDutyConfig{
					URL:        new(monitoringv1beta1.URL("http://test.com")),
					ClientURL:  new("http://test.com"),
					ServiceKey: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
					PagerDutyImageConfigs: []monitoringv1beta1.PagerDutyImageConfig{
						{
							Href: new("http://%><invalid.com"),
							Src:  new("this is a string"),
						},
					},
				},
			),
			expectErr: true,
		},
	}
}

func slackTestCases() []amcfgTestCase {
	slackBaseConfig := func(receivers ...monitoringv1beta1.SlackConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:         "different",
				SlackConfigs: receivers,
			},
		)
	}

	return []amcfgTestCase{
		{
			name: "Test validate on slack config - all fields valid",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Type:         "a",
							Text:         "b",
							URL:          "www.test.com",
							Name:         new("c"),
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{Text: "d"},
						},
					},
					Fields: []monitoringv1beta1.SlackField{
						{Title: "a", Value: "b"},
					},
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate on slack config - valid action fields - invalid fields field",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Type:         "a",
							Text:         "b",
							URL:          "www.test.com",
							Name:         new("c"),
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{Text: "d"},
						},
					},
					Fields: []monitoringv1beta1.SlackField{
						{},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on slack config - invalid action fields missing type",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Text:         "b",
							URL:          "www.test.com",
							Name:         new("c"),
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{Text: "d"},
						},
					},
					Fields: []monitoringv1beta1.SlackField{
						{Title: "a", Value: "b"},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on slack config - invalid action fields missing text",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Type:         "a",
							URL:          "www.test.com",
							Name:         new("c"),
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{Text: "d"},
						},
					},
					Fields: []monitoringv1beta1.SlackField{
						{Title: "a", Value: "b"},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on slack config - invalid action fields missing url and name",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Type:         "a",
							Text:         "b",
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{Text: "d"},
						},
					},
					Fields: []monitoringv1beta1.SlackField{
						{Title: "a", Value: "b"},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on slack config - invalid action fields missing text in confirm field",
			in: slackBaseConfig(
				monitoringv1beta1.SlackConfig{
					Actions: []monitoringv1beta1.SlackAction{
						{
							Type:         "a",
							Text:         "b",
							URL:          "www.test.com",
							Name:         new("c"),
							ConfirmField: &monitoringv1beta1.SlackConfirmationField{},
						},
					},
					Fields: []monitoringv1beta1.SlackField{{}},
				},
			),
			expectErr: true,
		},
	}
}

func webhookTestCases() []amcfgTestCase {
	webhookBaseConfig := func(receivers ...monitoringv1beta1.WebhookConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:           "different",
				WebhookConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test fail to validate webhook config - missing required fields",
			in: webhookBaseConfig(
				monitoringv1beta1.WebhookConfig{},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate webhook config - url specified",
			in: webhookBaseConfig(
				monitoringv1beta1.WebhookConfig{
					URL: new("https://webhook.url"),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate webhook config - url secret specified",
			in: webhookBaseConfig(
				monitoringv1beta1.WebhookConfig{
					URLSecret: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate webhook config - invalid url",
			in: webhookBaseConfig(
				monitoringv1beta1.WebhookConfig{
					URL: new("://invalid"),
				},
			),
			expectErr: true,
		},
	}
}

func wechatTestCases() []amcfgTestCase {
	wechatBaseConfig := func(receivers ...monitoringv1beta1.WeChatConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:          "different",
				WeChatConfigs: receivers,
			},
		)
	}

	return []amcfgTestCase{
		{
			name: "Test fail to validate wechat config - invalid URL",
			in: wechatBaseConfig(
				monitoringv1beta1.WeChatConfig{
					APIURL: new(monitoringv1beta1.URL("http://%><invalid.com")),
				},
			),
			expectErr: true,
		},
	}
}

func emailTestCases() []amcfgTestCase {
	emailBaseConfig := func(receivers ...monitoringv1beta1.EmailConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:         "different",
				EmailConfigs: receivers,
			},
		)
	}

	return []amcfgTestCase{
		{
			name: "Test fail to validate email config - missing to field",
			in: emailBaseConfig(
				monitoringv1beta1.EmailConfig{},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate email config - invalid smarthost",
			in: emailBaseConfig(
				monitoringv1beta1.EmailConfig{
					To:        new("a"),
					Smarthost: new("invalid"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate email config - valid smarthost",
			in: emailBaseConfig(
				monitoringv1beta1.EmailConfig{
					To:        new("a"),
					Smarthost: new("smtpserver:587"),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate email config - duplicate headers",
			in: emailBaseConfig(
				monitoringv1beta1.EmailConfig{
					To:        new("a"),
					Smarthost: new("smtpserver:587"),
					Headers: []monitoringv1beta1.KeyValue{
						{Key: "Foo", Value: "bar"},
						{Key: "Foo", Value: "bar"},
					},
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate email config - non-duplicate headers",
			in: emailBaseConfig(
				monitoringv1beta1.EmailConfig{
					To:        new("a"),
					Smarthost: new("smtpserver:587"),
					Headers: []monitoringv1beta1.KeyValue{
						{Key: "Foo1", Value: "bar"},
						{Key: "Foo2", Value: "bar"},
					},
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate email config - threading with References header",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []monitoringv1beta1.EmailConfig{
								{
									To:        new("a"),
									Smarthost: new("smtpserver:587"),
									Threading: &monitoringv1beta1.EmailThreadingConfig{ThreadByDate: monitoringv1beta1.ThreadByDateTypeDaily},
									Headers: []monitoringv1beta1.KeyValue{
										{Key: "References", Value: "bar"},
									},
								},
							},
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test fail to validate email config - threading with In-Reply-To header",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []monitoringv1beta1.EmailConfig{
								{
									To:        new("a"),
									Smarthost: new("smtpserver:587"),
									Threading: &monitoringv1beta1.EmailThreadingConfig{ThreadByDate: monitoringv1beta1.ThreadByDateTypeDaily},
									Headers: []monitoringv1beta1.KeyValue{
										{Key: "in-reply-to", Value: "bar"},
									},
								},
							},
						},
					},
				},
			},
			expectErr: true,
		},
		{
			name: "Test validate email config - References header without threading",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{
							Name: "email",
							EmailConfigs: []monitoringv1beta1.EmailConfig{
								{
									To:        new("a"),
									Smarthost: new("smtpserver:587"),
									Headers: []monitoringv1beta1.KeyValue{
										{Key: "References", Value: "bar"},
									},
								},
							},
						},
					},
				},
			},
			expectErr: false,
		},
	}
}

func victoropsTestCases() []amcfgTestCase {
	victoropsBaseConfig := func(receivers ...monitoringv1beta1.VictorOpsConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:             "different",
				VictorOpsConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test fail to validate VictorOpsConfigs - missing routing key",
			in: victoropsBaseConfig(
				monitoringv1beta1.VictorOpsConfig{},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate VictorOpsConfigs - reservedFields",
			in: victoropsBaseConfig(
				monitoringv1beta1.VictorOpsConfig{
					RoutingKey: "a",
					CustomFields: []monitoringv1beta1.KeyValue{
						{
							Key:   "routing_key",
							Value: "routing_key",
						},
					},
				},
			),
			expectErr: true,
		},
	}
}

func pushoverTestCases() []amcfgTestCase {
	pushoverBaseConfig := func(receivers ...monitoringv1beta1.PushoverConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:            "different",
				PushoverConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test validate PushoverConfigs - userKey and token are specified",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate PushoverConfigs - userKeyFile and tokenFile are specified",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKeyFile: new("/path/user_key_file"),
					TokenFile:   new("/path/token_file"),
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate PushoverConfigs - userKeyFile and token are specified",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKeyFile: new("/path/user_key_file"),
					Token:       &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate PushoverConfigs - userKey and tokenFile are specified",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					TokenFile: new("/path/token_file"),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate PushoverConfigs - empty config",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate PushoverConfigs - missing token and tokenFile",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate PushoverConfigs - token and tokenFile has been configured",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:     &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					TokenFile: new("/path/token_file"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate PushoverConfigs - missing userKey and userKeyFile",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					Token: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate PushoverConfigs - userKey and userKeyFile has been configured",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey:     &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					UserKeyFile: new("/path/user_key_file"),
					Token:       &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate PushoverConfigs - html is true, no monospace",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					HTML:    new(true),
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate PushoverConfigs - monospace is true, no html",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:     &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Monospace: new(true),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate PushoverConfigs - html and monospace are both true",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:     &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					HTML:      new(true),
					Monospace: new(true),
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate PushoverConfigs - correct url",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					HTML:    new(true),
					URL:     "https://pushover.url",
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate PushoverConfigs - invalid url",
			in: pushoverBaseConfig(
				monitoringv1beta1.PushoverConfig{
					UserKey: &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					Token:   &monitoringv1beta1.SecretKeySelector{Name: "creds", Key: "user"},
					HTML:    new(true),
					URL:     "http://%><invalid.com",
				},
			),
			expectErr: true,
		},
	}
}

func snsTestCases() []amcfgTestCase {
	snsBaseConfig := func(receivers ...monitoringv1beta1.SNSConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:       "different",
				SNSConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test fail to validate SNSConfigs - valid",
			in: snsBaseConfig(
				monitoringv1beta1.SNSConfig{
					PhoneNumber: new("+13324653687"),
				},
			),
			expectErr: false,
		},
		{
			name: "Test fail to validate SNSConfigs - invalid no required field",
			in: snsBaseConfig(
				monitoringv1beta1.SNSConfig{
					ApiURL: new("http://sns.api.url"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate SNSConfigs - invalid URL",
			in: snsBaseConfig(
				monitoringv1beta1.SNSConfig{
					PhoneNumber: new("+13324653687"),
					ApiURL:      new("http://%><invalid.com"),
				},
			),
			expectErr: true,
		},
	}
}

func telegramTestCases() []amcfgTestCase {
	telegramBaseConfig := func(receivers ...monitoringv1beta1.TelegramConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:            "different",
				TelegramConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test fail to validate telegram config - missing chatID",
			in: telegramBaseConfig(
				monitoringv1beta1.TelegramConfig{
					BotToken: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate telegram config - both botToken and botTokenFile specified",
			in: telegramBaseConfig(
				monitoringv1beta1.TelegramConfig{
					BotToken:     &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
					BotTokenFile: new("/etc/secrets/bot-token"),
					ChatID:       12345,
				},
			),
			expectErr: true,
		},
		{
			name: "Test fail to validate telegram config - invalid apiURL",
			in: telegramBaseConfig(
				monitoringv1beta1.TelegramConfig{
					APIURL:   new(monitoringv1beta1.URL("http://%><invalid.com")),
					BotToken: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
					ChatID:   12345,
				},
			),
			expectErr: true,
		},
		{
			name: "Test happy path telegram config - botToken specified",
			in: telegramBaseConfig(
				monitoringv1beta1.TelegramConfig{
					APIURL:   new(monitoringv1beta1.URL("https://api.telegram.org")),
					BotToken: &monitoringv1beta1.SecretKeySelector{Name: "foo", Key: "bar"},
					ChatID:   12345,
				},
			),
			expectErr: false,
		},
		{
			name: "Test happy path telegram config - botTokenFile specified",
			in: telegramBaseConfig(
				monitoringv1beta1.TelegramConfig{
					BotTokenFile: new("/etc/secrets/bot-token"),
					ChatID:       12345,
				},
			),
			expectErr: false,
		},
	}
}

func rocketChatTestCases() []amcfgTestCase {
	rocketChatBaseConfig := func(receivers ...monitoringv1beta1.RocketChatConfig) *monitoringv1beta1.AlertmanagerConfig {
		return baseAlertmanagerConfig(
			monitoringv1beta1.Receiver{
				Name:              "different",
				RocketChatConfigs: receivers,
			},
		)
	}
	return []amcfgTestCase{
		{
			name: "Test validate on rocketchat config - valid",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{},
			),
			expectErr: false,
		},
		{
			name: "Test validate on rocketchat config - valid URLs",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					APIURL:   new(monitoringv1beta1.URL("http://rocketchat.api.url")),
					IconURL:  new("{{ .labels.url }}"),
					ImageURL: new("{{ .labels.url }}"),
					ThumbURL: new("{{ .labels.url }}"),
					Actions: []monitoringv1beta1.RocketChatActionConfig{
						{
							URL: new("{{ .labels.url }}"),
						},
					},
				},
			),
			expectErr: false,
		},
		{
			name: "Test validate on rocketchat config - invalid API URL",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					APIURL: new(monitoringv1beta1.URL("http://%><invalid.com")),
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on rocketchat config - invalid icon URL",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					IconURL: new("{{ .labels.url"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on rocketchat config - invalid image URL",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					ImageURL: new("{{ .labels.url"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on rocketchat config - invalid thumb URL",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					ThumbURL: new("{{ .labels.url"),
				},
			),
			expectErr: true,
		},
		{
			name: "Test validate on rocketchat config - invalid action URL",
			in: rocketChatBaseConfig(
				monitoringv1beta1.RocketChatConfig{
					Actions: []monitoringv1beta1.RocketChatActionConfig{
						{
							URL: new("{{ .labels.url"),
						},
					},
				},
			),
			expectErr: true,
		},
	}
}

func TestValidateRouteLabels(t *testing.T) {
	testCases := []struct {
		name      string
		in        *monitoringv1beta1.AlertmanagerConfig
		expectErr bool
	}{
		{
			name: "route with valid labels",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{Name: "test"},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "test",
						Labels: []monitoringv1beta1.KeyValue{
							{Key: "severity", Value: "critical"},
							{Key: "team", Value: "platform"},
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "route with valid template labels",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{Name: "test"},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "test",
						Labels: []monitoringv1beta1.KeyValue{
							{Key: "environment", Value: "{{ .Labels.env }}"},
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "route with unclosed template label accepted (rendered by Alertmanager at runtime)",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{Name: "test"},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "test",
						Labels: []monitoringv1beta1.KeyValue{
							{Key: "environment", Value: "{{ .Labels.env"},
						},
					},
				},
			},
			expectErr: false,
		},
		{
			name: "route with no labels",
			in: &monitoringv1beta1.AlertmanagerConfig{
				Spec: monitoringv1beta1.AlertmanagerConfigSpec{
					Receivers: []monitoringv1beta1.Receiver{
						{Name: "test"},
					},
					Route: &monitoringv1beta1.Route{
						Receiver: "test",
					},
				},
			},
			expectErr: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAlertmanagerConfig(tc.in)
			if tc.expectErr && err == nil {
				t.Error("expected error but got none")
			}

			if err != nil {
				if tc.expectErr {
					return
				}
				t.Errorf("got error but expected none -%s", err.Error())
			}
		})
	}
}

func TestValidateWebexConfigsRequireAuthorization(t *testing.T) {
	withAuthorization := &monitoringv1beta1.HTTPConfig{
		Authorization: &monitoringv1.SafeAuthorization{
			Credentials: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "webex"},
				Key:                  "token",
			},
		},
	}

	for _, tc := range []struct {
		name      string
		config    monitoringv1beta1.WebexConfig
		expectErr bool
	}{
		{
			name:      "no httpConfig",
			config:    monitoringv1beta1.WebexConfig{RoomID: "room-1"},
			expectErr: true,
		},
		{
			name:      "httpConfig without authorization",
			config:    monitoringv1beta1.WebexConfig{RoomID: "room-1", HTTPConfig: &monitoringv1beta1.HTTPConfig{}},
			expectErr: true,
		},
		{
			name:   "httpConfig with authorization",
			config: monitoringv1beta1.WebexConfig{RoomID: "room-1", HTTPConfig: withAuthorization},
		},
		{
			name: "httpConfig with bearerTokenSecret",
			config: monitoringv1beta1.WebexConfig{RoomID: "room-1", HTTPConfig: &monitoringv1beta1.HTTPConfig{
				BearerTokenSecret: &monitoringv1beta1.SecretKeySelector{
					Name: "webex",
					Key:  "token",
				},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWebexConfigs([]monitoringv1beta1.WebexConfig{tc.config})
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
		config    monitoringv1beta1.MSTeamsV2Config
		expectErr bool
	}{
		{
			name:      "no webhookURL",
			config:    monitoringv1beta1.MSTeamsV2Config{},
			expectErr: true,
		},
		{
			name: "webhookURL",
			config: monitoringv1beta1.MSTeamsV2Config{
				WebhookURL: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "msteams"},
					Key:                  "url",
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMSTeamsV2Configs([]monitoringv1beta1.MSTeamsV2Config{tc.config})
			if tc.expectErr && err == nil {
				t.Fatal("expected error but got none")
			}
			if !tc.expectErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func runReceiverValidation(testCases []amcfgTestCase) func(t *testing.T) {
	return func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				err := ValidateAlertmanagerConfig(tc.in)
				if tc.expectErr && err == nil {
					t.Error("expected error but got none")
				}

				if err != nil {
					if tc.expectErr {
						return
					}
					t.Errorf("got error but expected none -%s", err.Error())
				}
			})
		}
	}
}
