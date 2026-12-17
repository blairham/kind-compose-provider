// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package vcluster

import (
	"encoding/json"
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

// Placement reaches the control plane and every synced pod: the selector
// through the host nodes the vcluster syncs (which is what makes it add the
// selector to each pod, measured on 0.38.1), the tolerations enforced. It
// sits beside ServiceAccount syncing, not instead of it.
func TestPlacementValues(t *testing.T) {
	v := Spec{
		Name: "r", SyncServiceAccounts: true,
		NodeSelector: map[string]string{"plane": "perf"},
		Tolerations:  []string{"plane=perf:NoSchedule", "spot:NoExecute"},
	}.values()
	got, err := json.Marshal(map[string]any{"cp": v["controlPlane"], "sync": v["sync"]})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"cp":{"statefulSet":{"image":{"repository":"loft-sh/vcluster-oss"},` +
		`"scheduling":{"nodeSelector":{"plane":"perf"},"tolerations":[` +
		`{"effect":"NoSchedule","key":"plane","operator":"Equal","value":"perf"},` +
		`{"effect":"NoExecute","key":"spot","operator":"Exists"}]}}},` +
		`"sync":{"fromHost":{"nodes":{"enabled":true,"selector":{"labels":{"plane":"perf"}}}},` +
		`"toHost":{"pods":{"enforceTolerations":["plane=perf:NoSchedule","spot:NoExecute"]},` +
		`"serviceAccounts":{"enabled":true}}}}`
	if string(got) != want {
		t.Errorf("values\n got %s\nwant %s", got, want)
	}
	if _, ok := (Spec{Name: "r"}).values()["controlPlane"].(map[string]any)["statefulSet"].(map[string]any)["scheduling"]; ok {
		t.Error("scheduling values without placement")
	}
}
