/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package onprem

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/utils/eventgatewaycheck"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/internal/utils/listenerports"
)

// The listeners of a gateway are attached to the gateway itself, and their
// policies are their children. A forwarding policy references a virtual cluster
// of the gateway, and is sent with the id of the virtual cluster.

// addListeners adds the listeners of the gateway, and converts their policies,
// which reference the TLS trust bundles and the virtual clusters among the
// targets, to add once their names are reserved. It returns the listeners, for
// their policy chains, and their policies.
func (c *configuration) addListeners(ctx context.Context, cl uidResolver, gateway *eventgatewayv1alpha1.OnPremEventGateway, targets referenceTargets) (parents, policyGroup, error) {
	var listeners configurationv1alpha1.EventGatewayListenerList
	var clashes listenerClashes
	parentsOfPolicies, err := addAttached(ctx, c, cl, gateway, &listeners, &listeners.Items, index.IndexFieldEventGatewayListenerOnOnPremEventGatewayRef,
		entityKind[*configurationv1alpha1.EventGatewayListener, gwadminapi.EventGatewayListenerOnPrem]{
			kind: "EventGatewayListener",
			request: func(_ context.Context, _ client.Client, l *configurationv1alpha1.EventGatewayListener) (any, error) {
				// keg refuses the whole configuration on a port it can't read.
				if _, err := listenerports.Parse(l.Spec.APISpec.Ports); err != nil {
					return nil, err
				}
				return l.Spec.APISpec.ToCreateEventGatewayListenerRequest()
			},
			name:    func(e gwadminapi.EventGatewayListenerOnPrem) string { return e.Name },
			prepare: clashes.prepare,
			unique:  clashes.unique,
			list:    in[*configurationv1alpha1.EventGatewayListener]("listeners", &c.entities.Listeners),
		})
	if err != nil {
		return parents{}, policyGroup{}, err
	}
	// gw-admin requires the list of policies.
	for i := range c.entities.Listeners {
		c.entities.Listeners[i].Policies = []gwadminapi.EventGatewayListenerPolicyOnPrem{}
	}

	var policies configurationv1alpha1.EventGatewayListenerPolicyList
	claimants, add, err := convertChildren(ctx, c, cl, parentsOfPolicies, &policies, &policies.Items, index.IndexFieldEventGatewayListenerPolicyOnEventGatewayListenerRef,
		func(i int) (string, *[]gwadminapi.EventGatewayListenerPolicyOnPrem) {
			return fmt.Sprintf("listeners.%d.policies", i), &c.entities.Listeners[i].Policies
		},
		nil,
		entityKind[*configurationv1alpha1.EventGatewayListenerPolicy, gwadminapi.EventGatewayListenerPolicyOnPrem]{
			kind:   "EventGatewayListenerPolicy",
			policy: true,
			unique: func(p *configurationv1alpha1.EventGatewayListenerPolicy, e gwadminapi.EventGatewayListenerPolicyOnPrem) []uniqueValue {
				return portMapping(p, e, clashes.ids[listenerKey(p)])
			},
			// The entity sent forwards on the listener it was sent under,
			// which a policy moved since doesn't reference anymore.
			uniqueSent: func(p *configurationv1alpha1.EventGatewayListenerPolicy, e gwadminapi.EventGatewayListenerPolicyOnPrem) []uniqueValue {
				return portMapping(p, e, c.sentListeners[sentID(p)])
			},
			request: func(ctx context.Context, cl client.Client, p *configurationv1alpha1.EventGatewayListenerPolicy) (any, error) {
				if err := checkPolicyReferences(ctx, cl, p); err != nil {
					return nil, err
				}
				req, err := withUIDAsKonnectID(p).ToCreateEventGatewayListenerPolicyRequest(ctx, cl)
				if err != nil {
					return nil, err
				}
				if err := eventgatewaycheck.ListenerPolicy(req.EventGatewayListenerPolicyCreate); err != nil {
					return nil, err
				}
				return req.EventGatewayListenerPolicyCreate, nil
			},
			adjust: targets.resolveReferences(listenerPolicyReferences),
		})
	if err != nil {
		return parents{}, policyGroup{}, err
	}
	var group policyGroup
	group.join(claimants, add)
	return parentsOfPolicies, group, nil
}

// listenerClashes tells where the listeners of a gateway clash: keg can't
// serve two listeners on a port on overlapping addresses, and only the first
// gets the connections.
type listenerClashes struct {
	// listeners are the listeners converted, by object.
	listeners map[types.UID]listenerports.Listener
	// ids are the ids of the entities of the listeners converted, by object.
	ids map[client.ObjectKey]uuid.UUID
}

// prepare records the listeners converted.
func (lc *listenerClashes) prepare(objs []*configurationv1alpha1.EventGatewayListener, entities []gwadminapi.EventGatewayListenerOnPrem) {
	lc.listeners = make(map[types.UID]listenerports.Listener, len(objs))
	lc.ids = make(map[client.ObjectKey]uuid.UUID, len(objs))
	for i, obj := range objs {
		if id, ok := entityIDOf(obj); ok {
			lc.ids[client.ObjectKeyFromObject(obj)] = id
		}
		if l, ok := bindingOf(entities[i]); ok {
			lc.listeners[obj.GetUID()] = l
		}
	}
}

// unique returns a value for each other listener converted the entity of
// the listener clashes with: the pair of listeners, the same for both, so
// that one of them keeps the port (see reserve). It shows where they clash.
// The entity may be the one last sent, as it ran: the pair stays the same
// when the place of the clash moves, e.g. when the listener sent takes
// another address, so it keeps the port.
func (lc *listenerClashes) unique(obj *configurationv1alpha1.EventGatewayListener, e gwadminapi.EventGatewayListenerOnPrem) []uniqueValue {
	l, ok := bindingOf(e)
	if !ok {
		return nil
	}
	var values []uniqueValue
	for uid, other := range lc.listeners {
		if uid == obj.GetUID() {
			continue
		}
		if at, ok := listenerports.Clash(l, other); ok {
			pair := []string{string(obj.GetUID()), string(uid)}
			slices.Sort(pair)
			values = append(values, uniqueValue{
				kind: "EventGatewayListener", scope: portScope, value: strings.Join(pair, " "),
				text: at,
			})
		}
	}
	// The first value lost names the clash: the same from one build to the
	// next.
	slices.SortFunc(values, func(a, b uniqueValue) int {
		return cmp.Or(strings.Compare(a.text, b.text), strings.Compare(a.value, b.value))
	})
	return values
}

// bindingOf returns what keg binds for a listener entity: its addresses and
// its ports.
func bindingOf(e gwadminapi.EventGatewayListenerOnPrem) (listenerports.Listener, bool) {
	data, err := json.Marshal(e)
	if err != nil {
		return listenerports.Listener{}, false
	}
	var spec struct {
		Addresses []string             `json:"addresses"`
		Ports     []intstr.IntOrString `json:"ports"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return listenerports.Listener{}, false
	}
	ports, err := listenerports.Parse(spec.Ports)
	if err != nil {
		return listenerports.Listener{}, false
	}
	return listenerports.Listener{Addresses: spec.Addresses, Ports: ports}, true
}

// listenerKey returns the key of the listener of the policy.
func listenerKey(p *configurationv1alpha1.EventGatewayListenerPolicy) client.ObjectKey {
	ref := p.Spec.EventGatewayListenerRef.NamespacedRef
	if ref == nil {
		return client.ObjectKey{Namespace: p.GetNamespace()}
	}
	return refKey(p, ref.Namespace, ref.Name)
}

// portScope is the scope of a port two listeners clash on (see
// listenerClashes.unique).
const portScope = "port"

// heldTogether tells whether every entity sent with the value keeps it: keg
// runs two listeners on one port, or two policies forwarding by port mapping
// on one listener, as gw-admin has them.
func heldTogether(v uniqueKey) bool {
	return v.scope == portScope || v.scope == portMappingScope
}

// portMappingScope is the scope of the port mapping of a listener (see
// uniqueKey).
const portMappingScope = "port mapping forwarding on the EventGatewayListener"

// portMapping returns, for a policy forwarding by port mapping, its listener
// as a unique value: a listener can have one such policy, and keg ignores
// another one. The value is the id of the entity of the listener, listener:
// the one of the policy, or the one its entity last sent was sent under. The
// key of the listener of the policy names it.
func portMapping(p *configurationv1alpha1.EventGatewayListenerPolicy, e gwadminapi.EventGatewayListenerPolicyOnPrem, listener uuid.UUID) []uniqueValue {
	if listener == uuid.Nil {
		return nil
	}
	value, err := jsonValue(e)
	if err != nil {
		return nil
	}
	fields, _ := value.(map[string]any)
	config, _ := fields["config"].(map[string]any)
	if fields["type"] != string(gwadminapi.ForwardToVirtualCluster) || config["type"] != string(gwadminapi.PortMapping) {
		return nil
	}
	return []uniqueValue{{
		kind: "EventGatewayListenerPolicy", scope: portMappingScope, value: listener.String(),
		text: listenerKey(p).String(),
	}}
}
