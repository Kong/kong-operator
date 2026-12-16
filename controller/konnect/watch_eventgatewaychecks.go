package konnect

import (
	"context"

	"k8s.io/apimachinery/pkg/api/meta"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// A virtual cluster letting clients in anonymously isn't sent while its
// backend cluster doesn't allow it, nor a backend cluster disallowing it while
// a virtual cluster Konnect holds does; an ACL policy isn't sent while its
// virtual cluster has aclMode passthrough, nor such a virtual cluster while an
// ACL policy of it Konnect holds (see ops.checkEventGatewayVirtualCluster).
// The generated watches reconcile a child again when its parent changes. A
// parent is reconciled again when one of its children changes or goes, found
// by the Konnect IDs their status records, so that the one not sent is sent
// once the other one is fixed.

// eventGatewayVirtualClusterReconciliationWatchOptions are the generated watch
// options of EventGatewayVirtualCluster, which watch its backend cluster, and
// a watch of the virtual cluster policies.
func eventGatewayVirtualClusterReconciliationWatchOptions(cl client.Client) []func(*ctrl.Builder) *ctrl.Builder {
	return append(EventGatewayVirtualClusterReconciliationWatchOptions(cl),
		watchReferenced(&configurationv1alpha1.EventGatewayVirtualClusterPolicy{}, cl,
			func() client.ObjectList { return &configurationv1alpha1.EventGatewayVirtualClusterList{} },
			index.IndexFieldEventGatewayVirtualClusterOnKonnectID,
			func(obj client.Object) string {
				return obj.(*configurationv1alpha1.EventGatewayVirtualClusterPolicy).GetVirtualClusterID()
			}),
	)
}

// The name of an entity is unique among the entities of its kind of its
// gateway, the DNS label of a virtual cluster among the virtual clusters of
// its gateway, and the name of a policy among every policy of its gateway,
// whatever their kind (see ops.checkUnique). When one of them changes or
// goes, the others of its gateway not Programmed for their generation are
// reconciled again, so that the one not sent is sent once the value is free.

// othersOfGateway are the watches of the kinds whose names the name of an
// object of the kind of obj is compared with, for the objects of its kind of
// their gateway (see ops.EventGatewayUniquePeers); none for another kind.
func othersOfGateway(obj client.Object, cl client.Client) []func(*ctrl.Builder) *ctrl.Builder {
	peers, list, field := ops.EventGatewayUniquePeers(obj)
	newList := func() client.ObjectList { return list.DeepCopyObject().(client.ObjectList) }
	watches := make([]func(*ctrl.Builder) *ctrl.Builder, 0, len(peers))
	for _, peer := range peers {
		watches = append(watches, ofKindOfGateway(peer, cl, newList, field))
	}
	return watches
}

// ofKindOfGateway watches the objects of the type of watched, and enqueues
// the objects newList lists by the index field (see enqueueOfGateway).
func ofKindOfGateway(watched client.Object, cl client.Client, newList func() client.ObjectList, field string) func(*ctrl.Builder) *ctrl.Builder {
	return func(b *ctrl.Builder) *ctrl.Builder {
		return b.Watches(watched,
			handler.EnqueueRequestsFromMapFunc(enqueueOfGateway(cl, newList, field)),
			builder.WithPredicates(referrerChangedOrGone()),
		)
	}
}

// enqueueOfGateway returns the requests of the objects newList lists by the
// index field, with the Konnect ID of the gateway of the object that changed
// or went, but itself, and those Programmed for their generation: Konnect
// holds them as they are.
func enqueueOfGateway(cl client.Client, newList func() client.ObjectList, field string) func(context.Context, client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		withGateway, ok := obj.(interface{ GetGatewayID() string })
		if !ok || withGateway.GetGatewayID() == "" {
			return nil
		}
		list := newList()
		if err := cl.List(ctx, list, client.MatchingFields{field: withGateway.GetGatewayID()}); err != nil {
			ctrllog.FromContext(ctx).Error(err, "failed to list the objects to check again", "field", field, "key", withGateway.GetGatewayID())
			return nil
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for _, item := range items {
			o, ok := item.(client.Object)
			if !ok || o.GetUID() == obj.GetUID() || ops.ProgrammedForGeneration(o) {
				continue
			}
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(o)})
		}
		return reqs
	}
}

// watchVirtualClustersOfBackendClusters is a watch of the virtual clusters,
// for the backend clusters.
func watchVirtualClustersOfBackendClusters(cl client.Client) func(*ctrl.Builder) *ctrl.Builder {
	return watchReferenced(&configurationv1alpha1.EventGatewayVirtualCluster{}, cl,
		func() client.ObjectList { return &configurationv1alpha1.EventGatewayBackendClusterList{} },
		index.IndexFieldEventGatewayBackendClusterOnKonnectID,
		func(obj client.Object) string {
			return obj.(*configurationv1alpha1.EventGatewayVirtualCluster).GetEventGatewayBackendClusterID()
		})
}

// watchReferenced watches the objects of the type of watched, and enqueues
// the objects that newList lists by the index field, with the key keyOf
// returns for the object that changed or went. The key of the object as it
// is now is enough: only an object Konnect holds keeps the other one from
// being sent, and the reference of a virtual cluster to its backend cluster,
// or of a policy to its virtual cluster, can't change once it is in Konnect
// (see the CEL rules of their CRDs).
func watchReferenced(
	watched client.Object, cl client.Client, newList func() client.ObjectList, field string, keyOf func(client.Object) string,
) func(*ctrl.Builder) *ctrl.Builder {
	return func(b *ctrl.Builder) *ctrl.Builder {
		return b.Watches(watched,
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
				key := keyOf(obj)
				if key == "" {
					return nil
				}
				list := newList()
				if err := cl.List(ctx, list, client.MatchingFields{field: key}); err != nil {
					ctrllog.FromContext(ctx).Error(err, "failed to list the objects to check again", "field", field, "key", key)
					return nil
				}
				items, err := meta.ExtractList(list)
				if err != nil {
					return nil
				}
				reqs := make([]reconcile.Request, 0, len(items))
				for _, item := range items {
					if o, ok := item.(client.Object); ok {
						reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(o)})
					}
				}
				return reqs
			}),
			builder.WithPredicates(referrerChangedOrGone()),
		)
	}
}

// referrerChangedOrGone is referrerChanged, and the deletion of the object:
// once it is gone, it no longer keeps the other one from being sent.
func referrerChangedOrGone() predicate.Predicate {
	return predicate.Or[client.Object](
		referrerChanged(),
		predicate.Funcs{
			CreateFunc:  func(event.CreateEvent) bool { return false },
			UpdateFunc:  func(event.UpdateEvent) bool { return false },
			DeleteFunc:  func(event.DeleteEvent) bool { return true },
			GenericFunc: func(event.GenericEvent) bool { return false },
		},
	)
}
