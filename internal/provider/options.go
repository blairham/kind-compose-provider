// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"path/filepath"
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
	prefReadyPath   = "ready-path."         // ready-path.<service>=/path
	prefHTTPPort    = "http-port."          // http-port.<service>=8080
)

// options are a run's parsed provider options.
type options struct {
	readyPath    map[string]string
	httpPort     map[string]int32
	projectDir   string
	config       string
	target       string
	project      string
	bin          string
	chaosMeshVer string
	promEndpoint string
	files        []string
	chaosMesh    bool
	prometheus   bool
	metricsSrv   bool
}

// parseOptions reads opts. Relative paths are resolved against base.
func parseOptions(opts map[string]string, base string) (options, error) {
	o := options{
		bin:        "kind-compose",
		chaosMesh:  true,
		prometheus: true,
		readyPath:  map[string]string{},
		httpPort:   map[string]int32{},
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
	return o, nil
}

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
	prefReadyPath + "<service>", prefHTTPPort + "<service>",
}

// names reports whether the options name any compose project at all.
func (o options) names() bool { return o.projectDir != "" || o.config != "" || len(o.files) > 0 }
