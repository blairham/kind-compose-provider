// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package addons applies the pinned manifests the provider puts on a kind
// cluster beside Chaos Mesh: a Prometheus that scrapes the kubelets' cAdvisor
// metrics, which chaos-lab reads container CPU and memory from, and
// metrics-server, for `kubectl top`. Applying is server-side and idempotent,
// and waits until what it applied is ready. Nothing is ever deleted; the
// cluster owns what is there.
package addons

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"

	"github.com/blairham/kind-compose-provider/pkg/prometheus"
)

// PrometheusEndpoint is the installed Prometheus, as chaos-lab names an endpoint.
const PrometheusEndpoint = prometheus.Endpoint

// owner is the provider, as the shared Prometheus manifest is labeled.
const owner = "kind-compose-provider"

var (
	//go:embed metrics-server.yaml
	metricsServerYAML []byte
	//go:embed prometheus-relay.yaml
	prometheusRelayYAML []byte
)

const timeout = 3 * time.Minute

// Addon is one pinned manifest, and what else "ready" means for it.
type Addon struct {
	ready    func(context.Context, kubernetes.Interface) error
	Name     string
	manifest []byte
}

// The add-ons.
var (
	Prometheus    = Addon{Name: "Prometheus", manifest: prometheus.Manifest(owner), ready: scraped}
	MetricsServer = Addon{Name: "metrics-server", manifest: metricsServerYAML}
)

// PrometheusRelay is the relay a vcluster reaches its host's Prometheus
// through, at target (host:port). Ready is scraped, as for Prometheus: the
// relay answering is not the host's Prometheus holding samples.
func PrometheusRelay(target string) Addon {
	return Addon{
		Name:     "Prometheus relay",
		manifest: bytes.ReplaceAll(prometheusRelayYAML, []byte("@TARGET@"), []byte(target)),
		ready:    scraped,
	}
}

// Cluster is where to apply: always an explicit kubeconfig and context.
type Cluster struct {
	Kubeconfig string
	Context    string
}

// Apply server-side applies a to c and waits until it is ready. It does not
// force: a field another manager owns is a conflict, reported, never taken.
func Apply(ctx context.Context, c Cluster, a Addon) error {
	if c.Context == "" {
		return fmt.Errorf("%s: no kube context; refusing to use the current one", a.Name)
	}
	settings := cli.New()
	settings.KubeConfig, settings.KubeContext = c.Kubeconfig, c.Context
	cfg := action.NewConfiguration()
	if err := cfg.Init(settings.RESTClientGetter(), "default", "secret"); err != nil {
		return fmt.Errorf("%s: client for %s: %w", a.Name, c.Context, err)
	}
	res, err := cfg.KubeClient.Build(bytes.NewReader(a.manifest), false)
	if err != nil {
		return fmt.Errorf("%s: manifest: %w", a.Name, err)
	}
	if len(res) == 0 {
		return fmt.Errorf("%s: empty manifest", a.Name)
	}
	if _, err = cfg.KubeClient.Create(res, kube.ClientCreateOptionServerSideApply(true, false)); err != nil {
		return fmt.Errorf("%s: apply on %s: %w", a.Name, c.Context, err)
	}
	w, err := cfg.KubeClient.GetWaiter(kube.StatusWatcherStrategy)
	if err != nil {
		return err
	}
	if err = w.Wait(res, timeout); err != nil {
		return fmt.Errorf("%s: not ready on %s after %s: %w", a.Name, c.Context, timeout, err)
	}
	if a.ready == nil {
		return ctx.Err()
	}
	rc, err := settings.RESTClientGetter().ToRESTConfig()
	if err != nil {
		return err
	}
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return err
	}
	if err = a.ready(ctx, cs); err != nil {
		return fmt.Errorf("%s on %s: %w", a.Name, c.Context, err)
	}
	return nil
}

// scraped waits until Prometheus holds a container's CPU: ready is not
// scraped, and a reader that asks before the first scrape finds nothing.
func scraped(ctx context.Context, cs kubernetes.Interface) error {
	var last error
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		var n int
		n, last = cpuSeries(ctx, cs)
		return n > 0, nil
	})
	if err != nil {
		return fmt.Errorf("not scraping the kubelets after %s: %w", timeout, last)
	}
	return nil
}

// cpuSeries is how many containers' CPU the Prometheus holds.
func cpuSeries(ctx context.Context, cs kubernetes.Interface) (int, error) {
	body, err := cs.CoreV1().Services("monitoring").ProxyGet("http", "prometheus", "web", "/api/v1/query",
		map[string]string{"query": `container_cpu_usage_seconds_total{container!=""}`}).DoRaw(ctx)
	if err != nil {
		return 0, err
	}
	var r struct {
		Data struct {
			Result []json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, err
	}
	if len(r.Data.Result) == 0 {
		return 0, errors.New("no container CPU samples yet")
	}
	return len(r.Data.Result), nil
}
