// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/blairham/kind-compose-provider/internal/kc"
	"github.com/blairham/kind-compose-provider/internal/kindaws"
)

func TestKindAWSIsThePinnedOneUnlessNamed(t *testing.T) {
	o, err := parseOptions(map[string]string{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if o.kindAWS != "" {
		t.Errorf("default kind-aws = %q, want the pinned one", o.kindAWS)
	}
	p := &Provider{StateDir: t.TempDir()}
	ka, ok := p.kindAWS(o.kindAWS, "/opt/kind-compose").(kindaws.CLI)
	if !ok || ka.Bin != "/opt/kind-compose" || ka.Dir != filepath.Join(p.StateDir, "kind-aws") || len(ka.Args) == 0 {
		t.Errorf("pinned kind-aws = %+v, want kind-compose plugin exec in the state dir", ka)
	}
	ka, ok = p.kindAWS("/opt/kind-aws", "/opt/kind-compose").(kindaws.CLI)
	if !ok || ka.Bin != "/opt/kind-aws" || len(ka.Args) != 0 || ka.Dir != "" {
		t.Errorf("named kind-aws = %+v, want that binary as it is", ka)
	}
}

// A named kind-aws in a mode with services runs as kind-compose's kind-aws
// target, through a dev override beside the run's record; otherwise
// kind-compose runs with this process's environment as it is.
func TestANamedKindAWSIsKindComposesDevOverride(t *testing.T) {
	p := &Provider{StateDir: t.TempDir()}
	run, err := p.kcFor("/opt/kind-compose", "chaos-abc",
		&modeRecord{Name: "chaos-abc", KindAWS: "/opt/kind-aws", Services: true})
	if err != nil {
		t.Fatal(err)
	}
	dev := filepath.Join(p.StateDir, "runs", "chaos-abc.dev.yml")
	if c, ok := run.(kc.CLI); !ok || c.Bin != "/opt/kind-compose" ||
		!slices.Equal(c.Env, []string{"KIND_COMPOSE_DEV_OVERRIDES=" + dev}) {
		t.Errorf("kind-compose = %+v, want the dev override", run)
	}
	for _, m := range []*modeRecord{nil, {Name: "r", Services: true}, {Name: "r", KindAWS: "/opt/kind-aws"}} {
		if c, ok := mustKC(t, p, m).(kc.CLI); !ok || len(c.Env) != 0 {
			t.Errorf("%+v: kind-compose = %+v, want no override", m, c)
		}
	}
}

func mustKC(t *testing.T, p *Provider, m *modeRecord) KindCompose {
	t.Helper()
	run, err := p.kcFor("kind-compose", "r", m)
	if err != nil {
		t.Fatal(err)
	}
	return run
}
