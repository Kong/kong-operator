package konnect

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
)

// A listener isn't sent while another listener of its gateway has one of its
// ports on an overlapping address, nor a policy forwarding by port mapping
// while another one of its listener does (see ops.checkEventGatewayListener).
// The listeners of a gateway, and the policies of a listener, are reconciled
// again when one of them changes or goes, so that the one left out is sent
// once the clash goes away, and the one left out at each sync too.

// eventGatewayListenerReconciliationWatchOptions are the generated watch
// options of EventGatewayListener, and a watch of the other listeners of its
// gateway.
func eventGatewayListenerReconciliationWatchOptions(cl client.Client) []func(*ctrl.Builder) *ctrl.Builder {
	return append(EventGatewayListenerReconciliationWatchOptions(cl),
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&configurationv1alpha1.EventGatewayListener{},
				handler.EnqueueRequestsFromMapFunc(enqueueOtherEventGatewayListeners(cl)),
				builder.WithPredicates(referrerChanged()),
			)
		},
	)
}

// eventGatewayListenerPolicyReconciliationWatchOptions are the generated
// watch options of EventGatewayListenerPolicy, and a watch of the other
// policies of its listener.
func eventGatewayListenerPolicyReconciliationWatchOptions(cl client.Client) []func(*ctrl.Builder) *ctrl.Builder {
	return append(EventGatewayListenerPolicyReconciliationWatchOptions(cl),
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&configurationv1alpha1.EventGatewayListenerPolicy{},
				handler.EnqueueRequestsFromMapFunc(enqueueOtherEventGatewayListenerPolicies(cl)),
				builder.WithPredicates(referrerChanged()),
			)
		},
	)
}

// enqueueOtherEventGatewayListeners enqueues the other listeners of the
// gateway of a listener.
func enqueueOtherEventGatewayListeners(cl client.Client) func(context.Context, client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		l, ok := obj.(*configurationv1alpha1.EventGatewayListener)
		if !ok || l.SkipKonnectReconciliation() {
			return nil
		}
		listeners, err := ops.EventGatewayListenersOfGateway(ctx, cl, l)
		if err != nil {
			ctrllog.FromContext(ctx).Error(err, "failed to list the EventGatewayListeners of the gateway of a listener",
				"EventGatewayListener", client.ObjectKeyFromObject(l))
			return nil
		}
		return othersOf(l, listeners)
	}
}

// enqueueOtherEventGatewayListenerPolicies enqueues the other policies of the
// listener of a policy.
func enqueueOtherEventGatewayListenerPolicies(cl client.Client) func(context.Context, client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		p, ok := obj.(*configurationv1alpha1.EventGatewayListenerPolicy)
		if !ok {
			return nil
		}
		policies, err := ops.EventGatewayListenerPoliciesOfListener(ctx, cl, p)
		if err != nil {
			ctrllog.FromContext(ctx).Error(err, "failed to list the EventGatewayListenerPolicies of the listener of a policy",
				"EventGatewayListenerPolicy", client.ObjectKeyFromObject(p))
			return nil
		}
		return othersOf(p, policies)
	}
}

// othersOf returns a request for each object but obj.
func othersOf[T client.Object](obj client.Object, objs []T) []reconcile.Request {
	var reqs []reconcile.Request
	for _, other := range objs {
		if other.GetUID() != obj.GetUID() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(other)})
		}
	}
	return reqs
}
