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
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

func (f *fakeKindAWS) PodIdentityCreate(_ context.Context, c kindaws.Cluster, file string, _ func(string)) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var a kindaws.Association
	if err := yaml.Unmarshal(b, &a); err != nil {
		return err
	}
	f.ids++
	a.AssociationID, a.Runtime = fmt.Sprintf("a-%d", f.ids), true
	f.associations = append(f.associations, a)
	f.created = append(f.created, string(b))
	f.calls = append(f.calls, "pod-identity create "+c.Context+" "+a.Namespace+"/"+a.ServiceAccount)
	return nil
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

// The services config with a podIdentity: entry, whose namespace is what
// the file means on EKS.
const piServicesYAML = servicesYAML + `podIdentity:
  - namespace: app
    serviceAccount: data-sync
    roleArn: arn:aws:iam::000000000000:role/data-sync
    s3: {read: [my-bucket]}
`

// hostSA is data-sync's host ServiceAccount, as vcluster names it.
const hostSA = "data-sync-x-chaos-abc-x-chaos-abc"

func newPITest(t *testing.T, s3 bool) *modeTest {
	t.Helper()
	m := newModeTest(t, true)
	if err := os.WriteFile(filepath.Join(m.work, "kind-aws.yml"), []byte(piServicesYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	// What the vcluster's syncer makes once the ServiceAccount exists in it.
	if _, err := m.vc.host.CoreV1().ServiceAccounts("chaos-abc").Create(t.Context(),
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: hostSA, Namespace: "chaos-abc"}},
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if s3 {
		if _, err := m.vc.host.CoreV1().Services("kind-aws").Create(t.Context(),
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: "kind-aws"}},
			metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// On a kind-aws host, the run's vcluster syncs ServiceAccounts, the
// declared ServiceAccount is made in the run's namespace, and its host
// ServiceAccount is associated with the entry's role and grants; the S3
// stand-in is copied in; Teardown deletes the association and only it.
func TestPodIdentityAssociatesTheHostServiceAccount(t *testing.T) {
	m := newPITest(t, true)
	other := kindaws.Association{Namespace: "elsewhere", ServiceAccount: "x", AssociationID: "a-other", Runtime: true}
	m.ka.associations = []kindaws.Association{other}
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if !m.vc.sync || m.vc.fromHost["kind-aws/s3"] != "kind-aws/s3" {
		t.Errorf("vcluster: sync %v, from host %v", m.vc.sync, m.vc.fromHost)
	}
	if _, err := m.ka.cs.CoreV1().
		ServiceAccounts("chaos-abc").
		Get(t.Context(), "data-sync", metav1.GetOptions{}); err != nil {
		t.Errorf("the ServiceAccount in the vcluster: %v", err)
	}
	if len(m.ka.created) != 1 {
		t.Fatalf("pod-identity create calls: %q", m.ka.calls)
	}
	var got map[string]any
	if err := yaml.Unmarshal([]byte(m.ka.created[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got["namespace"] != "chaos-abc" || got["serviceAccount"] != hostSA ||
		got["roleArn"] != "arn:aws:iam::000000000000:role/data-sync" ||
		fmt.Sprint(got["s3"]) != "map[read:[my-bucket]]" {
		t.Errorf("association handed to kind-aws: %v", got)
	}
	// Created before the project: its pods are matched when they start.
	up := slices.Index(m.f.calls, "up")
	if up < 0 || !slices.Contains(m.ka.calls, "pod-identity create kind-lab-aws chaos-abc/"+hostSA) {
		t.Errorf("kind-aws calls %q, kind-compose calls %q", m.ka.calls, m.f.calls)
	}
	m.teardown(t)
	if !slices.Equal(m.ka.associations, []kindaws.Association{other}) {
		t.Errorf("after teardown the host has %+v; want only the other run's", m.ka.associations)
	}
	if _, err := os.Stat(filepath.Join(m.p.StateDir, "runs", "chaos-abc"+podIdentityFile)); err == nil {
		t.Error("the association file outlived the run")
	}
	m.teardown(t) // again: nothing left to delete, no error
}

// Provision stopping after an association was made still has Teardown
// delete it.
func TestFailedProvisionDeletesItsAssociations(t *testing.T) {
	m := newPITest(t, false)
	m.ka.installErr = errors.New("msk did not become ready")
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err == nil {
		t.Fatal("provision succeeded with a failed install")
	}
	if len(m.ka.associations) != 1 || m.vc.fromHost["kind-aws/s3"] != "" {
		t.Fatalf("associations %+v, from host %v", m.ka.associations, m.vc.fromHost)
	}
	m.teardown(t)
	if len(m.ka.associations) != 0 {
		t.Errorf("after teardown: %+v", m.ka.associations)
	}
}

// A ServiceAccount that never reaches the host (a vcluster that does not
// sync them, or names them otherwise) fails the run rather than making an
// association nothing matches.
func TestUnsyncedServiceAccountFails(t *testing.T) {
	m := newPITest(t, false)
	if err := m.vc.host.CoreV1().ServiceAccounts("chaos-abc").Delete(t.Context(), hostSA,
		metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	defer func(d time.Duration) { hostSyncTimeout = d }(hostSyncTimeout)
	hostSyncTimeout = 2 * pollInterval
	_, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"})
	if err == nil || !strings.Contains(err.Error(), hostSA) {
		t.Fatalf("provision = %v; want the missing host ServiceAccount named", err)
	}
	if len(m.ka.created) != 0 {
		t.Errorf("associations made: %q", m.ka.created)
	}
}

// A remote host without kind-aws's Pod Identity gets no ServiceAccount
// sync and no associations; a local one is an error.
func TestHostWithoutPodIdentity(t *testing.T) {
	m := newPITest(t, false)
	m.ka.noPI = true
	pr := &progress{}
	opts := map[string]string{"context": "dev", "services": "kind-aws.yml", "project-directory": "."}
	if _, err := m.p.Provision(t.Context(), provisionRequest(m, opts), pr); err != nil {
		t.Fatal(err)
	}
	if m.vc.sync || len(m.ka.created) != 0 {
		t.Errorf("remote without Pod Identity: sync %v, created %q", m.vc.sync, m.ka.created)
	}
	if !slices.ContainsFunc(pr.steps, func(s string) bool { return strings.Contains(s, "no kind-aws Pod Identity") }) {
		t.Errorf("steps %q do not say why", pr.steps)
	}
	m.teardown(t)

	l := newPITest(t, false)
	l.ka.noPI = true
	if _, err := l.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err == nil ||
		!errors.Is(err, kindaws.ErrNoPodIdentity) {
		t.Fatalf("local without Pod Identity: %v", err)
	}
}

// Without podIdentity: entries nothing about Pod Identity happens.
func TestNoAssociationsNoSync(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err != nil {
		t.Fatal(err)
	}
	if m.vc.sync || slices.ContainsFunc(m.ka.calls, func(c string) bool { return strings.HasPrefix(c, "pod-identity") }) {
		t.Errorf("sync %v, kind-aws calls %q", m.vc.sync, m.ka.calls)
	}
	m.teardown(t)
}
