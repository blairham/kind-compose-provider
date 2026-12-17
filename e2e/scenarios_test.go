// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// sharedCluster is the cluster the vcluster scenario's runs share.
const sharedCluster = "kcp-e2e-shared"

// scenario is one chaos-lab scenario the test runs, and the lines that prove
// it did what it says (each must appear in its output).
type scenario struct {
	name     string
	as       string // its name here and in the workflow, when one scenario runs in two places
	args     []string
	verdict  string
	evidence []string
	// vcluster runs it on a cluster that outlives the run, in a vcluster of
	// its own (kind-compose's isolation: vcluster), not on its own cluster.
	vcluster bool
}

func (s scenario) title() string {
	if s.as != "" {
		return s.as
	}
	return s.name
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
		{
			// Measured CPU is what isolation puts at risk: the kubelets are
			// the host's, so Prometheus is too, behind a relay in the vcluster.
			name: "CPUStressStaysReady", as: "CPUStressInAVCluster", vcluster: true, verdict: "PASS",
			evidence: []string{
				"> Chaos Mesh on vcluster-chaos-<run>: installed",
				"> Prometheus on kind-" + sharedCluster + ": ",
				"> Prometheus relay in vcluster-chaos-<run>: ",
				"cores under the stress (measured)",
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

// CI runs each scenario as a job of its own, from a list in the workflow. One
// missing from that list would never run, and nothing would be red.
func TestTheWorkflowRunsEveryScenario(t *testing.T) {
	raw, err := os.ReadFile("../.github/workflows/e2e.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ +scenario:\n((?: +- \w+\n)+)`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("no scenario list in e2e.yml")
	}
	var listed []string
	for l := range strings.SplitSeq(strings.TrimSpace(m[1]), "\n") {
		listed = append(listed, strings.TrimPrefix(strings.TrimSpace(l), "- "))
	}
	all := scenarios()
	want := make([]string, 0, len(all))
	for _, sc := range all {
		want = append(want, sc.title())
	}
	slices.Sort(listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("e2e.yml runs %q, the test has %q", listed, want)
	}
}
