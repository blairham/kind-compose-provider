// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

// Association is one podIdentity: entry of a services config, as written.
// The provider reads only the service account and moves the entry to the
// host's names; the role and the grants are kind-aws's to read.
type Association map[string]any

// ServiceAccount is the entry's service account.
func (a Association) ServiceAccount() string {
	s, _ := a["serviceAccount"].(string) //nolint:errcheck // checked by Associations
	return s
}

// Associations are the services config's podIdentity: entries. Each must
// name a service account.
func Associations(path string) ([]Association, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the services config the options name
	if err != nil {
		return nil, fmt.Errorf("services config: %w", err)
	}
	var f struct {
		PodIdentity []Association `json:"podIdentity"`
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("services config %s: %w", path, err)
	}
	for i, a := range f.PodIdentity {
		if a.ServiceAccount() == "" {
			return nil, fmt.Errorf("services config %s: podIdentity[%d] names no serviceAccount", path, i)
		}
	}
	return f.PodIdentity, nil
}
