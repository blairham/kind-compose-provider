// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package chaosmesh

import (
	"reflect"
	"testing"
)

// The values each provider installed with before they shared this package,
// kept as they were: kind's (the chart's three controllers, containerd at its
// own socket) and k3s's (its socket, one controller).
func TestValuesAreEachProvidersOwn(t *testing.T) {
	kind := map[string]any{
		"chaosDaemon": map[string]any{"runtime": "containerd", "socketPath": "/run/containerd/containerd.sock"},
		"dashboard":   map[string]any{"create": false},
	}
	if got := Values(Options{}); !reflect.DeepEqual(got, kind) {
		t.Errorf("kind's values = %v, want %v", got, kind)
	}
	k3s := map[string]any{
		"controllerManager": map[string]any{"replicaCount": 1},
		"chaosDaemon":       map[string]any{"runtime": "containerd", "socketPath": "/run/k3s/containerd/containerd.sock"},
		"dashboard":         map[string]any{"create": false},
	}
	if got := Values(
		Options{SocketPath: "/run/k3s/containerd/containerd.sock", ControllerReplicas: 1},
	); !reflect.DeepEqual(
		got,
		k3s,
	) {
		t.Errorf("k3s's values = %v, want %v", got, k3s)
	}
}
