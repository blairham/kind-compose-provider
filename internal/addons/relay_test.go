// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package addons

import (
	"bytes"
	"testing"
)

// The relay dials exactly the target it is given: a run's vcluster names the
// host Service's copy, kind-compose's vcluster the host Service's ClusterIP.
func TestPrometheusRelayDialsItsTarget(t *testing.T) {
	m := PrometheusRelay("10.96.0.7:80").manifest
	if !bytes.Contains(m, []byte(`"TCP:10.96.0.7:80"`)) || bytes.Contains(m, []byte("@TARGET@")) {
		t.Errorf("relay manifest does not dial 10.96.0.7:80:\n%s", m)
	}
}
