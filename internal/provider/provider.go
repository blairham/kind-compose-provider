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
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/blairham/chaos-lab/pkg/chaos"
	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	"github.com/blairham/chaos-lab/sdk/go/rig"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/blairham/kind-compose-provider/internal/addons"
	"github.com/blairham/kind-compose-provider/internal/kc"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/pkg/chaosmesh"
)

// Name is the provider's name: chaos-lab runs it as `-provider kind-compose`.
const Name = "kind-compose"

// KindCompose runs kind-compose; the CLI satisfies it, tests fake it.
type KindCompose interface {
	Up(ctx context.Context, p kc.Project, line func(string)) error
	Down(ctx context.Context, p kc.Project, line func(string)) error
	Describe(ctx context.Context, p kc.Project) (*kc.Description, error)
	Config(ctx context.Context, p kc.Project) ([]byte, error)
}

// Provider implements chaos-lab's provider.Provider.
type Provider struct {
	// KindCompose makes the runner for a binary; nil runs the real CLI.
	KindCompose func(bin string) KindCompose
	// EnsureChaosMesh installs Chaos Mesh; nil uses Helm's Go SDK.
	EnsureChaosMesh func(ctx context.Context, c chaosmesh.Cluster, o chaosmesh.Options) (chaosmesh.Result, error)
	// ApplyAddon applies Prometheus or metrics-server; nil applies for real.
	ApplyAddon func(ctx context.Context, c addons.Cluster, a addons.Addon) error
	// KindAWS makes the runner for a kind-aws binary; nil runs the real CLI.
	KindAWS func(bin string) KindAWS
	// Kube is a client for a cluster; nil builds one from its kubeconfig.
	Kube func(c kindaws.Cluster) (kubernetes.Interface, error)
	// VClusters stands runs' vclusters up and down; nil uses Helm's SDK.
	VClusters VCluster
	// forwards are the vcluster API forwards this process holds, by run.
	forwards map[string]Forwarder
	// markers stop each run's markRunNodes, by run.
	markers map[string]context.CancelFunc
	// held are the runs this process provisioned and has not torn down.
	held map[string]bool
	mu   sync.Mutex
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

func (p *Provider) ensure(
	ctx context.Context, c chaosmesh.Cluster, version string, d chaosmesh.Daemon,
) (chaosmesh.Result, error) {
	o := chaosmesh.Options{Version: version, CacheDir: filepath.Join(p.CacheDir, "helm"), Daemon: d}
	if p.EnsureChaosMesh != nil {
		return p.EnsureChaosMesh(ctx, c, o)
	}
	return chaosmesh.Ensure(ctx, c, o)
}

// Info implements provider.Provider. chaos-mesh and container-usage are
// promised because a kind environment (and a mode run's vcluster) gets Chaos
// Mesh and a Prometheus; redis and kafka-admin because a mode run with the
// services option gets kind-aws's ElastiCache and MSK stand-ins. Info sees no
// options, so these are promises: chaos-lab's Target detects what is really
// there, and a run without them is skipped after provisioning.
func (p *Provider) Info(context.Context) (*sdk.Info, error) {
	return &sdk.Info{
		Name: Name, Version: p.Version, CanProvision: true, CanAttach: true,
		CapabilityNames: []string{chaos.CapChaosMesh, chaos.CapContainerUsage, chaos.CapRedis, chaos.CapKafkaAdmin},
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
	rec := record{Bin: o.bin, Project: proj, PID: os.Getpid()}
	if o.mode() {
		if rec.Mode, err = p.prepareMode(ctx, req.GetRunId(), &rec.Project, o, base, pr); err != nil {
			// Nothing was created yet; only the run's kind-compose.yml.
			_ = p.dropRecord(req.GetRunId()) //nolint:errcheck // the error above is the one to report
			return nil, err
		}
		proj = rec.Project
	}
	// Recorded before anything is created, so Teardown finds a run that
	// failed halfway.
	if serr := p.saveRecord(req.GetRunId(), rec); serr != nil {
		return nil, serr
	}
	p.hold(req.GetRunId())
	var eps map[string]string
	var prom string
	if rec.Mode != nil {
		if prom, err = p.provisionMode(ctx, req.GetRunId(), &rec, o, pr); err != nil {
			return nil, err
		}
		proj = rec.Project // with a static keys override, layered last
	}
	run, err := p.kcFor(o.bin, req.GetRunId(), rec.Mode)
	if err != nil {
		return nil, err
	}
	pr.Step("kind-compose up " + req.GetRunId())
	if uerr := run.Up(ctx, proj, func(l string) { pr.Log("kind-compose", l) }); uerr != nil {
		return nil, uerr
	}
	if rec.Mode != nil && rec.Mode.Services {
		if eps, err = p.serviceEndpoints(ctx, rec.Mode, o.services); err != nil {
			return nil, err
		}
	}
	d, err := run.Describe(ctx, proj)
	if err != nil {
		return nil, err
	}
	if prom, err = p.settle(ctx, d, o, rec.Mode, prom, pr); err != nil {
		return nil, err
	}
	env := descriptor(d, o, prom)
	withEndpoints(env, eps)
	return env, nil
}

// settle checks what kind-compose brought up and, outside a mode, installs
// Chaos Mesh and the addons on its cluster (a mode run has them in its
// vcluster already). It returns the Prometheus endpoint for the descriptor.
func (p *Provider) settle(
	ctx context.Context, d *kc.Description, o options, m *modeRecord, prom string, pr sdk.Progress,
) (string, error) {
	if err := checkServices(d, o); err != nil {
		return "", err
	}
	if m != nil {
		if err := checkNamespace(d, m.Name); err != nil {
			return "", err
		}
		if o.chaosMesh {
			cs, err := p.kube(p.vc(m))
			if err != nil {
				return "", err
			}
			if err := daemonsReady(ctx, cs, m.Name); err != nil {
				return "", fmt.Errorf("vcluster %s: %w", m.Name, err)
			}
			pr.Step("chaos-daemon ready on every node that holds the run's pods")
		}
		return prom, nil
	}
	if err := p.chaosMesh(ctx, d, o, pr); err != nil {
		return "", err
	}
	return p.addons(ctx, d, o, pr)
}

// kcFor is the kind-compose a run uses: with a kind-aws binary named (the
// kind-aws option, in a mode with services), kind-compose runs it as kind-aws
// in place of the pinned release, through a dev override beside the record.
func (p *Provider) kcFor(bin, runID string, m *modeRecord) (KindCompose, error) {
	if p.KindCompose != nil || m == nil || m.KindAWS == "" || !m.Services {
		return p.kc(bin), nil
	}
	path, err := p.runFile(runID, ".dev.yml")
	if err != nil {
		return nil, err
	}
	env, err := kindaws.DevOverride(path, m.KindAWS)
	if err != nil {
		return nil, err
	}
	return kc.CLI{Bin: bin, Env: env}, nil
}

// prepareMode readies a local or remote run: its cluster (created, for
// local, when missing), the run's kind-compose.yml aimed at it, and what
// Teardown must undo. Nothing is installed yet.
func (p *Provider) prepareMode(
	ctx context.Context, runID string, proj *kc.Project, o options, base string, pr sdk.Progress,
) (*modeRecord, error) {
	m := &modeRecord{
		KindAWS: o.kindAWS, KindCompose: o.bin, Name: runID, Services: o.services != "",
		NodeSelector: o.nodeSelector, Tolerations: o.tolerations,
	}
	path, err := p.runFile(runID, ".kind-compose.yml")
	if err != nil {
		return nil, err
	}
	mp, err := modeProject(path, runID, p.vc(m), *proj, o, base)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	*proj = mp
	if m.Host, err = p.cluster(ctx, o, pr); err != nil {
		return nil, err
	}
	cs, err := p.kube(m.Host)
	if err != nil {
		return nil, err
	}
	// The vcluster's namespace is deleted with it: never take one that was
	// already there.
	_, err = cs.CoreV1().Namespaces().Get(ctx, runID, metav1.GetOptions{})
	switch {
	case err == nil:
		return nil, status.Errorf(codes.AlreadyExists, "namespace %s already exists on %s", runID, m.Host.Context)
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("namespace %s on %s: %w", runID, m.Host.Context, err)
	}
	return m, nil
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
		if c.TLS {
			o.httpTLS[name] = true
		}
	}
	o.kafkaBrokers = proj.KafkaBrokers()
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
	res, err := p.ensure(
		ctx,
		chaosmesh.Cluster{Kubeconfig: d.Kubeconfig, Context: d.Context},
		o.chaosMeshVer,
		chaosmesh.DaemonEverywhere,
	)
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
	// Both read the kubelets, so under kind-compose's isolation: vcluster
	// they go on the real cluster: the vcluster's stand-in kubelets refuse.
	env := addons.Cluster{Kubeconfig: d.Kubeconfig, Context: d.Context}
	host := env
	if d.Host != nil {
		host = addons.Cluster{Kubeconfig: d.Host.Kubeconfig, Context: d.Host.Context}
	}
	endpoint := o.promEndpoint
	if installProm {
		if err := apply(ctx, host, addons.Prometheus); err != nil {
			return "", err
		}
		pr.Step("Prometheus on " + host.Context + ": " + addons.PrometheusEndpoint)
		if d.Host != nil {
			if err := p.relayToHost(ctx, host, env, apply); err != nil {
				return "", err
			}
			pr.Step("Prometheus relay in " + env.Context + ": " + addons.PrometheusEndpoint)
		}
		endpoint = addons.PrometheusEndpoint
	}
	if o.metricsSrv {
		if err := apply(ctx, host, addons.MetricsServer); err != nil {
			return "", err
		}
		pr.Step("metrics-server on " + host.Context)
	}
	return endpoint, nil
}

// relayToHost puts monitoring/prometheus:web inside kind-compose's vcluster
// in front of the host's Prometheus, at the host Service's ClusterIP: that
// vcluster does not copy host Services in, and its pods are host pods, so
// the address routes.
func (p *Provider) relayToHost(
	ctx context.Context, host, env addons.Cluster,
	apply func(context.Context, addons.Cluster, addons.Addon) error,
) error {
	cs, err := p.kube(kindaws.Cluster(host))
	if err != nil {
		return err
	}
	svc, err := cs.CoreV1().Services("monitoring").Get(ctx, "prometheus", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("the Prometheus Service on %s: %w", host.Context, err)
	}
	ip := svc.Spec.ClusterIP
	if ip == "" || ip == corev1.ClusterIPNone {
		return fmt.Errorf("the Prometheus Service on %s has no ClusterIP", host.Context)
	}
	return apply(ctx, env, addons.PrometheusRelay(net.JoinHostPort(ip, "80")))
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
	if o.mode() {
		// A mode run's vcluster is reached through a forward its own
		// provider process holds; attach to it by its context instead.
		return nil, status.Errorf(codes.InvalidArgument,
			"attach does not take %s or %s: a run's vcluster lives only as long as its run; "+
				"attach with chaos-lab -attach -context vcluster-<run id> while it runs", optCluster, optContext)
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
	if r.Mode != nil {
		if err := p.teardownMode(ctx, r, pr); err != nil {
			return err
		}
		return p.forget(req.GetRunId())
	}
	pr.Step("kind-compose down -v " + req.GetRunId())
	if err := p.kc(r.Bin).Down(ctx, r.Project, func(l string) { pr.Log("kind-compose", l) }); err != nil {
		return err
	}
	return p.forget(req.GetRunId())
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
	if bootstrap := rigKafka(d.Namespace, o.kafkaBrokers); bootstrap != "" {
		if env.Endpoints == nil {
			env.Endpoints = map[string]string{}
		}
		env.Endpoints["kafka"] = bootstrap
	}
	for _, s := range d.Services {
		c := &sdk.Component{
			Selector:  s.MatchLabels,
			Container: s.Container,
			ReadyPath: o.readyPath[s.Name],
			HttpPort:  o.httpPort[s.Name],
			HttpTls:   o.httpTLS[s.Name],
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

// rigKafkaPort is the port a rig's brokers are bootstrapped at. The rig names
// no Kafka port, so it is Kafka's own default, which the image a scenario
// declares listens on unless it is told otherwise.
const rigKafkaPort = 9092

// rigKafka is the kafka endpoint for a rig's brokers: each one's Service in the
// project's namespace, which chaos-lab reaches by port-forward. A kafka
// endpoint the run's services hand over replaces it (withEndpoints).
func rigKafka(namespace string, brokers []string) string {
	addrs := make([]string, len(brokers))
	for i, b := range brokers {
		addrs[i] = fmt.Sprintf("%s/%s:%d", namespace, b, rigKafkaPort)
	}
	return strings.Join(addrs, ",")
}
