// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/cli"
)

// optionsOf lists every command's Options type, so TestHelpListsEveryOption
// covers them all; TestEveryOptionsTypeIsChecked fails when one is missing.
var optionsOf = map[string]any{
	cmdChaosMesh: ChaosMeshOptions{},
	cmdTeardown:  TeardownOptions{},
}

type result struct {
	out, err string
	code     int
}

func run(t *testing.T, args ...string) result {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(args, strings.NewReader(""), &out, &errb)
	return result{out: out.String(), err: errb.String(), code: code}
}

func command(t *testing.T, name string) cli.Command {
	t.Helper()
	c, err := Commands(Meta{UI: cli.NewMockUi()})[name]()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHelpListsEveryOption(t *testing.T) {
	for name, opts := range optionsOf {
		help := command(t, name).Help()
		typ := reflect.TypeOf(opts)
		for i := range typ.NumField() {
			if long := typ.Field(i).Tag.Get("long"); long != "" && !strings.Contains(help, "-"+long) {
				t.Errorf("%s: option -%s is not in its help", name, long)
			}
		}
	}
}

func TestEveryOptionsTypeIsChecked(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, o := range optionsOf {
		listed[reflect.TypeOf(o).Name()] = true
	}
	found := 0
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || !strings.HasSuffix(ts.Name.Name, "Options") {
				return true
			}
			found++
			if !listed[ts.Name.Name] {
				t.Errorf("%s (%s) is not in optionsOf, so nothing checks its help", ts.Name.Name, f)
			}
			return true
		})
	}
	// The guard must be able to fire: it has to have seen the types it guards.
	if found < len(optionsOf) {
		t.Fatalf("found %d options types in the source, fewer than the %d listed: the scan is broken", found, len(optionsOf))
	}
}

func TestEveryCommandDescribesItself(t *testing.T) {
	for name := range Commands(Meta{UI: cli.NewMockUi()}) {
		c := command(t, name)
		if c.Synopsis() == "" {
			t.Errorf("%s has no synopsis", name)
		}
		if !strings.Contains(c.Help(), "Usage: kind-compose-provider "+name) {
			t.Errorf("%s: help has no usage line", name)
		}
	}
}

func TestTopLevelHelpGroupsTheCommands(t *testing.T) {
	r := run(t, "-help")
	for _, want := range []string{"Common commands", "Other commands", "chaos-mesh", "version"} {
		if !strings.Contains(r.out+r.err, want) {
			t.Errorf("help lacks %q:\n%s", want, r.out+r.err)
		}
	}
}

// record writes a run record as Provision does, for a kind-compose that logs
// its arguments, and returns that log's path.
func record(t *testing.T, runID string, pid int) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	log, bin := filepath.Join(dir, "log"), filepath.Join(dir, "kind-compose")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // a script
		t.Fatal(err)
	}
	runs := filepath.Join(dir, "kind-compose-provider", "runs")
	if err := os.MkdirAll(runs, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"bin":%q,"project":{"Name":%q,"Dir":%q},"pid":%d}`, bin, runID, dir, pid)
	if err := os.WriteFile(filepath.Join(runs, runID+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return log
}

func TestTeardownListsAndRemovesARecordedRun(t *testing.T) {
	log := record(t, "chaos-abc", 0)
	if r := run(t, "teardown"); r.code != 0 || !strings.Contains(r.out, "chaos-abc") {
		t.Fatalf("list: %+v", r)
	}
	if b, err := os.ReadFile(log); err == nil { //nolint:gosec // the test's own file
		t.Fatalf("listing ran kind-compose %s", b)
	}
	if r := run(t, "teardown", "chaos-nope"); r.code != 1 || !strings.Contains(r.err, "chaos-nope") {
		t.Errorf("an unknown run: %+v", r)
	}
	if r := run(t, "teardown", "chaos-abc"); r.code != 0 {
		t.Fatalf("teardown: %+v", r)
	}
	b, err := os.ReadFile(log) //nolint:gosec // the test's own file
	if err != nil || !strings.Contains(string(b), "down") || !strings.Contains(string(b), "chaos-abc") {
		t.Errorf("kind-compose got %q (%v), want down of chaos-abc", b, err)
	}
	if r := run(t, "teardown"); strings.Contains(r.out, "chaos-abc") {
		t.Errorf("still recorded after teardown: %+v", r)
	}
}

// A run whose provider still runs belongs to a chaos-lab that will tear it
// down.
func TestTeardownLeavesALiveRunAlone(t *testing.T) {
	log := record(t, "chaos-abc", os.Getpid())
	if r := run(t, "teardown", "chaos-abc"); r.code != 1 || !strings.Contains(r.err, "-force") {
		t.Errorf("a live run: %+v", r)
	}
	if b, err := os.ReadFile(log); err == nil { //nolint:gosec // the test's own file
		t.Fatalf("a refused teardown ran kind-compose %s", b)
	}
	if r := run(t, "teardown", "-force", "chaos-abc"); r.code != 0 {
		t.Errorf("forced: %+v", r)
	}
}

func TestChaosMeshRefusesBeforeTouchingAnything(t *testing.T) {
	cases := map[string][]string{
		"no context":      {"chaos-mesh"},
		"not kind":        {"chaos-mesh", "-context", "arn:aws:eks:region:acct:cluster/prod"},
		"an argument":     {"chaos-mesh", "-context", "kind-x", "extra"},
		"an unknown flag": {"chaos-mesh", "-context", "kind-x", "-nope"},
	}
	for name, args := range cases {
		if r := run(t, args...); r.code != 1 || r.out != "" || r.err == "" {
			t.Errorf("%s: code %d, out %q, err %q; want 1 with only an error", name, r.code, r.out, r.err)
		}
	}
}

func TestVersion(t *testing.T) {
	if r := run(t, "version"); r.code != 0 || strings.TrimSpace(r.out) != Name+" "+Version {
		t.Fatalf("version: %d %q %q", r.code, r.out, r.err)
	}
}

func TestNormaliseFlags(t *testing.T) {
	got := normaliseFlags([]string{"-context=kind-x", "-c", "--kubeconfig", "k", "--", "-z"})
	want := []string{"--context=kind-x", "-c", "--kubeconfig", "k", "--", "-z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normaliseFlags = %v, want %v", got, want)
	}
}

func TestCLIReferenceIsCurrent(t *testing.T) {
	path := filepath.Join("..", "docs", "cli.md")
	want := Reference()
	if os.Getenv("UPDATE_CLI_REFERENCE") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // the docs dir
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path) //nolint:gosec // the repo's own docs
	if err != nil {
		t.Fatalf("%v (run `make docs`)", err)
	}
	if string(got) != want {
		t.Fatal("docs/cli.md is out of date: run `make docs`")
	}
}
