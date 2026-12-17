// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package chaosmesh

import (
	"context"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// Daemon says where the privileged chaos-daemon runs.
type Daemon int

const (
	// DaemonEverywhere is the chart's default: on every node.
	DaemonEverywhere Daemon = iota
	// DaemonOnNamed starts it on no node; DaemonOn adds nodes to it, one
	// node-affinity term each.
	DaemonOnNamed
)

// DaemonSet is the chart's chaos-daemon DaemonSet, in Namespace.
const DaemonSet = "chaos-daemon"

// noNode is the affinity term DaemonOnNamed starts with: a label no node
// carries. Required node-affinity terms are ORed, so it matches nothing,
// and keeps the list valid (never empty) before any node is named.
var noNode = corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{
	Key: "kind-compose-provider.blairham.github.io/no-node", Operator: corev1.NodeSelectorOpExists,
}}}

// daemonValues are the chart's chaosDaemon values for d, beyond the runtime.
//
// The placement is node affinity on node names, never a label: inside a
// vcluster a pod's node selector reaches the host pod as it is, and a label
// put on a vcluster's node is not on the host's, so the host would never
// schedule it. The DaemonSet controller evaluates the affinity against the
// nodes it sees and then pins each pod with its own metadata.name term, which
// is all the host pod carries. OnDelete: naming another node later adds a
// daemon there and restarts none of the others, mid-fault.
func daemonValues(d Daemon) map[string]any {
	if d != DaemonOnNamed {
		return nil
	}
	return map[string]any{
		"affinity": map[string]any{"nodeAffinity": map[string]any{
			"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
				"nodeSelectorTerms": []any{map[string]any{"matchExpressions": []any{map[string]any{
					"key": noNode.MatchExpressions[0].Key, "operator": string(noNode.MatchExpressions[0].Operator),
				}}}},
			},
		}},
		"updateStrategy": map[string]any{"type": string(appsv1.OnDeleteDaemonSetStrategyType)},
	}
}

// DaemonOn adds nodes to those a DaemonOnNamed chaos-daemon runs on. Nodes
// already named stay; none is ever taken off.
func DaemonOn(ctx context.Context, cs kubernetes.Interface, nodes ...string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		ds, err := cs.AppsV1().DaemonSets(Namespace).Get(ctx, DaemonSet, metav1.GetOptions{})
		if err != nil {
			return err
		}
		named := DaemonNodes(ds)
		all := slices.Clone(named)
		for _, n := range nodes {
			if n != "" && !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
		if len(all) == len(named) {
			return nil
		}
		slices.Sort(all)
		terms := []corev1.NodeSelectorTerm{noNode}
		for _, n := range all {
			terms = append(terms, corev1.NodeSelectorTerm{MatchFields: []corev1.NodeSelectorRequirement{{
				Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{n},
			}}})
		}
		spec := &ds.Spec.Template.Spec
		if spec.Affinity == nil {
			spec.Affinity = &corev1.Affinity{}
		}
		if spec.Affinity.NodeAffinity == nil {
			spec.Affinity.NodeAffinity = &corev1.NodeAffinity{}
		}
		spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: terms,
		}
		if _, err := cs.AppsV1().DaemonSets(Namespace).Update(ctx, ds, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("chaos-daemon on %v: %w", all, err)
		}
		return nil
	})
}

// DaemonNodes are the nodes DaemonOn has named in ds.
func DaemonNodes(ds *appsv1.DaemonSet) []string {
	a := ds.Spec.Template.Spec.Affinity
	if a == nil || a.NodeAffinity == nil || a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		return nil
	}
	var nodes []string
	for _, t := range a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
		for _, f := range t.MatchFields {
			if f.Key == metav1.ObjectNameField && f.Operator == corev1.NodeSelectorOpIn {
				nodes = append(nodes, f.Values...)
			}
		}
	}
	return nodes
}
