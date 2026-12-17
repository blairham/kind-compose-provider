// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"fmt"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"

	"github.com/blairham/kind-compose-provider/internal/provider"
)

// TeardownCommand removes runs that outlived their chaos-lab, from their
// records.
type TeardownCommand struct{ Meta }

// TeardownOptions are teardown's options.
type TeardownOptions struct {
	Force bool `long:"force"`
}

// Name is the command's name.
func (c *TeardownCommand) Name() string { return cmdTeardown }

// Synopsis implements cli.Command.
func (c *TeardownCommand) Synopsis() string {
	return "List the runs that are still up, or tear some down"
}

// Help implements cli.Command.
func (c *TeardownCommand) Help() string {
	return helpText(`
Usage: kind-compose-provider teardown [options] [<run id> ...]

  With no run id, list the runs this machine provisioned and has not torn
  down, and change nothing. With run ids, tear those down as chaos-lab
  would have: the project, and for a local or remote mode run its vcluster,
  its host namespace with its volumes, and its context in your kubeconfig.

  A run needs this when its chaos-lab did not tear it down: it was kept
  (chaos-lab run -keep), or chaos-lab and this provider were both killed.
  When only chaos-lab is killed, the provider tears its run down by itself.

Teardown Options:

  -force
    Tear a run down even though the provider process that provisioned it
    still runs. Its chaos-lab is then most likely still using it.
`)
}

// Run implements cli.Command.
func (c *TeardownCommand) Run(args []string) int {
	var opts TeardownOptions
	ids, ok := c.Parse(c.Name(), &opts, args)
	if !ok {
		return 1
	}
	p, err := provider.New(Version)
	if err != nil {
		c.UI.Error(err.Error())
		return 1
	}
	runs, err := p.Runs()
	if err != nil {
		c.UI.Error(err.Error())
		return 1
	}
	if len(ids) == 0 {
		c.list(runs)
		return 0
	}
	byID := map[string]provider.Run{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	code := 0
	for _, id := range ids {
		r, known := byID[id]
		switch {
		case !known:
			err = fmt.Errorf("no run %s is recorded here; teardown with no run id lists them", id)
		case r.Live && !opts.Force:
			err = fmt.Errorf("run %s is still going: stop its chaos-lab, which tears it down, or use -force", id)
		default:
			err = p.Teardown(ctx(), &sdk.TeardownRequest{RunId: id}, printer{c.Meta})
		}
		if err != nil {
			c.UI.Error(err.Error())
			code = 1
			continue
		}
		c.UI.Output(styles.accent.Render("✔") + " " + id + " torn down")
	}
	return code
}

func (c *TeardownCommand) list(runs []provider.Run) {
	if len(runs) == 0 {
		c.UI.Output("no runs are up")
		return
	}
	for _, r := range runs {
		state := "left behind"
		if r.Live {
			state = "still going"
		}
		line := r.ID + "  " + state
		if r.Host != "" {
			line += "  on " + r.Host
		}
		c.UI.Output(line)
	}
}

// printer shows a teardown's progress.
type printer struct{ m Meta }

// Step implements provider.Progress.
func (p printer) Step(text string) { p.m.UI.Info(text) }

// Log implements provider.Progress.
func (p printer) Log(component, line string) { p.m.UI.Info("[" + component + "] " + line) }
