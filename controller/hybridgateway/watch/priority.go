package watch

import (
	"context"
	"time"

	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// EndpointSliceEventPriority is the queue priority of routes enqueued by EndpointSlice events.
// It puts backend endpoint changes before other route work, so that Konnect targets follow
// pod changes without waiting for the queue to drain. It must stay below the priority of
// ordered deletion continuations in the hybrid gateway controller.
const EndpointSliceEventPriority = 100

// Handler returns the event handler for the watcher.
// When endpointSlicePriority is true, routes enqueued by EndpointSlice events
// get EndpointSliceEventPriority.
func (w Watcher) Handler(endpointSlicePriority bool) handler.EventHandler {
	h := handler.EnqueueRequestsFromMapFunc(w.MapFunc)
	if !endpointSlicePriority {
		return h
	}
	if _, ok := w.Object.(*discoveryv1.EndpointSlice); ok {
		return withDefaultPriority(h, EndpointSliceEventPriority)
	}
	return h
}

// withDefaultPriority returns a handler that enqueues requests from h with priority
// when h does not set a priority. Requests that h sets explicitly, for example the
// low priority of initial list and resync events, keep their priority.
// It has no effect when the controller does not use a priority queue.
func withDefaultPriority(h handler.EventHandler, priority int) handler.EventHandler {
	return defaultPriorityHandler{inner: h, priority: priority}
}

type defaultPriorityHandler struct {
	inner    handler.EventHandler
	priority int
}

// Create implements handler.EventHandler.
func (h defaultPriorityHandler) Create(
	ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.inner.Create(ctx, e, h.wrap(q))
}

// Update implements handler.EventHandler.
func (h defaultPriorityHandler) Update(
	ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.inner.Update(ctx, e, h.wrap(q))
}

// Delete implements handler.EventHandler.
func (h defaultPriorityHandler) Delete(
	ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.inner.Delete(ctx, e, h.wrap(q))
}

// Generic implements handler.EventHandler.
func (h defaultPriorityHandler) Generic(
	ctx context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request],
) {
	h.inner.Generic(ctx, e, h.wrap(q))
}

func (h defaultPriorityHandler) wrap(
	q workqueue.TypedRateLimitingInterface[reconcile.Request],
) workqueue.TypedRateLimitingInterface[reconcile.Request] {
	pq, ok := q.(priorityqueue.PriorityQueue[reconcile.Request])
	if !ok {
		return q
	}
	return queueWithDefaultPriority{PriorityQueue: pq, priority: h.priority}
}

// queueWithDefaultPriority adds items with priority when the caller does not set one.
// It still implements priorityqueue.PriorityQueue, so that the inner handler can set
// an explicit priority.
type queueWithDefaultPriority struct {
	priorityqueue.PriorityQueue[reconcile.Request]

	priority int
}

// Add adds item with the default priority.
func (q queueWithDefaultPriority) Add(item reconcile.Request) {
	q.AddWithOpts(priorityqueue.AddOpts{}, item)
}

// AddAfter adds item with the default priority after the given duration.
func (q queueWithDefaultPriority) AddAfter(item reconcile.Request, after time.Duration) {
	q.AddWithOpts(priorityqueue.AddOpts{After: after}, item)
}

// AddRateLimited adds item with the default priority after the rate limiter allows it.
func (q queueWithDefaultPriority) AddRateLimited(item reconcile.Request) {
	q.AddWithOpts(priorityqueue.AddOpts{RateLimited: true}, item)
}

// AddWithOpts adds items with the default priority when o does not set a priority.
func (q queueWithDefaultPriority) AddWithOpts(o priorityqueue.AddOpts, items ...reconcile.Request) {
	if o.Priority == nil {
		o.Priority = new(q.priority)
	}
	q.PriorityQueue.AddWithOpts(o, items...)
}

var _ priorityqueue.PriorityQueue[reconcile.Request] = queueWithDefaultPriority{}
