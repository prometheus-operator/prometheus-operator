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

package validation

import (
	"errors"
	"net/url"
	"testing"

	"github.com/prometheus/alertmanager/config/common"
	"github.com/stretchr/testify/require"
)

func TestValidateUrl(t *testing.T) {
	tests := []struct {
		name         string
		in           string
		expectErr    bool
		expectResult func() *common.URL
	}{
		{
			name:      "invalid url",
			in:        "https://!^example.com",
			expectErr: true,
		},
		{
			name:      "missing host",
			in:        "http://",
			expectErr: true,
		},
		{
			name:      "missing scheme",
			in:        "example.com",
			expectErr: true,
		},
		{
			name:      "invalid scheme",
			in:        "tcp://example.com",
			expectErr: true,
		},
		{
			name: "valid URL",
			in:   "https://u:p@example.com",
			expectResult: func() *common.URL {
				u, _ := url.Parse("https://u:p@example.com")
				return &common.URL{URL: u}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := ValidateURL(tc.in)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			res := tc.expectResult()
			require.Equal(t, u.String(), res.String())
		})
	}
}
func TestValidateSecretUrl(t *testing.T) {
	tests := []struct {
		name         string
		in           string
		expectErr    bool
		expectResult func() *common.URL
	}{
		{
			name:      "invalid URL",
			in:        "https://!^example.com",
			expectErr: true,
		},
		{
			name:      "missing host",
			in:        "http://",
			expectErr: true,
		},
		{
			name:      "missing scheme",
			in:        "example.com",
			expectErr: true,
		},
		{
			name:      "invalid scheme",
			in:        "tcp://example.com",
			expectErr: true,
		},
		{
			name: "Test happy path",
			in:   "https://u:p@example.com",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSecretURL(tc.in)
			if tc.expectErr {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestValidateTemplateURL(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		err  bool
	}{
		{
			name: "plain URL",
			url:  "https://example.com",
		},
		{
			name: "invalid URL",
			url:  "not-a-valid-url",
			err:  true,
		},
		{
			name: "template with field access",
			url:  `{{ .CommonAnnotations.client }}`,
		},
		// URL templates are parsed with a bare text/template, matching
		// Alertmanager's own load-time parse which rejects templates calling
		// Alertmanager functions (see
		// https://github.com/prometheus/alertmanager/issues/5777).
		{
			name: "template with toUpper",
			url:  `https://example.com/{{ .CommonLabels.namespace | toUpper }}`,
			err:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTemplateURL(tc.url)
			if tc.err {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("expected no error but got: %s", err)
			}
		})
	}
}

func TestFieldErrorHelpers(t *testing.T) {
	sentinel := errors.New("boom")

	require.NoError(t, WrapWithField("spec", nil))

	plain := WrapWithField("", sentinel)
	require.Equal(t, sentinel, plain)

	wrapped := WrapWithField("apiURL", sentinel)
	require.EqualError(t, wrapped, "boom")
	require.ErrorIs(t, wrapped, sentinel)

	nested := WrapWithField("receivers[0].wechatConfigs[0]", wrapped)
	var fieldErr *FieldError
	require.ErrorAs(t, nested, &fieldErr)
	require.Equal(t, "receivers[0].wechatConfigs[0].apiURL", fieldErr.Field)
	require.EqualError(t, nested, "boom")
	require.ErrorIs(t, nested, sentinel)

	type sampleCfg struct {
		fail bool
	}
	err := ValidateConfigSlice("webhookConfigs", []sampleCfg{{}, {fail: true}}, func(c sampleCfg) error {
		if c.fail {
			return ValidateHTTPConfig(func() error {
				return errors.New("bad tls")
			})
		}
		return nil
	})
	require.ErrorAs(t, err, &fieldErr)
	require.Equal(t, "webhookConfigs[1].httpConfig", fieldErr.Field)
	require.EqualError(t, err, "'webhookConfigs'[1]: 'httpConfig': bad tls")
}
