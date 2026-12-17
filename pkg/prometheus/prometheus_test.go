// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package prometheus

import (
	"bytes"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Every object is the owner's, the cluster-wide RBAC is named after it, and
// nothing of the placeholder is left for the cluster to see.
func TestManifestIsTheOwners(t *testing.T) {
	m := Manifest("k3s-provider")
	if bytes.Contains(m, []byte("__OWNER__")) {
		t.Fatal("the placeholder is left in the manifest")
	}
	docs := bytes.Split(m, []byte("\n---\n"))
	if len(docs) != 7 {
		t.Fatalf("%d objects, want 7", len(docs))
	}
	for _, d := range docs {
		var o struct {
			Kind     string
			Metadata struct {
				Name   string
				Labels map[string]string
			}
		}
		if err := yaml.Unmarshal(d, &o); err != nil {
			t.Fatal(err)
		}
		if o.Metadata.Labels["app.kubernetes.io/managed-by"] != "k3s-provider" {
			t.Errorf("%s %s: managed-by %q", o.Kind, o.Metadata.Name, o.Metadata.Labels["app.kubernetes.io/managed-by"])
		}
		if strings.HasPrefix(o.Kind, "ClusterRole") && o.Metadata.Name != "k3s-provider-prometheus" {
			t.Errorf("%s named %q, want k3s-provider-prometheus", o.Kind, o.Metadata.Name)
		}
	}
	if !bytes.Contains(m, []byte("name: k3s-provider-prometheus}")) {
		t.Error("the binding's roleRef does not name the owner's ClusterRole")
	}
}
