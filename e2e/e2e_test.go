// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package e2e runs chaos-lab through this provider against real kind clusters,
// from nothing and back to nothing: every run creates its own cluster, installs
// Chaos Mesh, kills containers, recovers, and tears all of it down. It needs
// docker and kind, and takes a few minutes:
//
//	E2E_CHAOS_LAB_ROOT=../chaos-lab E2E_KIND_COMPOSE=$(which kind-compose) \
//	  go test -tags e2e -timeout 45m ./e2e/
//
// E2E_CHAOS_LAB_ROOT is a chaos-lab checkout after `make build examples`; its
// examples/environments/kind-compose-basic is the environment.
package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const runs = 2

func need(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Skipf("%s is not set", key)
	}
	abs, err := filepath.Abs(v)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// inventory is everything a run could leave behind, outside the test's own
// temp dirs: kind clusters, docker containers, volumes, networks and images,
// and the provider's and kind-compose's state.
func lines(t *testing.T, name string, args ...string) []string {
	t.Helper()
	out, err := exec.Command(name, args...).Output() //nolint:gosec // fixed tools, test args
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	var l []string
	for s := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if s = strings.TrimSpace(s); s != "" && s != "No kind clusters found." {
			l = append(l, s)
		}
	}
	slices.Sort(l)
	return l
}

func entries(dir string) []string {
	es, _ := os.ReadDir(dir)
	var l []string
	for _, e := range es {
		l = append(l, e.Name())
	}
	return l
}

func take(t *testing.T, stateDir, kcDir string) inventory {
	t.Helper()
	return inventory{
		clusters:   lines(t, "kind", "get", "clusters"),
		containers: lines(t, "docker", "ps", "-a", "--format", "{{.Names}}"),
		volumes:    lines(t, "docker", "volume", "ls", "-q", "--filter", "dangling=true"),
		networks:   lines(t, "docker", "network", "ls", "--format", "{{.Name}}"),
		images:     lines(t, "docker", "images", "--format", "{{.Repository}}:{{.Tag}}"),
		records:    entries(filepath.Join(stateDir, "kind-compose-provider", "runs")),
		kcState:    entries(kcDir),
	}
}

// steps is a run's output reduced to what must be the same every time: every
// step line, the verdict, and kind-compose's cluster and image lines, with
// the run id masked.
func steps(out string) []string {
	var s []string
	for l := range strings.SplitSeq(out, "\n") {
		l = strings.TrimSpace(l)
		keep := strings.HasPrefix(l, "> ") || strings.HasPrefix(l, "PASS") || strings.HasPrefix(l, "FAIL") ||
			strings.HasPrefix(l, "SKIP") ||
			strings.Contains(l, "Creating kind cluster") || strings.Contains(l, "Deleting kind") ||
			(strings.Contains(l, "Image ") && strings.Contains(l, "Removed"))
		if keep {
			s = append(s, runID.ReplaceAllString(l, "chaos-<run>"))
		}
	}
	return s
}

// shared creates the cluster the vcluster scenario's runs share, deleted with
// the test, and returns a kind-compose.yml that puts a project in a vcluster
// on it.
func shared(t *testing.T, root string) string {
	t.Helper()
	dir := t.TempDir()
	if slices.Contains(lines(t, "kind", "get", "clusters"), sharedCluster) {
		t.Fatalf("kind cluster %s is already there", sharedCluster)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("kind", "delete", "cluster", "--name", sharedCluster,
			"--kubeconfig", filepath.Join(dir, "kubeconfig")).CombinedOutput(); err != nil {
			t.Errorf("delete %s: %v\n%s", sharedCluster, err, out)
		}
	})
	if out, err := exec.Command(
		"kind",
		"create",
		"cluster",
		"--name",
		sharedCluster,
		"--wait",
		"2m",
		"--kubeconfig",
		filepath.Join(dir, "kubeconfig"),
	).CombinedOutput(); err != nil { //nolint:gosec // the test's own temp dir
		t.Fatalf("create %s: %v\n%s", sharedCluster, err, out)
	}
	cfg := filepath.Join(dir, "kind-compose.yml")
	yml := "compose: " + filepath.Join(root, "examples/environments/kind-compose-basic/compose.yaml") + `
default: vc
targets:
  vc:
    kind: {name: ` + sharedCluster + `, shared: true, create: never, isolation: vcluster}
`
	if err := os.WriteFile(cfg, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// noRunNamespaces fails when a run's host namespace, which holds its
// vcluster, outlives it. It goes a moment after kind-compose asks.
func noRunNamespaces(t *testing.T, run int) {
	t.Helper()
	var left []string
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		all := lines(t, "docker", "exec", sharedCluster+"-control-plane",
			"kubectl", "--kubeconfig", "/etc/kubernetes/admin.conf", "get", "namespaces", "-o", "name")
		if !slices.Contains(all, "namespace/monitoring") {
			t.Fatalf("the host's namespaces lack Prometheus's: %q is not the host the run used", all)
		}
		if left = slices.DeleteFunc(all, func(n string) bool { return !runID.MatchString(n) }); len(left) == 0 {
			return
		}
	}
	t.Errorf("run %d left %q on the shared cluster", run, left)
}

func TestNothingToNothing(t *testing.T) {
	root := need(t, "E2E_CHAOS_LAB_ROOT")
	kindCompose := need(t, "E2E_KIND_COMPOSE")
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	// chaos-lab runs the build under test by its path: it never looks on PATH,
	// and a bare name would be fetched from the plugin registry instead.
	provider := filepath.Join(bin, "kind-compose-provider")
	if out, err := exec.Command("go", "build", "-o", provider, "../cmd/kind-compose-provider").
		CombinedOutput(); err != nil {
		t.Fatalf("build provider: %v\n%s", err, out)
	}
	stateDir, kcDir := filepath.Join(tmp, "state"), filepath.Join(tmp, "kind-compose")
	env := append(os.Environ(),
		"KUBECONFIG="+filepath.Join(tmp, "kubeconfig"),
		"KIND_COMPOSE_STATE_DIR="+kcDir,
		"XDG_STATE_HOME="+stateDir,
		"XDG_CACHE_HOME="+filepath.Join(tmp, "cache"),
	)
	arch := lines(t, "docker", "info", "--format", "{{.Architecture}}")
	t.Logf("docker host architecture: %v", arch)

	before := take(t, stateDir, kcDir)
	// The instrument must be able to see a leftover: an inventory that saw no
	// docker networks or images at all is not looking.
	if len(before.networks) == 0 || len(before.images) == 0 {
		t.Fatalf("the inventory saw no docker networks or images at all: it is not looking")
	}
	for _, sc := range scenarios() {
		t.Run(sc.title(), func(t *testing.T) {
			target := []string{"-provider-opt", "target=ephemeral"}
			if sc.vcluster {
				target = []string{"-provider-opt", "config=" + shared(t, root)}
			}
			var got [runs][]string
			for i := range runs {
				args := append([]string{
					"run", "-s", sc.name, "--set", "component=api", "-provider", provider, "-no-history",
					"-provider-opt", "project-directory=examples/environments/kind-compose-basic",
					"-provider-opt", "kind-compose=" + kindCompose,
				}, slices.Concat(target, sc.args)...)
				cmd := exec.Command(filepath.Join(root, "build", "chaos-lab"), args...) //nolint:gosec // the checkout's own binary
				cmd.Dir, cmd.Env = root, env
				var out bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &out
				_ = cmd.Run() // the verdict line is the result; SKIP exits 0 too
				got[i] = steps(out.String())
				t.Logf("run %d:\n  %s", i+1, strings.Join(got[i], "\n  "))
				if !slices.ContainsFunc(got[i], func(l string) bool { return strings.HasPrefix(l, sc.verdict) }) {
					t.Fatalf("run %d: want %s\n%s", i+1, sc.verdict, out.String())
				}
				for _, ev := range sc.evidence {
					if !slices.ContainsFunc(got[i], func(l string) bool { return strings.Contains(l, ev) }) {
						t.Errorf("run %d: no %q in its output", i+1, ev)
					}
				}
				if d := leftovers(before, take(t, stateDir, kcDir)); len(d) > 0 {
					t.Errorf("run %d left something behind:\n  %s", i+1, strings.Join(d, "\n  "))
				}
				if sc.vcluster {
					noRunNamespaces(t, i+1)
				}
			}
			for i := 1; i < runs; i++ {
				if !slices.Equal(repeatable(got[0]), repeatable(got[i])) {
					t.Errorf("run %d's steps differ from run 1's:\nrun 1: %q\nrun %d: %q", i+1, got[0], i+1, got[i])
				}
			}
		})
	}
}
