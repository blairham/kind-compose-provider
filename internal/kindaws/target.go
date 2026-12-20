// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package kindaws

import (
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

// A run's services go through kind-compose's kind-aws target: the run's
// kind-compose.yml names a provider: kind-aws target whose kind-aws.yml is the
// services file adopting the run's vcluster (WriteServices), and kind-compose
// fetches the release the lock pins (WriteLock), verifies it, and has it
// install the services and make the run's Pod Identity on the vcluster's host.

// Address is kind-aws's address in kind-compose's plugin registry.
const Address = "kind-compose/provider/kind-aws"

// Requires is the pin's requires: block, for a run's kind-compose.yml.
func Requires() (map[string]any, error) {
	b, err := pin.ReadFile("pin/kind-compose.yml")
	if err != nil {
		return nil, err
	}
	var f struct {
		Requires map[string]any `json:"requires"`
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if f.Requires == nil {
		return nil, fmt.Errorf("pin/kind-compose.yml: no requires")
	}
	return f.Requires, nil
}

// WriteLock writes the pinned lock to dir, beside the runs' kind-compose.yml
// files, where kind-compose reads it. Every run writes the same bytes, so
// runs side by side only ever replace it with itself.
func WriteLock(dir string) error {
	b, err := pin.ReadFile("pin/kind-compose.lock")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "kind-compose.lock"), b)
}

// Adoption is the run's vcluster as its kind-aws.yml adopts it: its context,
// its name, and the host it runs on, in the host namespace of the same name.
type Adoption struct {
	VCluster Cluster
	Name     string
	Host     Cluster
}

// WriteServices writes path: the services file with the vcluster as its
// context: and vcluster:, so kind-aws installs into the vcluster and makes Pod
// Identity on its host. The file's own context, kubeconfig or vcluster are
// replaced, and so is each podIdentity: entry's namespace: where a run's
// services and ServiceAccounts go is the run's to say.
func WriteServices(path, services string, a Adoption) error {
	b, err := os.ReadFile(filepath.Clean(services))
	if err != nil {
		return err
	}
	m := map[string]any{}
	if uerr := yaml.Unmarshal(b, &m); uerr != nil {
		return fmt.Errorf("%s: %w", services, uerr)
	}
	m["context"], m["kubeconfig"] = a.VCluster.Context, a.VCluster.Kubeconfig
	// A podIdentity: entry's namespace is what the file means on EKS; in a
	// run, its ServiceAccount is in the run's namespace, where the project is.
	if entries, ok := m["podIdentity"].([]any); ok {
		for _, e := range entries {
			if entry, ok := e.(map[string]any); ok {
				entry["namespace"] = a.Name
			}
		}
	}
	vc := map[string]any{"name": a.Name, "hostContext": a.Host.Context, "hostNamespace": a.Name}
	if a.Host.Kubeconfig != "" {
		vc["hostKubeconfig"] = a.Host.Kubeconfig
	}
	m["vcluster"] = vc
	out, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return writeAtomic(path, out)
}

// DevOverride writes path, a kind-compose dev overrides file that runs bin as
// kind-aws instead of the pinned release, and returns the environment that
// points kind-compose at it.
func DevOverride(path, bin string) ([]string, error) {
	abs, err := filepath.Abs(bin)
	if err != nil {
		return nil, err
	}
	b, err := yaml.Marshal(map[string]any{"overrides": map[string]string{Address: abs}})
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(path, b); err != nil {
		return nil, err
	}
	return []string{"KIND_COMPOSE_DEV_OVERRIDES=" + path}, nil
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err := tmp.Write(b); err != nil {
		tmp.Close() //nolint:errcheck,gosec // the write's error is the one to report
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
