// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package vcluster

import (
	"fmt"
	"testing"
)

// The names vcluster 0.38.1 gave ServiceAccounts it synced to the host,
// read off a real host: a short one as is, and a long one cut and hashed.
func TestHostNameMatchesVCluster(t *testing.T) {
	for _, c := range []struct{ name, ns, vc, want string }{
		{"data-sync", "probe", "vcpi", "data-sync-x-probe-x-vcpi"},
		{
			"validatingadmissionpolicy-status-controller", "kube-system", "vcpi",
			"validatingadmissionpolicy-status-controller-x-kube-s-35d9acc771",
		},
	} {
		if got := HostName(c.name, c.ns, c.vc); got != c.want {
			t.Errorf("HostName(%s, %s, %s) = %s, want %s", c.name, c.ns, c.vc, got, c.want)
		}
	}
	// Exactly 63 characters is kept as it is.
	n := "a23456789012345678901234567890123456789012345678901234"
	if got := HostName(n, "ns", "v"); got != n+"-x-ns-x-v" || len(got) != 63 {
		t.Errorf("63 characters: %s (%d)", got, len(got))
	}
}

func TestSyncServiceAccountsValue(t *testing.T) {
	v := Spec{Name: "r", Namespace: "r", SyncServiceAccounts: true}.values()
	if got := fmt.Sprint(v["sync"]); got != "map[toHost:map[serviceAccounts:map[enabled:true]]]" {
		t.Errorf("sync values = %s", got)
	}
	if _, ok := (Spec{Name: "r"}).values()["sync"]; ok {
		t.Error("sync values without SyncServiceAccounts")
	}
}
