// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"regexp"
	"slices"
	"testing"
)

// inventory is what the machine holds that a run could leave behind. volumes
// are the dangling ones: a kind node's volume is anonymous, so the only sign
// one leaked is a new volume nothing is attached to.
type inventory struct {
	clusters, containers, volumes, networks, images, records, kcState []string
}

// runID is how every run names what it creates: its kind cluster, the
// cluster's node and port-proxy containers, and its images all carry it.
var runID = regexp.MustCompile(`chaos-[0-9a-f]{10}`)

// measured is a number a scenario measured: "api uses 0.01 cores".
var measured = regexp.MustCompile(`uses \d+(\.\d+)? cores`)

// repeatable is a run's steps with what it measured left out: two runs must
// do the same things, but they never read the same CPU to a hundredth.
func repeatable(steps []string) []string {
	out := make([]string, len(steps))
	for i, l := range steps {
		out[i] = measured.ReplaceAllString(l, "uses <n> cores")
	}
	return out
}

// leftovers is what appeared between before and after that a run made. The
// machine is shared, so other work's containers and images come and go
// during a run; only names carrying a run id, new dangling volumes, and the
// provider's and kind-compose's own state (which live in the test's own
// directories) count.
func leftovers(before, after inventory) []string {
	var out []string
	added := func(what string, x, y []string, ours func(string) bool) {
		for _, s := range y {
			if !slices.Contains(x, s) && ours(s) {
				out = append(out, what+" "+s)
			}
		}
	}
	named := runID.MatchString
	anything := func(string) bool { return true }
	added("cluster", before.clusters, after.clusters, named)
	added("container", before.containers, after.containers, named)
	added("network", before.networks, after.networks, named)
	added("image", before.images, after.images, named)
	added("dangling volume", before.volumes, after.volumes, anything)
	added("provider record", before.records, after.records, anything)
	added("kind-compose state", before.kcState, after.kcState, anything)
	return out
}

// The check must fire on what a run leaves, and stay quiet about what other
// work on the machine does at the same time.
func TestLeftoversSeesOnlyTheRunsOwn(t *testing.T) {
	before := inventory{
		clusters:   []string{"forever"},
		containers: []string{"forever-control-plane", "dreamy_darwin"},
		images:     []string{"up-surname-build:local"},
		volumes:    []string{"0123abcd"},
	}
	after := inventory{
		clusters: []string{"forever", "kind-compose-chaos-0123456789"},
		containers: []string{
			"forever-control-plane", "kind-compose-chaos-0123456789-control-plane",
			"testcontainers-ryuk-945f4c28",
		},
		images:  []string{"chaos-0123456789-api:latest", "redis:7.4"},
		volumes: []string{"0123abcd", "4567ef01"},
		records: []string{"chaos-0123456789.json"},
	}
	want := []string{
		"cluster kind-compose-chaos-0123456789",
		"container kind-compose-chaos-0123456789-control-plane",
		"image chaos-0123456789-api:latest",
		"dangling volume 4567ef01",
		"provider record chaos-0123456789.json",
	}
	if got := leftovers(before, after); !slices.Equal(got, want) {
		t.Errorf("leftovers = %q, want %q", got, want)
	}
	if got := leftovers(after, after); len(got) != 0 {
		t.Errorf("nothing changed, but leftovers = %q", got)
	}
}

func TestRepeatableIgnoresOnlyWhatWasMeasured(t *testing.T) {
	a := repeatable([]string{"> api uses 0.01 cores before the stress", "> ready 200 on 10 checks under stress"})
	b := repeatable([]string{"> api uses 0.02 cores before the stress", "> ready 200 on 10 checks under stress"})
	if !slices.Equal(a, b) {
		t.Errorf("two readings of one step differ: %q, %q", a, b)
	}
	c := repeatable([]string{"> api uses 0.02 cores before the stress", "> ready 200 on 9 checks under stress"})
	if slices.Equal(b, c) {
		t.Errorf("a different step compares equal: %q", c)
	}
}
