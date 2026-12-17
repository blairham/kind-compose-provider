// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package chaosmesh

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func event(name, kind, obj, typ, reason, msg string, at time.Time) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: Namespace},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: obj, Namespace: Namespace},
		Type:           typ, Reason: reason, Message: msg,
		LastTimestamp: metav1.NewTime(at),
	}
}

const forbidden = `pods "chaos-daemon-x" is forbidden: violates PodSecurity "baseline:latest": privileged`

// What admission refused is a refusal; what is merely slow, or a warning
// about something else, is not.
func TestRefusalsAreOnlyWhatAdmissionRefused(t *testing.T) {
	now := time.Now()
	pending := func(name string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: Namespace},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		}
	}
	running := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "chaos-daemon-z", Namespace: Namespace},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	series := event("h", "Pod", "chaos-daemon-s", corev1.EventTypeWarning, "SyncError", forbidden, time.Time{})
	series.EventTime = metav1.NewMicroTime(now.Add(-time.Minute))
	series.Series = &corev1.EventSeries{Count: 2, LastObservedTime: metav1.NewMicroTime(now)}
	cs := fake.NewClientset(
		pending("chaos-daemon-y"),
		pending("chaos-daemon-s"),
		running,
		series,
		// Refused once, then let through when the vcluster retried.
		event("i", "Pod", "chaos-daemon-z", corev1.EventTypeWarning, "SyncError", forbidden, now),
		// Refused, and since deleted.
		event("j", "Pod", "chaos-daemon-gone", corev1.EventTypeWarning, "SyncError", forbidden, now),
		event("a", "DaemonSet", "chaos-daemon", corev1.EventTypeWarning, "FailedCreate", "Error creating: "+forbidden, now),
		event("a2", "DaemonSet", "chaos-daemon", corev1.EventTypeWarning, "FailedCreate", "Error creating: "+forbidden, now),
		event(
			"b",
			"Pod",
			"chaos-daemon-y",
			corev1.EventTypeWarning,
			"SyncError",
			"Error syncing to physical cluster: "+forbidden,
			now,
		),
		event("c", "ReplicaSet", "ctrl", corev1.EventTypeWarning, "FailedCreate", "exceeded quota: no", now),
		event("d", "Pod", "ctrl-1", corev1.EventTypeWarning, "BackOff", "Back-off pulling image", now),
		event(
			"g",
			"Pod",
			"ctrl-3",
			corev1.EventTypeWarning,
			"SyncError",
			`Error syncing: patch host object: update object: Operation cannot be fulfilled on pods "ctrl-3": the object has been modified`,
			now,
		),
		// A vcluster's RBAC on another kind, seen on a real host.
		event("k", "Service", "chaos-mesh-controller-manager", corev1.EventTypeWarning, "SyncError",
			`Error syncing to host cluster: update object status: services "chaos-mesh-controller-manager" is forbidden: `+
				`User "system:serviceaccount:r:vc-r" cannot update resource "services/status"`, now),
		// A controller forbidden something other than creating pods.
		event("l", "ReplicaSet", "ctrl", corev1.EventTypeWarning, "FailedCreate",
			`Error creating: serviceaccounts "x" is forbidden: not allowed`, now),
		event("e", "Pod", "ctrl-2", corev1.EventTypeNormal, "SyncError", "not a warning", now),
		// An earlier attempt's, from before the namespace's policy was lifted.
		event("f", "DaemonSet", "chaos-old", corev1.EventTypeWarning, "FailedCreate", forbidden, now.Add(-time.Minute)),
	)
	why, err := refusals(context.Background(), cs, Namespace, now.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(why) != 3 || !strings.HasPrefix(why[0], "DaemonSet/chaos-daemon: FailedCreate: ") ||
		!strings.HasPrefix(why[1], "Pod/chaos-daemon-s: SyncError: ") ||
		!strings.HasPrefix(why[2], "Pod/chaos-daemon-y: SyncError: ") {
		t.Errorf("refusals = %q", why)
	}
}

// The install is cut short at the first refusal, and its error quotes it.
func TestARefusalCutsTheWaitShortAndIsQuoted(t *testing.T) {
	pollEvery = 10 * time.Millisecond
	t.Cleanup(func() { pollEvery = 3 * time.Second })
	cs := fake.NewClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "chaos-daemon-y", Namespace: Namespace},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
		event("b", "Pod", "chaos-daemon-y", corev1.EventTypeWarning, "SyncError", forbidden, time.Now().Add(time.Second)),
	)
	ctx := context.Background()
	run, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go watchRefusals(run, cancel, cs, Namespace)
	select {
	case <-run.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("a refusal did not cut the wait short")
	}
	err := explain(ctx, run, cs, errors.New("context canceled"))
	if !errors.Is(err, errRefused) || !strings.Contains(err.Error(), "chaos-daemon is privileged") ||
		!strings.Contains(err.Error(), `violates PodSecurity "baseline:latest"`) {
		t.Errorf("explain = %v", err)
	}
}

// Any other failed wait names each pod that is not ready, and why.
func TestAFailedWaitNamesTheStuckPods(t *testing.T) {
	readyPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ok", Namespace: Namespace},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	pulling := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ctrl-1", Namespace: Namespace},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "no such image"},
				},
			},
		}},
	}
	pending := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "daemon-1", Namespace: Namespace},
		Status:     corev1.PodStatus{Phase: corev1.PodPending},
	}
	old, newer := time.Now().Add(-time.Minute), time.Now()
	objs := []runtime.Object{
		readyPod, pulling, pending,
		event("e1", "Pod", "daemon-1", corev1.EventTypeWarning, "FailedScheduling", "old news", old),
		event("e2", "Pod", "daemon-1", corev1.EventTypeWarning, "FailedScheduling", "0/1 nodes are available", newer),
	}
	cs := fake.NewClientset(objs...)
	ctx := context.Background()
	run, cancel := context.WithCancelCause(ctx)
	cancel(nil)
	err := explain(ctx, run, cs, errors.New("timed out"))
	want := "timed out; not ready: ctrl-1: ImagePullBackOff: no such image; daemon-1: FailedScheduling: 0/1 nodes are available"
	if err.Error() != want {
		t.Errorf("explain = %q\nwant      %q", err, want)
	}
}
