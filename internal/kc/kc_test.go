// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package kc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBin writes a kind-compose stand-in that logs its arguments to argsFile
// and runs body.
func fakeBin(t *testing.T, body string) (bin, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	bin = filepath.Join(dir, "kind-compose")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	return bin, argsFile
}

func args(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file) //nolint:gosec // the test's own file
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

var proj = Project{Name: "chaos-abc", Dir: "/env", Files: []string{"/a.yml", "/b.yml"}, Target: "lab"}

func TestUpPassesTheProjectAndStreamsOutput(t *testing.T) {
	bin, argsFile := fakeBin(t, "echo built; echo started >&2")
	var lines []string
	if err := (CLI{Bin: bin}).Up(context.Background(), proj, func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	want := "--project-directory /env --file /a.yml --file /b.yml --target lab --project-name chaos-abc up --detach --wait"
	if got := args(t, argsFile); got != want {
		t.Errorf("args = %q\nwant   %q", got, want)
	}
	if strings.Join(lines, ",") != "built,started" {
		t.Errorf("streamed %v, want stdout and stderr lines", lines)
	}
}

func TestAFailureCarriesItsLastLines(t *testing.T) {
	bin, argsFile := fakeBin(t, "echo 'Error: port is already allocated' >&2; exit 1")
	err := (CLI{Bin: bin}).Down(context.Background(), proj, nil)
	if err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Fatalf("err = %v, want kind-compose's own message", err)
	}
	if !strings.HasSuffix(args(t, argsFile), "down --volumes --rmi local") {
		t.Errorf("args = %q, want down --volumes --rmi local", args(t, argsFile))
	}
}

func TestDescribeParsesTheJSON(t *testing.T) {
	bin, _ := fakeBin(t, `cat <<'J'
{"project":"chaos-abc","targetType":"kind","context":"kind-chaos-lab","namespace":"chaos-abc",
 "kubeconfig":"/k","services":[{"name":"api","container":"api","replicas":2,
 "matchLabels":{"kind-compose/service":"api"},"controller":{"kind":"StatefulSet","name":"api"}}]}
J`)
	d, err := (CLI{Bin: bin}).Describe(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	if d.TargetType != TargetTypeKind || d.Context != "kind-chaos-lab" || len(d.Services) != 1 ||
		d.Services[0].Controller.Name != "api" || d.Services[0].MatchLabels["kind-compose/service"] != "api" {
		t.Errorf("description = %+v", d)
	}
}

func TestDescribeRefusesAKindComposeWithoutIt(t *testing.T) {
	bin, _ := fakeBin(t, "echo 'Usage: kind-compose [-version] [-help] <command>'")
	if _, err := (CLI{Bin: bin}).Describe(context.Background(), proj); err == nil ||
		!strings.Contains(err.Error(), "without describe") {
		t.Fatalf("err = %v", err)
	}
}
