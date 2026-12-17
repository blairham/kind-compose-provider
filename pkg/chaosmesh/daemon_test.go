// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package chaosmesh

import (
	"encoding/json"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// daemonSetFrom is the DaemonSet the chart renders from Values: its
// affinity and update strategy, round-tripped through JSON as Helm would.
func daemonSetFrom(t *testing.T, d Daemon) *appsv1.DaemonSet {
	t.Helper()
	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: DaemonSet, Namespace: Namespace}}
	cd, _ := Values(Options{Daemon: d})["chaosDaemon"].(map[string]any)
	if a, ok := cd["affinity"]; ok {
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		ds.Spec.Template.Spec.Affinity = &corev1.Affinity{}
		if err := json.Unmarshal(b, ds.Spec.Template.Spec.Affinity); err != nil {
			t.Fatal(err)
		}
	}
	if s, ok := cd["updateStrategy"].(map[string]any); ok {
		ds.Spec.UpdateStrategy.Type = appsv1.DaemonSetUpdateStrategyType(s["type"].(string)) //nolint:forcetypeassert // ours
	}
	return ds
}

// The chart's default puts the daemon everywhere; DaemonOnNamed starts it on
// no node (a term no node matches), on an affinity, never a node selector,
// which a vcluster would hand to the host as it is, and with OnDelete so a
// node named later restarts no daemon already running.
func TestValuesPlaceTheDaemon(t *testing.T) {
	everywhere := daemonSetFrom(t, DaemonEverywhere)
	if everywhere.Spec.Template.Spec.Affinity != nil || everywhere.Spec.UpdateStrategy.Type != "" {
		t.Errorf("DaemonEverywhere sets placement: %+v", everywhere.Spec)
	}
	named := daemonSetFrom(t, DaemonOnNamed)
	a := named.Spec.Template.Spec.Affinity
	if a == nil || a.NodeAffinity == nil || a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatalf("DaemonOnNamed: no required node affinity: %+v", a)
	}
	terms := a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 || !slices.EqualFunc(terms[0].MatchExpressions, noNode.MatchExpressions,
		func(x, y corev1.NodeSelectorRequirement) bool { return x.Key == y.Key && x.Operator == y.Operator }) {
		t.Errorf("DaemonOnNamed starts with terms %+v, want only the term no node matches", terms)
	}
	if named.Spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType {
		t.Errorf("update strategy %q, want OnDelete", named.Spec.UpdateStrategy.Type)
	}
	cd, _ := Values(Options{Daemon: DaemonOnNamed})["chaosDaemon"].(map[string]any)
	if _, ok := cd["nodeSelector"]; ok {
		t.Error("DaemonOnNamed sets a node selector")
	}
	if cd["runtime"] != "containerd" {
		t.Errorf("placement replaced the runtime: %v", cd)
	}
}

// DaemonOn adds nodes, one exact name each, and never takes one off.
func TestDaemonOnOnlyAdds(t *testing.T) {
	cs := fake.NewClientset(daemonSetFrom(t, DaemonOnNamed))
	get := func() *appsv1.DaemonSet {
		ds, err := cs.AppsV1().DaemonSets(Namespace).Get(t.Context(), DaemonSet, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return ds
	}
	if err := DaemonOn(t.Context(), cs, "worker-2"); err != nil {
		t.Fatal(err)
	}
	if err := DaemonOn(t.Context(), cs, "worker-1"); err != nil {
		t.Fatal(err)
	}
	ds := get()
	if got := DaemonNodes(ds); !slices.Equal(got, []string{"worker-1", "worker-2"}) {
		t.Errorf("daemon on %v, want worker-1 and worker-2", got)
	}
	terms := ds.Spec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 3 || len(terms[0].MatchExpressions) != 1 ||
		terms[0].MatchExpressions[0].Key != noNode.MatchExpressions[0].Key {
		t.Errorf("terms %+v, want the no-node term and one per node", terms)
	}
	for _, term := range terms[1:] {
		if len(term.MatchFields) != 1 || term.MatchFields[0].Key != metav1.ObjectNameField ||
			len(term.MatchFields[0].Values) != 1 {
			t.Errorf("term %+v, want metadata.name In [one node]", term)
		}
	}
	gen := ds.ResourceVersion
	if err := DaemonOn(t.Context(), cs, "worker-1"); err != nil {
		t.Fatal(err)
	}
	if get().ResourceVersion != gen {
		t.Error("naming a node already named updated the DaemonSet")
	}
}
