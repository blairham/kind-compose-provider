// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/blairham/kind-compose-provider/internal/kc"
)

// record is what Teardown needs and does not get: Teardown receives only the
// run id and options, but kind-compose down needs the project's files. It is
// written before up starts, so a half-provisioned run is torn down too.
type record struct {
	Mode    *modeRecord `json:"mode,omitempty"`
	Bin     string      `json:"bin"`
	Project kc.Project  `json:"project"`
	// PID is the provider process that provisioned the run.
	PID int `json:"pid,omitempty"`
}

// runIDPattern keeps a run id a safe file name (chaos-lab's are chaos-<hex>).
var runIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (p *Provider) recordPath(runID string) (string, error) {
	if !runIDPattern.MatchString(runID) {
		return "", fmt.Errorf("run id %q: want lowercase letters, digits and dashes", runID)
	}
	return filepath.Join(p.StateDir, "runs", runID+".json"), nil
}

// composePath is where a run's rendered compose file lives: beside its record,
// so Teardown can run kind-compose down with it, and removed with it.
func (p *Provider) composePath(runID string) (string, error) {
	return p.runFile(runID, ".compose.yaml")
}

// runFile is a file of the run's beside its record, removed with it.
func (p *Provider) runFile(runID, suffix string) (string, error) {
	path, err := p.recordPath(runID)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(path, ".json") + suffix, nil
}

// runFileSuffixes are every file of a run's beside its record.
var runFileSuffixes = []string{
	".compose.yaml",
	".kind-compose.yml",
	".kubeconfig",
	".kind-aws.yml",
	".dev.yml",
	staticKeysSuffix,
}

func (p *Provider) saveRecord(runID string, r record) error {
	path, err := p.recordPath(runID)
	if err != nil {
		return err
	}
	if merr := os.MkdirAll(filepath.Dir(path), 0o700); merr != nil {
		return merr
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadRecord returns the run's record, or nil when there is none: nothing was
// provisioned, or it was already torn down.
func (p *Provider) loadRecord(runID string) (*record, error) {
	path, err := p.recordPath(runID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path) //nolint:gosec // our own state dir, run id validated
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no record is not an error
	}
	if err != nil {
		return nil, err
	}
	var r record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("run record %s: %w", path, err)
	}
	return &r, nil
}

func (p *Provider) dropRecord(runID string) error {
	path, err := p.recordPath(runID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, suffix := range runFileSuffixes {
		f, err := p.runFile(runID, suffix)
		if err != nil {
			return err
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
