// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/blairham/chaos-lab/pkg/chaos"
	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/blairham/kind-compose-provider/internal/addons"
	"github.com/blairham/kind-compose-provider/internal/kc"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/pkg/chaosmesh"
)

// fakeKC records what the provider asked kind-compose to do.
type fakeKC struct {
	desc  *kc.Description
	upErr error
	calls []string
	projs []kc.Project
	bins  []string
	// onUp, when set, is what up does in the cluster (a mode test: kind-aws's
	// target installing the instance).
	onUp func(kc.Project) error
	// model is what config prints.
	model string
}

func (f *fakeKC) Up(_ context.Context, p kc.Project, line func(string)) error {
	f.calls, f.projs = append(f.calls, "up"), append(f.projs, p)
	if f.onUp != nil {
		if err := f.onUp(p); err != nil {
			return err
		}
	}
	line("✔ Container api-1  Started")
	return f.upErr
}

func (f *fakeKC) Down(_ context.Context, p kc.Project, _ func(string)) error {
	f.calls, f.projs = append(f.calls, "down"), append(f.projs, p)
	return nil
}

func (f *fakeKC) Config(_ context.Context, p kc.Project) ([]byte, error) {
	f.calls, f.projs = append(f.calls, "config"), append(f.projs, p)
	return []byte(f.model), nil
}

func (f *fakeKC) Describe(_ context.Context, p kc.Project) (*kc.Description, error) {
	f.calls, f.projs = append(f.calls, "describe"), append(f.projs, p)
	return f.desc, nil
}

type progress struct{ steps, logs []string }

func (p *progress) Step(s string)      { p.steps = append(p.steps, s) }
func (p *progress) Log(_, line string) { p.logs = append(p.logs, line) }

func description(targetType string) *kc.Description {
	return &kc.Description{
		Project: "chaos-abc", Target: "lab", TargetType: targetType, Cluster: "kind cluster chaos-lab",
		Kubeconfig: "/state/kubeconfig", Context: "kind-chaos-lab", Namespace: "chaos-abc",
		Services: []kc.Service{
			{
				Name: "api", Container: "api", Replicas: 2,
				MatchLabels: map[string]string{"kind-compose/project": "chaos-abc", "kind-compose/service": "api"},
			},
			{
				Name: "db", Container: "db", Replicas: 1, Controller: &kc.Controller{Kind: "StatefulSet", Name: "db"},
				MatchLabels: map[string]string{"kind-compose/project": "chaos-abc", "kind-compose/service": "db"},
			},
		},
	}
}

// newTest returns a provider over a fake kind-compose, counting Chaos Mesh
// installs.
func newTest(t *testing.T, d *kc.Description) (*Provider, *fakeKC, *[]chaosmesh.Cluster) {
	p, f, installs, _ := newTestAddons(t, d)
	return p, f, installs
}

// newTestAddons is newTest that also records the add-ons applied, as
// "<name> on <context>".
func newTestAddons(t *testing.T, d *kc.Description) (*Provider, *fakeKC, *[]chaosmesh.Cluster, *[]string) {
	t.Helper()
	f := &fakeKC{desc: d}
	var installs []chaosmesh.Cluster
	var applied []string
	p := &Provider{
		ApplyAddon: func(_ context.Context, c addons.Cluster, a addons.Addon) error {
			applied = append(applied, a.Name+" on "+c.Context)
			return nil
		},
		StateDir: t.TempDir(), CacheDir: t.TempDir(),
		KindCompose: func(bin string) KindCompose { f.bins = append(f.bins, bin); return f },
		EnsureChaosMesh: func(_ context.Context, c chaosmesh.Cluster, _ chaosmesh.Options) (chaosmesh.Result, error) {
			installs = append(installs, c)
			return chaosmesh.Installed, nil
		},
	}
	return p, f, &installs, &applied
}

func provision(p *Provider, opts map[string]string, files ...string) (*sdk.Environment, *progress, error) {
	pr := &progress{}
	env, err := p.Provision(context.Background(), &sdk.ProvisionRequest{
		RunId: "chaos-abc", WorkDir: "/work", Options: opts, EnvironmentFiles: files,
	}, pr)
	return env, pr, err
}

func TestProvisionUpsDescribesAndInstallsChaosMeshOnKind(t *testing.T) {
	p, f, installs := newTest(t, description("kind"))
	env, pr, err := provision(p, map[string]string{
		"project-directory": "env", "ready-path.api": "/healthz", "http-port.api": "8080",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"up", "describe"}) {
		t.Errorf("kind-compose calls = %v, want up then describe", f.calls)
	}
	if got := f.projs[0]; got.Name != "chaos-abc" || got.Dir != "/work/env" {
		t.Errorf("up project = %+v, want named after the run id, dir resolved against the work dir", got)
	}
	if len(*installs) != 1 || (*installs)[0].Context != "kind-chaos-lab" ||
		(*installs)[0].Kubeconfig != "/state/kubeconfig" {
		t.Errorf("chaos-mesh installs = %+v, want one on kind-chaos-lab with describe's kubeconfig", *installs)
	}
	if env.GetKubeContext() != "kind-chaos-lab" || env.GetKubeconfig() != "/state/kubeconfig" ||
		env.GetNamespace() != "chaos-abc" {
		t.Errorf("descriptor = %+v", env)
	}
	api, db := env.GetComponents()["api"], env.GetComponents()["db"]
	if api.GetSelector()["kind-compose/service"] != "api" || api.GetContainer() != "api" ||
		api.GetReadyPath() != "/healthz" || api.GetHttpPort() != 8080 || api.GetWorkloadKind() != "" {
		t.Errorf("api component = %+v", api)
	}
	if db.GetWorkloadKind() != "StatefulSet" || db.GetWorkloadName() != "db" {
		t.Errorf("db component = %+v, want its StatefulSet", db)
	}
	if !slices.Contains(pr.logs, "✔ Container api-1  Started") {
		t.Errorf("kind-compose output not streamed as progress: %v", pr.logs)
	}
}

func TestProvisionNeverInstallsChaosMeshOnAContextTarget(t *testing.T) {
	p, _, installs := newTest(t, description("context"))
	if _, pr, err := provision(p, map[string]string{"project-directory": "/env"}); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(strings.Join(pr.steps, "\n"), "only on kind clusters") {
		t.Errorf("steps %v do not say why Chaos Mesh was skipped", pr.steps)
	}
	if len(*installs) != 0 {
		t.Fatalf("installed Chaos Mesh on a context target: %+v", *installs)
	}
}

func TestProvisionChaosMeshCanBeTurnedOff(t *testing.T) {
	p, _, installs := newTest(t, description("kind"))
	if _, _, err := provision(p, map[string]string{"project-directory": "/env", "chaos-mesh": "false"}); err != nil {
		t.Fatal(err)
	}
	if len(*installs) != 0 {
		t.Fatalf("chaos-mesh=false still installed: %+v", *installs)
	}
}

func TestProvisionAddsPrometheusOnKind(t *testing.T) {
	cases := []struct {
		opts     map[string]string
		name     string
		target   string
		endpoint string
		applied  []string
	}{
		{
			name: "default", target: "kind",
			applied:  []string{"Prometheus on kind-chaos-lab"},
			endpoint: "monitoring/prometheus:web",
		},
		{
			name: "and metrics-server", target: "kind",
			opts:     map[string]string{"metrics-server": "true"},
			applied:  []string{"Prometheus on kind-chaos-lab", "metrics-server on kind-chaos-lab"},
			endpoint: "monitoring/prometheus:web",
		},
		{
			name: "turned off", target: "kind",
			opts: map[string]string{"prometheus": "false"},
		},
		{
			name: "one the options name", target: "kind",
			opts:     map[string]string{"prometheus-endpoint": "obs/prom:9090"},
			endpoint: "obs/prom:9090",
		},
		{
			name: "never on a context target", target: "context",
			opts: map[string]string{"metrics-server": "true"},
		},
		{
			name: "a context target's own", target: "context",
			opts:     map[string]string{"prometheus-endpoint": "http://prom:9090"},
			endpoint: "http://prom:9090",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _, _, applied := newTestAddons(t, description(c.target))
			opts := map[string]string{"project-directory": "/env"}
			maps.Copy(opts, c.opts)
			env, _, err := provision(p, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*applied, c.applied) {
				t.Errorf("applied %v, want %v", *applied, c.applied)
			}
			if got := env.GetEndpoints()["prometheus"]; got != c.endpoint {
				t.Errorf("prometheus endpoint %q, want %q", got, c.endpoint)
			}
		})
	}
}

// Under a vcluster, what reads the kubelets goes on the real cluster, and a
// relay inside the vcluster is what chaos-lab is pointed at.
func TestProvisionPutsPrometheusOnTheHostUnderAVCluster(t *testing.T) {
	d := description("kind")
	d.Context = "vcluster-chaos-abc"
	d.Host = &kc.Host{Kubeconfig: "/state/kubeconfig", Context: "kind-shared", Namespace: "chaos-abc"}
	p, _, installs, applied := newTestAddons(t, d)
	var askedIP string
	p.Kube = func(c kindaws.Cluster) (kubernetes.Interface, error) {
		askedIP = c.Context
		return fake.NewClientset(&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "prometheus", Namespace: "monitoring"},
			Spec:       corev1.ServiceSpec{ClusterIP: "10.96.0.7"},
		}), nil
	}
	env, _, err := provision(p, map[string]string{"project-directory": "/env", "metrics-server": "true"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Prometheus on kind-shared", "Prometheus relay on vcluster-chaos-abc", "metrics-server on kind-shared",
	}
	if !slices.Equal(*applied, want) || askedIP != "kind-shared" {
		t.Errorf("applied %v (ClusterIP asked of %q), want %v", *applied, askedIP, want)
	}
	if got := env.GetEndpoints()["prometheus"]; got != "monitoring/prometheus:web" ||
		env.GetKubeContext() != "vcluster-chaos-abc" {
		t.Errorf("endpoint %q on %q, want the relay in the vcluster", got, env.GetKubeContext())
	}
	if len(*installs) != 1 || (*installs)[0].Context != "vcluster-chaos-abc" {
		t.Errorf("chaos-mesh installs %+v, want one inside the vcluster", *installs)
	}
}

func TestProvisionFailsWhenPrometheusDoesNot(t *testing.T) {
	p, _, _ := newTest(t, description("kind"))
	p.ApplyAddon = func(context.Context, addons.Cluster, addons.Addon) error { return errors.New("not ready") }
	if _, _, err := provision(p, map[string]string{"project-directory": "/env"}); err == nil ||
		!strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err = %v, want the add-on's failure", err)
	}
}

func TestScenarioFilesTakePrecedence(t *testing.T) {
	p, f, _ := newTest(t, description("kind"))
	if _, _, err := provision(p, map[string]string{"file": "a.yml,b.yml"}, "/scenario/compose.yaml"); err != nil {
		t.Fatal(err)
	}
	if got := f.projs[0].Files; !slices.Equal(got, []string{"/scenario/compose.yaml"}) {
		t.Errorf("files = %v, want the scenario's own", got)
	}
}

func TestProvisionRefusals(t *testing.T) {
	cases := []struct {
		opts map[string]string
		req  func(*sdk.ProvisionRequest)
		name string
		want string
		code codes.Code
	}{
		{name: "no project", code: codes.InvalidArgument, want: "no compose project"},
		{name: "a rig that cannot render", req: func(r *sdk.ProvisionRequest) {
			r.Rig = &chaos.RigSpec{Components: []string{"api"}}
		}, code: codes.InvalidArgument, want: `component "api" has neither an image nor a build`},
		{
			name: "unknown option", opts: map[string]string{"project-dir": "/x"},
			code: codes.InvalidArgument, want: `unknown provider option "project-dir"`,
		},
		{
			name: "attach option", opts: map[string]string{"project-directory": "/x", "project": "p"},
			code: codes.InvalidArgument, want: "for -attach",
		},
		{
			name: "bad port", opts: map[string]string{"project-directory": "/x", "http-port.api": "web"},
			code: codes.InvalidArgument, want: "want a port number",
		},
		{
			name: "unknown service", opts: map[string]string{"project-directory": "/x", "ready-path.apii": "/r"},
			code: codes.InvalidArgument, want: "ready-path.apii",
		},
	}
	for _, c := range cases {
		p, _, _ := newTest(t, description("kind"))
		req := &sdk.ProvisionRequest{RunId: "chaos-abc", WorkDir: "/work", Options: c.opts}
		if c.req != nil {
			c.req(req)
		}
		_, err := p.Provision(context.Background(), req, &progress{})
		if status.Code(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %s containing %q", c.name, err, c.code, c.want)
		}
	}
}

// Teardown gets only the run id; it must find what Provision stood up, even
// when Provision failed halfway, and be a no-op afterwards.
func TestTeardownUsesTheRunRecordAndIsIdempotent(t *testing.T) {
	p, f, _ := newTest(t, description("kind"))
	f.upErr = errors.New("build failed")
	if _, _, err := provision(p, map[string]string{"project-directory": "/env", "kind-compose": "/bin/kc"}); err == nil {
		t.Fatal("provision succeeded with a failing up")
	}
	td := &sdk.TeardownRequest{RunId: "chaos-abc"}
	if err := p.Teardown(context.Background(), td, &progress{}); err != nil {
		t.Fatal(err)
	}
	last := f.projs[len(f.projs)-1]
	if f.calls[len(f.calls)-1] != "down" || last.Name != "chaos-abc" || last.Dir != "/env" ||
		f.bins[len(f.bins)-1] != "/bin/kc" {
		t.Fatalf("teardown: calls %v, project %+v, bin %v", f.calls, last, f.bins)
	}
	n := len(f.calls)
	if err := p.Teardown(context.Background(), td, &progress{}); err != nil || len(f.calls) != n {
		t.Fatalf("second teardown: err %v, calls %v; want a no-op", err, f.calls[n:])
	}
}

func TestTeardownWithoutAProvisionIsANoOp(t *testing.T) {
	p, f, _ := newTest(t, description("kind"))
	if err := p.Teardown(
		context.Background(),
		&sdk.TeardownRequest{RunId: "chaos-never"},
		&progress{},
	); err != nil ||
		len(f.calls) != 0 {
		t.Fatalf("err %v, calls %v", err, f.calls)
	}
}

func TestRunIDsAreSafeFileNames(t *testing.T) {
	p, _, _ := newTest(t, description("kind"))
	for _, id := range []string{"../etc/passwd", "", "Chaos-ABC", "a/b"} {
		if err := p.Teardown(context.Background(), &sdk.TeardownRequest{RunId: id}, &progress{}); err == nil {
			t.Errorf("run id %q accepted", id)
		}
	}
}

func TestAttachDescribesWithoutUpOrInstall(t *testing.T) {
	p, f, installs := newTest(t, description("kind"))
	env, err := p.Attach(context.Background(), map[string]string{"project-directory": "/env", "project": "chaos-basic"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"describe"}) || f.projs[0].Name != "chaos-basic" || len(*installs) != 0 {
		t.Errorf("attach: calls %v, project %+v, installs %v; want describe only", f.calls, f.projs[0], *installs)
	}
	if env.GetKubeContext() != "kind-chaos-lab" {
		t.Errorf("descriptor = %+v", env)
	}
	if _, err := p.Attach(context.Background(), nil); status.Code(err) != codes.InvalidArgument {
		t.Errorf("attach with no project: %v, want InvalidArgument", err)
	}
}

// apiRig declares api and db, as description() describes them.
func apiRig() *chaos.RigSpec {
	return &chaos.RigSpec{
		Components: []string{"api", "db"},
		Knobs: map[string]string{
			"api.build": "services/api", "api.http_port": "8080", "api.ready_path": "/healthz",
			"db.image": "postgres:17", "db.ready_path": "/db-ready",
		},
		EnvOverrides: map[string]*chaos.EnvOverride{"api": {Env: map[string]string{"TOKEN": "s3cret"}}},
	}
}

func provisionRig(p *Provider, rig *chaos.RigSpec, opts map[string]string, files ...string) (*sdk.Environment, error) {
	return p.Provision(context.Background(), &sdk.ProvisionRequest{
		RunId: "chaos-abc", WorkDir: "/work", Rig: rig, Options: opts, EnvironmentFiles: files,
	}, &progress{})
}

// A scenario that declares its environment needs no compose file: the
// provider renders one for the run, and the options still choose the target.
func TestProvisionRendersADeclaredEnvironment(t *testing.T) {
	p, f, _ := newTest(t, description("kind"))
	env, err := provisionRig(p, apiRig(), map[string]string{"target": "ephemeral", "ready-path.db": "/mine"})
	if err != nil {
		t.Fatal(err)
	}
	up := f.projs[0]
	want, _ := p.composePath("chaos-abc")
	if !slices.Equal(up.Files, []string{want}) || up.Target != "ephemeral" || up.Name != "chaos-abc" {
		t.Fatalf("up project = %+v, want the rendered %s on the chosen target", up, want)
	}
	b, err := os.ReadFile(want) //nolint:gosec // the test's own state dir
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "context: /work/services/api") || !strings.Contains(string(b), "s3cret") {
		t.Errorf("rendered file lacks the resolved build context or the env override:\n%s", b)
	}
	if st, _ := os.Stat(want); st.Mode().Perm() != 0o600 {
		t.Errorf("rendered file mode %v, want 0600: env overrides can be secrets", st.Mode().Perm())
	}
	api, db := env.GetComponents()["api"], env.GetComponents()["db"]
	if api.GetHttpPort() != 8080 || api.GetReadyPath() != "/healthz" {
		t.Errorf("api = %+v, want the port and ready path the rig declared", api)
	}
	if db.GetReadyPath() != "/mine" {
		t.Errorf("db ready path = %q, want the option over the rig's", db.GetReadyPath())
	}
	if err := p.Teardown(context.Background(), &sdk.TeardownRequest{RunId: "chaos-abc"}, &progress{}); err != nil {
		t.Fatal(err)
	}
	if f.calls[len(f.calls)-1] != "down" || !slices.Equal(f.projs[len(f.projs)-1].Files, []string{want}) {
		t.Errorf("teardown: calls %v, project %+v; want down with the rendered file", f.calls, f.projs[len(f.projs)-1])
	}
	if _, err := os.Stat(want); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rendered file still there after teardown: %v", err)
	}
}

// A scenario's own environment files take precedence over its rig, and the
// rig over -provider-opt files.
func TestDeclarationPrecedence(t *testing.T) {
	p, f, _ := newTest(t, description("kind"))
	if _, err := provisionRig(p, apiRig(), map[string]string{"file": "/opt.yml"}, "/scenario.yml"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.projs[0].Files, []string{"/scenario.yml"}) {
		t.Errorf("files = %v, want the scenario's own", f.projs[0].Files)
	}
	p2, f2, _ := newTest(t, description("kind"))
	if _, err := provisionRig(p2, apiRig(), map[string]string{"file": "/opt.yml"}); err != nil {
		t.Fatal(err)
	}
	if want, _ := p2.composePath("chaos-abc"); !slices.Equal(f2.projs[0].Files, []string{want}) {
		t.Errorf("files = %v, want the rendered rig over the option", f2.projs[0].Files)
	}
}
