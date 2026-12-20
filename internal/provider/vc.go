// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/blairham/kind-compose-provider/internal/addons"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/internal/vcluster"
	"github.com/blairham/kind-compose-provider/pkg/chaosmesh"
	"github.com/blairham/kind-compose-provider/pkg/services"
)

// VCluster stands a run's vcluster up and down; the Helm SDK satisfies it
// (vclusterSDK), tests fake it.
type VCluster interface {
	Install(ctx context.Context, host kindaws.Cluster, s vcluster.Spec) error
	Uninstall(ctx context.Context, host kindaws.Cluster, s vcluster.Spec) error
	// Kubeconfig is the vcluster's own kubeconfig, as its control plane
	// writes it.
	Kubeconfig(ctx context.Context, host kindaws.Cluster, s vcluster.Spec) ([]byte, error)
	// Forward forwards 127.0.0.1:port (0: any) to the vcluster's API.
	Forward(ctx context.Context, host kindaws.Cluster, s vcluster.Spec, port int) (Forwarder, error)
}

// Forwarder is a vcluster's API on a local port, held for the run.
type Forwarder interface {
	Port() int
	Close()
}

type vclusterSDK struct{ cacheDir string }

func (v vclusterSDK) Install(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) error {
	return vcluster.Install(ctx, vcluster.Host(h), s, v.cacheDir)
}

func (v vclusterSDK) Uninstall(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) error {
	cs, err := kubeClient(h)
	if err != nil {
		return err
	}
	return vcluster.Uninstall(ctx, vcluster.Host(h), cs, s, v.cacheDir)
}

func (vclusterSDK) Kubeconfig(ctx context.Context, h kindaws.Cluster, s vcluster.Spec) ([]byte, error) {
	cs, err := kubeClient(h)
	if err != nil {
		return nil, err
	}
	return vcluster.Kubeconfig(ctx, cs, s)
}

func (vclusterSDK) Forward(ctx context.Context, h kindaws.Cluster, s vcluster.Spec, port int) (Forwarder, error) {
	rc, err := restConfig(h)
	if err != nil {
		return nil, err
	}
	return vcluster.NewForward(ctx, rc, s, port)
}

func (p *Provider) vcluster() VCluster {
	if p.VClusters != nil {
		return p.VClusters
	}
	return vclusterSDK{cacheDir: filepath.Join(p.CacheDir, "helm")}
}

func spec(m *modeRecord, fromHost map[string]string) vcluster.Spec {
	return vcluster.Spec{
		Name: m.Name, Namespace: m.Name, FromHost: fromHost, SyncServiceAccounts: m.PodIdentity,
		NodeSelector: m.NodeSelector, Tolerations: m.Tolerations,
	}
}

// promRelay is the Prometheus a run's vcluster reaches its host's through:
// the host Service copied in as prometheus-host, and a relay in front of it.
type promRelay struct {
	fromHost map[string]string
	port     string
}

// hostPrometheus is the host Prometheus the run reads container usage from:
// on a local host the one the provider installs there, else the one
// prometheus-endpoint names on the host (<namespace>/<service>:<port>). A
// URL, or none, is used as it is, with no relay.
func (p *Provider) hostPrometheus(ctx context.Context, m *modeRecord, o options, pr sdk.Progress) (*promRelay, error) {
	if o.promEndpoint != "" {
		ns, rest, ok := cutService(o.promEndpoint)
		if !ok {
			return nil, nil //nolint:nilnil // a URL: read as it is
		}
		svc, port := rest[0], rest[1]
		if _, err := strconv.Atoi(port); err != nil {
			// A named port is the host Service's: the relay dials its number.
			if port, err = p.servicePort(ctx, m.Host, ns, svc, port); err != nil {
				return nil, fmt.Errorf("provider option %s=%s: %w", optPromEndpoint, o.promEndpoint, err)
			}
		}
		return &promRelay{fromHost: map[string]string{ns + "/" + svc: "monitoring/prometheus-host"}, port: port}, nil
	}
	if o.cluster == "" || !o.prometheus {
		return nil, nil //nolint:nilnil // remote: the owner names one, or there is none
	}
	apply := p.ApplyAddon
	if apply == nil {
		apply = addons.Apply
	}
	if err := apply(ctx, addons.Cluster(m.Host), addons.Prometheus); err != nil {
		return nil, err
	}
	pr.Step("Prometheus on " + m.Host.Context + ": " + addons.PrometheusEndpoint)
	return &promRelay{fromHost: map[string]string{"monitoring/prometheus": "monitoring/prometheus-host"}, port: "80"}, nil
}

// servicePort is the number of the host Service's port named name.
func (p *Provider) servicePort(ctx context.Context, host kindaws.Cluster, ns, svc, name string) (string, error) {
	cs, err := p.kube(host)
	if err != nil {
		return "", err
	}
	s, err := cs.CoreV1().Services(ns).Get(ctx, svc, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("the host Service: %w", err)
	}
	for _, sp := range s.Spec.Ports {
		if sp.Name == name {
			return strconv.Itoa(int(sp.Port)), nil
		}
	}
	return "", fmt.Errorf("the host Service %s/%s has no port named %s", ns, svc, name)
}

// cutService splits <namespace>/<service>:<port>.
func cutService(s string) (string, [2]string, bool) {
	ns, rest, ok := strings.Cut(s, "/")
	if !ok {
		return "", [2]string{}, false
	}
	svc, port, ok := strings.Cut(rest, ":")
	if !ok || ns == "" || svc == "" || port == "" {
		return "", [2]string{}, false
	}
	return ns, [2]string{svc, port}, true
}

// provisionMode stands the run's vcluster up on the host and readies it:
// its API forwarded here, its context in the run's kubeconfig and the
// user's, Chaos Mesh and the Prometheus relay in it, and the stand-ins. It
// returns the Prometheus endpoint for the descriptor and the services'
// endpoints. Every step is recorded first, so Teardown undoes a partial one.
func (p *Provider) provisionMode(
	ctx context.Context, runID string, rec *record, o options, pr sdk.Progress,
) (string, error) {
	m := rec.Mode
	relay, rerr := p.hostPrometheus(ctx, m, o, pr)
	if rerr != nil {
		return "", rerr
	}
	var fromHost map[string]string
	if relay != nil {
		fromHost = relay.fromHost
	}
	var as []services.Association
	staticKeys := false
	if m.Services {
		var err error
		if as, err = services.Associations(o.services); err != nil {
			return "", err
		}
		if len(as) > 0 {
			// A host without kind-aws's Pod Identity gets static keys instead.
			_, lerr := p.kindAWS(m.KindAWS, m.KindCompose).PodIdentityList(ctx, m.Host, m.Name)
			if staticKeys = errors.Is(lerr, kindaws.ErrNoPodIdentity); !staticKeys && lerr != nil {
				return "", lerr
			}
		}
		// Recorded before the vcluster: the vcluster then syncs ServiceAccounts
		// to its host, where kind-aws associates them, and Teardown deletes
		// the run's associations whatever stage Provision stopped at.
		if m.PodIdentity = len(as) > 0 && !staticKeys; m.PodIdentity {
			if err := p.saveRecord(runID, *rec); err != nil {
				return "", err
			}
		}
	}
	if err := p.standUp(ctx, runID, rec, fromHost, pr); err != nil {
		return "", err
	}
	if m.Services {
		path, err := p.runFile(runID, ".kind-aws.yml")
		if err != nil {
			return "", err
		}
		if err := kindaws.WriteServices(path, o.services, kindaws.Adoption{
			VCluster: p.vc(m), Name: m.Name, Host: m.Host,
		}); err != nil {
			return "", err
		}
		if staticKeys {
			if err := p.staticKeys(ctx, runID, rec, o, as); err != nil {
				return "", err
			}
			pr.Step(
				fmt.Sprintf(
					"kind-aws target: the services into vcluster %s, with static keys (%s has no kind-aws Pod Identity)",
					m.Name,
					m.Host.Context,
				),
			)
		} else {
			pr.Step(
				fmt.Sprintf("kind-aws target: the services into vcluster %s, its Pod Identity on %s", m.Name, m.Host.Context),
			)
		}
	}
	if o.chaosMesh {
		// The daemon only on nodes holding the run's pods, which markRun
		// names as they land, however many nodes the vcluster syncs.
		res, err := p.ensure(ctx, chaosmesh.Cluster(p.vc(m)), o.chaosMeshVer, chaosmesh.DaemonOnNamed)
		if err != nil {
			return "", err
		}
		pr.Step(fmt.Sprintf("Chaos Mesh in vcluster %s: %s (its daemon only on nodes holding the run's pods)", m.Name, res))
		if err := p.markRun(ctx, m); err != nil {
			return "", err
		}
	}
	prom := o.promEndpoint
	if relay != nil {
		apply := p.ApplyAddon
		if apply == nil {
			apply = addons.Apply
		}
		if err := apply(
			ctx,
			addons.Cluster(p.vc(m)),
			addons.PrometheusRelay("prometheus-host.monitoring.svc:"+relay.port),
		); err != nil {
			return "", err
		}
		prom = addons.PrometheusEndpoint
		pr.Step("Prometheus relay in vcluster " + m.Name + ": " + prom)
	}
	return prom, nil
}

// standUp installs the run's vcluster, forwards its API here and merges its
// context into the user's kubeconfig, recording each step as it lands.
func (p *Provider) standUp(
	ctx context.Context, runID string, rec *record, fromHost map[string]string, pr sdk.Progress,
) error {
	m := rec.Mode
	pr.Step(fmt.Sprintf("vcluster %s on %s", m.Name, m.Host.Context))
	if err := p.vcluster().Install(ctx, m.Host, spec(m, fromHost)); err != nil {
		return err
	}
	if err := p.connect(ctx, m, 0); err != nil {
		return err
	}
	if err := p.saveRecord(runID, *rec); err != nil {
		return err
	}
	if err := mergeContext(p.vc(m)); err != nil {
		return err
	}
	m.Merged = true
	if err := p.saveRecord(runID, *rec); err != nil {
		return err
	}
	pr.Step("context " + vcContext(m.Name) + " added to your kubeconfig (your current context is unchanged)")
	if err := p.reachable(ctx, p.vc(m)); err != nil {
		return fmt.Errorf("vcluster %s: %w", m.Name, err)
	}
	return nil
}

// connect forwards the vcluster's API to 127.0.0.1:port (0: any) and writes
// the run's kubeconfig for it, unless this process already holds the
// forward.
func (p *Provider) connect(ctx context.Context, m *modeRecord, port int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.forwards[m.Name]; ok {
		return nil
	}
	vc := p.vcluster()
	raw, err := vc.Kubeconfig(ctx, m.Host, spec(m, nil))
	if err != nil {
		return err
	}
	fw, err := vc.Forward(ctx, m.Host, spec(m, nil), port)
	if err != nil && port != 0 {
		fw, err = vc.Forward(ctx, m.Host, spec(m, nil), 0) // the old port is taken
	}
	if err != nil {
		return err
	}
	cfg, err := runKubeconfig(raw, m.Name, fw.Port())
	if err != nil {
		fw.Close()
		return err
	}
	path := p.vc(m).Kubeconfig
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		fw.Close()
		return err
	}
	if err := clientcmd.WriteToFile(*cfg, path); err != nil {
		fw.Close()
		return err
	}
	if p.forwards == nil {
		p.forwards = map[string]Forwarder{}
	}
	p.forwards[m.Name] = fw
	m.Port = fw.Port()
	return nil
}

// disconnect closes the run's forward, if this process holds it, and stops
// marking its nodes.
func (p *Provider) disconnect(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if stop, ok := p.markers[name]; ok {
		stop()
		delete(p.markers, name)
	}
	if fw, ok := p.forwards[name]; ok {
		fw.Close()
		delete(p.forwards, name)
	}
}

// runKubeconfig is the vcluster's kubeconfig as the run uses it: one
// context, vcluster-<run id>, whose server is the local forward.
func runKubeconfig(raw []byte, runID string, port int) (*clientcmdapi.Config, error) {
	in, err := clientcmd.Load(raw)
	if err != nil {
		return nil, fmt.Errorf("vcluster %s: its kubeconfig: %w", runID, err)
	}
	cur, ok := in.Contexts[in.CurrentContext]
	if !ok {
		return nil, fmt.Errorf("vcluster %s: its kubeconfig has no current context", runID)
	}
	cl, user := in.Clusters[cur.Cluster], in.AuthInfos[cur.AuthInfo]
	if cl == nil || user == nil {
		return nil, fmt.Errorf("vcluster %s: its kubeconfig's context names no cluster or user", runID)
	}
	name := vcContext(runID)
	cl = cl.DeepCopy()
	cl.Server = "https://127.0.0.1:" + strconv.Itoa(port)
	out := clientcmdapi.NewConfig()
	out.Clusters[name] = cl
	out.AuthInfos[name] = user.DeepCopy()
	out.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	out.CurrentContext = name
	return out, nil
}

// mergeContext adds vc's context (with its cluster and user, all named after
// it) to the user's kubeconfig, KUBECONFIG's first file else ~/.kube/config.
// The current context is left as it is.
func mergeContext(vc kindaws.Cluster) error {
	run, err := clientcmd.LoadFromFile(vc.Kubeconfig)
	if err != nil {
		return err
	}
	return editUserKubeconfig(func(c *clientcmdapi.Config) {
		// Loaded entries remember their file, and ModifyConfig writes each
		// back where it came from: these go to the user's.
		cl, user, ctx := run.Clusters[vc.Context].DeepCopy(), run.AuthInfos[vc.Context].DeepCopy(),
			run.Contexts[vc.Context].DeepCopy()
		cl.LocationOfOrigin, user.LocationOfOrigin, ctx.LocationOfOrigin = "", "", ""
		c.Clusters[vc.Context], c.AuthInfos[vc.Context], c.Contexts[vc.Context] = cl, user, ctx
	})
}

// unmergeContext removes what mergeContext added.
func unmergeContext(name string) error {
	return editUserKubeconfig(func(c *clientcmdapi.Config) {
		delete(c.Clusters, name)
		delete(c.AuthInfos, name)
		delete(c.Contexts, name)
	})
}

func editUserKubeconfig(edit func(*clientcmdapi.Config)) error {
	pa := clientcmd.NewDefaultPathOptions()
	c, err := pa.GetStartingConfig()
	if err != nil {
		return err
	}
	current := c.CurrentContext
	edit(c)
	c.CurrentContext = current
	return clientcmd.ModifyConfig(pa, *c, false)
}

// teardownMode removes a mode run's vcluster: the project inside it first,
// while it can still be reached (its built images and kind-compose's state
// are on this machine), then the vcluster and its host namespace, then its
// context from the user's kubeconfig. The stand-ins and Chaos Mesh go with
// the vcluster. Every step is safe to repeat and after a partial Provision.
func (p *Provider) teardownMode(ctx context.Context, r *record, pr sdk.Progress) error {
	m := r.Mode
	var errs []error
	if m.Port != 0 {
		// Bounded: a vcluster already on its way out has no kubeconfig to
		// wait for.
		dial, cancel := context.WithTimeout(ctx, reachTimeout)
		err := p.connect(dial, m, m.Port)
		cancel()
		if err == nil && p.reachable(ctx, p.vc(m)) == nil {
			pr.Step("kind-compose down -v " + m.Name)
			down, cancel := half(ctx)
			if run, kerr := p.kcFor(r.Bin, m.Name, m); kerr != nil {
				errs = append(errs, kerr)
			} else {
				errs = append(errs, run.Down(down, r.Project, func(l string) { pr.Log("kind-compose", l) }))
			}
			cancel()
		} else {
			pr.Step("vcluster " + m.Name + " cannot be reached: not running kind-compose down in it")
		}
	}
	p.disconnect(m.Name)
	if m.PodIdentity {
		errs = append(errs, p.deleteAssociations(ctx, m, pr))
	}
	// Before the vcluster, whose namespace can outlast ctx: with the forward
	// closed the context reaches nothing.
	if m.Merged {
		errs = append(errs, unmergeContext(vcContext(m.Name)))
	}
	pr.Step(fmt.Sprintf("deleting vcluster %s and namespace %s on %s", m.Name, m.Name, m.Host.Context))
	if err := p.vcluster().Uninstall(ctx, m.Host, spec(m, nil)); err != nil {
		return errors.Join(append(errs, err)...)
	}
	return errors.Join(errs...)
}
