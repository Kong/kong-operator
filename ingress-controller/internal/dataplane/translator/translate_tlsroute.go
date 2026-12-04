package translator

import (
	"fmt"
	"strings"

	"github.com/kong/go-kong/kong"
	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/translator/subtranslator"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	mgrconsts "github.com/kong/kong-operator/v2/ingress-controller/internal/manager/consts"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/versions"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// -----------------------------------------------------------------------------
// Translate TLSRoute - IngressRules Translation
// -----------------------------------------------------------------------------

// ingressRulesFromTLSRoutes processes a list of TLSRoute objects and translates
// then into Kong configuration objects.
func (t *Translator) ingressRulesFromTLSRoutes() ingressRules {
	result := newIngressRules()

	tlsRouteList, err := t.storer.ListTLSRoutes()
	if err != nil {
		t.logger.Error(err, "Failed to list TLSRoutes")
		return result
	}

	var errs []error
	for _, tlsroute := range tlsRouteList {
		if err := t.ingressRulesFromTLSRoute(&result, tlsroute); err != nil {
			t.failuresCollector.PushResourceFailure(err.Error(), tlsroute)
			err = fmt.Errorf("TLSRoute %s/%s can't be routed: %w", tlsroute.Namespace, tlsroute.Name, err)
			errs = append(errs, err)
		} else {
			// at this point the object has been configured and can be
			// reported as successfully translated.
			t.registerSuccessfullyTranslatedObject(tlsroute)
		}
	}

	if t.featureFlags.ExpressionRoutes {
		applyExpressionToIngressRules(&result)
	}

	for _, err := range errs {
		t.logger.Error(err, "Could not generate route from TLSRoute")
	}

	return result
}

func (t *Translator) ingressRulesFromTLSRoute(result *ingressRules, tlsroute *gwtypes.TLSRoute) error {
	spec := tlsroute.Spec

	if len(spec.Hostnames) == 0 {
		return fmt.Errorf("no hostnames provided")
	}
	if t.kongVersion.LT(versions.KongWildcardSNICutoff) &&
		lo.ContainsBy(spec.Hostnames, func(hostname gwtypes.Hostname) bool {
			return strings.HasPrefix(string(hostname), "*.")
		}) {
		return fmt.Errorf("wildcard TLS SNIs are not supported in TLSRoute with Kong versions below %s", versions.KongWildcardSNICutoff.String())
	}

	if len(spec.Rules) == 0 {
		return subtranslator.ErrRouteValidationNoRules
	}

	terminate, passthrough, err := t.tlsRouteHostnamesByMode(tlsroute)
	if err != nil {
		return err
	}

	// Each rule may represent a different set of backend services that will be accepting
	// traffic, so we make separate routes and Kong services for every present rule.
	for ruleNumber, rule := range spec.Rules {
		routeForHostnames := func(hostnames []gwtypes.Hostname, protocol string) (kongstate.Route, error) {
			routeWithHostnames := tlsroute.DeepCopy()
			routeWithHostnames.Spec.Hostnames = hostnames
			routes, err := generateKongRoutesFromRouteRule(routeWithHostnames, nil, ruleNumber, rule)
			if err != nil {
				return kongstate.Route{}, err
			}
			routes[0].Protocols = kong.StringSlice(protocol)
			return routes[0], nil
		}

		var routes []kongstate.Route
		if len(terminate) > 0 {
			r, err := routeForHostnames(terminate, "tls")
			if err != nil {
				return err
			}
			routes = append(routes, r)
		}
		if len(passthrough) > 0 {
			r, err := routeForHostnames(passthrough, "tls_passthrough")
			if err != nil {
				return err
			}
			if len(terminate) > 0 {
				// generateRouteName always ends in the per-rule route index .0.
				r.Name = new(strings.TrimSuffix(*r.Name, ".0") + ".1")
			}
			routes = append(routes, r)
		}

		// create a service and attach the routes to it
		service, err := generateKongServiceFromBackendRefWithRuleNumber(t.logger, t.storer, result, tlsroute, ruleNumber, "tcp", rule.BackendRefs...)
		if err != nil {
			return err
		}
		service.Routes = append(service.Routes, routes...)

		// cache the service to avoid duplicates in further loop iterations
		result.ServiceNameToServices[*service.Name] = service
		result.ServiceNameToParent[*service.Name] = tlsroute
	}

	return nil
}

// tlsRouteHostnamesByMode assigns every route hostname to the TLS mode of the
// listeners it reaches: the listener named by sectionName, or every TLS
// listener of the parent whose hostname matches. A hostname reaching both
// modes follows the most specific listener, with passthrough on a tie; a
// hostname reaching none follows the mode all selected listeners share, or
// Terminate when they differ or none was found.
func (t *Translator) tlsRouteHostnamesByMode(tlsroute *gwtypes.TLSRoute) (terminate, passthrough []gwtypes.Hostname, err error) {
	lookup := store.NewParentLookup(t.storer)

	var selected []gwtypes.Listener
	for _, parentStatus := range tlsroute.Status.Parents {
		if parentStatus.ControllerName != mgrconsts.GetControllerName() {
			continue
		}
		if !lo.ContainsBy(parentStatus.Conditions, func(c metav1.Condition) bool {
			return c.Type == string(gwtypes.RouteConditionAccepted) && c.Status == metav1.ConditionTrue
		}) {
			continue
		}
		parent, ok, err := gatewayapi.ResolveRouteParent(lookup, tlsroute.Namespace, parentStatus.ParentRef, true)
		if err != nil {
			return nil, nil, err
		}
		if !ok || parent.Attachment != gatewayapi.ParentAttachmentAccepted {
			continue
		}
		for _, listener := range parent.Listeners {
			if listener.Protocol != gwtypes.TLSProtocolType {
				continue
			}
			if parentStatus.ParentRef.SectionName != nil && listener.Name != *parentStatus.ParentRef.SectionName {
				continue
			}
			selected = append(selected, listener)
		}
	}

	sharedPassthrough := len(selected) > 0
	for _, listener := range selected {
		if !tlsListenerPassthrough(listener) {
			sharedPassthrough = false
		}
	}

	for _, hostname := range tlsroute.Spec.Hostnames {
		// The most specific matching listener wins: an exact hostname, then the
		// longest wildcard. A hostname reaching no listener follows the shared mode.
		bestSpecificity := -1
		passthroughHostname := sharedPassthrough
		for _, listener := range selected {
			specificity, matches := listenerHostnameSpecificity(listener.Hostname, hostname)
			if !matches {
				continue
			}
			// A specificity tie keeps passthrough, the mode the old single
			// boolean picked.
			if specificity > bestSpecificity || (specificity == bestSpecificity && tlsListenerPassthrough(listener)) {
				bestSpecificity = specificity
				passthroughHostname = tlsListenerPassthrough(listener)
			}
		}
		if passthroughHostname {
			passthrough = append(passthrough, hostname)
		} else {
			terminate = append(terminate, hostname)
		}
	}

	return terminate, passthrough, nil
}

func tlsListenerPassthrough(listener gwtypes.Listener) bool {
	return listener.TLS != nil && listener.TLS.Mode != nil && *listener.TLS.Mode == gwtypes.TLSModePassthrough
}

// listenerHostnameSpecificity reports whether a route hostname reaches a
// listener and how specific the listener hostname is: an exact hostname beats a
// wildcard, a longer wildcard beats a shorter one, and an absent listener
// hostname is the least specific.
func listenerHostnameSpecificity(listenerHostname *gwtypes.Hostname, hostname gwtypes.Hostname) (int, bool) {
	if listenerHostname == nil {
		return 0, true
	}
	if *listenerHostname == hostname {
		return len(*listenerHostname) + 1, true
	}
	if suffix, ok := strings.CutPrefix(string(*listenerHostname), "*"); ok && strings.HasSuffix(string(hostname), suffix) {
		return len(suffix), true
	}
	return 0, false
}
