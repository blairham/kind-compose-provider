// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
)

// A run outlives its chaos-lab in three ways: chaos-lab is killed (Abandon
// tears the run down), this process is killed with it, or the run was kept.
// The run's record covers the last two: Runs lists what is recorded, and
// Teardown takes a run down from any process.

var _ sdk.Abandoner = (*Provider)(nil)

// Abandon implements provider.Abandoner: chaos-lab died without calling
// Teardown, so the runs this process provisioned are torn down here. The SDK
// gives it 30 seconds, less than a namespace can take to go: Teardown asks
// for every deletion before it waits for one, so what is left then finishes
// on the host without this process. The record stays in that case, and
// `kind-compose-provider teardown` finishes and confirms it.
func (p *Provider) Abandon(ctx context.Context) {
	p.mu.Lock()
	ids := slices.Sorted(maps.Keys(p.held))
	p.mu.Unlock()
	for _, id := range ids {
		// Nobody is left to tell: chaos-lab's end of every pipe is gone.
		_ = p.Teardown(ctx, &sdk.TeardownRequest{RunId: id}, quiet{}) //nolint:errcheck // see above
	}
}

// hold notes that this process provisioned runID and owes it a Teardown.
func (p *Provider) hold(runID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == nil {
		p.held = map[string]bool{}
	}
	p.held[runID] = true
}

// forget removes a run that is gone: its record and files, and the hold.
func (p *Provider) forget(runID string) error {
	p.mu.Lock()
	delete(p.held, runID)
	p.mu.Unlock()
	return p.dropRecord(runID)
}

type quiet struct{}

func (quiet) Step(string)        {}
func (quiet) Log(string, string) {}

// Run is a recorded run: provisioned and not torn down yet.
type Run struct {
	ID string
	// Host is the kube context of the cluster a mode run's vcluster is on;
	// empty outside the modes.
	Host string
	// Live: the provider process that provisioned it still runs, so its
	// chaos-lab will tear it down.
	Live bool
}

// Runs lists the recorded runs by id.
func (p *Provider) Runs() ([]Run, error) {
	files, err := filepath.Glob(filepath.Join(p.StateDir, "runs", "*.json"))
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(files))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		r, err := p.loadRecord(id)
		if err != nil {
			return nil, err
		}
		if r == nil {
			continue // torn down meanwhile
		}
		run := Run{ID: id, Live: alive(r.PID)}
		if r.Mode != nil {
			run.Host = r.Mode.Host.Context
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// alive reports whether pid runs. 0 is a record from before they had one.
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}

// half is ctx with half of the time it has left, so one step that hangs
// leaves the next ones some.
func half(ctx context.Context) (context.Context, context.CancelFunc) {
	d, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(d)/2)
}
