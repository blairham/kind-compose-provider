// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/blairham/kind-compose-provider/internal/chaosmesh"
)

func pod(ns, name, node string, edit ...func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	for _, e := range edit {
		e(p)
	}
	return p
}

func ownedByDaemonSet(p *corev1.Pod) {
	p.OwnerReferences = []metav1.OwnerReference{{Kind: "DaemonSet", Name: "x", APIVersion: "apps/v1"}}
}

func daemon(node string, ready bool) *corev1.Pod {
	return pod(chaosmesh.Namespace, "chaos-daemon-"+node, node, ownedByDaemonSet, func(p *corev1.Pod) {
		p.Labels = map[string]string{"app.kubernetes.io/component": chaosmesh.DaemonSet}
		st := corev1.ConditionFalse
		if ready {
			st = corev1.ConditionTrue
		}
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: st}}
	})
}

// The run's pods are its namespace's, scheduled and still running, and not
// a DaemonSet's.
func TestRunPod(t *testing.T) {
	for _, tc := range []struct {
		pod  *corev1.Pod
		name string
		want bool
	}{
		{name: "the project's", pod: pod("chaos-abc", "api-1", "w2"), want: true},
		{name: "unscheduled", pod: pod("chaos-abc", "api-1", ""), want: false},
		{name: "another namespace", pod: pod("monitoring", "prometheus-relay", "w1"), want: false},
		{name: "Chaos Mesh's", pod: pod(chaosmesh.Namespace, "chaos-controller-manager", "w3"), want: false},
		{name: "the vcluster's DNS", pod: pod(metav1.NamespaceSystem, "coredns", "w3"), want: false},
		{name: "a DaemonSet's", pod: pod("chaos-abc", "agent", "w3", ownedByDaemonSet), want: false},
		{name: "finished", pod: pod("chaos-abc", "job", "w3", func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }), want: false},
		{name: "failed", pod: pod("chaos-abc", "job", "w3", func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }), want: false},
		{name: "going", pod: pod("chaos-abc", "api-1", "w3", func(p *corev1.Pod) { p.DeletionTimestamp = &metav1.Time{} }), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if node, ok := runPod(tc.pod, "chaos-abc"); ok != tc.want || (ok && node != tc.pod.Spec.NodeName) {
				t.Errorf("runPod = %q, %v; want %v", node, ok, tc.want)
			}
		})
	}
}

// As run pods land, their nodes are named to the daemon, and only theirs:
// a node with only Chaos Mesh's or another namespace's pods gets none.
func TestMarkRunNodesNamesOnlyTheRunsNodes(t *testing.T) {
	cs := fake.NewClientset(
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: chaosmesh.DaemonSet, Namespace: chaosmesh.Namespace}},
	)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { markRunNodes(ctx, cs, "chaos-abc"); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	for _, p := range []*corev1.Pod{
		pod(chaosmesh.Namespace, "chaos-controller-manager", "w3"),
		pod("monitoring", "prometheus-relay", "w1"),
		pod("chaos-abc", "api-1", "w2"),
	} {
		if _, err := cs.CoreV1().Pods(p.Namespace).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	named := func() []string {
		ds, err := cs.AppsV1().DaemonSets(chaosmesh.Namespace).Get(ctx, chaosmesh.DaemonSet, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return chaosmesh.DaemonNodes(ds)
	}
	waitFor := func(want []string) {
		t.Helper()
		err := wait.PollUntilContextTimeout(ctx, 10*time.Millisecond, 10*time.Second, true,
			func(context.Context) (bool, error) { return slices.Equal(named(), want), nil })
		if err != nil {
			t.Fatalf("daemon named on %v, want %v", named(), want)
		}
	}
	waitFor([]string{"w2"})

	// A pod moves: its new node is added, and the old one stays.
	if err := cs.CoreV1().Pods("chaos-abc").Delete(ctx, "api-1", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CoreV1().
		Pods("chaos-abc").
		Create(ctx, pod("chaos-abc", "api-1b", "w4"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor([]string{"w2", "w4"})
}

// Provision waits for a ready daemon on every node a run pod is on, and no
// other.
func TestWithoutDaemon(t *testing.T) {
	cs := fake.NewClientset(
		pod("chaos-abc", "api-1", "w1"), pod("chaos-abc", "api-2", "w2"), pod("chaos-abc", "api-3", "w2"),
		pod(chaosmesh.Namespace, "chaos-controller-manager", "w3"),
		daemon("w1", true), daemon("w2", false),
	)
	got, err := withoutDaemon(t.Context(), cs, "chaos-abc")
	if err != nil || !slices.Equal(got, []string{"w2"}) {
		t.Fatalf("withoutDaemon = %v, %v; want [w2], whose daemon is not ready", got, err)
	}
	ds, _ := cs.CoreV1().Pods(chaosmesh.Namespace).Get(t.Context(), "chaos-daemon-w2", metav1.GetOptions{})
	ds.Status.Conditions[0].Status = corev1.ConditionTrue
	if _, err := cs.CoreV1().Pods(chaosmesh.Namespace).UpdateStatus(t.Context(), ds, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := daemonsReady(t.Context(), cs, "chaos-abc"); err != nil {
		t.Errorf("daemonsReady with a ready daemon on w1 and w2: %v", err)
	}
}

// A mode run is not handed over until a daemon is ready where its pods are:
// Provision says which node has none.
func TestModeProvisionWaitsForTheDaemons(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.ka.cs.CoreV1().Pods("chaos-abc").Create(t.Context(), pod("chaos-abc", "api-1", "w1"),
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := m.p.Provision(ctx, provisionRequest(m, map[string]string{"cluster": "lab-aws", "prometheus": "false"}),
		&progress{})
	if err == nil || !strings.Contains(err.Error(), "chaos-daemon not ready on w1") {
		t.Errorf("Provision = %v; want it to wait for a daemon on w1", err)
	}
	m.teardown(t)
}
