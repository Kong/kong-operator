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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
)

// TestBuildConfigurationDeletedUnreferenced checks a static key being deleted
// that can't be sent, held by FinalizerInUse, with no configuration built
// before: it stops the push while a policy references it, and no longer once
// none does, so that the push releasing it happens.
func TestBuildConfigurationDeletedUnreferenced(t *testing.T) {
	breakSecret := map[string]func(t *testing.T, cl client.Client, secret *corev1.Secret){
		"the Secret is gone": func(t *testing.T, cl client.Client, secret *corev1.Secret) {
			require.NoError(t, cl.Delete(t.Context(), secret))
		},
		"the Secret lacks the key": func(t *testing.T, cl client.Client, secret *corev1.Secret) {
			require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(secret), secret))
			secret.Data = map[string][]byte{"other": []byte("x")}
			require.NoError(t, cl.Update(t.Context(), secret))
		},
		"the value is empty": func(t *testing.T, cl client.Client, secret *corev1.Secret) {
			require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(secret), secret))
			secret.Data = map[string][]byte{"key": {}}
			require.NoError(t, cl.Update(t.Context(), secret))
		},
	}
	const keyName = "EventGatewayStaticKey key"

	for name, brk := range breakSecret {
		for _, referenced := range []bool{true, false} {
			label := name + ", no policy references the key"
			if referenced {
				label = name + ", a policy references the key"
			}
			t.Run(label, func(t *testing.T) {
				gateway, key, secret, objects := staticKeyObjects(t)
				key.Finalizers = []string{FinalizerInUse}
				cl := newFakeClient(t, append(objects, key, secret)...)

				brk(t, cl, secret)
				require.NoError(t, cl.Delete(t.Context(), key))
				if !referenced {
					for _, obj := range objects {
						if policy, ok := obj.(*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy); ok {
							require.NoError(t, cl.Delete(t.Context(), policy))
						}
					}
				}

				cfg, err := buildConfiguration(t.Context(), cl, gateway, "", nil)
				require.NoError(t, err)

				out := excludedBlocking(cfg)
				require.Contains(t, out, keyName)
				assert.Empty(t, cfg.entities.StaticKeys)
				if referenced {
					assert.True(t, out[keyName])
					assert.Error(t, cfg.blocked())
					return
				}
				assert.False(t, out[keyName])
				require.NoError(t, cfg.blocked())
				assert.Len(t, out, 1)
				require.Len(t, cfg.entities.VirtualClusters, 1)
				assert.Empty(t, cfg.entities.VirtualClusters[0].ProducePolicies)
			})
		}
	}

	t.Run("a key not being deleted still stops the push", func(t *testing.T) {
		// The Secret of the key isn't created.
		gateway, key, _, objects := staticKeyObjects(t)
		var kept []client.Object
		for _, obj := range objects {
			if _, ok := obj.(*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy); !ok {
				kept = append(kept, obj)
			}
		}
		cl := newFakeClient(t, append(kept, key)...)

		cfg, err := buildConfiguration(t.Context(), cl, gateway, "", nil)
		require.NoError(t, err)
		out := excludedBlocking(cfg)
		require.Contains(t, out, keyName)
		assert.True(t, out[keyName])
		assert.Error(t, cfg.blocked())
	})
}

// TestLeaveOutDeletedUnreferencedTransitive checks a backend cluster being
// deleted that can't be sent doesn't stop the push when only a virtual cluster
// that is itself left out, being deleted and referenced by none uses it, as
// when their namespace is deleted: neither is needed. It stops the push while
// the virtual cluster is not being deleted.
func TestLeaveOutDeletedUnreferencedTransitive(t *testing.T) {
	deleted := metav1.Now()
	build := func(vcDeleted bool) *configuration {
		backend := &configurationv1alpha1.EventGatewayBackendCluster{}
		backend.Namespace, backend.Name = ns, "backend"
		backend.DeletionTimestamp, backend.Finalizers = &deleted, []string{FinalizerInUse}
		vc := &configurationv1alpha1.EventGatewayVirtualCluster{
			Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{EventGatewayBackendClusterRef: namespacedRef("backend")},
		}
		vc.Namespace, vc.Name = ns, "vc"
		if vcDeleted {
			vc.DeletionTimestamp, vc.Finalizers = &deleted, []string{FinalizerInUse}
		}
		return &configuration{excluded: []excludedEntity{
			{obj: backend, blocks: true},
			{obj: vc},
		}}
	}

	cfg := build(true)
	cfg.leaveOutDeletedUnreferenced()
	assert.False(t, cfg.excluded[0].blocks, "nothing needed references the backend cluster")

	cfg = build(false)
	cfg.leaveOutDeletedUnreferenced()
	assert.True(t, cfg.excluded[0].blocks, "a virtual cluster not being deleted needs it")
}

// TestLeaveOutDeletedUnreferencedNotOfTheGateway checks an object that isn't
// of the gateway, left out as no KongReferenceGrant lets it reference its
// parent or as its name is taken, doesn't keep an object being deleted in
// the configuration by referencing it.
func TestLeaveOutDeletedUnreferencedNotOfTheGateway(t *testing.T) {
	deleted := metav1.Now()
	build := func(outsider excludedEntity) *configuration {
		backend := &configurationv1alpha1.EventGatewayBackendCluster{}
		backend.Namespace, backend.Name = ns, "backend"
		backend.DeletionTimestamp, backend.Finalizers = &deleted, []string{FinalizerInUse}
		ref := namespacedRef("backend")
		ref.NamespacedRef.Namespace = new(ns)
		vc := &configurationv1alpha1.EventGatewayVirtualCluster{
			Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{EventGatewayBackendClusterRef: ref},
		}
		vc.Namespace, vc.Name = "other", "outsider"
		outsider.obj = vc
		return &configuration{excluded: []excludedEntity{{obj: backend, blocks: true}, outsider}}
	}
	for name, tc := range map[string]struct {
		outsider excludedEntity
		blocks   bool
	}{
		"not of the gateway": {outsider: excludedEntity{notOfGateway: true}},
		"of the gateway":     {outsider: excludedEntity{}, blocks: true},
		"of the gateway, missing a grant to a sibling": {
			outsider: excludedEntity{reason: eventgatewayv1alpha1.OnPremEntityRefNotPermittedReason, blocks: true}, blocks: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := build(tc.outsider)
			cfg.leaveOutDeletedUnreferenced()
			assert.Equal(t, tc.blocks, cfg.excluded[0].blocks)
		})
	}
}

// TestBuildConfigurationDeletedUnreferencedUnderAParentNotOfTheGateway checks
// what is under an object that isn't of the gateway isn't of it either: a
// policy under a virtual cluster of another namespace no KongReferenceGrant
// lets reference its backend cluster can't keep a static key of the gateway
// being deleted in the configuration by naming it, while a policy under a
// policy of the gateway that can't be sent does.
func TestBuildConfigurationDeletedUnreferencedUnderAParentNotOfTheGateway(t *testing.T) {
	const keyName = "EventGatewayStaticKey key"
	created := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	virtualCluster := func(namespace, backend string) client.Object {
		vc := fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, created, `
metadata: {name: other-vc}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: `+backend+`, namespace: `+ns+`}}
  apiSpec:
    name: other-vc
    aclMode: passthrough
    authentication: [{type: anonymous}]
    dnsLabel: other-vc
`)
		vc.Namespace = namespace
		return vc
	}
	policy := func(namespace, vc, name, key, parent string) client.Object {
		p := fromYAML[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](t, created, `
metadata: {name: `+name+`}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: `+vc+`}}
  apiSpec:
    type: encrypt
    `+parent+`
    encrypt:
      name: `+name+`
      config:
        failureMode: error
        partOfRecord: [value]
        encryptionKey: {type: static, static: {key: {name: `+key+`, namespace: `+ns+`}}}
`)
		p.Namespace = namespace
		return p
	}
	for name, tc := range map[string]struct {
		objects []client.Object
		blocks  bool
	}{
		"a policy under a virtual cluster that isn't of the gateway": {
			objects: []client.Object{virtualCluster("other", "backend"), policy("other", "other-vc", "names-key", "key", "")},
		},
		"a policy under a policy under a virtual cluster that isn't of the gateway": {
			objects: []client.Object{
				virtualCluster("other", "backend"),
				policy("other", "other-vc", "parent", "another", ""),
				policy("other", "other-vc", "names-key", "key", "parentPolicyRef: {name: parent}"),
			},
		},
		"a policy under a policy of the gateway that can't be sent": {
			objects: []client.Object{
				policy(ns, "vc", "parent", "another", ""),
				policy(ns, "vc", "names-key", "key", "parentPolicyRef: {name: parent}"),
			},
			blocks: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			gateway, key, _, objects := staticKeyObjects(t)
			key.Finalizers = []string{FinalizerInUse}
			var own []client.Object
			for _, obj := range objects {
				// The policy of the gateway naming the key is deleted with it.
				if _, ok := obj.(*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy); !ok {
					own = append(own, obj)
				}
			}
			// The Secret of the key is gone.
			cl := newFakeClient(t, append(append(own, key), tc.objects...)...)
			require.NoError(t, cl.Delete(t.Context(), key))

			cfg, err := buildConfiguration(t.Context(), cl, gateway, "", nil)
			require.NoError(t, err)
			out := excludedBlocking(cfg)
			require.Contains(t, out, keyName)
			require.Contains(t, out, "EventGatewayVirtualClusterProducePolicy names-key", "the policy naming the key is left out")
			assert.Equal(t, tc.blocks, out[keyName])
		})
	}
}

// TestLeftOutNotOfTheGateway checks which objects left out are recorded as not
// of the gateway.
func TestLeftOutNotOfTheGateway(t *testing.T) {
	obj := &configurationv1alpha1.EventGatewayVirtualCluster{}
	obj.Namespace, obj.Name = "other", "vc"
	for name, tc := range map[string]struct {
		leaveOut func(c *configuration)
		want     bool
	}{
		"no grant to its parent": {leaveOut: func(c *configuration) { c.leaveOutNotPermitted(entityStatus{obj: obj}, "") }, want: true},
		"its name is taken":      {leaveOut: func(c *configuration) { c.leaveOutConflict(entityStatus{obj: obj}, "") }, want: true},
		"left out":               {leaveOut: func(c *configuration) { c.leaveOut(entityStatus{obj: obj}, "") }},
		"missing a grant to a sibling": {leaveOut: func(c *configuration) {
			c.exclude(entityStatus{obj: obj}, eventgatewayv1alpha1.OnPremEntityRefNotPermittedReason, "")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := &configuration{}
			tc.leaveOut(c)
			assert.Equal(t, tc.want, c.leftOutNotOfGateway(virtualClusterType, client.ObjectKeyFromObject(obj)))
		})
	}
}
