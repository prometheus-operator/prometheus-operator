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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation"
)

func TestUniqueVolumeName(t *testing.T) {
	cases := []struct {
		prefix   string
		name     string
		expected string
		err      bool
	}{
		{
			name:     "@$!!@$%!#$%!#$%!#$!#$%%$#@!#",
			expected: "",
			err:      true,
		},
		{
			name:     "NAME",
			expected: "name-4cfd3574",
		},
		{
			name:     "foo--",
			expected: "foo-e705c7c8",
		},
		{
			name:     "foo^%#$bar",
			expected: "foo-bar-f3e212b1",
		},
		{
			name:     "fOo^%#$bar",
			expected: "foo-bar-ee5c3c18",
		},
		{
			name: strings.Repeat("a", validation.DNS1123LabelMaxLength*2),
			expected: strings.Repeat("a", validation.DNS1123LabelMaxLength-9) +
				"-4ed69ce2",
		},
		{
			prefix:   "with-prefix",
			name:     "name",
			expected: "with-prefix-name-6c5f7b2e",
		},
		{
			prefix:   "with-prefix-",
			name:     "name",
			expected: "with-prefix-name-6c5f7b2e",
		},
		{
			prefix:   "with-prefix",
			name:     strings.Repeat("a", validation.DNS1123LabelMaxLength*2),
			expected: "with-prefix-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-4ed69ce2",
		},
	}

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rn := ResourceNamer{prefix: c.prefix}

			out, err := rn.UniqueDNS1123Label(c.name)
			if c.err {
				if err == nil {
					t.Errorf("expecting error, got nil")
				}
				return
			}

			if err != nil {
				t.Errorf("expecting no error, got %v", err)
			}

			if c.expected != out {
				t.Errorf("expected test case %d to be %q but got %q", i, c.expected, out)
			}
		})
	}
}

func TestDNS1123VolumeName(t *testing.T) {
	short := "prometheus-foo-rulefiles-0"
	got, err := DNS1123VolumeName(short)
	require.NoError(t, err)
	require.Equal(t, short, got)

	long0 := "prometheus-" + strings.Repeat("a", 50) + "-rulefiles-0"
	long1 := "prometheus-" + strings.Repeat("a", 50) + "-rulefiles-1"
	vol0, err := DNS1123VolumeName(long0)
	require.NoError(t, err)
	vol1, err := DNS1123VolumeName(long1)
	require.NoError(t, err)
	require.Empty(t, validation.IsDNS1123Label(vol0))
	require.Empty(t, validation.IsDNS1123Label(vol1))
	require.NotEqual(t, vol0, vol1)
	require.NotEqual(t, long0, vol0)

	dotted := "prometheus-foo.bar-rulefiles-0"
	require.NotEmpty(t, validation.IsDNS1123Label(dotted))
	require.Empty(t, validation.IsDNS1123Subdomain(dotted))
	dottedVol, err := DNS1123VolumeName(dotted)
	require.NoError(t, err)
	require.Empty(t, validation.IsDNS1123Label(dottedVol))
	require.NotEqual(t, dotted, dottedVol)
	require.NotContains(t, dottedVol, ".")

	exact := strings.Repeat("a", validation.DNS1123LabelMaxLength)
	exactVol, err := DNS1123VolumeName(exact)
	require.NoError(t, err)
	require.Equal(t, exact, exactVol)

	over := exact + "a"
	require.Len(t, over, validation.DNS1123LabelMaxLength+1)
	overVol, err := DNS1123VolumeName(over)
	require.NoError(t, err)
	require.Empty(t, validation.IsDNS1123Label(overVol))
	require.NotEqual(t, over, overVol)
	require.NotEqual(t, exactVol, overVol)
}

func TestUniqueVolumeNameCollision(t *testing.T) {
	// a<63>-foo
	foo := strings.Repeat("a", validation.DNS1123LabelMaxLength) + "foo"
	// a<63>-bar
	bar := strings.Repeat("a", validation.DNS1123LabelMaxLength) + "bar"

	rn := ResourceNamer{}

	fooSanitized, err := rn.UniqueDNS1123Label(foo)
	if err != nil {
		t.Errorf("expecting no error, got %v", err)
	}

	barSanitized, err := rn.UniqueDNS1123Label(bar)
	if err != nil {
		t.Errorf("expecting no error, got %v", err)
	}

	require.NotEqual(t, fooSanitized, barSanitized, "expected sanitized volume name of %q and %q to be different but got %q", foo, bar, fooSanitized)
}

func TestDNS1123Label(t *testing.T) {
	cases := []struct {
		name     string
		prefix   string
		input    string
		expected string
		wantErr  bool
	}{
		{
			name:     "short name with prefix",
			prefix:   "secret",
			input:    "my-secret",
			expected: "secret-my-secret",
		},
		{
			name:     "truncation landing on hyphen with prefix",
			prefix:   "secret",
			input:    strings.Repeat("a", 55) + "-tail",
			expected: "secret-" + strings.Repeat("a", 55),
		},
		{
			name:     "truncation landing on hyphen without prefix",
			input:    strings.Repeat("a", 62) + "-extra",
			expected: strings.Repeat("a", 62),
		},
		{
			name:     "truncation landing on multiple hyphens",
			input:    strings.Repeat("a", 60) + "---extra",
			expected: strings.Repeat("a", 60),
		},
		{
			name:     "truncation landing on dot sanitized to hyphen",
			input:    strings.Repeat("a", 62) + ".domain",
			expected: strings.Repeat("a", 62),
		},
		{
			name:    "only invalid characters",
			input:   "@$!!",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rn := NewResourceNamerWithPrefix(tc.prefix)
			got, err := rn.DNS1123Label(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
			require.Empty(t, validation.IsDNS1123Label(got))
		})
	}
}

func TestHashSuffix(t *testing.T) {
	require.Equal(t, "-00000000", hashSuffix(0))
	require.Equal(t, "-00001234", hashSuffix(0x1234))
	require.Equal(t, "-12345678", hashSuffix(0x0123456789abcdef))
	require.Equal(t, "-4cfd3574", hashSuffix(0x4cfd357400000000))
}
