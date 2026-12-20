// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package kindaws

import (
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"
)

// A run's kind-aws.yml is its services file adopting its vcluster: the
// vcluster's context, and where the vcluster runs, so kind-aws makes Pod
// Identity on the host. A context the file had is replaced.
func TestWriteServicesAdoptsTheRunsVCluster(t *testing.T) {
	dir := t.TempDir()
	svc := filepath.Join(dir, "aws.yml")
	if err := os.WriteFile(
		svc,
		[]byte(
			"name: lab\ncontext: elsewhere\ns3:\n  buckets: [b]\npodIdentity:\n  - {namespace: app, serviceAccount: api, roleArn: arn:aws:iam::0:role/api}\n",
		),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "runs", "r.kind-aws.yml")
	if err := WriteServices(out, svc, Adoption{
		VCluster: Cluster{Kubeconfig: "/runs/r.kubeconfig", Context: "vcluster-r"},
		Name:     "r",
		Host:     Cluster{Kubeconfig: "/h", Context: "kind-lab"},
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Name        string           `json:"name"`
		Context     string           `json:"context"`
		Kubeconfig  string           `json:"kubeconfig"`
		VCluster    map[string]any   `json:"vcluster"`
		S3          map[string]any   `json:"s3"`
		PodIdentity []map[string]any `json:"podIdentity"`
	}
	if err := yaml.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "lab" || got.Context != "vcluster-r" || got.Kubeconfig != "/runs/r.kubeconfig" || got.S3 == nil {
		t.Errorf("kind-aws.yml:\n%s", b)
	}
	if len(got.PodIdentity) != 1 || got.PodIdentity[0]["namespace"] != "r" ||
		got.PodIdentity[0]["serviceAccount"] != "api" {
		t.Errorf("podIdentity: %v, want its namespace the run's", got.PodIdentity)
	}
	if got.VCluster["name"] != "r" || got.VCluster["hostContext"] != "kind-lab" ||
		got.VCluster["hostKubeconfig"] != "/h" || got.VCluster["hostNamespace"] != "r" {
		t.Errorf("vcluster: %v", got.VCluster)
	}
}

// The run's kind-compose.yml requires what the pin requires, and the lock
// beside it is the pinned one.
func TestTheTargetUsesThePin(t *testing.T) {
	req, err := Requires()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := req["providers"].(map[string]any)[Address]; !ok {
		t.Errorf("requires = %v, want %s", req, Address)
	}
	dir := t.TempDir()
	if werr := WriteLock(dir); werr != nil {
		t.Fatal(werr)
	}
	got, err := os.ReadFile(filepath.Join(dir, "kind-compose.lock"))
	want, _ := pin.ReadFile("pin/kind-compose.lock")
	if err != nil || string(got) != string(want) {
		t.Errorf("lock = %d bytes (%v), want the pinned %d", len(got), err, len(want))
	}
	env, err := DevOverride(filepath.Join(dir, "dev.yml"), "/opt/kind-aws")
	if err != nil || len(env) != 1 || env[0] != "KIND_COMPOSE_DEV_OVERRIDES="+filepath.Join(dir, "dev.yml") {
		t.Fatalf("env = %v, %v", env, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "dev.yml"))
	if string(b) != "overrides:\n  "+Address+": /opt/kind-aws\n" {
		t.Errorf("dev.yml = %q", b)
	}
}
