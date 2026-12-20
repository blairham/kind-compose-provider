// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/blairham/kind-compose-provider/internal/kc"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/pkg/services"
)

// The local and remote modes. chaos-lab says only how to run; with the
// cluster option (local) the provider makes sure a shared kind-aws cluster
// exists, and with context (remote) it uses that existing cluster. Either
// way that is only the host: every run gets a vcluster of its own on it,
// named after the run id in a host namespace of the same name (vc.go), and
// everything else happens inside: Chaos Mesh, kind-aws's RDS, ElastiCache and
// MSK stand-ins (with the services option), and the project. So the
// environment a scenario sees is the same on kind-aws and on EKS, and a run
// leaves nothing on the host but what the vcluster's deletion takes with it.
//
// kind-compose is pointed at the vcluster by the run's own kind-compose.yml
// (runs/<run id>.kind-compose.yml), a single context target, with the
// project's compose files passed with -f: the project's own kind-compose.yml
// still says which files make it up and nothing about where it goes.

// KindAWS runs kind-aws; the CLI satisfies it, tests fake it.
type KindAWS interface {
	Create(ctx context.Context, config string, line func(string)) error
	Kubeconfig(ctx context.Context, config string) (string, error)
	PodIdentityList(ctx context.Context, c kindaws.Cluster, namespace string) ([]kindaws.Association, error)
	PodIdentityDelete(ctx context.Context, c kindaws.Cluster, id string, line func(string)) error
}

// kindAWS is the kind-aws a run uses: bin when the kind-aws option named one,
// else the release internal/kindaws pins, run by kindCompose (its lock is
// written under the state dir).
func (p *Provider) kindAWS(bin, kindCompose string) KindAWS {
	if p.KindAWS != nil {
		return p.KindAWS(bin)
	}
	if bin != "" {
		return kindaws.CLI{Bin: bin}
	}
	ka, err := kindaws.Pinned(filepath.Join(p.StateDir, "kind-aws"), cmp.Or(kindCompose, "kind-compose"))
	if err != nil {
		return failedKindAWS{err}
	}
	return ka
}

// failedKindAWS is a kind-aws that could not be set up: every call says why.
type failedKindAWS struct{ err error }

func (f failedKindAWS) Create(context.Context, string, func(string)) error { return f.err }

func (f failedKindAWS) Kubeconfig(context.Context, string) (string, error) { return "", f.err }

func (f failedKindAWS) PodIdentityList(context.Context, kindaws.Cluster, string) ([]kindaws.Association, error) {
	return nil, f.err
}

func (f failedKindAWS) PodIdentityDelete(context.Context, kindaws.Cluster, string, func(string)) error {
	return f.err
}

func (p *Provider) kube(c kindaws.Cluster) (kubernetes.Interface, error) {
	if p.Kube != nil {
		return p.Kube(c)
	}
	return kubeClient(c)
}

// kubeClient is a client for c's context, never the current one.
func kubeClient(c kindaws.Cluster) (kubernetes.Interface, error) {
	cfg, err := restConfig(c)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

// restConfig is c's context's client config, never the current context's.
func restConfig(c kindaws.Cluster) (*rest.Config, error) {
	if c.Context == "" {
		return nil, errors.New("no kube context; refusing to use the current one")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if c.Kubeconfig != "" {
		rules.ExplicitPath = c.Kubeconfig
	}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: c.Context}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube context %s: %w", c.Context, err)
	}
	return cfg, nil
}

// modeRecord is what Teardown needs of a mode run, besides kind-compose's
// project: the host, and the vcluster on it.
type modeRecord struct {
	Host    kindaws.Cluster `json:"host"`
	KindAWS string          `json:"kindAWS,omitempty"` // "": the pinned one, through KindCompose
	// KindCompose runs the pinned kind-aws.
	KindCompose string `json:"kindCompose,omitempty"`
	Name        string `json:"name"`     // the vcluster, and its host namespace
	Port        int    `json:"port"`     // its API's local forward
	Services    bool   `json:"services"` // kind-aws's stand-ins installed in it
	Merged      bool   `json:"merged"`   // its context is in the user's kubeconfig
	// PodIdentity: the vcluster syncs ServiceAccounts to the host, and the
	// run's Pod Identity associations are made there (podidentity.go).
	PodIdentity bool `json:"podIdentity,omitempty"`
	// NodeSelector and Tolerations place the vcluster and every pod it
	// syncs (node-selector, tolerations).
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	Tolerations  []string          `json:"tolerations,omitempty"`
}

// vc is the vcluster as a kube target: the run's kubeconfig and context.
func (p *Provider) vc(m *modeRecord) kindaws.Cluster {
	path, _ := p.runFile(m.Name, ".kubeconfig") //nolint:errcheck // the run id was validated with the record
	return kindaws.Cluster{Kubeconfig: path, Context: vcContext(m.Name)}
}

// vcContext is a run's vcluster's context name.
func vcContext(runID string) string { return "vcluster-" + runID }

// localClusterConfig is the kind-aws.yml the provider creates a local
// cluster from: one node group and nothing else, since the run's stand-ins
// are installed into its own namespace by the services layer.
func localClusterConfig(name string) []byte {
	return []byte("# Written by kind-compose-provider for chaos-lab's local mode.\n" +
		"name: " + name + "\nregion: us-east-1\nnodeGroups:\n  - name: default\n")
}

// cluster is where a mode run goes: for local, the kind-aws cluster, created
// when it is missing or cannot be reached; for remote, the context as given.
func (p *Provider) cluster(ctx context.Context, o options, pr sdk.Progress) (kindaws.Cluster, error) {
	if o.context != "" {
		c := kindaws.Cluster{Kubeconfig: o.kubeconfig, Context: o.context}
		if err := p.reachable(ctx, c); err != nil {
			return c, fmt.Errorf("remote cluster: %w", err)
		}
		return c, nil
	}
	cfg := filepath.Join(p.StateDir, "kind-aws", o.cluster+".yml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		return kindaws.Cluster{}, err
	}
	if err := os.WriteFile(cfg, localClusterConfig(o.cluster), 0o600); err != nil {
		return kindaws.Cluster{}, err
	}
	ka := p.kindAWS(o.kindAWS, o.bin)
	path, err := ka.Kubeconfig(ctx, cfg)
	if err != nil {
		return kindaws.Cluster{}, err
	}
	c := kindaws.Cluster{Kubeconfig: path, Context: "kind-" + o.cluster}
	if rerr := p.reachable(ctx, c); rerr == nil {
		pr.Step("kind-aws cluster " + o.cluster + ": reused")
		return c, nil
	}
	pr.Step("kind-aws create " + o.cluster)
	if err := ka.Create(ctx, cfg, func(l string) { pr.Log("kind-aws", l) }); err != nil {
		return kindaws.Cluster{}, err
	}
	if err := p.reachable(ctx, c); err != nil {
		return c, fmt.Errorf("kind-aws cluster %s after create: %w", o.cluster, err)
	}
	return c, nil
}

// reachable reports whether c's API server answers.
func (p *Provider) reachable(ctx context.Context, c kindaws.Cluster) error {
	if _, err := os.Stat(c.Kubeconfig); c.Kubeconfig != "" && err != nil {
		return err
	}
	cs, err := p.kube(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, reachTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := cs.Discovery().ServerVersion(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s does not answer: %w", c.Context, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%s does not answer: %w", c.Context, ctx.Err())
	}
}

// modeProject points kind-compose at the mode's cluster: the run's own
// kind-compose.yml with one target, and the project's compose files.
// The file is written to path; the target is vc's context, namespace ns.
// With services, the target is kind-aws's instead (provider: kind-aws), whose
// kind-aws.yml (servicesPath, written once the host is known) adopts vc: up
// then installs the stand-ins and the run's Pod Identity before the project,
// and down removes them. The lock it pins is written beside path.
func modeProject(path, ns string, vc kindaws.Cluster, proj kc.Project, o options, base string) (kc.Project, error) {
	files, err := composeFiles(proj, base)
	if err != nil {
		return proj, err
	}
	target := map[string]any{"context": vc.Context, "kubeconfig": vc.Kubeconfig, "namespace": ns}
	doc := map[string]any{}
	if o.services != "" {
		target = map[string]any{"provider": "kind-aws", "config": servicesPath(path), "namespace": ns}
		if doc["requires"], err = kindaws.Requires(); err != nil {
			return proj, err
		}
		if lerr := kindaws.WriteLock(filepath.Dir(path)); lerr != nil {
			return proj, lerr
		}
	}
	if o.registry != "" {
		target["registry"] = o.registry
	}
	doc["targets"] = map[string]any{modeTarget: target}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return proj, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return proj, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return proj, err
	}
	proj.Config, proj.Target, proj.Files = path, "", files
	return proj, nil
}

// servicesPath is the run's kind-aws.yml, beside its kind-compose.yml.
func servicesPath(kindComposeYML string) string {
	return strings.TrimSuffix(kindComposeYML, ".kind-compose.yml") + ".kind-aws.yml"
}

// How long a cluster gets to answer, and a deleted namespace to go.
const (
	reachTimeout     = 10 * time.Second
	namespaceTimeout = 3 * time.Minute
	pollInterval     = time.Second
)

// modeTarget is the single target of a mode run's kind-compose.yml.
const modeTarget = "chaos-lab"

// composeFiles are the project's compose files, found as kind-compose finds
// them: the files given, else kind-compose.yml's compose list (the named one,
// or the first found walking up from the project directory), else docker
// compose's default names in that directory.
func composeFiles(proj kc.Project, base string) ([]string, error) {
	if len(proj.Files) > 0 {
		return proj.Files, nil
	}
	dir := proj.Dir
	if dir == "" {
		dir = base
	}
	cfg := proj.Config
	if cfg == "" {
		cfg = findUp(dir, "kind-compose.yml", "kind-compose.yaml")
	}
	if cfg != "" {
		files, err := composeList(cfg)
		if err != nil || len(files) > 0 {
			return files, err
		}
		dir = filepath.Dir(cfg)
	}
	for _, name := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return []string{filepath.Join(dir, name)}, nil
		}
	}
	return nil, fmt.Errorf("no compose file in %s", dir)
}

// composeList is kind-compose.yml's compose: list, relative to the file.
func composeList(cfg string) ([]string, error) {
	b, err := os.ReadFile(cfg) //nolint:gosec // the project's kind-compose.yml
	if err != nil {
		return nil, err
	}
	var f struct {
		Compose stringList `json:"compose"`
	}
	if err = yaml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", cfg, err)
	}
	files := make([]string, 0, len(f.Compose))
	for _, c := range f.Compose {
		if !filepath.IsAbs(c) {
			c = filepath.Join(filepath.Dir(cfg), c)
		}
		files = append(files, c)
	}
	return files, nil
}

// stringList is a YAML string or list of strings, as kind-compose.yml's
// compose: is written.
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	var one string
	if err := yaml.Unmarshal(b, &one); err == nil {
		*s = stringList{one}
		return nil
	}
	var many []string
	if err := yaml.Unmarshal(b, &many); err != nil {
		return errors.New("compose: must be a string or a list of strings")
	}
	*s = many
	return nil
}

func findUp(dir string, names ...string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
				return filepath.Join(dir, n)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// serviceEndpoints are chaos-lab's endpoints for the installed stand-ins.
func (p *Provider) serviceEndpoints(ctx context.Context, m *modeRecord, file string) (map[string]string, error) {
	cfg, err := services.ReadConfig(file)
	if err != nil {
		return nil, err
	}
	cs, err := p.kube(p.vc(m))
	if err != nil {
		return nil, err
	}
	in, err := services.ReadInstance(ctx, cs, m.Name)
	if err != nil {
		return nil, err
	}
	return services.Endpoints(cfg, in)
}

// withEndpoints adds eps to env's endpoints.
func withEndpoints(env *sdk.Environment, eps map[string]string) {
	if len(eps) == 0 {
		return
	}
	if env.Endpoints == nil {
		env.Endpoints = map[string]string{}
	}
	maps.Copy(env.Endpoints, eps)
}

// checkNamespace refuses a describe whose namespace is not the run's: the
// stand-ins went into the run's namespace.
func checkNamespace(d *kc.Description, ns string) error {
	if d.Namespace != ns {
		return fmt.Errorf("kind-compose put the project in namespace %s, not the run's %s", d.Namespace, ns)
	}
	return nil
}
