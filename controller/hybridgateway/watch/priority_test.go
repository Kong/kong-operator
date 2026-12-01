package watch

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func routeRequest(name string) reconcile.Request {
	return reconcile.Request{Namespace: "default", Name: name}
}

func mapTo(name string) handler.MapFunc {
	return func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{routeRequest(name)}
	}
}

func endpointSlice(resourceVersion string) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		Name:            "slice",
		Namespace:       "default",
		ResourceVersion: resourceVersion,
	}
}

func newPriorityQueue(t *testing.T) priorityqueue.PriorityQueue[reconcile.Request] {
	t.Helper()
	q := priorityqueue.New[reconcile.Request]("test")
	t.Cleanup(q.ShutDown)
	return q
}

func getWithPriority(t *testing.T, q priorityqueue.PriorityQueue[reconcile.Request]) (reconcile.Request, int) {
	t.Helper()
	item, priority, shutdown := q.GetWithPriority()
	require.False(t, shutdown)
	q.Done(item)
	return item, priority
}

func TestWatcherHandler_EndpointSlicePriority(t *testing.T) {
	ctx := t.Context()
	w := Watcher{MapFunc: mapTo("route"), Object: &discoveryv1.EndpointSlice{}}

	tests := []struct {
		name     string
		enqueue  func(handler.EventHandler, workqueue.TypedRateLimitingInterface[reconcile.Request])
		expected int
	}{
		{
			name: "create event gets EndpointSlice priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Create(ctx, event.CreateEvent{Object: endpointSlice("1")}, q)
			},
			expected: EndpointSliceEventPriority,
		},
		{
			name: "update event with new resourceVersion gets EndpointSlice priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Update(ctx, event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("2")}, q)
			},
			expected: EndpointSliceEventPriority,
		},
		{
			name: "delete event gets EndpointSlice priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Delete(ctx, event.DeleteEvent{Object: endpointSlice("1")}, q)
			},
			expected: EndpointSliceEventPriority,
		},
		{
			name: "generic event gets EndpointSlice priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Generic(ctx, event.GenericEvent{Object: endpointSlice("1")}, q)
			},
			expected: EndpointSliceEventPriority,
		},
		{
			name: "initial list create event keeps low priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Create(ctx, event.CreateEvent{Object: endpointSlice("1"), IsInInitialList: true}, q)
			},
			expected: handler.LowPriority,
		},
		{
			name: "resync update event keeps low priority",
			enqueue: func(h handler.EventHandler, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				h.Update(ctx, event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("1")}, q)
			},
			expected: handler.LowPriority,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := newPriorityQueue(t)
			tt.enqueue(w.Handler(true), q)

			item, priority := getWithPriority(t, q)
			assert.Equal(t, routeRequest("route"), item)
			assert.Equal(t, tt.expected, priority)
		})
	}
}

func TestWatcherHandler_OtherObjectsKeepDefaultPriority(t *testing.T) {
	w := Watcher{MapFunc: mapTo("route"), Object: &corev1.Service{}}
	q := newPriorityQueue(t)

	w.Handler(true).Update(t.Context(), event.UpdateEvent{
		ObjectOld: &corev1.Service{Name: "svc", Namespace: "default", ResourceVersion: "1"},
		ObjectNew: &corev1.Service{Name: "svc", Namespace: "default", ResourceVersion: "2"},
	}, q)

	_, priority := getWithPriority(t, q)
	assert.Equal(t, 0, priority)
}

func TestWatcherHandler_EndpointSliceRouteGoesBeforeBacklog(t *testing.T) {
	q := newPriorityQueue(t)
	for _, name := range []string{"backlog-1", "backlog-2", "backlog-3"} {
		q.Add(routeRequest(name))
	}

	w := Watcher{MapFunc: mapTo("endpoint-route"), Object: &discoveryv1.EndpointSlice{}}
	w.Handler(true).Update(t.Context(), event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("2")}, q)

	item, priority := getWithPriority(t, q)
	assert.Equal(t, routeRequest("endpoint-route"), item)
	assert.Equal(t, EndpointSliceEventPriority, priority)
}

func TestWatcherHandler_EndpointSliceRaisesQueuedRoute(t *testing.T) {
	q := newPriorityQueue(t)
	q.Add(routeRequest("backlog"))
	q.Add(routeRequest("route"))

	w := Watcher{MapFunc: mapTo("route"), Object: &discoveryv1.EndpointSlice{}}
	w.Handler(true).Update(t.Context(), event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("2")}, q)

	item, priority := getWithPriority(t, q)
	assert.Equal(t, routeRequest("route"), item)
	assert.Equal(t, EndpointSliceEventPriority, priority)
	assert.Equal(t, 1, q.Len())
}

func TestWatcherHandler_WithoutPriorityQueue(t *testing.T) {
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	t.Cleanup(q.ShutDown)

	w := Watcher{MapFunc: mapTo("route"), Object: &discoveryv1.EndpointSlice{}}
	w.Handler(true).Update(t.Context(), event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("2")}, q)

	require.Equal(t, 1, q.Len())
	item, shutdown := q.Get()
	require.False(t, shutdown)
	q.Done(item)
	assert.Equal(t, routeRequest("route"), item)
}

func TestWatcherHandler_EndpointSlicePriorityDisabled(t *testing.T) {
	q := newPriorityQueue(t)
	q.Add(routeRequest("backlog"))

	w := Watcher{MapFunc: mapTo("route"), Object: &discoveryv1.EndpointSlice{}}
	w.Handler(false).Update(t.Context(), event.UpdateEvent{ObjectOld: endpointSlice("1"), ObjectNew: endpointSlice("2")}, q)

	item, priority := getWithPriority(t, q)
	assert.Equal(t, routeRequest("backlog"), item)
	assert.Equal(t, 0, priority)
	item, priority = getWithPriority(t, q)
	assert.Equal(t, routeRequest("route"), item)
	assert.Equal(t, 0, priority)
}
