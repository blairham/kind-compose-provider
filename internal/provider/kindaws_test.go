// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"path/filepath"
	"testing"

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
