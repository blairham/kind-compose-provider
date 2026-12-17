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
	"fmt"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
)

// PrometheusEndpoint is the installed Prometheus, as chaos-lab names an endpoint.
const PrometheusEndpoint = "monitoring/prometheus:web"

var (
	//go:embed prometheus.yaml
	prometheusYAML []byte
	//go:embed metrics-server.yaml
	metricsServerYAML []byte
)

const timeout = 3 * time.Minute

// Addon is one pinned manifest.
type Addon struct {
	Name     string
	manifest []byte
}

// The add-ons.
var (
	Prometheus    = Addon{Name: "Prometheus", manifest: prometheusYAML}
	MetricsServer = Addon{Name: "metrics-server", manifest: metricsServerYAML}
)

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
	return ctx.Err()
}
