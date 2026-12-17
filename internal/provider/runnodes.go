// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"

	"github.com/blairham/kind-compose-provider/internal/chaosmesh"
)

// daemonTimeout bounds the wait for the daemons after up: a fresh node pulls
// the daemon's image.
const daemonTimeout = 5 * time.Minute

// runPod reports the node a pod of the run is assigned to. The run's pods
// are those in its namespace (ns, the run id): the project's and kind-aws's
// stand-ins. Chaos Mesh's own, the Prometheus relay and the vcluster's DNS
// are not, and a DaemonSet's pods follow nodes rather than choose them.
func runPod(p *corev1.Pod, ns string) (string, bool) {
	if p.Namespace != ns || p.Spec.NodeName == "" || p.DeletionTimestamp != nil ||
		p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return "", false
	}
	for _, o := range p.OwnerReferences {
		if o.Kind == "DaemonSet" {
			return "", false
		}
	}
	return p.Spec.NodeName, true
}

// markRunNodes names to the run's chaos-daemon (chaosmesh.DaemonOn), until
// ctx ends, every node a run pod is assigned to, as it is assigned. In a mode
// the daemon starts on no node: with node-selector the vcluster syncs every
// host node the selector matches, and a plain DaemonSet would put a
// privileged pod on each, used or not. A node is never taken off: a fault may
// still be on its way to a pod that left it.
func markRunNodes(ctx context.Context, cs kubernetes.Interface, ns string) {
	f := informers.NewSharedInformerFactoryWithOptions(cs, 0, informers.WithNamespace(ns))
	pods := f.Core().V1().Pods().Informer()
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]())
	enqueue := func(obj any) {
		if p, ok := obj.(*corev1.Pod); ok {
			if node, ok := runPod(p, ns); ok {
				q.Add(node)
			}
		}
	}
	//nolint:errcheck // fails only on an informer already stopped
	_, _ = pods.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    enqueue,
		UpdateFunc: func(_, obj any) { enqueue(obj) },
	})
	f.Start(ctx.Done())
	defer f.Shutdown()
	go func() {
		<-ctx.Done()
		q.ShutDown()
	}()
	for {
		node, quit := q.Get()
		if quit {
			return
		}
		if err := chaosmesh.DaemonOn(ctx, cs, node); err != nil {
			q.AddRateLimited(node) // the DaemonSet not there yet, or the forward reconnecting
		} else {
			q.Forget(node)
		}
		q.Done(node)
	}
}

// markRun starts markRunNodes for a mode run on its vcluster, for as long as
// this process holds the run's forward: disconnect stops it, not the end of
// ctx, the Provision call's.
func (p *Provider) markRun(ctx context.Context, m *modeRecord) error {
	cs, err := p.kube(p.vc(m))
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.markers[m.Name]; ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if p.markers == nil {
		p.markers = map[string]context.CancelFunc{}
	}
	p.markers[m.Name] = cancel
	go markRunNodes(ctx, cs, m.Name)
	return nil
}

// daemonsReady waits until every node that holds a run pod runs a ready
// chaos-daemon, so the run's first fault finds one, and names the nodes
// still without one when it gives up.
func daemonsReady(ctx context.Context, cs kubernetes.Interface, ns string) error {
	var missing []string
	err := wait.PollUntilContextTimeout(ctx, time.Second, daemonTimeout, true, func(ctx context.Context) (bool, error) {
		var err error
		missing, err = withoutDaemon(ctx, cs, ns)
		return err == nil && len(missing) == 0, err
	})
	if err != nil && len(missing) > 0 {
		return fmt.Errorf("chaos-daemon not ready on %s, which hold the run's pods: %w", strings.Join(missing, ", "), err)
	}
	return err
}

// withoutDaemon lists the nodes holding a run pod that have no ready
// chaos-daemon.
func withoutDaemon(ctx context.Context, cs kubernetes.Interface, ns string) ([]string, error) {
	all, err := cs.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var want, ready []string
	for i := range all.Items {
		p := &all.Items[i]
		if node, ok := runPod(p, ns); ok {
			want = append(want, node)
		}
		if p.Namespace == chaosmesh.Namespace && p.Labels["app.kubernetes.io/component"] == chaosmesh.DaemonSet &&
			podReady(p) {
			ready = append(ready, p.Spec.NodeName)
		}
	}
	var missing []string
	for _, node := range want {
		if !slices.Contains(ready, node) && !slices.Contains(missing, node) {
			missing = append(missing, node)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
