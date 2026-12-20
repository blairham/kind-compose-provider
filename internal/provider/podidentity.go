// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"

	sdk "github.com/blairham/chaos-lab/sdk/go/provider"

	"github.com/blairham/kind-compose-provider/internal/kindaws"
)

// EKS Pod Identity for a run's pods is kind-aws's: the run's kind-aws target
// adopts its vcluster (kind-aws.yml's vcluster:), and kind-aws makes an
// association on the host for each podIdentity: entry's ServiceAccount, as
// the vcluster syncs it there, which is what its pods run as. kind-compose
// down removes them. The provider only has the vcluster sync ServiceAccounts
// (modeRecord.PodIdentity), and, when down could not reach the vcluster,
// deletes what is left on the host (deleteAssociations).

// deleteAssociations deletes every association made at run time for the
// run's host namespace: what kind-compose down did not remove, because the
// vcluster could not be reached or Provision stopped part way. A host
// without kind-aws's Pod Identity has none.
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
