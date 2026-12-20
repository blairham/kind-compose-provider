// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/blairham/kind-compose-provider/internal/kc"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/internal/vcluster"
	"github.com/blairham/kind-compose-provider/pkg/chaosmesh"
	"github.com/blairham/kind-compose-provider/pkg/services"
)

// fakeKindAWS stands in for kind-aws: create makes the cluster reachable,
// and install, which kind-compose's up runs through the kind-aws target,
// leaves an instance in the fake cluster as kind-aws does (its namespace,
// state and CA).
type fakeKindAWS struct {
	cs           *fake.Clientset
	installErr   error
	noPI         bool                  // the host has no kind-aws Pod Identity
	associations []kindaws.Association // the host's
	kubeconfig   string
	calls        []string
	exists       bool
}

func (f *fakeKindAWS) Create(_ context.Context, config string, _ func(string)) error {
	if _, err := os.Stat(config); err != nil {
		return err
	}
	f.calls = append(f.calls, "create "+filepath.Base(config))
	f.exists = true
	return nil
}

func (f *fakeKindAWS) Kubeconfig(context.Context, string) (string, error) { return f.kubeconfig, nil }

func (f *fakeKindAWS) install(ctx context.Context, ns string) error {
	f.calls = append(f.calls, "install "+ns)
	_, err := f.cs.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}},
		metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) { // kind-aws creates it when missing
		return err
	}
	if f.installErr != nil {
		return f.installErr
	}
	if _, err = f.cs.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: services.StateConfigMap, Namespace: ns},
		Data: map[string]string{"endpoints": "master.cache.abc123.use1.cache.amazonaws.com elasticache-cache\n" +
			"b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com msk-orders-b-1\n" +
			"b-2.orders.abc123.c2.kafka.us-east-1.amazonaws.com msk-orders-b-2"},
	}, metav1.CreateOptions{}); err != nil {
		return err
	}
	_, err = f.cs.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: services.CASecret, Namespace: ns},
		Data:       map[string][]byte{"ca.crt": []byte("PEM")},
	}, metav1.CreateOptions{})
	return err
}

const servicesYAML = `elasticache:
  - primaryEndpoint: master.cache.abc123.use1.cache.amazonaws.com
    transitEncryptionEnabled: true
msk:
  - clusterName: orders
    brokers:
      - b-1.orders.abc123.c2.kafka.us-east-1.amazonaws.com
      - b-2.orders.abc123.c2.kafka.us-east-1.amazonaws.com
`

// fakeVC stands in for the vcluster SDK: install makes the host namespace,
// uninstall deletes it.
type fakeVC struct {
	host     *fake.Clientset
	fromHost map[string]string
	sync     bool // the last install synced ServiceAccounts to the host
	spec     vcluster.Spec
	calls    []string
	closed   int
}

func (v *fakeVC) Install(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) error {
	v.calls = append(v.calls, "install "+s.Name+" on "+h.Context)
	v.fromHost, v.sync, v.spec = s.FromHost, s.SyncServiceAccounts, s
	_, err := v.host.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: s.Namespace}},
		metav1.CreateOptions{})
	return err
}

func (v *fakeVC) Uninstall(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) error {
	v.calls = append(v.calls, "uninstall "+s.Name+" on "+h.Context)
	_ = v.host.CoreV1().Namespaces().Delete(ctx, s.Namespace, metav1.DeleteOptions{})
	return nil
}

const vcKubeconfig = `apiVersion: v1
kind: Config
clusters: [{name: my-vcluster, cluster: {server: "https://localhost:8443", certificate-authority-data: Q0E=}}]
users: [{name: my-vcluster, user: {client-certificate-data: Q0VSVA==, client-key-data: S0VZ}}]
contexts: [{name: my-vcluster, context: {cluster: my-vcluster, user: my-vcluster}}]
current-context: my-vcluster
`

func (v *fakeVC) Kubeconfig(context.Context, kindaws.Cluster, vcluster.Spec) ([]byte, error) {
	return []byte(vcKubeconfig), nil
}

type fakeForward struct{ v *fakeVC }

func (fakeForward) Port() int { return 41234 }
func (f fakeForward) Close()  { f.v.closed++ }

func (v *fakeVC) Forward(context.Context, kindaws.Cluster, vcluster.Spec, int) (Forwarder, error) {
	return fakeForward{v}, nil
}

// modeTest is a provider over fake kind-compose, kind-aws and vcluster, a
// host cluster reachable once created (or from the start, existing), and the
// vcluster's own API, where kind-aws's stand-ins land.
type modeTest struct {
	p      *Provider
	f      *fakeKC
	ka     *fakeKindAWS
	vc     *fakeVC
	addons *[]string
	meshes *[]chaosmesh.Cluster
	daemon []chaosmesh.Daemon // each install's chaos-daemon placement
	work   string
	user   string
}

func newModeTest(t *testing.T, existing bool) *modeTest {
	t.Helper()
	d := description("context")
	d.Namespace, d.Context = "chaos-abc", "vcluster-chaos-abc"
	p, f, meshes, applied := newTestAddons(t, d)
	m := &modeTest{p: p, f: f, work: t.TempDir(), addons: applied, meshes: meshes}
	for name, body := range map[string]string{
		"compose.yaml":     "services: {api: {image: x}}\n",
		"kind-compose.yml": "compose: compose.yaml\ntargets: {lab: {kind: {}}}\n",
		"kind-aws.yml":     servicesYAML,
		"kubeconfig":       "",
	} {
		if err := os.WriteFile(filepath.Join(m.work, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.user = filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(m.user, []byte("apiVersion: v1\nkind: Config\ncurrent-context: mine\n"+
		"clusters: [{name: mine, cluster: {server: https://mine}}]\nusers: [{name: mine, user: {token: t}}]\n"+
		"contexts: [{name: mine, context: {cluster: mine, user: mine}}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", m.user)
	inner := fake.NewClientset()
	m.ka = &fakeKindAWS{cs: inner, kubeconfig: filepath.Join(m.work, "kubeconfig"), exists: existing}
	m.vc = &fakeVC{host: fake.NewClientset()}
	p.KindAWS = func(string) KindAWS { return m.ka }
	m.f.onUp = func(proj kc.Project) error {
		b, err := os.ReadFile(proj.Config)
		if err != nil || !strings.Contains(string(b), "provider: kind-aws") {
			return err
		}
		return m.ka.install(t.Context(), "chaos-abc")
	}
	p.VClusters = m.vc
	ensure := p.EnsureChaosMesh
	p.EnsureChaosMesh = func(ctx context.Context, c chaosmesh.Cluster, o chaosmesh.Options) (chaosmesh.Result, error) {
		m.daemon = append(m.daemon, o.Daemon)
		return ensure(ctx, c, o)
	}
	p.Kube = func(c kindaws.Cluster) (kubernetes.Interface, error) {
		switch {
		case c.Context == "vcluster-chaos-abc":
			return inner, nil
		case c.Context == "kind-lab-aws" && !m.ka.exists:
			return nil, errors.New("no such cluster")
		}
		return m.vc.host, nil
	}
	return m
}

func (m *modeTest) provision(opts map[string]string) (*sdk.Environment, error) {
	opts["project-directory"] = "."
	return m.p.Provision(context.Background(), provisionRequest(m, opts), &progress{})
}

func provisionRequest(m *modeTest, opts map[string]string) *sdk.ProvisionRequest {
	opts["project-directory"] = "."
	return &sdk.ProvisionRequest{RunId: "chaos-abc", WorkDir: m.work, Options: opts}
}

func (m *modeTest) teardown(t *testing.T) {
	t.Helper()
	if err := m.p.Teardown(context.Background(), &sdk.TeardownRequest{RunId: "chaos-abc"}, &progress{}); err != nil {
		t.Fatal(err)
	}
}

func (m *modeTest) hostNamespace(t *testing.T) bool {
	t.Helper()
	_, err := m.vc.host.CoreV1().Namespaces().Get(t.Context(), "chaos-abc", metav1.GetOptions{})
	return err == nil
}

func (m *modeTest) userContexts(t *testing.T) (string, []string) {
	t.Helper()
	c, err := clientcmd.LoadFromFile(m.user)
	if err != nil {
		t.Fatal(err)
	}
	return c.CurrentContext, slices.Sorted(maps.Keys(c.Contexts))
}

// Local: the kind-aws cluster is created when missing; the run gets a
// vcluster on it, reached through a forward and added to the user's
// kubeconfig without touching the current context; Chaos Mesh, the
// Prometheus relay and the stand-ins go inside it, before the project; the
// project goes to it as a context target with its own compose files; and
// Teardown takes the vcluster, its namespace and its context away.
func TestLocalModeRunsInAVCluster(t *testing.T) {
	m := newModeTest(t, false)
	env, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"})
	if err != nil {
		t.Fatal(err)
	}
	// The install is kind-compose up's, through the kind-aws target.
	if !slices.Equal(m.ka.calls, []string{"create lab-aws.yml", "install chaos-abc"}) {
		t.Errorf("kind-aws calls = %q", m.ka.calls)
	}
	if !slices.Equal(m.vc.calls, []string{"install chaos-abc on kind-lab-aws"}) ||
		m.vc.fromHost["monitoring/prometheus"] != "monitoring/prometheus-host" {
		t.Errorf("vcluster calls = %q, from host %v", m.vc.calls, m.vc.fromHost)
	}
	if !slices.Equal(*m.addons, []string{"Prometheus on kind-lab-aws", "Prometheus relay on vcluster-chaos-abc"}) {
		t.Errorf("add-ons = %q", *m.addons)
	}
	if len(*m.meshes) != 1 || (*m.meshes)[0].Context != "vcluster-chaos-abc" {
		t.Errorf("Chaos Mesh installs = %v; want one, in the vcluster", *m.meshes)
	}
	if !slices.Equal(m.daemon, []chaosmesh.Daemon{chaosmesh.DaemonOnNamed}) {
		t.Errorf("chaos-daemon placement %v; want only on the nodes named for the run's pods", m.daemon)
	}
	cfg, err := os.ReadFile(filepath.Join(m.p.StateDir, "kind-aws", "lab-aws.yml"))
	if err != nil || !strings.Contains(string(cfg), "name: lab-aws\n") {
		t.Errorf("cluster config = %q, %v", cfg, err)
	}
	proj := m.f.projs[0]
	if !slices.Equal(proj.Files, []string{filepath.Join(m.work, "compose.yaml")}) || proj.Target != "" {
		t.Errorf("project files %v, target %q", proj.Files, proj.Target)
	}
	kcYAML, err := os.ReadFile(proj.Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"provider: kind-aws", "namespace: chaos-abc", "chaos-abc.kind-aws.yml"} {
		if !strings.Contains(string(kcYAML), want) {
			t.Errorf("run's kind-compose.yml lacks %q:\n%s", want, kcYAML)
		}
	}
	run, err := clientcmd.LoadFromFile(filepath.Join(m.p.StateDir, "runs", "chaos-abc.kubeconfig"))
	if err != nil || run.Clusters["vcluster-chaos-abc"] == nil ||
		run.Clusters["vcluster-chaos-abc"].Server != "https://127.0.0.1:41234" {
		t.Errorf("run kubeconfig = %+v, %v; want vcluster-chaos-abc at the forward", run, err)
	}
	if cur, ctxs := m.userContexts(t); cur != "mine" || !slices.Equal(ctxs, []string{"mine", "vcluster-chaos-abc"}) {
		t.Errorf("user kubeconfig: current %q, contexts %v", cur, ctxs)
	}
	eps := env.GetEndpoints()
	if eps["redis"] != "chaos-abc/elasticache-cache:6379" || eps["redis.tls_ca"] != "PEM" ||
		!strings.Contains(eps["kafka.broker_map"], "=chaos-abc/msk-orders-b-2") ||
		eps["prometheus"] != "monitoring/prometheus:web" {
		t.Errorf("endpoints = %v", eps)
	}

	m.teardown(t)
	if !slices.Contains(m.f.calls, "down") || m.vc.closed != 1 {
		t.Errorf("kind-compose calls %v, forwards closed %d; want a down and the forward closed", m.f.calls, m.vc.closed)
	}
	if m.hostNamespace(t) {
		t.Error("the run's host namespace outlived Teardown")
	}
	if cur, ctxs := m.userContexts(t); cur != "mine" || !slices.Equal(ctxs, []string{"mine"}) {
		t.Errorf("user kubeconfig after teardown: current %q, contexts %v", cur, ctxs)
	}
	if _, err := os.Stat(proj.Config); !os.IsNotExist(err) {
		t.Errorf("the run's kind-compose.yml outlived Teardown: %v", err)
	}
	m.teardown(t) // again: a no-op
}

// An existing, reachable cluster is reused, not created again; with no
// services option nothing of kind-aws's is installed.
func TestLocalModeReusesTheCluster(t *testing.T) {
	m := newModeTest(t, true)
	env, err := m.provision(map[string]string{"cluster": "lab-aws", "prometheus": "false", "chaos-mesh": "false"})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ka.calls) != 0 || len(*m.addons) != 0 || len(*m.meshes) != 0 {
		t.Errorf("kind-aws calls %q, add-ons %q, meshes %v; want none", m.ka.calls, *m.addons, *m.meshes)
	}
	if _, ok := env.GetEndpoints()["kafka"]; ok {
		t.Error("kafka endpoint with no services")
	}
	m.teardown(t)
}

// Remote: the vcluster goes on the named context, which is never created and
// gets no Prometheus of the provider's; one named on the host is relayed.
func TestRemoteModeUsesTheContext(t *testing.T) {
	m := newModeTest(t, false)
	env, err := m.provision(map[string]string{
		"context": "dev", "kubeconfig": "kubeconfig", "registry": "registry.example/me", "services": "kind-aws.yml",
		"prometheus-endpoint": "obs/prom-server:9090",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.ka.calls, []string{"install chaos-abc"}) {
		t.Errorf("kind-aws calls = %q; want only the install", m.ka.calls)
	}
	if !slices.Equal(m.vc.calls, []string{"install chaos-abc on dev"}) ||
		m.vc.fromHost["obs/prom-server"] != "monitoring/prometheus-host" {
		t.Errorf("vcluster calls %q, from host %v", m.vc.calls, m.vc.fromHost)
	}
	if !slices.Equal(*m.addons, []string{"Prometheus relay on vcluster-chaos-abc"}) {
		t.Errorf("add-ons = %q; want only the relay", *m.addons)
	}
	kcYAML, _ := os.ReadFile(m.f.projs[0].Config)
	if !strings.Contains(string(kcYAML), "registry: registry.example/me") {
		t.Errorf("run's kind-compose.yml lacks the registry:\n%s", kcYAML)
	}
	if env.GetEndpoints()["kafka"] == "" || env.GetEndpoints()["prometheus"] != "monitoring/prometheus:web" {
		t.Errorf("endpoints = %v", env.GetEndpoints())
	}
	m.teardown(t)
	if m.hostNamespace(t) {
		t.Error("the run's host namespace outlived Teardown")
	}
}

// A remote run is placed where the options say: its vcluster, and through
// it every pod, on the labeled nodes, tolerating their taints.
func TestRemoteModePlacesTheRun(t *testing.T) {
	m := newModeTest(t, false)
	if _, err := m.provision(map[string]string{
		"context": "dev", "prometheus-endpoint": "obs/prom-server:9090",
		"node-selector": "plane=perf, kubernetes.io/arch=arm64", "tolerations": "plane=perf:NoSchedule",
	}); err != nil {
		t.Fatal(err)
	}
	s := m.vc.spec
	if !maps.Equal(s.NodeSelector, map[string]string{"plane": "perf", "kubernetes.io/arch": "arm64"}) ||
		!slices.Equal(s.Tolerations, []string{"plane=perf:NoSchedule"}) {
		t.Errorf("vcluster placed by %v, tolerating %v", s.NodeSelector, s.Tolerations)
	}
	m.teardown(t)
}

// A context that does not answer stops the run before anything is created
// or recorded.
func TestRemoteModeRefusesAnUnreachableContext(t *testing.T) {
	m := newModeTest(t, false)
	m.p.Kube = func(kindaws.Cluster) (kubernetes.Interface, error) { return nil, errors.New("connection refused") }
	if _, err := m.provision(map[string]string{"context": "gone"}); err == nil {
		t.Fatal("provisioned against an unreachable context")
	}
	if len(m.f.calls) != 0 || len(m.vc.calls) != 0 {
		t.Errorf("kind-compose calls %v, vcluster calls %v; want none", m.f.calls, m.vc.calls)
	}
	entries, _ := os.ReadDir(filepath.Join(m.p.StateDir, "runs"))
	if len(entries) != 0 {
		t.Errorf("state left behind: %v", entries)
	}
}

// A provision that fails installing the stand-ins (in up, through the
// kind-aws target) is still torn down completely: the vcluster, its
// namespace and its context, after a down that removes what kind-aws made.
func TestFailedInstallIsTornDown(t *testing.T) {
	m := newModeTest(t, true)
	m.ka.installErr = errors.New("msk did not become ready")
	if _, err := m.provision(map[string]string{"cluster": "lab-aws", "services": "kind-aws.yml"}); err == nil ||
		!strings.Contains(err.Error(), "msk did not become ready") {
		t.Fatalf("provision = %v; want the failed install", err)
	}
	m.teardown(t)
	if m.hostNamespace(t) {
		t.Error("the vcluster's namespace outlived Teardown")
	}
	if _, ctxs := m.userContexts(t); !slices.Equal(ctxs, []string{"mine"}) {
		t.Errorf("user contexts after teardown: %v", ctxs)
	}
}

// A host namespace named like the run that was already there is never taken:
// the vcluster's namespace is deleted with it.
func TestModeRefusesAnExistingNamespace(t *testing.T) {
	m := newModeTest(t, true)
	if _, err := m.vc.host.CoreV1().Namespaces().Create(t.Context(),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "chaos-abc"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.provision(map[string]string{"cluster": "lab-aws"}); err == nil {
		t.Fatal("provisioned into an existing namespace")
	}
	m.teardown(t)
	if !m.hostNamespace(t) || len(m.vc.calls) != 0 {
		t.Errorf("an existing namespace was touched: vcluster calls %q", m.vc.calls)
	}
}

func TestModeOptionsConflict(t *testing.T) {
	for _, opts := range []map[string]string{
		{"cluster": "a", "context": "b"},
		{"cluster": "a", "target": "lab"},
		{"kubeconfig": "k"},
		{"registry": "r"},
		{"services": "kind-aws.yml"},
		{"cluster": "Not_A_Name"},
		{"node-selector": "plane=perf"},
		{"tolerations": "plane=perf:NoSchedule"},
		{"context": "dev", "node-selector": "plane"},
		{"context": "dev", "node-selector": ","},
		{"context": "dev", "tolerations": "plane=perf"},
		{"context": "dev", "tolerations": "plane=perf:Never"},
		{"context": "dev", "tolerations": "=perf:NoSchedule"},
	} {
		if _, err := parseOptions(opts, "/work"); err == nil {
			t.Errorf("%v parsed", opts)
		}
	}
}

func TestComposeFiles(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "docker-compose.yml"), "")
	got, err := composeFiles(kcProject(sub), dir)
	if err == nil {
		t.Errorf("no compose file in %s: %v", sub, got)
	}
	got, err = composeFiles(kcProject(dir), "")
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, "docker-compose.yml")}) {
		t.Errorf("default name: %v, %v", got, err)
	}
	write(filepath.Join(dir, "kind-compose.yml"), "compose: [a.yaml, /abs/b.yaml]\n")
	got, err = composeFiles(kcProject(sub), "") // found walking up
	if err != nil || !slices.Equal(got, []string{filepath.Join(dir, "a.yaml"), "/abs/b.yaml"}) {
		t.Errorf("kind-compose.yml's list: %v, %v", got, err)
	}
}

func kcProject(dir string) kc.Project { return kc.Project{Dir: dir} }

// A prometheus-endpoint with a named port relays the host Service's number
// for that name; a name the Service does not have fails, naming it.
func TestRemoteModeRelaysANamedPort(t *testing.T) {
	m := newModeTest(t, false)
	if _, err := m.vc.host.CoreV1().Services("obs").Create(t.Context(), &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "prom-server", Namespace: "obs"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{
			{Name: "metrics", Port: 8080}, {Name: "web", Port: 9090},
		}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	host := &modeRecord{Host: kindaws.Cluster{Context: "dev"}}
	relay, err := m.p.hostPrometheus(t.Context(), host, options{promEndpoint: "obs/prom-server:web"}, &progress{})
	if err != nil || relay == nil || relay.port != "9090" ||
		relay.fromHost["obs/prom-server"] != "monitoring/prometheus-host" {
		t.Fatalf("relay = %+v, %v; want port 9090 from obs/prom-server", relay, err)
	}
	_, err = m.p.hostPrometheus(t.Context(), host, options{promEndpoint: "obs/prom-server:grpc"}, &progress{})
	if err == nil || !strings.Contains(err.Error(), "no port named grpc") {
		t.Errorf("an unknown port name: %v", err)
	}
	if _, err := m.provision(
		map[string]string{"context": "dev", "prometheus-endpoint": "obs/prom-server:web"},
	); err != nil {
		t.Fatalf("a run with a named port: %v", err)
	}
	m.teardown(t)
}
