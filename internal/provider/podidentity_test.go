// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/blairham/kind-compose-provider/internal/kindaws"
)

func (f *fakeKindAWS) PodIdentityList(_ context.Context, c kindaws.Cluster, ns string) ([]kindaws.Association, error) {
	f.calls = append(f.calls, "pod-identity list "+c.Context+" "+ns)
	if f.noPI {
		return nil, fmt.Errorf("%w: not a kind-aws cluster", kindaws.ErrNoPodIdentity)
	}
	var out []kindaws.Association
	for _, a := range f.associations {
		if ns == "" || a.Namespace == ns {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeKindAWS) PodIdentityDelete(_ context.Context, c kindaws.Cluster, id string, _ func(string)) error {
	f.calls = append(f.calls, "pod-identity delete "+c.Context+" "+id)
	n := len(f.associations)
	f.associations = slices.DeleteFunc(f.associations, func(a kindaws.Association) bool { return a.AssociationID == id })
	if len(f.associations) == n {
		return errors.New("no association " + id)
	}
	return nil
}

// The services config with a podIdentity: entry.
const piServicesYAML = servicesYAML + `podIdentity:
  - namespace: app
    serviceAccount: data-sync
    roleArn: arn:aws:iam::000000000000:role/data-sync
`

func newPITest(t *testing.T) *modeTest {
	t.Helper()
	m := newModeTest(t, true)
	if err := os.WriteFile(filepath.Join(m.work, "kind-aws.yml"), []byte(piServicesYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	return m
}

// A run's services and Pod Identity go through kind-aws's target: the run's
// kind-compose.yml names it, pinned, and its kind-aws.yml adopts the run's
// vcluster and says where that runs, so kind-aws makes the associations on
// the host. The provider only has the vcluster sync ServiceAccounts, and
// makes no association itself.
func TestPodIdentityGoesThroughTheKindAWSTarget(t *testing.T) {
	m := newPITest(t)
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if !m.vc.sync || m.vc.fromHost["kind-aws/s3"] != "" {
		t.Errorf("vcluster: sync %v, from host %v; want a sync and no host S3", m.vc.sync, m.vc.fromHost)
	}
	if slices.ContainsFunc(m.ka.calls, func(c string) bool {
		return strings.HasPrefix(c, "pod-identity") && !strings.HasPrefix(c, "pod-identity list")
	}) {
		t.Errorf("the provider called kind-aws's Pod Identity itself: %q", m.ka.calls)
	}
	runs := filepath.Join(m.p.StateDir, "runs")
	kcYAML, err := os.ReadFile(m.f.projs[0].Config)
	if err != nil {
		t.Fatal(err)
	}
	var proj struct {
		Requires map[string]map[string]string `json:"requires"`
		Targets  map[string]map[string]any    `json:"targets"`
	}
	if err = yaml.Unmarshal(kcYAML, &proj); err != nil {
		t.Fatal(err)
	}
	tg := proj.Targets[modeTarget]
	if tg["provider"] != "kind-aws" || tg["namespace"] != "chaos-abc" ||
		tg["config"] != filepath.Join(runs, "chaos-abc.kind-aws.yml") || tg["context"] != nil ||
		proj.Requires["providers"][kindaws.Address] == "" {
		t.Errorf("run's kind-compose.yml:\n%s", kcYAML)
	}
	if _, err = os.Stat(filepath.Join(runs, "kind-compose.lock")); err != nil {
		t.Errorf("no lock beside the run's kind-compose.yml: %v", err)
	}
	awsYAML, err := os.ReadFile(filepath.Join(runs, "chaos-abc.kind-aws.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"context: vcluster-chaos-abc", "kubeconfig: " + filepath.Join(runs, "chaos-abc.kubeconfig"),
		"hostContext: kind-lab-aws", "hostNamespace: chaos-abc", "name: chaos-abc", "serviceAccount: data-sync",
		"namespace: chaos-abc\n",
	} {
		if !strings.Contains(string(awsYAML), want) {
			t.Errorf("run's kind-aws.yml lacks %q:\n%s", want, awsYAML)
		}
	}
	m.teardown(t)
	if _, err := os.Stat(filepath.Join(runs, "chaos-abc.kind-aws.yml")); err == nil {
		t.Error("the run's kind-aws.yml outlived the run")
	}
}

// What down could not remove (a vcluster that could not be reached, a
// Provision that stopped part way) Teardown deletes from the host: every
// runtime association of the run's host namespace, and only those.
func TestTeardownDeletesWhatTheRunLeftOnTheHost(t *testing.T) {
	m := newPITest(t)
	m.ka.installErr = errors.New("msk did not become ready")
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err == nil {
		t.Fatal("provision succeeded with a failed install")
	}
	left := kindaws.Association{
		Namespace: "chaos-abc", ServiceAccount: "data-sync-x-chaos-abc-x-chaos-abc",
		AssociationID: "a-left", Runtime: true,
	}
	other := kindaws.Association{Namespace: "elsewhere", ServiceAccount: "x", AssociationID: "a-other", Runtime: true}
	declared := kindaws.Association{Namespace: "chaos-abc", ServiceAccount: "y", AssociationID: "a-file"}
	m.ka.associations = []kindaws.Association{left, other, declared}
	m.teardown(t)
	if !slices.Equal(m.ka.associations, []kindaws.Association{other, declared}) {
		t.Errorf("after teardown the host has %+v; want the other run's and the declared one", m.ka.associations)
	}
	m.teardown(t) // again: nothing left to delete, no error
}

// Without podIdentity: entries the vcluster syncs no ServiceAccounts.
func TestNoAssociationsNoSync(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if m.vc.sync {
		t.Error("a vcluster syncing ServiceAccounts for a run with no podIdentity:")
	}
	m.teardown(t)
}

// On a host without kind-aws's Pod Identity, the run syncs no ServiceAccounts
// and its project gets a last compose override: each service running as an
// entry's ServiceAccount takes the entry's static keys from kind-aws-iam,
// keeping its own x-kind-compose, with the run's STS and S3 and its region.
func TestAHostWithoutPodIdentityGetsStaticKeys(t *testing.T) {
	m := newModeTest(t, true)
	yml := piServicesYAML + "s3:\n  buckets: [b]\nregion: eu-west-1\n"
	if err := os.WriteFile(filepath.Join(m.work, "kind-aws.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	m.ka.noPI = true
	m.f.model = `services:
  app:
    image: x
    environment: {AWS_REGION: us-west-2}
    x-kind-compose:
      serviceAccount: data-sync
      tolerations: [{key: k, operator: Exists}]
  other: {image: y}
`
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if m.vc.sync {
		t.Error("a vcluster syncing ServiceAccounts to a host without Pod Identity")
	}
	up := m.f.projs[len(m.f.projs)-1]
	override := filepath.Join(m.p.StateDir, "runs", "chaos-abc"+staticKeysSuffix)
	if len(up.Files) == 0 || up.Files[len(up.Files)-1] != override {
		t.Fatalf("up's files %q do not end with the override", up.Files)
	}
	b, err := os.ReadFile(override)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Services map[string]struct {
			Environment map[string]string `json:"environment"`
			Ext         struct {
				SecretEnv      map[string]map[string]string `json:"secretEnv"`
				ServiceAccount string                       `json:"serviceAccount"`
				Tolerations    []any                        `json:"tolerations"`
			} `json:"x-kind-compose"`
		} `json:"services"`
	}
	if err := yaml.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	app, ok := got.Services["app"]
	if _, other := got.Services["other"]; !ok || other || app.Ext.ServiceAccount != "data-sync" ||
		len(app.Ext.Tolerations) != 1 {
		t.Fatalf("override:\n%s", b)
	}
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		if ref := app.Ext.SecretEnv[k]; ref["secret"] != "kind-aws-iam" || ref["key"] != "chaos-abc.data-sync."+k {
			t.Errorf("secretEnv %s = %v", k, ref)
		}
	}
	want := map[string]string{
		"AWS_ENDPOINT_URL_STS": "http://sts.chaos-abc.svc.cluster.local",
		"AWS_ENDPOINT_URL_S3":  "http://s3.chaos-abc.svc.cluster.local:8333",
	}
	if len(app.Environment) != len(want) || app.Environment["AWS_ENDPOINT_URL_STS"] != want["AWS_ENDPOINT_URL_STS"] ||
		app.Environment["AWS_ENDPOINT_URL_S3"] != want["AWS_ENDPOINT_URL_S3"] {
		t.Errorf("environment = %v, want %v (the service's own AWS_REGION kept)", app.Environment, want)
	}
	m.teardown(t)
	if _, err := os.Stat(override); err == nil {
		t.Error("the override outlived the run")
	}
}

// Keys are made only with s3: or an RDS instance with IAM authentication:
// without either there is nothing to hand over, and no override.
func TestNoKeysNoOverride(t *testing.T) {
	m := newPITest(t)
	m.ka.noPI = true
	m.f.model = "services:\n  app:\n    image: x\n    x-kind-compose: {serviceAccount: data-sync}\n"
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(m.f.calls, "config") {
		t.Errorf("kind-compose config ran with no keys to give: %q", m.f.calls)
	}
	m.teardown(t)
}
