package onprem

import (
	"context"
	"fmt"
	"slices"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/utils/eventgatewaycheck"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// Two rules span two objects (see eventgatewaycheck): a virtual cluster
// letting clients in anonymously needs a backend cluster allowing it, or keg
// refuses the whole configuration, and an ACL policy needs a virtual cluster
// enforcing ACLs, or Konnect refuses it. Of the two objects of a pair breaking
// one, the one that changed since it was sent, with the value the rule reads,
// is left out, decided as on Konnect (see eventgatewaycheck.AnonymousLoser).
// Never sent, it is only left out, and one already sent stops the push (see
// excludeConflict).

// checkAcrossObjects decides, before any entity is added, which objects of
// the gateway are left out for a rule across two objects, recording why in
// conflicts, and them in leftOutAcross: addPending leaves them out, and
// reserve gives them no unique value.
func (c *configuration) checkAcrossObjects(ctx context.Context, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway) error {
	if c.conflicts == nil {
		c.conflicts = map[string]string{}
	}
	c.leftOutAcross = map[string]bool{}
	c.checkedAcross = map[string]string{}
	var bcs configurationv1alpha1.EventGatewayBackendClusterList
	if err := cl.List(ctx, &bcs, client.MatchingFields{
		index.IndexFieldEventGatewayBackendClusterOnOnPremEventGatewayRef: client.ObjectKeyFromObject(gateway).String(),
	}); err != nil {
		return fmt.Errorf("failed to list the EventGatewayBackendClusters of the gateway: %w", err)
	}
	for _, bc := range eventgatewaycheck.ByKey(live[configurationv1alpha1.EventGatewayBackendCluster](bcs.Items)) {
		granted, err := c.granted(ctx, cl, bc, "EventGatewayBackendCluster")
		if err != nil {
			return err
		}
		if !granted {
			continue
		}
		c.checkedAcross[ownerOf("EventGatewayBackendCluster", bc)] = bc.ResourceVersion
		var vcs configurationv1alpha1.EventGatewayVirtualClusterList
		if err := cl.List(ctx, &vcs, client.MatchingFields{
			index.IndexFieldEventGatewayVirtualClusterOnEventGatewayBackendClusterRef: client.ObjectKeyFromObject(bc).String(),
		}); err != nil {
			return fmt.Errorf("failed to list the EventGatewayVirtualClusters of a backend cluster: %w", err)
		}
		for _, vc := range eventgatewaycheck.ByKey(live[configurationv1alpha1.EventGatewayVirtualCluster](vcs.Items)) {
			granted, err := c.granted(ctx, cl, vc, "EventGatewayVirtualCluster")
			if err != nil {
				return err
			}
			if !granted {
				continue
			}
			c.checkedAcross[ownerOf("EventGatewayVirtualCluster", vc)] = vc.ResourceVersion
			c.checkAnonymous(bc, vc)
			var policies configurationv1alpha1.EventGatewayVirtualClusterPolicyList
			if err := cl.List(ctx, &policies, client.MatchingFields{
				index.IndexFieldEventGatewayVirtualClusterPolicyOnEventGatewayVirtualClusterRef: client.ObjectKeyFromObject(vc).String(),
			}); err != nil {
				return fmt.Errorf("failed to list the EventGatewayVirtualClusterPolicies of a virtual cluster: %w", err)
			}
			for _, p := range eventgatewaycheck.ByKey(live[configurationv1alpha1.EventGatewayVirtualClusterPolicy](policies.Items)) {
				granted, err := c.granted(ctx, cl, p, "EventGatewayVirtualClusterPolicy")
				if err != nil {
					return err
				}
				if granted {
					c.checkedAcross[ownerOf("EventGatewayVirtualClusterPolicy", p)] = p.ResourceVersion
					c.checkACL(vc, p)
				}
			}
		}
	}
	return nil
}

// checkedAcrossKinds are the kinds of the objects checkAcrossObjects judges.
var checkedAcrossKinds = map[string]bool{
	"EventGatewayBackendCluster":       true,
	"EventGatewayVirtualCluster":       true,
	"EventGatewayVirtualClusterPolicy": true,
}

// granted tells whether the object may reference its parent: one that may not
// doesn't belong to the gateway, and is left out anyway.
func (c *configuration) granted(ctx context.Context, cl client.Client, obj client.Object, kind string) (bool, error) {
	message, err := c.parentNotGranted(ctx, cl, obj, kind)
	return message == "" && err == nil, err
}

// checkAnonymous leaves out the virtual cluster, or its backend cluster, when
// the virtual cluster lets clients in anonymously and the backend cluster
// doesn't allow it (see eventgatewaycheck.AnonymousLoser).
func (c *configuration) checkAnonymous(bc *configurationv1alpha1.EventGatewayBackendCluster, vc *configurationv1alpha1.EventGatewayVirtualCluster) {
	if !eventgatewaycheck.AuthenticatesAnonymously(vc) || eventgatewaycheck.AllowsAnonymous(bc) {
		return
	}
	vcKey, bcKey := ownerOf("EventGatewayVirtualCluster", vc), ownerOf("EventGatewayBackendCluster", bc)
	sentBC, bcSent := c.sentEntity(bc).(gwadminapi.EventGatewayBackendClusterOnPrem)
	bcChanged := !bcSent || ptr.Deref(sentBC.InsecureAllowAnonymousVirtualClusterAuth, false)
	sentVC, vcSent := c.sentEntity(vc).(gwadminapi.EventGatewayVirtualClusterOnPrem)
	vcChanged := !vcSent || !sentAnonymous(sentVC)
	switch eventgatewaycheck.AnonymousLoser(bcChanged, vcChanged) {
	case eventgatewaycheck.Parent:
		c.leaveOutAcross(bcKey, eventgatewaycheck.DisallowsAnonymous(vcKey))
	case eventgatewaycheck.Child:
		c.leaveOutAcross(vcKey, eventgatewaycheck.AnonymousNotAllowed(bcKey))
	case eventgatewaycheck.Neither:
		// Never returned by AnonymousLoser: listed for the exhaustive linter.
	}
}

// checkACL leaves out the ACL policy, or its virtual cluster, when the
// virtual cluster has aclMode passthrough (see eventgatewaycheck.ACLLoser).
func (c *configuration) checkACL(vc *configurationv1alpha1.EventGatewayVirtualCluster, p *configurationv1alpha1.EventGatewayVirtualClusterPolicy) {
	if !eventgatewaycheck.IsACLPolicy(p) || !eventgatewaycheck.IsPassthrough(vc) {
		return
	}
	vcKey, pKey := ownerOf("EventGatewayVirtualCluster", vc), ownerOf("EventGatewayVirtualClusterPolicy", p)
	sentVC, vcSent := c.sentEntity(vc).(gwadminapi.EventGatewayVirtualClusterOnPrem)
	vcChanged := !vcSent || sentVC.AclMode != gwadminapi.VirtualClusterACLModePassthrough
	sentP, pSent := c.sentEntity(p).(gwadminapi.EventGatewayClusterPolicyOnPrem)
	pChanged := !pSent || !sentACLPolicy(sentP)
	switch eventgatewaycheck.ACLLoser(vcChanged, pChanged) {
	case eventgatewaycheck.Parent:
		c.leaveOutAcross(vcKey, eventgatewaycheck.PassthroughWithACL(pKey))
	case eventgatewaycheck.Child:
		c.leaveOutAcross(pKey, eventgatewaycheck.ACLOnPassthrough(vcKey))
	case eventgatewaycheck.Neither:
		// Both sent so: keg enforces the policy.
	}
}

// leaveOutAcross records why the object of key is left out, unless another
// rule left it out already.
func (c *configuration) leaveOutAcross(key, message string) {
	if _, ok := c.conflicts[key]; !ok {
		c.conflicts[key] = message
		c.leftOutAcross[key] = true
	}
}

// sentAnonymous tells whether the virtual cluster was sent letting clients in
// anonymously.
func sentAnonymous(vc gwadminapi.EventGatewayVirtualClusterOnPrem) bool {
	return slices.ContainsFunc(vc.Authentication, func(a gwadminapi.VirtualClusterAuthenticationScheme) bool {
		kind, err := a.Discriminator()
		return err == nil && kind == string(gwadminapi.VirtualClusterAuthenticationAnonymousTypeAnonymous)
	})
}

// sentACLPolicy tells whether the policy was sent as an ACL policy.
func sentACLPolicy(p gwadminapi.EventGatewayClusterPolicyOnPrem) bool {
	kind, err := p.Discriminator()
	return err == nil && kind == string(gwadminapi.Acls)
}
