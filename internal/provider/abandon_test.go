// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/internal/vcluster"
)

// chaos-lab died: the run this process provisioned goes, without a Teardown
// call, and a run another process recorded stays.
func TestAbandonTearsDownTheRunsHeldHere(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.provision(map[string]string{"context": "dev-eks"}); err != nil {
		t.Fatal(err)
	}
	if err := m.p.saveRecord("chaos-other", record{PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	m.p.Abandon(t.Context())
	if m.hostNamespace(t) || !slices.Contains(m.f.calls, "down") {
		t.Errorf("the run outlived its chaos-lab: kind-compose %v, vcluster %v", m.f.calls, m.vc.calls)
	}
	if _, ctxs := m.userContexts(t); !slices.Equal(ctxs, []string{"mine"}) {
		t.Errorf("user contexts: %v", ctxs)
	}
	runs, err := m.p.Runs()
	if err != nil || len(runs) != 1 || runs[0].ID != "chaos-other" {
		t.Errorf("recorded runs %+v (%v), want only the other process's", runs, err)
	}
	// A run that was torn down is not held: nothing is left to do.
	n := len(m.vc.calls)
	m.p.Abandon(t.Context())
	if len(m.vc.calls) != n {
		t.Errorf("torn down twice: %v", m.vc.calls)
	}
}

// slowVC is a host whose namespace outlasts the time Abandon has, as EKS's
// do.
type slowVC struct{ *fakeVC }

func (v slowVC) Uninstall(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) error {
	if err := v.fakeVC.Uninstall(ctx, h, s); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// When time runs out waiting for the namespace, its deletion was asked for,
// the user's kubeconfig is clean, and the record is kept for teardown.
func TestAbandonAsksForEverythingBeforeItWaits(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.provision(map[string]string{"context": "dev-eks"}); err != nil {
		t.Fatal(err)
	}
	m.p.VClusters = slowVC{m.vc}
	asked := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer close(asked)
		m.p.Abandon(ctx)
	}()
	for m.hostNamespace(t) { // a state, reached without a clock
		select {
		case <-asked:
			t.Fatal("Abandon returned and the namespace's deletion was never asked for")
		default:
		}
	}
	if _, ctxs := m.userContexts(t); !slices.Equal(ctxs, []string{"mine"}) {
		t.Errorf("user contexts while the namespace goes: %v", ctxs)
	}
	cancel()
	<-asked
	runs, err := m.p.Runs()
	if err != nil || len(runs) != 1 || runs[0].Host != "dev-eks" || !runs[0].Live {
		t.Fatalf("recorded runs %+v (%v), want the unconfirmed one", runs, err)
	}
	// Another process finishes it from the record.
	later := &Provider{
		StateDir: m.p.StateDir, CacheDir: m.p.CacheDir, KindCompose: m.p.KindCompose, KindAWS: m.p.KindAWS,
		VClusters: m.vc, Kube: m.p.Kube,
	}
	m.p = later
	m.teardown(t)
	if left, _ := filepath.Glob(
		filepath.Join(later.StateDir, "runs", "*"),
	); len(
		left,
	) != 0 { //nolint:errcheck // a fixed pattern
		t.Errorf("left after teardown: %v", left)
	}
}
