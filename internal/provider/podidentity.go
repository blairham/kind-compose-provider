// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"time"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/blairham/kind-compose-provider/internal/kindaws"
	"github.com/blairham/kind-compose-provider/internal/vcluster"
	"github.com/blairham/kind-compose-provider/pkg/services"
)

// EKS Pod Identity for a run's pods. The services config's podIdentity:
// entries are the run's associations. On a host with kind-aws's Pod
// Identity, the vcluster syncs its ServiceAccounts to the host, so each
// synced pod runs as a host ServiceAccount of its own, and the provider
// associates that one, as an association on EKS names a host ServiceAccount:
// kind-aws's webhook and agent need to know nothing about vclusters. The
// associations are made with kind-aws pod-identity create and deleted at
// Teardown. Each entry's ServiceAccount is the one of that name in the run's
// namespace, where kind-compose puts the project (its namespace: is what the
// file means elsewhere, and is not read here).

// podIdentityFile is the run file an association is handed to kind-aws in.
const podIdentityFile = ".pod-identity.yml"

// hostSyncTimeout bounds the wait for a ServiceAccount to reach the host.
var hostSyncTimeout = 2 * time.Minute

// podIdentityPlan returns the run's associations when its host has
// kind-aws's Pod Identity. A local host always has it: one that does not is
// an error. A remote host without it (EKS, a plain cluster) gets none: the
// services instance's static keys are all the entries give there.
func (p *Provider) podIdentityPlan(
	ctx context.Context, m *modeRecord, o options, pr sdk.Progress,
) ([]services.Association, error) {
	if o.services == "" {
		return nil, nil
	}
	as, err := services.Associations(o.services)
	if err != nil || len(as) == 0 {
		return nil, err
	}
	_, err = p.kindAWS(m.KindAWS, m.KindCompose).PodIdentityList(ctx, m.Host, "")
	if errors.Is(err, kindaws.ErrNoPodIdentity) && o.cluster == "" {
		pr.Step("host " + m.Host.Context + " has no kind-aws Pod Identity: podIdentity entries get static keys only")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return as, nil
}

// hostS3 copies the host's S3 stand-in into the vcluster under its own name,
// so the AWS_ENDPOINT_URL_S3 the webhook gives associated pods resolves
// there. A host without one adds nothing.
func (p *Provider) hostS3(ctx context.Context, m *modeRecord, fromHost map[string]string) (map[string]string, error) {
	cs, err := p.kube(m.Host)
	if err != nil {
		return nil, err
	}
	_, err = cs.CoreV1().Services(kindAWSNamespace).Get(ctx, "s3", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return fromHost, nil
	}
	if err != nil {
		return nil, err
	}
	out := maps.Clone(fromHost)
	if out == nil {
		out = map[string]string{}
	}
	out[kindAWSNamespace+"/s3"] = kindAWSNamespace + "/s3"
	return out, nil
}

// kindAWSNamespace is where kind-aws runs its own workloads on its cluster.
const kindAWSNamespace = "kind-aws"

// createAssociations makes the run's ServiceAccounts in its vcluster, waits
// for each to reach the host, and associates the host's with its entry's
// role and grants.
func (p *Provider) createAssociations(
	ctx context.Context, runID string, m *modeRecord, as []services.Association, pr sdk.Progress,
) error {
	vc, err := p.kube(p.vc(m))
	if err != nil {
		return err
	}
	host, err := p.kube(m.Host)
	if err != nil {
		return err
	}
	_, err = vc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: m.Name}},
		metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("namespace %s in vcluster %s: %w", m.Name, m.Name, err)
	}
	path, err := p.runFile(runID, podIdentityFile)
	if err != nil {
		return err
	}
	defer os.Remove(path) //nolint:errcheck // a run file; Teardown removes it too
	for _, a := range as {
		sa := a.ServiceAccount()
		_, err := vc.CoreV1().ServiceAccounts(m.Name).Create(ctx, &corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{Name: sa, Namespace: m.Name},
		}, metav1.CreateOptions{})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("service account %s/%s in vcluster %s: %w", m.Name, sa, m.Name, err)
		}
		hostSA := vcluster.HostName(sa, m.Name, m.Name)
		if werr := waitServiceAccount(ctx, host, m.Name, hostSA); werr != nil {
			return fmt.Errorf("service account %s/%s on %s (synced from vcluster %s): %w",
				m.Name, hostSA, m.Host.Context, m.Name, werr)
		}
		entry := maps.Clone(a)
		entry["namespace"], entry["serviceAccount"] = m.Name, hostSA
		b, err := yaml.Marshal(entry)
		if err != nil {
			return err
		}
		if werr := os.WriteFile(path, b, 0o600); werr != nil {
			return werr
		}
		pr.Step(fmt.Sprintf("kind-aws pod-identity create: %s/%s in vcluster %s is %s/%s on %s",
			m.Name, sa, m.Name, m.Name, hostSA, m.Host.Context))
		if err := p.kindAWS(m.KindAWS, m.KindCompose).PodIdentityCreate(ctx, m.Host, path,
			func(l string) { pr.Log("kind-aws", l) }); err != nil {
			return err
		}
	}
	return nil
}

// waitServiceAccount waits for a ServiceAccount to exist.
func waitServiceAccount(ctx context.Context, cs kubernetes.Interface, ns, name string) error {
	return wait.PollUntilContextTimeout(ctx, pollInterval, hostSyncTimeout, true,
		func(ctx context.Context) (bool, error) {
			_, err := cs.CoreV1().ServiceAccounts(ns).Get(ctx, name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return err == nil, err
		})
}

// deleteAssociations deletes every association made at run time for the
// run's host namespace: the ones createAssociations made, including any a
// failed Provision made before it stopped. A host without kind-aws's Pod
// Identity has none.
func (p *Provider) deleteAssociations(ctx context.Context, m *modeRecord, pr sdk.Progress) error {
	ka := p.kindAWS(m.KindAWS, m.KindCompose)
	list, err := ka.PodIdentityList(ctx, m.Host, m.Name)
	if errors.Is(err, kindaws.ErrNoPodIdentity) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range list {
		if !a.Runtime {
			continue
		}
		pr.Step(fmt.Sprintf("kind-aws pod-identity delete %s (%s/%s)", a.AssociationID, a.Namespace, a.ServiceAccount))
		errs = append(errs, ka.PodIdentityDelete(ctx, m.Host, a.AssociationID, func(l string) { pr.Log("kind-aws", l) }))
	}
	return errors.Join(errs...)
}
