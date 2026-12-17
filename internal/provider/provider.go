// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package provider is chaos-lab's kind-compose provider: Provision is
// `kind-compose up` of the run's compose files under the run id, the
// environment descriptor comes from `kind-compose describe`, and Teardown is
// `kind-compose down -v`. On a kind cluster it also makes sure a pinned Chaos
// Mesh runs, so chaos-lab's HardKill can kill containers in kind-compose's
// bare pods.
package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/blairham/chaos-lab/pkg/chaos"
	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	"github.com/blairham/chaos-lab/sdk/go/rig"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/blairham/kind-compose-provider/internal/addons"
	"github.com/blairham/kind-compose-provider/internal/chaosmesh"
	"github.com/blairham/kind-compose-provider/internal/kc"
)

// Name is the provider's name: chaos-lab runs it as `-provider kind-compose`.
const Name = "kind-compose"

// KindCompose runs kind-compose; the CLI satisfies it, tests fake it.
type KindCompose interface {
	Up(ctx context.Context, p kc.Project, line func(string)) error
	Down(ctx context.Context, p kc.Project, line func(string)) error
	Describe(ctx context.Context, p kc.Project) (*kc.Description, error)
}

// Provider implements chaos-lab's provider.Provider.
type Provider struct {
	// KindCompose makes the runner for a binary; nil runs the real CLI.
	KindCompose func(bin string) KindCompose
	// EnsureChaosMesh installs Chaos Mesh; nil uses Helm's Go SDK.
	EnsureChaosMesh func(ctx context.Context, c chaosmesh.Cluster, version, cacheDir string) (chaosmesh.Result, error)
	// ApplyAddon applies Prometheus or metrics-server; nil applies for real.
	ApplyAddon func(ctx context.Context, c addons.Cluster, a addons.Addon) error
	// StateDir holds one record per provisioned run; CacheDir holds Helm's
	// chart cache. New sets both under the user's directories.
	StateDir, CacheDir string
	Version            string
}

var _ sdk.Provider = (*Provider)(nil)

// New returns a Provider with its state under $XDG_STATE_HOME (else
// ~/.local/state) and its cache under $XDG_CACHE_HOME (else the platform's
// user cache dir), each in a kind-compose-provider directory.
func New(version string) (*Provider, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		state = filepath.Join(home, ".local", "state")
	}
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		var err error
		if cache, err = os.UserCacheDir(); err != nil {
			return nil, err
		}
	}
	return &Provider{
		StateDir: filepath.Join(state, "kind-compose-provider"),
		CacheDir: filepath.Join(cache, "kind-compose-provider"),
		Version:  version,
	}, nil
}

func (p *Provider) kc(bin string) KindCompose {
	if p.KindCompose != nil {
		return p.KindCompose(bin)
	}
	return kc.CLI{Bin: bin}
}

func (p *Provider) ensure(ctx context.Context, c chaosmesh.Cluster, version string) (chaosmesh.Result, error) {
	if p.EnsureChaosMesh != nil {
		return p.EnsureChaosMesh(ctx, c, version, filepath.Join(p.CacheDir, "helm"))
	}
	return chaosmesh.Ensure(ctx, c, version, filepath.Join(p.CacheDir, "helm"))
}

// Info implements provider.Provider. chaos-mesh and container-usage are
// promised because a kind environment gets Chaos Mesh and a Prometheus;
// chaos-lab's Target detects what is really there.
func (p *Provider) Info(context.Context) (*sdk.Info, error) {
	return &sdk.Info{
		Name: Name, Version: p.Version, CanProvision: true, CanAttach: true,
		CapabilityNames: []string{chaos.CapChaosMesh, chaos.CapContainerUsage},
	}, nil
}

// Provision implements provider.Provider.
func (p *Provider) Provision(
	ctx context.Context,
	req *sdk.ProvisionRequest,
	pr sdk.Progress,
) (*sdk.Environment, error) {
	base := req.GetWorkDir()
	if base == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		base = wd
	}
	o, err := parseOptions(req.GetOptions(), base)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if o.project != "" {
		return nil, status.Errorf(
			codes.InvalidArgument,
			"provider option %s is for -attach; a provisioned run is named after its run id",
			optProject,
		)
	}
	proj := kc.Project{Name: req.GetRunId(), Dir: o.projectDir, Config: o.config, Files: o.files, Target: o.target}
	// The scenario's own declaration takes precedence over the options: its
	// environment files, else the environment it declares, rendered here. The
	// options still choose the target.
	switch {
	case len(req.GetEnvironmentFiles()) > 0:
		proj.Files = req.GetEnvironmentFiles()
	case len(req.GetRig().GetComponents()) > 0:
		file, rerr := p.renderRig(req.GetRunId(), req.GetRig(), base, &o)
		if rerr != nil {
			return nil, rerr
		}
		proj.Files = []string{file}
		pr.Step("rendered the scenario's declared environment: " + strings.Join(req.GetRig().GetComponents(), ", "))
	}
	if len(proj.Files) == 0 && proj.Dir == "" && proj.Config == "" {
		return nil, status.Errorf(
			codes.InvalidArgument,
			"no compose project: set -provider-opt %s=<dir with kind-compose.yml>, %s= or %s=",
			optProjectDir,
			optConfig,
			optFile,
		)
	}
	// Recorded before up, so Teardown finds a run that failed halfway.
	if serr := p.saveRecord(req.GetRunId(), record{Bin: o.bin, Project: proj}); serr != nil {
		return nil, serr
	}
	run := p.kc(o.bin)
	pr.Step("kind-compose up " + req.GetRunId())
	if uerr := run.Up(ctx, proj, func(l string) { pr.Log("kind-compose", l) }); uerr != nil {
		return nil, uerr
	}
	d, err := run.Describe(ctx, proj)
	if err != nil {
		return nil, err
	}
	if err := checkServices(d, o); err != nil {
		return nil, err
	}
	if err := p.chaosMesh(ctx, d, o, pr); err != nil {
		return nil, err
	}
	prom, err := p.addons(ctx, d, o, pr)
	if err != nil {
		return nil, err
	}
	return descriptor(d, o, prom), nil
}

// renderRig renders the environment a scenario declares into the run's compose
// file, beside its record, and fills in the HTTP port and ready path the
// scenario declared for any component the options did not set. Relative paths
// in it resolve against the run's working directory.
func (p *Provider) renderRig(runID string, spec *chaos.RigSpec, base string, o *options) (string, error) {
	proj, err := rig.Compose(spec, rig.Options{BaseDir: base})
	if err != nil {
		return "", status.Error(codes.InvalidArgument, err.Error())
	}
	for name, c := range proj.Components {
		if _, set := o.readyPath[name]; !set && c.ReadyPath != "" {
			o.readyPath[name] = c.ReadyPath
		}
		if _, set := o.httpPort[name]; !set && c.HTTPPort != 0 {
			o.httpPort[name] = c.HTTPPort
		}
	}
	path, err := p.composePath(runID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	// 0600: environment overrides can carry secrets.
	if err := os.WriteFile(path, proj.YAML, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// chaosMesh makes sure Chaos Mesh runs on a kind cluster. It never touches a
// context target: that cluster's owner decides what runs on it.
func (p *Provider) chaosMesh(ctx context.Context, d *kc.Description, o options, pr sdk.Progress) error {
	if !o.chaosMesh {
		return nil
	}
	if d.TargetType != kc.TargetTypeKind {
		pr.Step("not installing Chaos Mesh on " + d.Cluster + ": only on kind clusters")
		return nil
	}
	res, err := p.ensure(ctx, chaosmesh.Cluster{Kubeconfig: d.Kubeconfig, Context: d.Context}, o.chaosMeshVer)
	if err != nil {
		return err
	}
	pr.Step(fmt.Sprintf("Chaos Mesh on %s: %s", d.Context, res))
	return nil
}

// addons applies Prometheus and metrics-server to a kind cluster, as the
// options say, and returns the Prometheus endpoint for the descriptor: the
// one the options name, else the one installed, else none. Like Chaos Mesh,
// nothing is installed on a context target.
func (p *Provider) addons(ctx context.Context, d *kc.Description, o options, pr sdk.Progress) (string, error) {
	installProm := o.prometheus && o.promEndpoint == ""
	if !installProm && !o.metricsSrv {
		return o.promEndpoint, nil
	}
	if d.TargetType != kc.TargetTypeKind {
		pr.Step("not installing Prometheus or metrics-server on " + d.Cluster + ": only on kind clusters")
		return o.promEndpoint, nil
	}
	apply := p.ApplyAddon
	if apply == nil {
		apply = addons.Apply
	}
	c := addons.Cluster{Kubeconfig: d.Kubeconfig, Context: d.Context}
	endpoint := o.promEndpoint
	if installProm {
		if err := apply(ctx, c, addons.Prometheus); err != nil {
			return "", err
		}
		pr.Step("Prometheus on " + d.Context + ": " + addons.PrometheusEndpoint)
		endpoint = addons.PrometheusEndpoint
	}
	if o.metricsSrv {
		if err := apply(ctx, c, addons.MetricsServer); err != nil {
			return "", err
		}
		pr.Step("metrics-server on " + d.Context)
	}
	return endpoint, nil
}

// Attach implements provider.Provider: describe a project that is already
// running. Nothing is created, installed or torn down.
func (p *Provider) Attach(ctx context.Context, opts map[string]string) (*sdk.Environment, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	o, err := parseOptions(opts, wd)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	proj := kc.Project{Name: o.project, Dir: o.projectDir, Config: o.config, Files: o.files, Target: o.target}
	if !o.names() && o.project == "" {
		return nil, status.Errorf(codes.InvalidArgument,
			"attach needs the project: -provider-opt %s=<dir with kind-compose.yml> (and %s= if it was renamed)",
			optProjectDir, optProject)
	}
	d, err := p.kc(o.bin).Describe(ctx, proj)
	if err != nil {
		return nil, err
	}
	if err := checkServices(d, o); err != nil {
		return nil, err
	}
	return descriptor(d, o, o.promEndpoint), nil
}

// Teardown implements provider.Provider: `kind-compose down -v` of the run's
// project. With no record nothing was provisioned, or it is already gone.
func (p *Provider) Teardown(ctx context.Context, req *sdk.TeardownRequest, pr sdk.Progress) error {
	r, err := p.loadRecord(req.GetRunId())
	if err != nil || r == nil {
		return err
	}
	pr.Step("kind-compose down -v " + req.GetRunId())
	if err := p.kc(r.Bin).Down(ctx, r.Project, func(l string) { pr.Log("kind-compose", l) }); err != nil {
		return err
	}
	return p.dropRecord(req.GetRunId())
}

// descriptor turns kind-compose's description into chaos-lab's.
func descriptor(d *kc.Description, o options, prometheus string) *sdk.Environment {
	env := &sdk.Environment{
		KubeContext: d.Context,
		Kubeconfig:  d.Kubeconfig,
		Namespace:   d.Namespace,
		Label:       fmt.Sprintf("kind-compose %s on %s", d.Project, d.Cluster),
		Components:  make(map[string]*sdk.Component, len(d.Services)),
	}
	if prometheus != "" {
		env.Endpoints = map[string]string{chaos.EndpointPrometheus: prometheus}
	}
	for _, s := range d.Services {
		c := &sdk.Component{
			Selector:  s.MatchLabels,
			Container: s.Container,
			ReadyPath: o.readyPath[s.Name],
			HttpPort:  o.httpPort[s.Name],
		}
		if s.Controller != nil {
			c.WorkloadKind, c.WorkloadName = s.Controller.Kind, s.Controller.Name
		}
		env.Components[s.Name] = c
	}
	return env
}

// checkServices refuses per-service options for services the project does not
// have: a typo there would otherwise silently change nothing.
func checkServices(d *kc.Description, o options) error {
	if bad := unknownServices(d, o); len(bad) > 0 {
		return status.Errorf(codes.InvalidArgument, "provider options for services %s does not have: %v", d.Project, bad)
	}
	return nil
}

// unknownServices names option keys for services the project does not have.
func unknownServices(d *kc.Description, o options) []string {
	have := map[string]bool{}
	for _, s := range d.Services {
		have[s.Name] = true
	}
	var bad []string
	for name := range o.readyPath {
		if !have[name] {
			bad = append(bad, prefReadyPath+name)
		}
	}
	for name := range o.httpPort {
		if !have[name] {
			bad = append(bad, prefHTTPPort+name)
		}
	}
	sort.Strings(bad)
	return bad
}
