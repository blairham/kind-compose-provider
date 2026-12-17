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

// scenario is one chaos-lab scenario the test runs, and the lines that prove
// it did what it says (each must appear in its output).
type scenario struct {
	name     string
	args     []string
	verdict  string
	evidence []string
}

func scenarios() []scenario {
	disk := scenario{
		name: "DiskFaultRecovery", args: []string{"--set", "store=redis", "--set", "volume=/data"},
		verdict: "PASS",
		evidence: []string{
			"> writes refused while the disk fails", "> reads unaffected: ready 200", "> writes accepted again",
		},
	}
	return []scenario{
		{
			name: "HardKillRecovery", verdict: "PASS",
			evidence: []string{
				"> pod api-1: same uid, restarts 0 -> 1", "> pod api-2: same uid, restarts 0 -> 1",
				"> kill evidence: 2 restarted in place, 0 replaced",
			},
		},
		{
			name: "NetworkPartitionRecovery", args: []string{"--set", "dependency=redis"}, verdict: "PASS",
			evidence: []string{"> ready while partitioned: 503", "> ready after revert: 200"},
		},
		{
			name: "NetworkDelayIsVisible", verdict: "PASS",
			evidence: []string{
				"> readiness slowed by at least 250ms under delay: true", "> readiness fast again after revert: true",
			},
		},
		{
			name:    "CPUStressStaysReady",
			verdict: "PASS",
			evidence: []string{
				"> CPU stress injected on api (Chaos Mesh reports AllInjected)",
				"> ready 200 on 10 checks under stress",
			},
		},
		disk,
		{
			// Declares its environment; the compose file in project-directory
			// only supplies the target.
			name: "DeclaredEnvironmentRecovery", verdict: "PASS",
			evidence: []string{
				"> rendered the scenario's declared environment: web, cache",
				"> web serves the greeting its environment override set, $ intact",
				"> web runs the 2 replicas the rig declared",
				"> kill evidence: 2 restarted in place",
			},
		},
	}
}

func TestNothingToNothing(t *testing.T) {
	root := need(t, "E2E_CHAOS_LAB_ROOT")
	kindCompose := need(t, "E2E_KIND_COMPOSE")
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, "kind-compose-provider"), "../cmd/kind-compose-provider").
		CombinedOutput(); err != nil {
		t.Fatalf("build provider: %v\n%s", err, out)
	}
	stateDir, kcDir := filepath.Join(tmp, "state"), filepath.Join(tmp, "kind-compose")
	env := append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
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
		t.Run(sc.name, func(t *testing.T) {
			var got [runs][]string
			for i := range runs {
				args := append([]string{
					"run", "-s", sc.name, "--set", "component=api", "-provider", "kind-compose", "-no-history",
					"-provider-opt", "project-directory=examples/environments/kind-compose-basic",
					"-provider-opt", "target=ephemeral",
					"-provider-opt", "kind-compose=" + kindCompose,
				}, sc.args...)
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
			}
			for i := 1; i < runs; i++ {
				if !slices.Equal(repeatable(got[0]), repeatable(got[i])) {
					t.Errorf("run %d's steps differ from run 1's:\nrun 1: %q\nrun %d: %q", i+1, got[0], i+1, got[i])
				}
			}
		})
	}
}
