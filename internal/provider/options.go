// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Option keys (chaos-lab's -provider-opt key=value). Unknown keys are an
// error, so a typo never silently does nothing.
const (
	optProjectDir   = "project-directory" // where kind-compose.yml is
	optConfig       = "config"            // kind-compose.yml
	optFile         = "file"              // compose files, comma-separated
	optTarget       = "target"            // a kind-compose.yml target
	optProject      = "project"           // attach only: the running project's name
	optBin          = "kind-compose"      // the kind-compose binary
	optChaosMesh    = "chaos-mesh"        // install Chaos Mesh on kind: true (default) or false
	optChaosMeshVer = "chaos-mesh-version"
	optPrometheus   = "prometheus"          // install Prometheus on kind: true (default) or false
	optPromEndpoint = "prometheus-endpoint" // a Prometheus to read instead: <ns>/<service>:<port> or a URL
	optMetricsSrv   = "metrics-server"      // install metrics-server on kind: true or false (default)
	optCluster      = "cluster"             // local mode: the kind-aws cluster, created when missing
	optContext      = "context"             // remote mode: an existing cluster's kube context
	optKubeconfig   = "kubeconfig"          // remote mode: the kubeconfig holding context
	optRegistry     = "registry"            // remote mode: where images built for the cluster are pushed
	optServices     = "services"            // a kind-aws services config: its stand-ins, per run
	optKindAWS      = "kind-aws"            // a kind-aws binary to run instead of the pinned one
	optNodeSelector = "node-selector"       // modes: host node labels every run pod needs, k=v,k=v
	optTolerations  = "tolerations"         // modes: host taints every run pod tolerates, key=value:Effect or key:Effect
	prefReadyPath   = "ready-path."         // ready-path.<service>=/path
	prefHTTPPort    = "http-port."          // http-port.<service>=8080
)

// options are a run's parsed provider options.
type options struct {
	readyPath map[string]string
	httpPort  map[string]int32
	// httpTLS and kafkaBrokers come from a rig: the components whose HTTP
	// port serves TLS, and the brokers the kafka endpoint bootstraps at.
	httpTLS      map[string]bool
	kafkaBrokers []string
	projectDir   string
	config       string
	target       string
	project      string
	bin          string
	chaosMeshVer string
	promEndpoint string
	cluster      string
	context      string
	kubeconfig   string
	registry     string
	services     string
	kindAWS      string
	files        []string
	// nodeSelector and tolerations place the run's vcluster and every pod
	// it syncs on the host (modes only).
	nodeSelector map[string]string
	tolerations  []string
	chaosMesh    bool
	prometheus   bool
	metricsSrv   bool
}

// parseOptions reads opts. Relative paths are resolved against base.
func parseOptions(opts map[string]string, base string) (options, error) {
	o := options{
		bin:        "kind-compose",
		kindAWS:    "", // the kind-aws internal/kindaws pins, through kind-compose
		chaosMesh:  true,
		prometheus: true,
		readyPath:  map[string]string{},
		httpPort:   map[string]int32{},
		httpTLS:    map[string]bool{},
	}
	abs := func(p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := o.set(k, opts[k], abs); err != nil {
			return o, err
		}
	}
	return o, o.checkMode()
}

// checkMode refuses options that contradict each other: a run goes to a
// kind-aws cluster (cluster), an existing cluster (context), or wherever
// kind-compose.yml's target says, never two of them.
func (o options) checkMode() error {
	switch {
	case o.cluster != "" && o.context != "":
		return fmt.Errorf("provider options %s and %s: pick one (local: %s, remote: %s)",
			optCluster, optContext, optCluster, optContext)
	case (o.cluster != "" || o.context != "") && o.target != "":
		return fmt.Errorf("provider option %s chooses a kind-compose.yml target; %s and %s choose the cluster themselves",
			optTarget, optCluster, optContext)
	case o.context == "" && (o.kubeconfig != "" || o.registry != ""):
		return fmt.Errorf("provider options %s and %s go with %s", optKubeconfig, optRegistry, optContext)
	case o.services != "" && o.cluster == "" && o.context == "":
		return fmt.Errorf("provider option %s needs %s or %s: the stand-ins go into the run's namespace on that cluster",
			optServices, optCluster, optContext)
	case !o.mode() && (len(o.nodeSelector) > 0 || len(o.tolerations) > 0):
		return fmt.Errorf("provider options %s and %s need %s or %s: they place the run's vcluster on that host",
			optNodeSelector, optTolerations, optCluster, optContext)
	case o.cluster != "" && !clusterName.MatchString(o.cluster):
		return fmt.Errorf("provider option %s=%q: want a kind cluster name (lowercase letters, digits and dashes)",
			optCluster, o.cluster)
	}
	return nil
}

// clusterName is a kind cluster name kind-aws accepts.
var clusterName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,48}[a-z0-9])?$`)

// mode reports whether the provider chooses the cluster (local or remote)
// rather than kind-compose.yml.
func (o options) mode() bool { return o.cluster != "" || o.context != "" }

// set applies one option.
func (o *options) set(k, v string, abs func(string) string) error {
	switch k {
	case optProjectDir:
		o.projectDir = abs(v)
	case optConfig:
		o.config = abs(v)
	case optFile:
		for f := range strings.SplitSeq(v, ",") {
			if f = strings.TrimSpace(f); f != "" {
				o.files = append(o.files, abs(f))
			}
		}
	case optTarget:
		o.target = v
	case optProject:
		o.project = v
	case optBin:
		o.bin = v
	case optChaosMesh, optPrometheus, optMetricsSrv:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("provider option %s=%q: want true or false", k, v)
		}
		*map[string]*bool{optChaosMesh: &o.chaosMesh, optPrometheus: &o.prometheus, optMetricsSrv: &o.metricsSrv}[k] = b
	case optChaosMeshVer:
		o.chaosMeshVer = v
	case optPromEndpoint:
		o.promEndpoint = v
	case optCluster:
		o.cluster = v
	case optContext:
		o.context = v
	case optKubeconfig:
		o.kubeconfig = abs(v)
	case optRegistry:
		o.registry = v
	case optServices:
		o.services = abs(v)
	case optKindAWS:
		o.kindAWS = v
	case optNodeSelector:
		sel, err := parseNodeSelector(v)
		if err != nil {
			return err
		}
		o.nodeSelector = sel
	case optTolerations:
		tols, err := parseTolerations(v)
		if err != nil {
			return err
		}
		o.tolerations = tols
	default:
		return o.setPerService(k, v)
	}
	return nil
}

// setPerService applies a per-service option: ready-path.<service> or
// http-port.<service>.
func (o *options) setPerService(k, v string) error {
	if svc, ok := strings.CutPrefix(k, prefReadyPath); ok && svc != "" {
		o.readyPath[svc] = v
		return nil
	}
	if svc, ok := strings.CutPrefix(k, prefHTTPPort); ok && svc != "" {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n <= 0 {
			return fmt.Errorf("provider option %s=%q: want a port number", k, v)
		}
		o.httpPort[svc] = int32(n)
		return nil
	}
	return fmt.Errorf("unknown provider option %q (known: %s)", k, strings.Join(knownOptions, ", "))
}

var knownOptions = []string{
	optProjectDir, optConfig, optFile, optTarget, optProject, optBin, optChaosMesh, optChaosMeshVer,
	optPrometheus, optPromEndpoint, optMetricsSrv, optCluster, optContext, optKubeconfig, optRegistry,
	optServices, optKindAWS, optNodeSelector, optTolerations, prefReadyPath + "<service>", prefHTTPPort + "<service>",
}

// names reports whether the options name any compose project at all.
func (o options) names() bool { return o.projectDir != "" || o.config != "" || len(o.files) > 0 }

// parseNodeSelector reads node-selector: comma-separated key=value labels.
func parseNodeSelector(v string) (map[string]string, error) {
	sel := map[string]string{}
	for kv := range strings.SplitSeq(v, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		k, val, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("provider option %s: %q: want key=value", optNodeSelector, kv)
		}
		sel[k] = val
	}
	if len(sel) == 0 {
		return nil, fmt.Errorf("provider option %s is empty: want comma-separated key=value labels", optNodeSelector)
	}
	return sel, nil
}

// parseTolerations reads tolerations: comma-separated key=value:Effect
// (tolerates that value) or key:Effect (any value), as vcluster's
// enforceTolerations spells them.
func parseTolerations(v string) ([]string, error) {
	var tols []string
	for t := range strings.SplitSeq(v, ",") {
		if t = strings.TrimSpace(t); t == "" {
			continue
		}
		kv, effect, ok := strings.Cut(t, ":")
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case !ok || k == "":
			return nil, fmt.Errorf("provider option %s: %q: want key=value:Effect or key:Effect", optTolerations, t)
		case effect != "NoSchedule" && effect != "PreferNoSchedule" && effect != "NoExecute":
			return nil, fmt.Errorf("provider option %s: %q: the effect must be NoSchedule, PreferNoSchedule or NoExecute",
				optTolerations, t)
		}
		tols = append(tols, t)
	}
	if len(tols) == 0 {
		return nil, fmt.Errorf(
			"provider option %s is empty: want comma-separated key=value:Effect tolerations",
			optTolerations,
		)
	}
	return tols, nil
}
