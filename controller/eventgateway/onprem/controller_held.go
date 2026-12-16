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
	"context"
	"iter"
	"maps"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync"
)

// What the gw-admin pods of a gateway hold of it is read once per reconcile,
// from every pod, before any pod is written (see Reconciler.readPods). What
// the pods are pushed is decided from that one reading, so that every pod is
// decided for alike, whatever the order they answer in.
//
// The revision the gateway records is the newest one pushed. A pod read that
// holds a newer one tells the status of the gateway was lost, e.g. restored
// from a backup: nothing is pushed, and the revision is set above it (see
// Reconciler.jumpRevision).
//
// An older revision than a pod holds is harmless: gw-admin refuses one older
// than the one it holds, and a keg keeps the one it runs when it is served
// an older one. So the last configuration accepted, given in place of one
// that can't be pushed, is pushed whatever the other pods hold: a pod holding
// a newer revision keeps it (see Reconciler.push), and one holding nothing,
// e.g. restarted, serves the gateway again.

// podRead is what a gw-admin pod held of a gateway when it was read.
type podRead struct {
	// err is why the pod couldn't be read.
	err error
	// found tells the pod knows the gateway.
	found bool
	// held is what it holds of the gateway.
	held gwadminapi.GatewayEntities
}

// podsRead is what the gw-admin pods of a gateway held of it when they were
// read.
type podsRead struct {
	// mu guards byPod while the pods are pushed.
	mu sync.Mutex
	// byPod holds what each pod held, by the key of the pod.
	byPod map[string]podRead
	// pending are the pods not listening yet: they hold nothing.
	pending []gwadminsync.Pod
	// unread tells a pod listening couldn't be read.
	unread bool
}

// readPods reads what each gw-admin pod of the target holds of the gateway.
func (r *Reconciler) readPods(ctx context.Context, target *gwadminsync.Target, gatewayID uuid.UUID) *podsRead {
	var mu sync.Mutex
	read := &podsRead{byPod: make(map[string]podRead, len(target.Pods))}
	pending, err := r.GWAdminSync.ForEachPod(ctx, target, target.Pods,
		func(ctx context.Context, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface) error {
			held, found, err := getEntities(ctx, gwAdmin, gatewayID)
			mu.Lock()
			defer mu.Unlock()
			read.byPod[pod.Key()] = podRead{err: err, found: found, held: held}
			return err
		})
	read.pending, read.unread = pending, err != nil
	return read
}

// of returns what the pod held, and whether it was read at all: one that
// wasn't, e.g. one found since, is read when it is pushed.
func (p *podsRead) of(pod gwadminsync.Pod) (podRead, bool) {
	if p == nil {
		return podRead{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	read, ok := p.byPod[pod.Key()]
	return read, ok
}

// off records the gateway was taken off the pod, which doesn't know it
// anymore: a later push of the reconcile, e.g. of the last configuration
// accepted to a pod refusing the current one, registers it again.
func (p *podsRead) off(pod gwadminsync.Pod) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byPod[pod.Key()] = podRead{}
}

// held returns what each pod read that knows the gateway holds of it, by the
// key of the pod, in the order of the keys. None for a nil one.
func (p *podsRead) held() iter.Seq2[string, gwadminapi.GatewayEntities] {
	return func(yield func(string, gwadminapi.GatewayEntities) bool) {
		if p == nil {
			return
		}
		for _, key := range slices.Sorted(maps.Keys(p.byPod)) {
			if read := p.byPod[key]; read.err == nil && read.found && !yield(key, read.held) {
				return
			}
		}
	}
}

// newest returns the newest revision a pod read holds, 0 when none holds any.
func (p *podsRead) newest() int64 {
	var newest int64
	for _, held := range p.held() {
		newest = max(newest, int64(held.ConfigVersion.DataVersion))
	}
	return newest
}

// newestUpTo returns what the pod read holding the newest revision of the
// gateway, at most the one given, holds, and that revision, or nil when none
// holds one.
func (p *podsRead) newestUpTo(revision int64) (*gwadminapi.GatewayEntities, int64) {
	var found *gwadminapi.GatewayEntities
	var newest int64
	for _, held := range p.held() {
		if v := int64(held.ConfigVersion.DataVersion); v > newest && v <= revision {
			found, newest = &held, v
		}
	}
	return found, newest
}

// holdingOther tells a pod read holds another revision of the gateway than
// the one given.
func (p *podsRead) holdingOther(revision int64) bool {
	for _, held := range p.held() {
		if int64(held.ConfigVersion.DataVersion) != revision {
			return true
		}
	}
	return false
}

// inUse returns the entities, among the objects of cfg, the policies of what
// the pods read hold use (see entitiesInUseBySent): what gw-admin serves, and
// so what FinalizerInUse holds, whatever the configuration of the gateway is
// since. The pods except tells, by key, are left out, e.g. those that hold the
// configuration pushed.
func (p *podsRead) inUse(cfg configuration, except func(pod string) bool) map[reportedEntity][]reportedEntity {
	inUse := map[reportedEntity][]reportedEntity{}
	for key, held := range p.held() {
		if except == nil || !except(key) {
			inUse = mergeEntitiesInUse(inUse, entitiesInUseBySent(held.Entities, cfg))
		}
	}
	return inUse
}

// sameInUse tells both hold the same entities for the same policies.
func sameInUse(a, b map[reportedEntity][]reportedEntity) bool {
	if len(a) != len(b) {
		return false
	}
	for entity, policies := range a {
		others, ok := b[entity]
		if !ok || len(others) != len(policies) || slices.ContainsFunc(policies, func(p reportedEntity) bool { return !slices.Contains(others, p) }) {
			return false
		}
	}
	return true
}
