// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package chaosmesh installs a pinned Chaos Mesh on a kind cluster through
// Helm's Go SDK: no helm binary, no script. It is idempotent: a cluster that
// already runs the pinned version is left alone. It never uninstalls; the
// cluster owns Chaos Mesh once it is there.
package chaosmesh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"helm.sh/helm/v4/pkg/action"
	ci "helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	rv1 "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/client-go/kubernetes"
)

// The pinned install. The values are kind's: containerd, at its socket.
// 2.8.10 is the first release whose arm64 chaos-daemon ships an arm64 toda;
// before it, IOChaos could not inject on arm64 nodes at all.
const (
	DefaultVersion = "2.8.10"
	Release        = "chaos-mesh"
	Namespace      = "chaos-mesh"
	repoURL        = "https://charts.chaos-mesh.org"
	chartName      = "chaos-mesh"
	timeout        = 5 * time.Minute
)

// values are the chart's values, with the chaos-daemon placed as d says.
func values(d Daemon) map[string]any {
	daemon := map[string]any{
		"runtime":    "containerd",
		"socketPath": "/run/containerd/containerd.sock",
	}
	for k, v := range daemonValues(d) {
		daemon[k] = v
	}
	return map[string]any{
		"chaosDaemon": daemon,
		"dashboard":   map[string]any{"create": false},
	}
}

// Cluster is where to install: always an explicit kubeconfig and context.
type Cluster struct {
	Kubeconfig string
	Context    string
}

// Result says what Ensure did.
type Result string

// Results of Ensure.
const (
	Present   Result = "present"   // the pinned version was already deployed
	Installed Result = "installed" // a first install
	Upgraded  Result = "upgraded"  // another version, or a failed release, replaced
)

// Ensure makes sure Chaos Mesh version runs on c. Helm's chart cache and
// repository file live under cacheDir, never in the user's Helm config.
// d says where the privileged chaos-daemon runs.
func Ensure(ctx context.Context, c Cluster, version, cacheDir string, d Daemon) (Result, error) {
	if c.Context == "" {
		return "", errors.New("chaos-mesh: no kube context; refusing to use the current one")
	}
	if version == "" {
		version = DefaultVersion
	}
	settings := cli.New()
	settings.KubeConfig, settings.KubeContext = c.Kubeconfig, c.Context
	settings.RepositoryConfig = filepath.Join(cacheDir, "repositories.yaml")
	settings.RepositoryCache = filepath.Join(cacheDir, "repository")
	settings.RegistryConfig = filepath.Join(cacheDir, "registry.json")
	settings.SetNamespace(Namespace)
	if err := os.MkdirAll(settings.RepositoryCache, 0o750); err != nil {
		return "", err
	}

	cfg := action.NewConfiguration()
	if err := cfg.Init(settings.RESTClientGetter(), Namespace, "secret"); err != nil {
		return "", fmt.Errorf("chaos-mesh: helm on %s: %w", c.Context, err)
	}
	exists, present, err := deployed(cfg, version)
	if err != nil {
		return "", fmt.Errorf("chaos-mesh: release on %s: %w", c.Context, err)
	}
	if present {
		return Present, nil
	}
	ch, err := fetchChart(settings, version)
	if err != nil {
		return "", err
	}
	cs, err := clientFor(settings)
	if err != nil {
		return "", fmt.Errorf("chaos-mesh: client for %s: %w", c.Context, err)
	}
	// A refused pod never starts, so the wait would run out its timeout and
	// say nothing of why: watch for a refusal and stop at the first one.
	run, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go watchRefusals(run, cancel, cs, Namespace)
	if !exists {
		in := action.NewInstall(cfg)
		in.ReleaseName, in.Namespace, in.CreateNamespace = Release, Namespace, true
		in.WaitStrategy, in.Timeout = kube.StatusWatcherStrategy, timeout
		if _, err := in.RunWithContext(run, ch, values(d)); err != nil {
			err = explain(ctx, run, cs, err)
			return "", fmt.Errorf("chaos-mesh %s: install on %s: %w", version, c.Context, err)
		}
		return Installed, nil
	}
	// Helm installs a chart's CRDs on first install and never again, so an
	// upgrade would run the new controller against the old schemas.
	if err := applyCRDs(cfg, ch); err != nil {
		return "", fmt.Errorf("chaos-mesh %s: CRDs on %s: %w", version, c.Context, err)
	}
	up := action.NewUpgrade(cfg)
	up.Namespace = Namespace
	up.WaitStrategy, up.Timeout = kube.StatusWatcherStrategy, timeout
	if _, err := up.RunWithContext(run, Release, ch, values(d)); err != nil {
		err = explain(ctx, run, cs, err)
		return "", fmt.Errorf("chaos-mesh %s: upgrade on %s: %w", version, c.Context, err)
	}
	return Upgraded, nil
}

// deployed reports whether the release exists, and whether it is version,
// deployed.
func deployed(cfg *action.Configuration, version string) (exists, present bool, err error) {
	rel, err := action.NewGet(cfg).Run(Release)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	r, ok := rel.(*rv1.Release)
	present = ok && r.Chart != nil && r.Chart.Metadata != nil && r.Info != nil &&
		r.Chart.Metadata.Version == version && r.Info.Status == rcommon.StatusDeployed
	return true, present, nil
}

// fetchChart downloads the chart at version into settings' cache and loads it.
func fetchChart(settings *cli.EnvSettings, version string) (ci.Charter, error) {
	locate := action.ChartPathOptions{RepoURL: repoURL, Version: version}
	path, err := locate.LocateChart(chartName, settings)
	if err != nil {
		return nil, fmt.Errorf("chaos-mesh %s: fetch chart: %w", version, err)
	}
	ch, err := loader.Load(path)
	if err != nil {
		return nil, fmt.Errorf("chaos-mesh %s: load chart: %w", version, err)
	}
	return ch, nil
}

// applyCRDs server-side applies every CRD the chart carries, creating what is
// missing and updating what is there, as Chaos Mesh's upgrade notes ask
// before the components move.
func applyCRDs(cfg *action.Configuration, ch ci.Charter) error {
	c, ok := ch.(*chart.Chart)
	if !ok {
		return fmt.Errorf("unexpected chart type %T", ch)
	}
	var all kube.ResourceList
	for _, crd := range c.CRDObjects() {
		if crd.File == nil || len(crd.File.Data) == 0 {
			return fmt.Errorf("CRD %s: empty file", crd.Name)
		}
		res, err := cfg.KubeClient.Build(bytes.NewReader(crd.File.Data), false)
		if err != nil {
			return fmt.Errorf("CRD %s: %w", crd.Name, err)
		}
		all = append(all, res...)
	}
	if len(all) == 0 {
		return errors.New("the chart carries no CRDs")
	}
	if _, err := cfg.KubeClient.Create(all, kube.ClientCreateOptionServerSideApply(true, true)); err != nil {
		return err
	}
	w, err := cfg.KubeClient.GetWaiter(kube.StatusWatcherStrategy)
	if err != nil {
		return err
	}
	return w.Wait(all, time.Minute)
}

func clientFor(settings *cli.EnvSettings) (kubernetes.Interface, error) {
	rc, err := settings.RESTClientGetter().ToRESTConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(rc)
}
