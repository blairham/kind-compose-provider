// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package vcluster gives a run a cluster of its own inside a host cluster: a
// vcluster (the open source build, pinned to the version chaos-lab's
// integration suite runs), installed with Helm's Go SDK into a host namespace
// of the same name, and reached through the host's API server alone. Its API
// is forwarded to this machine over a port-forward the provider holds for
// the run (Forward), so nothing is published on a node port and nothing
// outside the host's API server needs to be reachable, on kind or on EKS.
package vcluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/loader"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/storage/driver"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

// The pinned vcluster: chaos-lab's integration suite's version
// (VCLUSTER_VERSION in its Makefile), with the open source control plane
// image, as there (the chart's default is the commercial build).
const (
	DefaultVersion = "0.38.1"
	repoURL        = "https://charts.loft.sh"
	chartName      = "vcluster"
	image          = "loft-sh/vcluster-oss"
	// APIPort is the control plane's API port in its pod.
	APIPort = 8443
	timeout = 6 * time.Minute
)

// Host is the cluster the vcluster runs in: always an explicit context.
type Host struct {
	Kubeconfig string
	Context    string
}

// Spec is one vcluster.
type Spec struct {
	// FromHost copies host Services in, as networking.replicateServices
	// writes them: "<ns>/<name>" to "<ns>/<name>".
	FromHost map[string]string
	// Name is the Helm release and the vcluster's name; Namespace is its
	// host namespace. The provider uses the run id for both.
	Name, Namespace string
	Version         string
	// SyncServiceAccounts syncs the vcluster's ServiceAccounts to the host
	// (sync.toHost.serviceAccounts), so a synced pod runs as a host
	// ServiceAccount of its own (HostName) rather than the shared
	// vc-workload-<name>: what a host Pod Identity association matches.
	SyncServiceAccounts bool
	// NodeSelector and Tolerations place the control plane and every pod
	// the vcluster syncs to the host. The selector also limits the host
	// nodes it syncs, which is what makes vcluster add it to each synced
	// pod (measured on 0.38.1), so a DaemonSet inside covers only those.
	// Tolerations are vcluster's spelling: key=value:Effect or key:Effect.
	NodeSelector map[string]string
	Tolerations  []string
}

func (s Spec) values() map[string]any {
	statefulSet := map[string]any{"image": map[string]any{"repository": image}}
	v := map[string]any{"controlPlane": map[string]any{"statefulSet": statefulSet}}
	toHost, fromHost := map[string]any{}, map[string]any{}
	if s.SyncServiceAccounts {
		toHost["serviceAccounts"] = map[string]any{"enabled": true}
	}
	scheduling := map[string]any{}
	if len(s.NodeSelector) > 0 {
		labels := map[string]any{}
		for k, val := range s.NodeSelector {
			labels[k] = val
		}
		scheduling["nodeSelector"] = labels
		fromHost["nodes"] = map[string]any{"enabled": true, "selector": map[string]any{"labels": labels}}
	}
	if len(s.Tolerations) > 0 {
		enforce := make([]any, 0, len(s.Tolerations))
		tols := make([]any, 0, len(s.Tolerations))
		for _, t := range s.Tolerations {
			enforce = append(enforce, t)
			tols = append(tols, toleration(t))
		}
		scheduling["tolerations"] = tols
		toHost["pods"] = map[string]any{"enforceTolerations": enforce}
	}
	if len(scheduling) > 0 {
		statefulSet["scheduling"] = scheduling
	}
	sync := map[string]any{}
	if len(toHost) > 0 {
		sync["toHost"] = toHost
	}
	if len(fromHost) > 0 {
		sync["fromHost"] = fromHost
	}
	if len(sync) > 0 {
		v["sync"] = sync
	}
	if len(s.FromHost) > 0 {
		from := make([]any, 0, len(s.FromHost))
		for f, t := range s.FromHost {
			from = append(from, map[string]any{"from": f, "to": t})
		}
		v["networking"] = map[string]any{"replicateServices": map[string]any{"fromHost": from}}
	}
	return v
}

// toleration is a Kubernetes toleration from vcluster's spelling of one:
// key=value:Effect tolerates that value, key:Effect any value.
func toleration(t string) map[string]any {
	kv, effect, _ := strings.Cut(t, ":")
	k, val, hasValue := strings.Cut(kv, "=")
	if !hasValue {
		return map[string]any{"key": k, "operator": "Exists", "effect": effect}
	}
	return map[string]any{"key": k, "operator": "Equal", "value": val, "effect": effect}
}

// HostName is the name vcluster gives a namespaced object it syncs to its
// host namespace: <name>-x-<namespace>-x-<vcluster>, or, over 63
// characters, its first 52, a dash and the first 10 hex digits of the full
// name's SHA-256 (vcluster's translate.SafeConcatName, measured on 0.38.1).
func HostName(name, namespace, vcluster string) string {
	full := name + "-x-" + namespace + "-x-" + vcluster
	if len(full) <= 63 {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	return full[:52] + "-" + hex.EncodeToString(sum[:])[:10]
}

func settings(h Host, ns, cacheDir string) (*cli.EnvSettings, error) {
	if h.Context == "" {
		return nil, errors.New("vcluster: no host kube context; refusing to use the current one")
	}
	s := cli.New()
	s.KubeConfig, s.KubeContext = h.Kubeconfig, h.Context
	s.RepositoryConfig = filepath.Join(cacheDir, "repositories.yaml")
	s.RepositoryCache = filepath.Join(cacheDir, "repository")
	s.RegistryConfig = filepath.Join(cacheDir, "registry.json")
	s.SetNamespace(ns)
	return s, os.MkdirAll(s.RepositoryCache, 0o750)
}

// Install installs the vcluster and waits for its control plane. Helm's chart
// cache lives under cacheDir, never in the user's Helm config.
func Install(ctx context.Context, h Host, s Spec, cacheDir string) error {
	if s.Version == "" {
		s.Version = DefaultVersion
	}
	st, err := settings(h, s.Namespace, cacheDir)
	if err != nil {
		return err
	}
	cfg := action.NewConfiguration()
	if err = cfg.Init(st.RESTClientGetter(), s.Namespace, "secret"); err != nil {
		return fmt.Errorf("vcluster: helm on %s: %w", h.Context, err)
	}
	locate := action.ChartPathOptions{RepoURL: repoURL, Version: s.Version}
	path, err := locate.LocateChart(chartName, st)
	if err != nil {
		return fmt.Errorf("vcluster %s: fetch chart: %w", s.Version, err)
	}
	ch, err := loader.Load(path)
	if err != nil {
		return fmt.Errorf("vcluster %s: load chart: %w", s.Version, err)
	}
	in := action.NewInstall(cfg)
	in.ReleaseName, in.Namespace, in.CreateNamespace = s.Name, s.Namespace, true
	in.WaitStrategy, in.Timeout = kube.StatusWatcherStrategy, timeout
	if _, err := in.RunWithContext(ctx, ch, s.values()); err != nil {
		return fmt.Errorf("vcluster %s %s: install on %s: %w", s.Name, s.Version, h.Context, err)
	}
	return nil
}

// Uninstall removes the vcluster's release and then its host namespace, and
// waits until the namespace is gone. Either may already be gone.
func Uninstall(ctx context.Context, h Host, cs kubernetes.Interface, s Spec, cacheDir string) error {
	st, err := settings(h, s.Namespace, cacheDir)
	if err != nil {
		return err
	}
	cfg := action.NewConfiguration()
	if err := cfg.Init(st.RESTClientGetter(), s.Namespace, "secret"); err != nil {
		return fmt.Errorf("vcluster: helm on %s: %w", h.Context, err)
	}
	un := action.NewUninstall(cfg)
	// No waiting on the release's objects: Helm's status watcher was seen to
	// hang on them for good. The namespace's deletion below waits instead,
	// and takes the StatefulSet's volume claims, which Helm leaves.
	un.IgnoreNotFound, un.WaitStrategy, un.Timeout = true, kube.HookOnlyStrategy, timeout
	if _, err := un.Run(s.Name); err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
		return fmt.Errorf("vcluster %s: uninstall on %s: %w", s.Name, h.Context, err)
	}
	return DeleteNamespace(ctx, cs, s.Namespace)
}

// DeleteNamespace deletes ns and waits until it is gone.
func DeleteNamespace(ctx context.Context, cs kubernetes.Interface, ns string) error {
	err := cs.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("deleting namespace %s: %w", ns, err)
	}
	return wait.PollUntilContextTimeout(ctx, time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		_, err := cs.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}

// Kubeconfig is the vcluster's own kubeconfig, from the Secret its control
// plane writes into its host namespace a moment after it is ready.
func Kubeconfig(ctx context.Context, cs kubernetes.Interface, s Spec) ([]byte, error) {
	var kc []byte
	err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		sec, err := cs.CoreV1().Secrets(s.Namespace).Get(ctx, "vc-"+s.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kc = sec.Data["config"]
		return len(kc) > 0, nil
	})
	if err != nil {
		return nil, fmt.Errorf("vcluster %s: kubeconfig Secret vc-%s: %w", s.Name, s.Name, err)
	}
	return kc, nil
}
