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

package crd

import (
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestPrintAll(t *testing.T) {
	var buf bytes.Buffer
	err := PrintAll(&buf)
	require.NoError(t, err)

	crds := parseCRDs(t, buf.Bytes())
	require.GreaterOrEqual(t, len(crds), 10, "expected at least 10 CRDs")

	// Verify all are valid CRDs
	for _, crd := range crds {
		require.Equal(t, "CustomResourceDefinition", crd.Kind)
		require.Contains(t, crd.Name, "monitoring.coreos.com")
	}
}

func TestPrintAllFull(t *testing.T) {
	var buf bytes.Buffer
	err := PrintAllFull(&buf)
	require.NoError(t, err)

	crds := parseCRDs(t, buf.Bytes())
	require.GreaterOrEqual(t, len(crds), 10, "expected at least 10 full CRDs")

	// Verify all are valid CRDs
	for _, crd := range crds {
		require.Equal(t, "CustomResourceDefinition", crd.Kind)
		require.Contains(t, crd.Name, "monitoring.coreos.com")
	}
}

// TestEphemeralVolumeClaimTemplateMetadata checks that the generated CRDs keep
// the labels and annotations of the volumeClaimTemplate metadata of ephemeral
// volumes. Without them, the API server prunes (or rejects) the fields.
// See https://github.com/prometheus-operator/prometheus-operator/issues/7709.
func TestEphemeralVolumeClaimTemplateMetadata(t *testing.T) {
	for name, printFn := range map[string]func(io.Writer) error{
		"PrintAll":     PrintAll,
		"PrintAllFull": PrintAllFull,
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, printFn(&buf))

			found := map[string]struct{}{}
			for _, crd := range parseCRDs(t, buf.Bytes()) {
				switch crd.Spec.Names.Kind {
				case "Alertmanager", "Prometheus", "PrometheusAgent", "ThanosRuler":
				default:
					continue
				}
				found[crd.Spec.Names.Kind] = struct{}{}

				for _, version := range crd.Spec.Versions {
					spec := version.Schema.OpenAPIV3Schema.Properties["spec"]
					metadata := spec.Properties["volumes"].
						Items.Schema.
						Properties["ephemeral"].
						Properties["volumeClaimTemplate"].
						Properties["metadata"]

					for _, field := range []string{"labels", "annotations"} {
						require.Contains(t, metadata.Properties, field, "%s/%s: spec.volumes[].ephemeral.volumeClaimTemplate.metadata.%s is missing", crd.Spec.Names.Kind, version.Name, field)
					}
				}
			}

			require.Len(t, found, 4, "expected to check the Alertmanager, Prometheus, PrometheusAgent and ThanosRuler CRDs")
		})
	}
}

// parseCRDs parses multi-document YAML into CRD objects.
func parseCRDs(t *testing.T, data []byte) []apiextensionsv1.CustomResourceDefinition {
	t.Helper()

	var crds []apiextensionsv1.CustomResourceDefinition
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)

	for {
		var crd apiextensionsv1.CustomResourceDefinition
		err := decoder.Decode(&crd)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		crds = append(crds, crd)
	}

	return crds
}
