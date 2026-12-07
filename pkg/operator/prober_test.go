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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestProbers(t *testing.T) {
	for _, tc := range []struct {
		code int
		err  bool
	}{
		{
			code: http.StatusOK,
			err:  false,
		},
		{
			code: http.StatusServiceUnavailable,
			err:  true,
		},
	} {
		for _, p := range []struct {
			name   string
			prober func(string) string
		}{
			{
				name:   "curl",
				prober: curlProber,
			},
			{
				name:   "wget",
				prober: wgetProber,
			},
		} {
			t.Run(fmt.Sprintf("%d-%s", tc.code, p.name), func(t *testing.T) {
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.code)
				}))
				defer ts.Close()

				args := strings.Split(p.prober(ts.URL), " ")
				if _, err := exec.LookPath(args[0]); err != nil {
					t.Skipf("%s: %v", args[0], err)
				}

				cmd := exec.Command(args[0], args[1:]...)
				b, err := cmd.CombinedOutput()
				if tc.err {
					if err == nil {
						t.Logf("%s: %s", strings.Join(args, " "), string(b))
					}
					require.Error(t, err)
					return
				}

				if err != nil {
					t.Logf("%s: %s", strings.Join(args, " "), string(b))
				}
				require.NoError(t, err)
			})
		}
	}
}

func TestExecActionUsesShellCurlOrWget(t *testing.T) {
	got := ExecAction("http://localhost:9090/-/healthy")
	require.Equal(t, []string{"sh", "-c"}, got.Command[:2])
	require.Contains(t, got.Command[2], "curl --fail http://localhost:9090/-/healthy")
	require.Contains(t, got.Command[2], "wget -q -O /dev/null http://localhost:9090/-/healthy")
}

func TestExecActionSkipsTLSVerification(t *testing.T) {
	got := ExecAction("https://localhost:9090/-/ready")
	require.Contains(t, got.Command[2], "curl --fail --insecure https://localhost:9090/-/ready")
	require.Contains(t, got.Command[2], "wget -q -O /dev/null --no-check-certificate https://localhost:9090/-/ready")
}

func TestPromtoolExecAction(t *testing.T) {
	for _, tc := range []struct {
		url   string
		check string
	}{
		{url: "http://localhost:9090/-/healthy", check: "healthy"},
		{url: "http://localhost:9090/-/ready", check: "ready"},
		{url: "http://localhost:9090/prometheus/-/ready", check: "ready"},
	} {
		t.Run(tc.check+"-"+tc.url, func(t *testing.T) {
			got := PromtoolExecAction(tc.url, "")
			require.Equal(t, &corev1.ExecAction{
				Command: []string{
					"promtool",
					"check",
					tc.check,
					"--url",
					strings.Split(tc.url, "/-/")[0],
				},
			}, got)
		})
	}
}
