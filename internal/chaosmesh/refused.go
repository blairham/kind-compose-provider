// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package chaosmesh

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// kindPod is the kind events name a pod by.
const kindPod = "Pod"

// pollEvery is how often an install looks for a refusal.
var pollEvery = 3 * time.Second

// errRefused is the cause an install is cut short with when the cluster
// refuses Chaos Mesh's pods: no amount of waiting makes them start.
var errRefused = errors.New("refused")

// refusedError is a refusal, quoted.
type refusedError struct{ why []string }

func (e *refusedError) Error() string {
	return "the cluster refuses its pods (chaos-daemon is privileged): " + strings.Join(e.why, "; ")
}

func (e *refusedError) Unwrap() error { return errRefused }

// refusals are the warnings in ns that say a pod will never run, because
// admission refused it: a controller's FailedCreate that is forbidden (a
// PodSecurity level on the namespace), or a vcluster's SyncError (its host
// refused the pod the vcluster accepted, which then stays Pending).
//
// Only events since count: events outlive their attempt by an hour, and a
// refusal from before the namespace's policy was lifted is not this one's.
func refusals(ctx context.Context, cs kubernetes.Interface, ns string, since time.Time) ([]string, error) {
	evs, err := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: "type=Warning"})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var why []string
	for i := range evs.Items {
		ev := &evs.Items[i]
		if ev.Type != corev1.EventTypeWarning || eventTime(ev).Before(since) {
			continue
		}
		// Both reasons also carry what is no refusal of a pod: transient
		// errors (a vcluster's SyncError on an update conflict) and a
		// vcluster's RBAC on other kinds (forbidden to update a Service's
		// status on a real EKS host), both measured. So only a pod counts:
		// a SyncError on a Pod, or a controller's FailedCreate of pods.
		refused := strings.Contains(ev.Message, "is forbidden") &&
			((ev.Reason == "SyncError" && ev.InvolvedObject.Kind == kindPod) ||
				(ev.Reason == "FailedCreate" && strings.Contains(ev.Message, `pods "`)))
		obj := ev.InvolvedObject.Kind + "/" + ev.InvolvedObject.Name
		if !refused || seen[obj] || settled(ctx, cs, ns, &ev.InvolvedObject) {
			continue
		}
		seen[obj] = true
		why = append(why, obj+": "+ev.Reason+": "+clip(ev.Message))
	}
	sort.Strings(why)
	return why, nil
}

// settled reports that a refused pod has since run, or is gone: the host
// let it through after all (a vcluster retries its sync).
func settled(ctx context.Context, cs kubernetes.Interface, ns string, o *corev1.ObjectReference) bool {
	if o.Kind != kindPod {
		return false
	}
	p, err := cs.CoreV1().Pods(ns).Get(ctx, o.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true
	}
	return err == nil && p.Status.Phase != corev1.PodPending
}

// stuck says why each pod in ns that is not Ready is not: its first
// container's waiting reason, or else its latest warning.
func stuck(ctx context.Context, cs kubernetes.Interface, ns string) []string {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []string{"listing pods: " + err.Error()}
	}
	// Without events a pod is still named, by its phase.
	evs, err := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: "type=Warning"})
	if err != nil {
		evs = nil
	}
	var why []string
	for i := range pods.Items {
		p := &pods.Items[i]
		if ready(p) {
			continue
		}
		if r := waiting(p); r != "" {
			why = append(why, p.Name+": "+r)
			continue
		}
		if r := latestWarning(evs, p.Name); r != "" {
			why = append(why, p.Name+": "+r)
			continue
		}
		why = append(why, p.Name+": "+string(p.Status.Phase))
	}
	sort.Strings(why)
	return why
}

func ready(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func waiting(p *corev1.Pod) string {
	for _, s := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
		w := s.State.Waiting
		if w == nil || w.Reason == "ContainerCreating" || w.Reason == "PodInitializing" {
			continue
		}
		if w.Message != "" {
			return w.Reason + ": " + clip(w.Message)
		}
		return w.Reason
	}
	return ""
}

func latestWarning(evs *corev1.EventList, pod string) string {
	if evs == nil {
		return ""
	}
	var latest *corev1.Event
	for i := range evs.Items {
		ev := &evs.Items[i]
		if ev.Type != corev1.EventTypeWarning || ev.InvolvedObject.Kind != kindPod || ev.InvolvedObject.Name != pod {
			continue
		}
		if latest == nil || eventTime(ev).After(eventTime(latest)) {
			latest = ev
		}
	}
	if latest == nil {
		return ""
	}
	return latest.Reason + ": " + clip(latest.Message)
}

// eventTime is when ev was last seen: a vcluster reports through the events
// API, as a series with no lastTimestamp.
func eventTime(ev *corev1.Event) time.Time {
	switch {
	case ev.Series != nil && !ev.Series.LastObservedTime.IsZero():
		return ev.Series.LastObservedTime.Time
	case !ev.LastTimestamp.IsZero():
		return ev.LastTimestamp.Time
	case !ev.EventTime.IsZero():
		return ev.EventTime.Time
	}
	return ev.CreationTimestamp.Time
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// watchRefusals runs while an install waits, and cancels it with a
// refusedError as soon as the cluster refuses a pod.
func watchRefusals(ctx context.Context, cancel context.CancelCauseFunc, cs kubernetes.Interface, ns string) {
	// Not rounded down to the second: an earlier attempt's refusal can fall
	// in this attempt's first second (measured), while a controller that
	// keeps being refused reports again within seconds.
	since := time.Now()
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if why, err := refusals(ctx, cs, ns, since); err == nil && len(why) > 0 {
			cancel(&refusedError{why: why})
			return
		}
	}
}

// explain turns a failed install's error into one that says why: the
// refusal that cut it short, or each stuck pod.
func explain(ctx, run context.Context, cs kubernetes.Interface, err error) error {
	var r *refusedError
	if cause := context.Cause(run); errors.As(cause, &r) {
		return r
	}
	if ctx.Err() != nil {
		return err
	}
	if why := stuck(ctx, cs, Namespace); len(why) > 0 {
		return fmt.Errorf("%w; not ready: %s", err, strings.Join(why, "; "))
	}
	return err
}
