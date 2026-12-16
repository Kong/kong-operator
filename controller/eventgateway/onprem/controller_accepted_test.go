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
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync/gwadminsynctest"
	"github.com/kong/kong-operator/v2/internal/utils/gwadminref/gwadminreftest"
	mgrconfig "github.com/kong/kong-operator/v2/modules/manager/config"
)

// acceptedFixture is a gateway whose configuration gw-admin accepted once,
// with a policy that can be made impossible to send.
type acceptedFixture struct {
	*pushFixture

	s      schemaRegistryFixture
	policy *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy
}

func newAcceptedFixture(t *testing.T) acceptedFixture {
	t.Helper()
	return newAcceptedFixtureWith(t, interceptor.Funcs{})
}

// newAcceptedFixtureWith is newAcceptedFixture with a client intercepted.
// Each of prepare changes the fixture before its objects are created, and
// returns objects to create along with them.
func newAcceptedFixtureWith(t *testing.T, funcs interceptor.Funcs, prepare ...func(*pushFixture) []client.Object) acceptedFixture {
	t.Helper()
	s := newSchemaRegistryFixture(t)
	policy := s.validateWith("validate", `{name: orders}`, 3)
	f := newPushFixture(t, funcs, func(f *pushFixture) []client.Object {
		var more []client.Object
		for _, p := range prepare {
			more = append(more, p(f)...)
		}
		return slices.Concat(more, f.gwAdmin.Objects(), []client.Object{f.gateway},
			s.virtualCluster(), []client.Object{s.registry("orders", "gateway", 1), s.registry("other", "gateway", 2), policy},
			dataPlaneCertificateObjects(t))
	})
	af := acceptedFixture{pushFixture: f, s: s, policy: policy}
	af.reconcile(t)
	require.Equal(t, int64(1), read(t, f.cl, f.gateway).Status.ConfigRevision)
	return af
}

func (f acceptedFixture) reconcile(t *testing.T) {
	t.Helper()
	// A reconcile storing a configuration accepted asks for another.
	for range 3 {
		res, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.NoError(t, err)
		if res.RequeueAfter == 0 {
			return
		}
	}
}

// setRegistry makes the policy validate with the registry, missing to make it
// impossible to send.
func (f acceptedFixture) setRegistry(t *testing.T, registry string) {
	t.Helper()
	changed := f.s.validateWith("validate", `{name: `+registry+`}`, 3)
	changed.ObjectMeta = read(t, f.cl, f.policy).ObjectMeta
	changed.Generation++
	require.NoError(t, f.cl.Update(t.Context(), changed))
}

// stored returns the configuration the Secret of the gateway holds, or nil.
func (f acceptedFixture) stored(t *testing.T) *acceptedConfig {
	t.Helper()
	secret := &corev1.Secret{}
	err := f.cl.Get(t.Context(), f.r.acceptedConfigSecretKey(f.gateway.UID), secret)
	if apierrors.IsNotFound(err) {
		return nil
	}
	require.NoError(t, err)
	accepted, err := decodeAcceptedConfig(secret.Data[acceptedConfigKey])
	require.NoError(t, err)
	return accepted
}

// pushedCondition returns the ConfigurationPushed condition of the gateway.
func (f acceptedFixture) pushedCondition(t *testing.T) metav1.Condition {
	t.Helper()
	cond := apimeta.FindStatusCondition(read(t, f.cl, f.gateway).Status.Conditions, string(eventgatewayv1alpha1.OnPremEventGatewayConfigurationPushedType))
	require.NotNil(t, cond)
	return *cond
}

func TestAcceptedConfig(t *testing.T) {
	t.Run("it is stored once a pod holds it, and replaced by the next one accepted", func(t *testing.T) {
		f := newAcceptedFixture(t)
		stored := f.stored(t)
		require.NotNil(t, stored)
		assert.Equal(t, int64(1), stored.Revision)
		assert.Equal(t, read(t, f.cl, f.gateway).Status.ConfigHash, stored.Hash)
		assert.Equal(t, f.gateway.Name, stored.Gateway.Name)
		require.Len(t, stored.Entities.VirtualClusters, 1)
		require.Len(t, stored.Entities.VirtualClusters[0].ProducePolicies, 1)
		// As the pod holds it: a pod given it compares the same.
		_, pushing, err := stored.pushedAs(configuration{})
		require.NoError(t, err)
		same, err := sameEntitiesFor(withGWAdminDefaults(f.pod().gateways[f.gatewayID]), pushing.pushedKey, pushing.orderedPolicyLists())
		require.NoError(t, err)
		assert.True(t, same)

		f.setRegistry(t, "other")
		f.reconcile(t)
		require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
		assert.Equal(t, int64(2), f.stored(t).Revision)
	})

	t.Run("a configuration that can't be pushed isn't stored, and the gateway keeps the one accepted", func(t *testing.T) {
		f := newAcceptedFixture(t)
		held := f.pod().gateways[f.gatewayID]
		f.setRegistry(t, "missing")
		f.reconcile(t)
		assert.Equal(t, int64(1), f.stored(t).Revision)
		assert.Equal(t, held, f.pod().gateways[f.gatewayID])
		cond := f.pushedCondition(t)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Contains(t, cond.Message, "gw-admin pods are pushed revision 1, the last gw-admin accepted")
	})

	t.Run("the operator and the pod restarted while it can't be pushed, the pod gets the one accepted", func(t *testing.T) {
		f := newAcceptedFixture(t)
		held := f.pod().gateways[f.gatewayID]
		f.setRegistry(t, "missing")
		f.reconcile(t)

		f.restartOperator()
		f.pod().restart()
		f.reconcile(t)
		same, err := sameEntities(withGWAdminDefaults(f.pod().gateways[f.gatewayID]), mustComparisonKey(t, held))
		require.NoError(t, err)
		assert.True(t, same, "the pod holds the configuration accepted again")
		assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
		assert.Contains(t, f.pod().expected(), f.gatewayID, "and waits for the gateway")
		assert.Contains(t, f.pushedCondition(t).Message, "gw-admin pods are pushed revision 1")
	})

	t.Run("gw-admin refusing a configuration", func(t *testing.T) {
		f := newAcceptedFixture(t)
		held := f.pod().gateways[f.gatewayID]
		f.pod().refuse(2, "entities.virtual_clusters.0.produce_policies.0.config", "not valid")
		f.setRegistry(t, "other")
		f.reconcile(t)
		require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)

		assert.Equal(t, int64(1), f.stored(t).Revision, "a configuration refused isn't stored")
		assert.Equal(t, held, f.pod().gateways[f.gatewayID], "the pod keeps the one accepted")
		cond := f.pushedCondition(t)
		assert.Equal(t, metav1.ConditionFalse, cond.Status)
		assert.Contains(t, cond.Message, "gw-admin refuses the configuration, revision 2")
		assert.Contains(t, cond.Message, "the gateway keeps revision 1, the last gw-admin accepted")

		policy := read(t, f.cl, f.policy)
		programmed := apimeta.FindStatusCondition(policy.Status.Conditions, "Programmed")
		require.NotNil(t, programmed)
		assert.Equal(t, metav1.ConditionFalse, programmed.Status)
		assert.Equal(t, string(eventgatewayv1alpha1.OnPremEntityInvalidReason), programmed.Reason)
		assert.Contains(t, programmed.Message, "gw-admin refuses it")
		assert.Contains(t, programmed.Message, "not valid")

		orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
		require.NoError(t, f.cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: "orders"}, orders))
		assert.Contains(t, orders.GetFinalizers(), FinalizerInUse, "what the configuration accepted uses stays held")

		t.Run("a pod restarted gets the one accepted, whatever restarted", func(t *testing.T) {
			f.restartOperator()
			f.pod().restart()
			f.pod().refuse(2, "entities.virtual_clusters.0.produce_policies.0.config", "not valid")
			f.reconcile(t)
			same, err := sameEntities(withGWAdminDefaults(f.pod().gateways[f.gatewayID]), mustComparisonKey(t, held))
			require.NoError(t, err)
			assert.True(t, same)
			assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
			assert.Contains(t, f.pod().expected(), f.gatewayID)
			assert.NotEmpty(t, f.pod().holds(f.gatewayID), "with its data plane certificates")
		})

		t.Run("once fixed, the new configuration is pushed and stored", func(t *testing.T) {
			f.pod().refuse(0, "", "")
			f.setRegistry(t, "orders")
			f.reconcile(t)
			assert.Equal(t, metav1.ConditionTrue, f.pushedCondition(t).Status)
			assert.Equal(t, int64(3), f.stored(t).Revision)
			assert.Equal(t, 3, f.pod().versions[f.gatewayID].DataVersion)
		})
	})

	t.Run("gw-admin refusing the first configuration: nothing is stored, a pod holding nothing is kept off", func(t *testing.T) {
		s := newSchemaRegistryFixture(t)
		f := newPushFixture(t, interceptor.Funcs{}, func(f *pushFixture) []client.Object {
			return slices.Concat(f.gwAdmin.Objects(), []client.Object{f.gateway}, s.virtualCluster(), dataPlaneCertificateObjects(t))
		})
		f.pod().refuse(1, "entities.virtual_clusters.0.name", "not valid")
		af := acceptedFixture{pushFixture: f, s: s}
		af.reconcile(t)
		assert.Nil(t, af.stored(t))
		_, registered := f.pod().gateways[f.gatewayID]
		assert.False(t, registered)
		assert.Contains(t, af.pushedCondition(t).Message, "gw-admin accepted none before")
		gateway := read(t, f.cl, f.gateway)
		assert.True(t, notServable(gateway), "the pods don't wait for it")
	})

	t.Run("the operator stopped before storing a revision a pod accepted", func(t *testing.T) {
		f := newAcceptedFixture(t)
		first := f.stored(t)
		f.setRegistry(t, "other")
		f.reconcile(t)
		require.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
		// The Secret still holds revision 1.
		f.restartOperator()
		gateway := read(t, f.cl, f.gateway)
		gateway.Status.ConfigRevision, gateway.Status.ConfigHash = 1, first.Hash
		require.NoError(t, f.r.storeAccepted(t.Context(), gateway, first.config(), configuration{}))
		f.restartOperator()

		t.Run("a configuration that still builds is the one the pod holds, and is stored", func(t *testing.T) {
			f.pod().reset()
			f.reconcile(t)
			assert.Equal(t, int64(2), f.stored(t).Revision)
			assert.NotContains(t, f.pod().recorded(), callEntities, "nothing is written to the pod")
		})

		t.Run("one that can't be pushed: it is read back from the pod holding it, and stored", func(t *testing.T) {
			gateway := read(t, f.cl, f.gateway)
			gateway.Status.ConfigRevision, gateway.Status.ConfigHash = 1, first.Hash
			require.NoError(t, f.r.storeAccepted(t.Context(), gateway, first.config(), configuration{}))
			f.restartOperator()
			held := f.pod().gateways[f.gatewayID]
			f.setRegistry(t, "missing")
			f.pod().reset()
			f.reconcile(t)
			assert.Equal(t, int64(2), f.stored(t).Revision)
			assert.Equal(t, read(t, f.cl, f.gateway).Status.ConfigHash, f.stored(t).Hash)
			assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
			assert.False(t, slices.ContainsFunc(f.pod().recorded(), func(call string) bool { return strings.HasPrefix(call, callEntities) }),
				"nothing is written to the pod holding it")
			assert.Contains(t, f.pushedCondition(t).Message, "revision 2, the last gw-admin accepted")

			// What it uses is held, not what only the one stored before used.
			registry := func(name string) *configurationv1alpha1.EventGatewaySchemaRegistry {
				r := &configurationv1alpha1.EventGatewaySchemaRegistry{}
				require.NoError(t, f.cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, r))
				return r
			}
			assert.Contains(t, registry("other").GetFinalizers(), FinalizerInUse)
			assert.NotContains(t, registry("orders").GetFinalizers(), FinalizerInUse)

			// A pod restarted is given it, also once the operator restarted.
			f.restartOperator()
			f.pod().restart()
			f.reconcile(t)
			same, err := sameEntities(withGWAdminDefaults(f.pod().gateways[f.gatewayID]), mustComparisonKey(t, held))
			require.NoError(t, err)
			assert.True(t, same)
			assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
		})
	})

	t.Run("what it uses stays held while it is pushed in place of the current one", func(t *testing.T) {
		f := newAcceptedFixture(t)
		orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
		require.NoError(t, f.cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: "orders"}, orders))
		require.Contains(t, orders.GetFinalizers(), FinalizerInUse)

		// The policy no longer uses it, but can't be sent: gw-admin still
		// serves it using the registry. So it is after a restart.
		f.setRegistry(t, "missing")
		f.restartOperator()
		f.reconcile(t)
		require.NoError(t, f.cl.Get(t.Context(), client.ObjectKeyFromObject(orders), orders))
		assert.Contains(t, orders.GetFinalizers(), FinalizerInUse, "the registry stays held")

		// Deleted meanwhile, it is kept, so the policy can be fixed back.
		require.NoError(t, f.cl.Delete(t.Context(), orders))
		f.reconcile(t)
		require.NoError(t, f.cl.Get(t.Context(), client.ObjectKeyFromObject(orders), orders))
		f.setRegistry(t, "orders")
		f.reconcile(t)
		assert.True(t, apimeta.IsStatusConditionTrue(read(t, f.cl, f.gateway).Status.Conditions,
			string(eventgatewayv1alpha1.OnPremEventGatewayProgrammedType)), "the fixed configuration is pushed")

		// Once the configuration accepted no longer uses it, it goes.
		f.setRegistry(t, "other")
		f.reconcile(t)
		err := f.cl.Get(t.Context(), client.ObjectKeyFromObject(orders), orders)
		assert.True(t, apierrors.IsNotFound(err), "%v", err)
	})

	t.Run("the deletion of the gateway deletes it", func(t *testing.T) {
		f := newAcceptedFixture(t)
		require.NotNil(t, f.stored(t))
		gateway := read(t, f.cl, f.gateway)
		require.NoError(t, f.cl.Delete(t.Context(), gateway))
		f.reconcile(t)
		assert.Nil(t, f.stored(t))
	})

	t.Run("a Secret that can't be decoded holds none", func(t *testing.T) {
		f := newAcceptedFixture(t)
		secret := &corev1.Secret{}
		require.NoError(t, f.cl.Get(t.Context(), f.r.acceptedConfigSecretKey(f.gateway.UID), secret))
		secret.Data[acceptedConfigKey] = []byte("not gzip")
		require.NoError(t, f.cl.Update(t.Context(), secret))
		f.restartOperator()
		f.reconcile(t)
		assert.Equal(t, int64(1), f.stored(t).Revision, "the configuration the pod holds is stored again")
	})
}

// TestRevisionJump checks a gateway whose pods hold a newer revision than it
// records, e.g. as its status was restored from a backup, sets its revision
// above theirs and pushes its configuration then.
func TestRevisionJump(t *testing.T) {
	f := newAcceptedFixture(t)
	f.pod().mu.Lock()
	version := f.pod().versions[f.gatewayID]
	version.DataVersion = 7
	f.pod().versions[f.gatewayID] = version
	f.pod().mu.Unlock()

	recordedEvents(f.recorder)
	f.setRegistry(t, "other")
	f.reconcile(t)
	gateway := read(t, f.cl, f.gateway)
	assert.Equal(t, int64(8), gateway.Status.ConfigRevision)
	events := recordedEvents(f.recorder)
	require.Len(t, events, 1)
	assert.Contains(t, events[0], eventReasonRevisionRaised)
	assert.Contains(t, events[0], "held revision 7")
	assert.Contains(t, events[0], "the revision is now 8")
	assert.Equal(t, 8, f.pod().versions[f.gatewayID].DataVersion)
	assert.Equal(t, metav1.ConditionTrue, f.pushedCondition(t).Status)
	assert.Equal(t, int64(8), f.stored(t).Revision)
}

// TestNoPodWrittenBeforeEveryPodIsRead checks what the pods are pushed is
// decided from what every pod holds, read before any is written: a newer
// revision than the one recorded raises it before any pod is written,
// whichever answers first, and a pod holding a newer revision than the
// configuration accepted keeps it.
func TestNoPodWrittenBeforeEveryPodIsRead(t *testing.T) {
	// newerOnOther makes the second pod hold revision 7 of what the first
	// holds, and the first hold nothing, as one restarted.
	newerOnOther := func(t *testing.T, f acceptedFixture) *fakeGWAdminClient {
		t.Helper()
		other := f.pods.get(testTerminatingPodAddress)
		version := f.pod().versions[f.gatewayID]
		version.DataVersion = 7
		other.gateways[f.gatewayID], other.versions[f.gatewayID] = f.pod().gateways[f.gatewayID], version
		f.serveSecondPod(t)
		f.pod().restart()
		f.pod().reset()
		other.reset()
		return other
	}
	writesOfEntities := func(pod *fakeGWAdminClient) []string {
		return slices.DeleteFunc(pod.recorded(), func(call string) bool { return !strings.HasPrefix(call, callEntities) })
	}
	writes := func(pod *fakeGWAdminClient) []string {
		return slices.DeleteFunc(pod.recorded(), func(call string) bool { return strings.HasPrefix(call, callGetEntities) })
	}

	t.Run("a configuration that can be pushed: the revision is raised first", func(t *testing.T) {
		f := newAcceptedFixture(t)
		other := newerOnOther(t, f)
		res, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.NoError(t, err)
		assert.NotZero(t, res.RequeueAfter)
		assert.Equal(t, int64(8), read(t, f.cl, f.gateway).Status.ConfigRevision)
		assert.Empty(t, writes(f.pod()), "the pod holding nothing isn't written revision 1")
		assert.Empty(t, writes(other))

		f.reconcile(t)
		assert.Equal(t, 8, f.pod().versions[f.gatewayID].DataVersion)
		assert.Equal(t, 8, other.versions[f.gatewayID].DataVersion)
	})

	t.Run("a configuration that can't be pushed: the pod holding nothing is given the one accepted", func(t *testing.T) {
		f := newAcceptedFixture(t)
		other := newerOnOther(t, f)
		f.setRegistry(t, "missing")
		f.reconcile(t)
		assert.Equal(t, int64(1), read(t, f.cl, f.gateway).Status.ConfigRevision, "the revision isn't raised while nothing can be pushed")
		assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion, "it serves the gateway again")
		assert.Equal(t, 7, other.versions[f.gatewayID].DataVersion, "the pod holding a newer revision keeps it")
		assert.Empty(t, writesOfEntities(other))
	})

	t.Run("each pod is read once per reconcile", func(t *testing.T) {
		f := newAcceptedFixture(t)
		f.restartOperator()
		f.setRegistry(t, "missing")
		f.pod().reset()
		_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.NoError(t, err)
		reads := slices.DeleteFunc(f.pod().recorded(), func(call string) bool { return !strings.HasPrefix(call, callGetEntities) })
		assert.Len(t, reads, 1)
	})
}

// TestAcceptedConfigSecretWrittenAgain checks the Secret of the configuration
// accepted, deleted or changed by someone else, is written again by the next
// reconcile, with nothing else changing: it is there once the operator
// restarts.
func TestAcceptedConfigSecretWrittenAgain(t *testing.T) {
	f := newAcceptedFixture(t)
	key := f.r.acceptedConfigSecretKey(f.gateway.UID)
	want := f.stored(t)
	for name, tamper := range map[string]func(*testing.T, *corev1.Secret){
		"deleted": func(t *testing.T, secret *corev1.Secret) {
			require.NoError(t, f.cl.Delete(t.Context(), secret))
		},
		"its content changed": func(t *testing.T, secret *corev1.Secret) {
			secret.Data[acceptedConfigKey] = []byte("not a configuration")
			require.NoError(t, f.cl.Update(t.Context(), secret))
		},
		"its label removed": func(t *testing.T, secret *corev1.Secret) {
			delete(secret.Labels, acceptedConfigLabel)
			require.NoError(t, f.cl.Update(t.Context(), secret))
		},
	} {
		t.Run(name, func(t *testing.T) {
			secret := &corev1.Secret{}
			require.NoError(t, f.cl.Get(t.Context(), key, secret))
			tamper(t, secret)
			f.pod().reset()
			f.reconcile(t)
			require.NoError(t, f.cl.Get(t.Context(), key, secret))
			assert.Equal(t, "true", secret.Labels[acceptedConfigLabel])
			got := f.stored(t)
			require.NotNil(t, got)
			assert.Equal(t, want.Revision, got.Revision)
			assert.Equal(t, want.Hash, got.Hash)
			assert.False(t, slices.ContainsFunc(f.pod().recorded(), func(call string) bool { return strings.HasPrefix(call, callEntities) }),
				"nothing is pushed for it")
		})
	}

	t.Run("its Secret maps to it", func(t *testing.T) {
		secret := &corev1.Secret{}
		secret.Namespace, secret.Name = key.Namespace, key.Name
		assert.Equal(t, []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(f.gateway)}},
			mapAcceptedConfigToGateway(f.cl)(t.Context(), secret))
		assert.True(t, f.r.isAcceptedConfigSecret().Delete(event.DeleteEvent{Object: secret}))
		secret.Name = "another"
		assert.Empty(t, mapAcceptedConfigToGateway(f.cl)(t.Context(), secret))
		assert.False(t, f.r.isAcceptedConfigSecret().Delete(event.DeleteEvent{Object: secret}))
	})
}

// TestCollectAcceptedConfig checks the Secret of a configuration accepted is
// deleted once its gateway doesn't exist, e.g. deleted with its finalizer
// removed while the operator didn't run, or stored by a reconcile that was
// still running, and only then.
func TestCollectAcceptedConfig(t *testing.T) {
	f := newAcceptedFixture(t)
	key := f.r.acceptedConfigSecretKey(f.gateway.UID)
	collect := func(t *testing.T, key client.ObjectKey) {
		t.Helper()
		res, err := f.r.collectAcceptedConfig(t.Context(), reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		assert.Zero(t, res)
	}
	exists := func(key client.ObjectKey) bool {
		return f.cl.Get(t.Context(), key, &corev1.Secret{}) == nil
	}

	collect(t, key)
	require.True(t, exists(key), "its gateway exists")

	// A Secret that isn't one of a configuration accepted is left alone.
	other := &corev1.Secret{}
	other.Namespace, other.Name = key.Namespace, "someone-elses"
	other.Labels = map[string]string{acceptedConfigLabel: "true"}
	require.NoError(t, f.cl.Create(t.Context(), other))
	collect(t, client.ObjectKeyFromObject(other))
	assert.True(t, exists(client.ObjectKeyFromObject(other)))

	// So is one named as one of a configuration accepted, of no gateway UID.
	other = &corev1.Secret{}
	other.Namespace, other.Name = key.Namespace, acceptedConfigSecretPrefix+"not-a-uid"
	require.NoError(t, f.cl.Create(t.Context(), other))
	collect(t, client.ObjectKeyFromObject(other))
	assert.True(t, exists(client.ObjectKeyFromObject(other)))

	// One of a gateway that doesn't exist is deleted, also once its labels
	// were removed.
	unlabelled := &corev1.Secret{}
	unlabelled.Namespace, unlabelled.Name = key.Namespace, acceptedConfigSecretPrefix+"22222222-2222-4222-8222-222222222222"
	require.NoError(t, f.cl.Create(t.Context(), unlabelled))
	collect(t, client.ObjectKeyFromObject(unlabelled))
	assert.False(t, exists(client.ObjectKeyFromObject(unlabelled)))

	// The one of another gateway of the same name, e.g. deleted and created
	// again, is deleted.
	stale := &corev1.Secret{}
	stale.Namespace, stale.Name = key.Namespace, acceptedConfigSecretPrefix+"11111111-1111-4111-8111-111111111111"
	stale.Labels = map[string]string{acceptedConfigLabel: "true"}
	stale.Annotations = map[string]string{acceptedConfigGatewayAnnotation: client.ObjectKeyFromObject(f.gateway).String()}
	require.NoError(t, f.cl.Create(t.Context(), stale))
	collect(t, client.ObjectKeyFromObject(stale))
	assert.False(t, exists(client.ObjectKeyFromObject(stale)))
	assert.True(t, exists(key))

	// The gateway is gone without its cleanup.
	gateway := read(t, f.cl, f.gateway)
	gateway.Finalizers = nil
	require.NoError(t, f.cl.Update(t.Context(), gateway))
	require.NoError(t, f.cl.Delete(t.Context(), gateway))
	collect(t, key)
	assert.False(t, exists(key))
	collect(t, key)
}

// TestAcceptedConfigSecretLabels checks the Secret of the configuration
// accepted is told from the others, names its gateway, and carries the label
// the Secrets the operator caches are selected by, when there is one.
func TestAcceptedConfigSecretLabels(t *testing.T) {
	secretOf := func(t *testing.T, f acceptedFixture) *corev1.Secret {
		t.Helper()
		secret := &corev1.Secret{}
		require.NoError(t, f.cl.Get(t.Context(), f.r.acceptedConfigSecretKey(f.gateway.UID), secret))
		return secret
	}
	f := newAcceptedFixture(t)
	secret := secretOf(t, f)
	assert.Equal(t, map[string]string{acceptedConfigLabel: "true"}, secret.Labels, "no selector: no label for it")
	assert.Equal(t, client.ObjectKeyFromObject(f.gateway).String(), secret.Annotations[acceptedConfigGatewayAnnotation])

	const selector = "konghq.com/secret"
	f.r.GWAdminSync.SecretLabelSelector = selector
	f.setRegistry(t, "other")
	f.reconcile(t)
	secret = secretOf(t, f)
	assert.Equal(t, "true", secret.Labels[acceptedConfigLabel])
	assert.Equal(t, mgrconfig.LabelValueForSelectorInternal, secret.Labels[selector], "the next one stored is labelled")
}

func TestAcceptedConfigPushedAsComparesItsPolicyOrders(t *testing.T) {
	// The configuration accepted orders the cluster and produce policies of its
	// virtual cluster by chains, not by id.
	var entities gwadminapi.GatewayEntitySet
	require.NoError(t, json.Unmarshal([]byte(`{
		"virtual_clusters": [
			{"id":"00000000-0000-4000-8000-000000000001", "destination":{"id":"00000000-0000-4000-8000-000000000099"},
			 "cluster_policies":[
				{"id":"00000000-0000-4000-8000-000000000012","type":"acls"},
				{"id":"00000000-0000-4000-8000-000000000011","type":"acls"}],
			 "produce_policies":[
				{"id":"00000000-0000-4000-8000-000000000031","type":"modify_headers"},
				{"id":"00000000-0000-4000-8000-000000000032","type":"modify_headers"}]}
		]
	}`), &entities))
	ordered := []uuid.UUID{entities.VirtualClusters[0].Id}
	last := &acceptedConfig{
		Revision:               3,
		Entities:               entities,
		OrderedPolicies:        ordered,
		OrderedProducePolicies: ordered,
	}

	for name, current := range map[string]configuration{
		"the current configuration orders them too": {
			namespace: ns, orderedPolicies: ordered, orderedProducePolicies: ordered,
		},
		"the current configuration no longer orders them": {namespace: ns},
	} {
		t.Run(name, func(t *testing.T) {
			_, pushing, err := last.pushedAs(current)
			require.NoError(t, err)

			held := withGWAdminDefaults(entities)
			same, err := sameEntitiesFor(held, pushing.pushedKey, pushing.orderedPolicyLists())
			require.NoError(t, err)
			assert.True(t, same, "a pod holding the last entities isn't pushed them again")

			reordered := withGWAdminDefaults(entities)
			reordered.VirtualClusters[0].ClusterPolicies = slices.Clone(reordered.VirtualClusters[0].ClusterPolicies)
			slices.Reverse(reordered.VirtualClusters[0].ClusterPolicies)
			same, err = sameEntitiesFor(reordered, pushing.pushedKey, pushing.orderedPolicyLists())
			require.NoError(t, err)
			assert.False(t, same, "a pod holding cluster policies in another order is")

			reordered = withGWAdminDefaults(entities)
			reordered.VirtualClusters[0].ProducePolicies = slices.Clone(reordered.VirtualClusters[0].ProducePolicies)
			slices.Reverse(reordered.VirtualClusters[0].ProducePolicies)
			same, err = sameEntitiesFor(reordered, pushing.pushedKey, pushing.orderedPolicyLists())
			require.NoError(t, err)
			assert.False(t, same, "a pod holding produce policies in another order is")
		})
	}
}

func TestEntitiesInUseBySent(t *testing.T) {
	obj := func(o entityObject, name string) entityObject {
		o.SetNamespace(ns)
		o.SetName(name)
		o.SetUID(types.UID(uuid.NewString()))
		return o
	}
	backend := obj(&configurationv1alpha1.EventGatewayBackendCluster{}, "backend")
	vc := obj(&configurationv1alpha1.EventGatewayVirtualCluster{}, "vc")
	unused := obj(&configurationv1alpha1.EventGatewayVirtualCluster{}, "unused")
	registry := obj(&configurationv1alpha1.EventGatewaySchemaRegistry{}, "registry")
	forward := obj(&configurationv1alpha1.EventGatewayListenerPolicy{}, "forward")
	cfg := configuration{namespace: ns}
	for _, o := range []entityObject{backend, vc, unused, registry, forward} {
		cfg.included = append(cfg.included, entityStatus{obj: o})
	}
	goneID := uuid.NewString()

	var sent gwadminapi.GatewayEntitySet
	require.NoError(t, json.Unmarshal([]byte(`{
		"virtual_clusters": [
			{"id": "`+string(vc.GetUID())+`", "name": "vc", "destination": {"id": "`+string(backend.GetUID())+`"},
			 "produce_policies": [{"id": "`+goneID+`", "name": "validate", "type": "schema_validation",
			   "config": {"type": "confluent_schema_registry", "schema_registry": {"id": "`+string(registry.GetUID())+`"}}}]},
			{"id": "`+string(unused.GetUID())+`", "name": "unused", "destination": {"id": "`+string(backend.GetUID())+`"}}
		],
		"listeners": [{"id": "`+uuid.NewString()+`", "name": "l", "policies": [
			{"id": "`+string(forward.GetUID())+`", "name": "forward", "type": "forward_to_virtual_cluster",
			 "config": {"type": "port_mapping", "destination": {"id": "`+string(vc.GetUID())+`"}}}]}]
	}`), &sent))

	forwardPolicy := reportedEntity{typ: listenerPolicyType, key: client.ObjectKeyFromObject(forward)}
	gonePolicy := reportedEntity{typ: producePolicyType, key: client.ObjectKey{Name: "validate"}}
	assert.Equal(t, map[reportedEntity][]reportedEntity{
		{typ: virtualClusterType, key: client.ObjectKeyFromObject(vc)}:       {forwardPolicy},
		{typ: backendClusterType, key: client.ObjectKeyFromObject(backend)}:  {forwardPolicy},
		{typ: schemaRegistryType, key: client.ObjectKeyFromObject(registry)}: {gonePolicy},
	}, entitiesInUseBySent(sent, cfg), "a policy whose object is gone is named after its entity; an unused virtual cluster holds nothing")
}

// mustComparisonKey returns the key the entities are compared with.
func mustComparisonKey(t *testing.T, entities gwadminapi.GatewayEntitySet) []byte {
	t.Helper()
	key, err := comparisonKey(withGWAdminDefaults(entities))
	require.NoError(t, err)
	return key
}

// TestAcceptedConfigTooLarge checks a configuration too large for a Secret is
// pushed all the same and tells so in a Warning event, once. It is the last
// one accepted until the operator stops: the one stored before is deleted,
// not to be given to a pod in its place, and what only that one used is
// released.
func TestAcceptedConfigTooLarge(t *testing.T) {
	f := newAcceptedFixture(t)
	recordedEvents(f.recorder)
	limit := maxAcceptedConfigSize
	maxAcceptedConfigSize = 16
	t.Cleanup(func() { maxAcceptedConfigSize = limit })

	f.setRegistry(t, "other")
	res, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.NoError(t, err, "it isn't tried again")
	assert.Zero(t, res.RequeueAfter)
	assert.Equal(t, metav1.ConditionTrue, f.pushedCondition(t).Status, "it is pushed")
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
	assert.Nil(t, f.stored(t), "the one stored before is deleted")
	events := recordedEvents(f.recorder)
	require.Len(t, events, 1)
	assert.Contains(t, events[0], "Warning "+eventReasonStoreFailed)
	assert.Contains(t, events[0], "too large to be stored")

	orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
	require.NoError(t, f.cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: "orders"}, orders))
	assert.NotContains(t, orders.GetFinalizers(), FinalizerInUse, "what only the one stored before used is released")

	for range 3 {
		_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.NoError(t, err)
	}
	assert.Empty(t, recordedEvents(f.recorder), "the event isn't repeated")

	// It is what a restarted pod gets while a later one can't be pushed.
	held := f.pod().gateways[f.gatewayID]
	f.setRegistry(t, "missing")
	f.pod().restart()
	f.reconcile(t)
	same, err := sameEntities(withGWAdminDefaults(f.pod().gateways[f.gatewayID]), mustComparisonKey(t, held))
	require.NoError(t, err)
	assert.True(t, same)
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
}

// TestAcceptedConfigNotHeldOnceNotServed checks what only the configuration
// accepted uses is released once the gateway may not use its GWAdmin, and no
// gw-admin pod serves it anymore: nothing runs that configuration then.
func TestAcceptedConfigNotHeldOnceNotServed(t *testing.T) {
	grant := gwadminreftest.Grant("admins", "gateways", ns, "")
	f := newAcceptedFixtureWith(t, interceptor.Funcs{}, func(f *pushFixture) []client.Object {
		// The fixture creates the objects moved.
		inAnotherNamespace(f)
		return []client.Object{grant}
	})
	f.setRegistry(t, "missing")
	f.reconcile(t)
	orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
	key := client.ObjectKey{Namespace: ns, Name: "orders"}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	require.Contains(t, orders.GetFinalizers(), FinalizerInUse, "held while gw-admin serves the configuration accepted")

	require.NoError(t, f.cl.Delete(t.Context(), grant))
	f.reconcile(t)
	require.Contains(t, f.pod().recorded(), callDeleteGateway, "gw-admin stopped serving the gateway")
	require.Empty(t, f.pod().gateways, "gw-admin stopped serving the gateway")
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.NotContains(t, orders.GetFinalizers(), FinalizerInUse)
	assert.NotNil(t, f.stored(t), "the configuration accepted is kept for when the gateway may use its GWAdmin again")
}

// TestRefusalNamingAnEntityID checks the object of an entity gw-admin names
// by its id, not by a field, tells gw-admin refuses it.
func TestRefusalNamingAnEntityID(t *testing.T) {
	f := newAcceptedFixture(t)
	f.pod().refuse(2, "entities", "policy "+string(f.policy.GetUID())+": invalid expression")
	f.setRegistry(t, "other")
	f.reconcile(t)

	policy := read(t, f.cl, f.policy)
	programmed := apimeta.FindStatusCondition(policy.Status.Conditions, "Programmed")
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(eventgatewayv1alpha1.OnPremEntityInvalidReason), programmed.Reason)
	assert.Contains(t, programmed.Message, "gw-admin refuses it")
	assert.Contains(t, programmed.Message, "invalid expression")
}

// TestRefusedOnceTheRevisionHeldIsRecovered checks a revision the operator
// stopped before storing is read back from the pod holding it before the next
// one is recorded: a pod holding nothing, refusing that next one, is given it,
// not the older one stored.
func TestRefusedOnceTheRevisionHeldIsRecovered(t *testing.T) {
	f := newAcceptedFixture(t)
	first := f.stored(t)
	f.setRegistry(t, "other")
	f.reconcile(t)
	require.Equal(t, int64(2), f.stored(t).Revision)
	// Revision 2 was accepted, but revision 1 is the one stored.
	gateway := read(t, f.cl, f.gateway)
	gateway.Status.ConfigRevision, gateway.Status.ConfigHash = 1, first.Hash
	require.NoError(t, f.r.storeAccepted(t.Context(), gateway, first.config(), configuration{}))
	f.restartOperator()

	other := f.pods.get(testTerminatingPodAddress)
	other.gateways[f.gatewayID], other.versions[f.gatewayID] = f.pod().gateways[f.gatewayID], f.pod().versions[f.gatewayID]
	f.serveSecondPod(t)
	f.pod().restart()
	f.pod().refuse(3, "entities", "not valid")
	other.refuse(3, "entities", "not valid")
	f.setRegistry(t, "orders")
	f.reconcile(t)
	require.Equal(t, int64(3), read(t, f.cl, f.gateway).Status.ConfigRevision)

	assert.Equal(t, int64(2), f.stored(t).Revision)
	assert.Equal(t, 2, other.versions[f.gatewayID].DataVersion, "the pod holding revision 2 keeps it")
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion, "the pod holding nothing is given revision 2")
}

// TestAcceptedNotRecoveredWhileThePodHoldingItCantBeRead checks a revision the
// operator stopped before storing isn't taken as lost while the pod holding
// it can't be read: it is read back once it can.
func TestAcceptedNotRecoveredWhileThePodHoldingItCantBeRead(t *testing.T) {
	f := newAcceptedFixture(t)
	first := f.stored(t)
	f.setRegistry(t, "other")
	f.reconcile(t)
	gateway := read(t, f.cl, f.gateway)
	gateway.Status.ConfigRevision, gateway.Status.ConfigHash = 1, first.Hash
	require.NoError(t, f.r.storeAccepted(t.Context(), gateway, first.config(), configuration{}))
	f.restartOperator()

	f.setRegistry(t, "missing")
	f.pod().respond = func(call string) (*reply, error) {
		if strings.HasPrefix(call, callGetEntities) {
			return nil, context.DeadlineExceeded
		}
		return nil, nil
	}
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, int64(1), f.stored(t).Revision)
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion, "the pod isn't pushed an older revision")

	f.pod().respond = nil
	f.r.backoff.Forget(f.gateway.UID)
	f.reconcile(t)
	assert.Equal(t, int64(2), f.stored(t).Revision)
}

// TestAcceptedTooLargeRecoveredAfterRestart checks a configuration too large
// to be stored, which the operator only remembered, is read back from a pod
// holding it once the operator restarted.
func TestAcceptedTooLargeRecoveredAfterRestart(t *testing.T) {
	f := newAcceptedFixture(t)
	limit := maxAcceptedConfigSize
	maxAcceptedConfigSize = 16
	t.Cleanup(func() { maxAcceptedConfigSize = limit })
	f.setRegistry(t, "other")
	f.reconcile(t)
	require.Nil(t, f.stored(t))
	held := f.pod().gateways[f.gatewayID]

	f.restartOperator()
	f.setRegistry(t, "missing")
	f.reconcile(t)
	assert.Contains(t, f.pushedCondition(t).Message, "revision 2, the last gw-admin accepted")
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	same, err := sameEntities(withGWAdminDefaults(other.gateways[f.gatewayID]), mustComparisonKey(t, held))
	require.NoError(t, err)
	assert.True(t, same, "a pod holding nothing is given it")
	assert.Equal(t, 2, other.versions[f.gatewayID].DataVersion)
}

// TestAcceptedRecoveredWithNothingStored checks a gateway pushed by an
// operator that stored no configuration, e.g. a version before it did, and
// whose configuration can't be pushed anymore, is read back from the pod
// holding the revision it records, and stored: a pod holding nothing is given
// it.
func TestAcceptedRecoveredWithNothingStored(t *testing.T) {
	f := newAcceptedFixture(t)
	held := f.pod().gateways[f.gatewayID]
	secrets := &corev1.SecretList{}
	require.NoError(t, f.cl.List(t.Context(), secrets, client.MatchingLabels{acceptedConfigLabel: "true"}))
	require.Len(t, secrets.Items, 1)
	require.NoError(t, f.cl.Delete(t.Context(), &secrets.Items[0]))
	f.restartOperator()
	require.Nil(t, f.stored(t))

	f.setRegistry(t, "missing")
	f.reconcile(t)
	if stored := f.stored(t); assert.NotNil(t, stored) {
		assert.Equal(t, int64(1), stored.Revision)
	}
	assert.Contains(t, f.pushedCondition(t).Message, "revision 1, the last gw-admin accepted")
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	same, err := sameEntities(withGWAdminDefaults(other.gateways[f.gatewayID]), mustComparisonKey(t, held))
	require.NoError(t, err)
	assert.True(t, same, "a pod holding nothing is given it")
}

// TestRefusedWithNothingStoredRecoversWhatThePodsHold checks a gateway with
// no configuration stored, whose revision gw-admin refuses, keeps the one its
// pods hold: it is read back from one of them and stored, and a pod holding
// nothing is given it.
func TestRefusedWithNothingStoredRecoversWhatThePodsHold(t *testing.T) {
	f := newAcceptedFixture(t)
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	f.pod().refuse(2, "entities", "not valid")
	other.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
	require.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)

	secrets := &corev1.SecretList{}
	require.NoError(t, f.cl.List(t.Context(), secrets, client.MatchingLabels{acceptedConfigLabel: "true"}))
	require.Len(t, secrets.Items, 1)
	require.NoError(t, f.cl.Delete(t.Context(), &secrets.Items[0]))
	f.restartOperator()
	require.Nil(t, f.stored(t))

	other.restart()
	other.refuse(2, "entities", "not valid")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	if stored := f.stored(t); assert.NotNil(t, stored) {
		assert.Equal(t, int64(1), stored.Revision)
	}
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion, "a pod holding nothing is given what its peer holds")
	assert.Contains(t, f.pushedCondition(t).Message, "the gateway keeps revision 1, the last gw-admin accepted")
}

// TestRecoveredNotStoredIsRetried checks a configuration read back from a
// gw-admin pod that can't be stored is still given to a pod holding nothing,
// and fails the reconcile, which is then retried and stores it.
func TestRecoveredNotStoredIsRetried(t *testing.T) {
	var failing atomic.Bool
	f := newAcceptedFixtureWith(t, interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Create(ctx, obj, opts...)
		},
	})
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	f.pod().refuse(2, "entities", "not valid")
	other.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)

	secrets := &corev1.SecretList{}
	require.NoError(t, f.cl.List(t.Context(), secrets, client.MatchingLabels{acceptedConfigLabel: "true"}))
	require.Len(t, secrets.Items, 1)
	require.NoError(t, f.cl.Delete(t.Context(), &secrets.Items[0]))
	f.restartOperator()

	failing.Store(true)
	other.restart()
	other.refuse(2, "entities", "not valid")
	_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.ErrorContains(t, err, "the Secret can't be written")
	require.Nil(t, f.stored(t))
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion, "a pod holding nothing is given what its peer holds")

	failing.Store(false)
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	if stored := f.stored(t); assert.NotNil(t, stored) {
		assert.Equal(t, int64(1), stored.Revision)
	}
}

// TestStoredSecretNotWrittenAgainDoesNotStopThePush checks a Secret deleted
// that can't be written again doesn't stop the gateway from being pushed: the
// error is returned once it was.
func TestStoredSecretNotWrittenAgainDoesNotStopThePush(t *testing.T) {
	var failing atomic.Bool
	f := newAcceptedFixtureWith(t, interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Create(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Patch(ctx, obj, patch, opts...)
		},
	})
	secrets := &corev1.SecretList{}
	require.NoError(t, f.cl.List(t.Context(), secrets, client.MatchingLabels{acceptedConfigLabel: "true"}))
	require.Len(t, secrets.Items, 1)
	require.NoError(t, f.cl.Delete(t.Context(), &secrets.Items[0]))

	failing.Store(true)
	f.pod().restart()
	_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.ErrorContains(t, err, "the Secret can't be written")
	assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion, "the pod restarted is given the gateway")

	failing.Store(false)
	f.reconcile(t)
	if stored := f.stored(t); assert.NotNil(t, stored) {
		assert.Equal(t, int64(1), stored.Revision)
	}
}

// TestRefusedByOnePodAcceptedByAnother checks a revision one gw-admin pod
// accepts and another refuses isn't stored: the pod refusing it keeps, or is
// given, the last one no pod refused, and so are the pods left once the one
// that accepted it is gone.
func TestRefusedByOnePodAcceptedByAnother(t *testing.T) {
	f := newAcceptedFixture(t)
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	require.Equal(t, 1, other.versions[f.gatewayID].DataVersion)

	other.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion, "the pod refusing keeps what it holds")
	assert.Equal(t, int64(1), f.stored(t).Revision, "a revision a pod refuses isn't stored")

	// One holding nothing is given the last revision no pod refused, and
	// tells the gateway can be given whole.
	other.restart()
	other.refuse(2, "entities", "not valid")
	servable := string(eventgatewayv1alpha1.OnPremEventGatewayServableType)
	notTold := read(t, f.cl, f.gateway)
	apimeta.RemoveStatusCondition(&notTold.Status.Conditions, servable)
	require.NoError(t, f.cl.Status().Update(t.Context(), notTold))
	f.r.backoff.Forget(f.gateway.UID)
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion, "given the last revision no pod refused")
	assert.True(t, apimeta.IsStatusConditionTrue(read(t, f.cl, f.gateway).Status.Conditions, servable))

	// The pod that accepted the revision is replaced by one refusing it: it
	// is given the last revision no pod refused too, also once the operator
	// restarted.
	f.restartOperator()
	f.pod().restart()
	f.pod().refuse(2, "entities", "not valid")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.Equal(t, int64(1), f.stored(t).Revision)
	assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion, "the gateway stays on the last revision no pod refused")
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion)
	assert.True(t, apimeta.IsStatusConditionTrue(read(t, f.cl, f.gateway).Status.Conditions, servable))
}

// TestRefusedRevisionNotRecovered checks a revision a gw-admin pod holds
// isn't read back as the last one accepted while another pod holds another
// one: that pod may have refused it.
func TestRefusedRevisionNotRecovered(t *testing.T) {
	f := newAcceptedFixture(t)
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	other.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
	require.Equal(t, 1, other.versions[f.gatewayID].DataVersion)

	f.restartOperator()
	f.setRegistry(t, "missing")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.Equal(t, int64(1), f.stored(t).Revision)
}

// TestRefusedByOnePodWhileAnotherAccepted checks what the gateway tells and
// holds while a gw-admin pod refuses a revision another one accepted: the
// refusal is told, on the gateway and on the object gw-admin names, and what
// the pod refusing still serves stays held, also once the operator restarted,
// until the pod holds the revision too.
func TestRefusedByOnePodWhileAnotherAccepted(t *testing.T) {
	f := newAcceptedFixture(t)
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	require.Equal(t, 1, other.versions[f.gatewayID].DataVersion)
	held := func(name string) bool {
		registry := &configurationv1alpha1.EventGatewaySchemaRegistry{}
		require.NoError(t, f.cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, registry))
		return slices.Contains(registry.GetFinalizers(), FinalizerInUse)
	}
	programmed := func() *metav1.Condition {
		return apimeta.FindStatusCondition(read(t, f.cl, f.policy).Status.Conditions, "Programmed")
	}

	other.refuse(2, "entities", "policy "+string(f.policy.GetUID())+": invalid expression")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion)
	require.Equal(t, 1, other.versions[f.gatewayID].DataVersion)
	require.Equal(t, int64(1), f.stored(t).Revision)

	pushed := f.pushedCondition(t)
	assert.Equal(t, metav1.ConditionFalse, pushed.Status)
	assert.Contains(t, pushed.Message, "a gw-admin pod refuses the configuration, revision 2, which another one accepted")
	require.NotNil(t, programmed())
	assert.Equal(t, metav1.ConditionFalse, programmed().Status)
	assert.Contains(t, programmed().Message, "A gw-admin pod refuses it, while another one accepted it")
	assert.Contains(t, programmed().Message, "invalid expression")
	assert.True(t, held("other"), "what the revision accepted uses")
	assert.True(t, held("orders"), "what the pod refusing it still serves")

	// Also while the push waits for its backoff, and once the operator
	// restarted.
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.True(t, held("orders"))
	assert.Contains(t, f.pushedCondition(t).Message, "which another one accepted")
	f.restartOperator()
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	assert.True(t, held("orders"))

	// The pod takes the revision, e.g. replaced by one of the other version.
	other.refuse(0, "", "")
	f.r.backoff.Forget(f.gateway.UID)
	f.reconcile(t)
	require.Equal(t, 2, other.versions[f.gatewayID].DataVersion)
	assert.Equal(t, metav1.ConditionTrue, f.pushedCondition(t).Status, f.pushedCondition(t).Message)
	assert.Equal(t, metav1.ConditionTrue, programmed().Status, programmed().Message)
	assert.Equal(t, int64(2), f.stored(t).Revision, "stored once no pod refuses it")
	assert.True(t, held("other"))
	assert.False(t, held("orders"), "no pod serves it anymore")
}

// TestAcceptedGivenWhileAPeerCantBeRead checks a pod holding nothing is given
// the configuration accepted, older than the revision recorded, also while a
// peer that listens can't be read: gw-admin refuses an older revision than
// the one it holds, and a keg keeps the one it runs.
func TestAcceptedGivenWhileAPeerCantBeRead(t *testing.T) {
	unreadable := func(pod *fakeGWAdminClient) {
		pod.respond = func(call string) (*reply, error) {
			if strings.HasPrefix(call, callGetEntities) {
				return nil, context.DeadlineExceeded
			}
			return nil, nil
		}
	}
	t.Run("the configuration can't be sent", func(t *testing.T) {
		f := newAcceptedFixture(t)
		other := f.pods.get(testTerminatingPodAddress)
		f.serveSecondPod(t)
		f.reconcile(t)
		f.pod().refuse(2, "entities", "not valid")
		other.refuse(2, "entities", "not valid")
		f.setRegistry(t, "other")
		f.reconcile(t)
		require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
		require.Equal(t, int64(1), f.stored(t).Revision)

		f.setRegistry(t, "missing")
		f.restartOperator()
		f.pod().restart()
		unreadable(other)
		_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
	})
	t.Run("gw-admin refuses the configuration", func(t *testing.T) {
		f := newAcceptedFixture(t)
		other := f.pods.get(testTerminatingPodAddress)
		f.serveSecondPod(t)
		f.reconcile(t)
		f.pod().restart()
		f.pod().refuse(2, "entities", "not valid")
		unreadable(other)
		f.setRegistry(t, "other")
		_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
		assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
	})
}

// TestRefusedStatus checks what the gateway tells while gw-admin refuses its
// configuration and its pods hold the last one accepted: its conditions
// follow what the pods hold, also while the push waits for its backoff.
func TestRefusedStatus(t *testing.T) {
	f := newAcceptedFixture(t)
	condition := func(typ string) *metav1.Condition {
		return apimeta.FindStatusCondition(read(t, f.cl, f.gateway).Status.Conditions, typ)
	}
	servable := string(eventgatewayv1alpha1.OnPremEventGatewayServableType)
	require.Equal(t, metav1.ConditionTrue, condition(servable).Status)

	f.pod().refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	for range 4 {
		_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
		require.NoError(t, err)
		assert.Equal(t, metav1.ConditionTrue, condition(servable).Status, "every pod holds the configuration accepted")
	}

	// A pod restarted is given the configuration accepted: the gateway is
	// told one it waits for, whatever it told before.
	notTold := read(t, f.cl, f.gateway)
	apimeta.RemoveStatusCondition(&notTold.Status.Conditions, servable)
	require.NoError(t, f.cl.Status().Update(t.Context(), notTold))
	f.restartOperator()
	f.pod().restart()
	f.reconcile(t)
	require.NotNil(t, condition(servable))
	assert.Equal(t, metav1.ConditionTrue, condition(servable).Status)
	assert.Contains(t, f.pod().expected(), f.gatewayID)
}

// TestHoldsStableOnceNotServed checks the entities only the configuration
// accepted uses aren't held and released again on every reconcile once
// gw-admin stopped serving the gateway.
func TestHoldsStableOnceNotServed(t *testing.T) {
	f := newAcceptedFixture(t)
	f.setRegistry(t, "missing")
	f.reconcile(t)
	gateway := read(t, f.cl, f.gateway)
	gateway.Spec.GWAdminRef.Namespace = new("admins")
	require.NoError(t, f.cl.Update(t.Context(), gateway))
	f.reconcile(t)

	orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
	key := client.ObjectKey{Namespace: ns, Name: "orders"}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	version := orders.GetResourceVersion()
	for range 3 {
		f.reconcile(t)
	}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.Equal(t, version, orders.GetResourceVersion())

	conditions := read(t, f.cl, f.gateway).Status.Conditions
	cond := apimeta.FindStatusCondition(conditions, string(eventgatewayv1alpha1.OnPremEventGatewayServableType))
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, string(eventgatewayv1alpha1.OnPremEventGatewayNotServedReason), cond.Reason)
	assert.Equal(t, eventgatewayv1alpha1.OnPremEventGatewayNotServedMessage, cond.Message)
	assert.NotContains(t, f.pushedCondition(t).Message, "gw-admin pods are pushed revision")
}

// TestRefusedStaticKeyValueCanBeFixed checks a static key gw-admin refuses,
// which no pod holds as the pods are given the last configuration accepted,
// doesn't record the fingerprint of its value: fixing the value is not a
// change of a value pushed.
func TestRefusedStaticKeyValueCanBeFixed(t *testing.T) {
	f := newAcceptedFixture(t)
	key := fromYAML[configurationv1alpha1.EventGatewayStaticKey](t, time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC), `
metadata: {name: key}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec:
    name: key
    value: {type: secretRef, secretRef: {name: key-secret, key: key}}
`)
	secret := &corev1.Secret{}
	secret.Name, secret.Namespace = "key-secret", ns
	secret.Data = map[string][]byte{"key": []byte("c2VjcmV0LWtleS0xMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")}
	require.NoError(t, f.cl.Create(t.Context(), secret))
	key.ResourceVersion = ""
	require.NoError(t, f.cl.Create(t.Context(), key))
	f.pod().refuse(2, "entities.static_keys.0.value", "not valid")
	f.reconcile(t)
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
	require.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion, "the pod holds the configuration accepted")
	require.Empty(t, f.pod().gateways[f.gatewayID].StaticKeys)
	assert.Empty(t, read(t, f.cl, key).GetCreateInputsHash(), "no pod holds the key")

	secret = read(t, f.cl, secret)
	secret.Data["key"] = []byte("b3RoZXIta2V5LTEyMzQ1Njc4OTAxMjM0NTY3ODkwMTI=")
	require.NoError(t, f.cl.Update(t.Context(), secret))
	f.pod().refuse(0, "", "")
	f.restartOperator()
	f.reconcile(t)
	assert.Equal(t, metav1.ConditionTrue, f.pushedCondition(t).Status, f.pushedCondition(t).Message)
	assert.Len(t, f.pod().gateways[f.gatewayID].StaticKeys, 1)
	assert.NotEmpty(t, read(t, f.cl, key).GetCreateInputsHash())
}

// TestHoldsStableOnceGWAdminGone checks a gateway whose GWAdmin doesn't
// exist anymore stops holding what only the configuration accepted uses, once,
// and no reconcile writes its entities again, also after a restart of the
// operator.
func TestHoldsStableOnceGWAdminGone(t *testing.T) {
	f := newAcceptedFixture(t)
	f.setRegistry(t, "missing")
	f.reconcile(t)
	orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
	key := client.ObjectKey{Namespace: ns, Name: "orders"}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	require.Contains(t, orders.GetFinalizers(), FinalizerInUse, "held for the configuration accepted")

	gwAdmin := f.gwAdmin.GWAdmin.DeepCopy()
	require.NoError(t, f.cl.Get(t.Context(), client.ObjectKeyFromObject(gwAdmin), gwAdmin))
	gwAdmin.Finalizers = nil
	require.NoError(t, f.cl.Update(t.Context(), gwAdmin))
	require.NoError(t, client.IgnoreNotFound(f.cl.Delete(t.Context(), gwAdmin)))
	// Its pods are collected after it: until then they may still serve.
	f.reconcile(t)
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.Contains(t, orders.GetFinalizers(), FinalizerInUse, "held while the pods of the GWAdmin deleted still run")

	slice := f.gwAdmin.EndpointSlice.DeepCopy()
	require.NoError(t, f.cl.Delete(t.Context(), slice))
	f.reconcile(t)
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.NotContains(t, orders.GetFinalizers(), FinalizerInUse, "released once no pod is left")
	version := orders.GetResourceVersion()
	for range 3 {
		f.reconcile(t)
	}
	f.restartOperator()
	for range 3 {
		f.reconcile(t)
	}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.Equal(t, version, orders.GetResourceVersion(), "not written again")
}

// TestHoldsStableOnceNotServedAcrossRestart checks a gateway that may not use
// its GWAdmin, which its pods stopped serving, doesn't hold what the
// configuration accepted uses again after a restart of the operator.
func TestHoldsStableOnceNotServedAcrossRestart(t *testing.T) {
	f := newAcceptedFixture(t)
	f.setRegistry(t, "missing")
	f.reconcile(t)
	gateway := read(t, f.cl, f.gateway)
	gateway.Spec.GWAdminRef.Namespace = new("admins")
	require.NoError(t, f.cl.Update(t.Context(), gateway))
	f.reconcile(t)

	orders := &configurationv1alpha1.EventGatewaySchemaRegistry{}
	key := client.ObjectKey{Namespace: ns, Name: "orders"}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	version := orders.GetResourceVersion()
	f.restartOperator()
	for range 3 {
		f.reconcile(t)
	}
	require.NoError(t, f.cl.Get(t.Context(), key, orders))
	assert.Equal(t, version, orders.GetResourceVersion())
}

// refusedThenStopped makes gw-admin refuse revision 2, then the configuration
// impossible to send: the gateway records revision 2 and keeps revision 1,
// the one accepted.
func (f acceptedFixture) refusedThenStopped(t *testing.T) {
	t.Helper()
	f.pod().refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	f.reconcile(t)
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
	require.Equal(t, int64(1), f.stored(t).Revision)
	f.setRegistry(t, "missing")
	f.reconcile(t)
	require.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
}

// TestAcceptedGivenWhileAPodStarts checks a gw-admin pod restarted is given
// the configuration accepted while another pod isn't listening yet: that one
// holds nothing, and doesn't count as one that may hold a newer revision.
func TestAcceptedGivenWhileAPodStarts(t *testing.T) {
	f := newAcceptedFixture(t)
	f.refusedThenStopped(t)

	f.pods.add("10.0.0.3:8083", &fakeGWAdminClient{respond: func(string) (*reply, error) { return nil, connectionRefused() }})
	slice := f.gwAdmin.EndpointSlice.DeepCopy()
	require.NoError(t, f.cl.Get(t.Context(), client.ObjectKeyFromObject(slice), slice))
	slice.Endpoints = []discoveryv1.Endpoint{
		endpoint("gw-admin-0", "10.0.0.1", false),
		gwadminsynctest.NotServing(endpoint("gw-admin-2", "10.0.0.3", false)),
	}
	require.NoError(t, f.cl.Update(t.Context(), slice))

	f.restartOperator()
	f.pod().restart()
	f.reconcile(t)
	_, registered := f.pod().gateways[f.gatewayID]
	assert.True(t, registered)
	assert.Equal(t, 1, f.pod().versions[f.gatewayID].DataVersion)
	assert.False(t, notServable(read(t, f.cl, f.gateway)))
}

// TestRefusedWhileAPeerMayHoldTheRevision checks a pod holding nothing that
// refuses a revision is given the configuration accepted, also while the
// answer of another pod to that revision got lost.
func TestRefusedWhileAPeerMayHoldTheRevision(t *testing.T) {
	f := newAcceptedFixture(t)
	other := f.pods.get(testTerminatingPodAddress)
	f.serveSecondPod(t)
	f.reconcile(t)
	require.Equal(t, 1, other.versions[f.gatewayID].DataVersion)

	first := f.pod()
	first.respond = func(call string) (*reply, error) {
		if strings.HasPrefix(call, callEntities) {
			first.mu.Lock()
			version := first.versions[f.gatewayID]
			version.DataVersion = 2
			first.versions[f.gatewayID] = version
			first.mu.Unlock()
			return nil, context.DeadlineExceeded
		}
		return nil, nil
	}
	other.restart()
	other.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
	assert.Equal(t, 1, other.versions[f.gatewayID].DataVersion, "given the last revision no pod refused")
}

// TestRefusedByAPodKnowingTheGatewayWithoutEntities checks a pod that knows
// the gateway and holds no entities of it, and refuses the configuration, is
// given the last one accepted by the same reconcile: the gateway, taken off
// it on the refusal, is registered again.
func TestRefusedByAPodKnowingTheGatewayWithoutEntities(t *testing.T) {
	f := newAcceptedFixture(t)
	pod := f.pod()
	require.Equal(t, 1, pod.versions[f.gatewayID].DataVersion)
	pod.restart()
	pod.mu.Lock()
	pod.gateways = map[uuid.UUID]gwadminapi.GatewayEntitySet{f.gatewayID: {}}
	pod.mu.Unlock()
	pod.refuse(2, "entities", "not valid")
	f.setRegistry(t, "other")
	_, _ = f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.Equal(t, int64(2), read(t, f.cl, f.gateway).Status.ConfigRevision)
	assert.Equal(t, 1, pod.versions[f.gatewayID].DataVersion, "given the last revision accepted")
	assert.NotEmpty(t, pod.holds(f.gatewayID), "with its data plane certificates")
}

// TestStoppedDoesNotReportTheRefusalOfTheRevision checks a gateway whose
// configuration can't be sent doesn't report what gw-admin refused of the
// revision it recorded before, which isn't pushed anymore.
func TestStoppedDoesNotReportTheRefusalOfTheRevision(t *testing.T) {
	f := newAcceptedFixture(t)
	f.refusedThenStopped(t)
	message := f.pushedCondition(t).Message
	assert.Contains(t, message, "the last gw-admin accepted")
	assert.NotContains(t, message, "not valid", "what gw-admin refused of a revision no longer pushed")
}

// TestServableAgainOnceServedAgain checks a gateway that may use its GWAdmin
// again no longer tells no gw-admin pod serves it.
func TestServableAgainOnceServedAgain(t *testing.T) {
	f := newAcceptedFixture(t)
	gateway := read(t, f.cl, f.gateway)
	gateway.Spec.GWAdminRef.Namespace = new("admins")
	require.NoError(t, f.cl.Update(t.Context(), gateway))
	f.reconcile(t)
	servable := func() *metav1.Condition {
		return apimeta.FindStatusCondition(read(t, f.cl, f.gateway).Status.Conditions, string(eventgatewayv1alpha1.OnPremEventGatewayServableType))
	}
	require.NotNil(t, servable())
	require.Equal(t, string(eventgatewayv1alpha1.OnPremEventGatewayNotServedReason), servable().Reason)

	// A second pod not listening yet doesn't keep the gateway as not served.
	f.pods.add("10.0.0.3:8083", &fakeGWAdminClient{respond: func(string) (*reply, error) { return nil, connectionRefused() }})
	slice := f.gwAdmin.EndpointSlice.DeepCopy()
	require.NoError(t, f.cl.Get(t.Context(), client.ObjectKeyFromObject(slice), slice))
	slice.Endpoints = []discoveryv1.Endpoint{
		endpoint("gw-admin-0", "10.0.0.1", false),
		gwadminsynctest.NotServing(endpoint("gw-admin-2", "10.0.0.3", false)),
	}
	require.NoError(t, f.cl.Update(t.Context(), slice))
	gateway = read(t, f.cl, f.gateway)
	gateway.Spec.GWAdminRef.Namespace = nil
	require.NoError(t, f.cl.Update(t.Context(), gateway))
	f.reconcile(t)
	require.NotNil(t, servable())
	assert.Equal(t, metav1.ConditionTrue, servable().Status, servable().Message)
	assert.Contains(t, f.pod().expected(), f.gatewayID, "the pod serving waits for the gateway")
}

// TestStoreAcceptedRetried checks a configuration gw-admin accepted that
// can't be stored fails the reconcile, which is then retried, and is stored
// by the next one, with nothing pushed again.
func TestStoreAcceptedRetried(t *testing.T) {
	var failing atomic.Bool
	f := newAcceptedFixtureWith(t, interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Update(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Patch(ctx, obj, patch, opts...)
		},
	})
	failing.Store(true)
	f.setRegistry(t, "other")
	_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.ErrorContains(t, err, "the Secret can't be written")
	require.Equal(t, 2, f.pod().versions[f.gatewayID].DataVersion, "gw-admin holds the revision")
	require.Equal(t, int64(1), f.stored(t).Revision)

	failing.Store(false)
	f.pod().reset()
	f.reconcile(t)
	assert.Equal(t, int64(2), f.stored(t).Revision)
	assert.False(t, slices.ContainsFunc(f.pod().recorded(), func(call string) bool { return strings.HasPrefix(call, callEntities) }),
		"nothing is pushed again")
}

// TestStoreAcceptedFailedThenStopped checks a configuration gw-admin accepted
// that couldn't be stored is read back from the pod holding it when the next
// reconcile can't push the configuration anymore.
func TestStoreAcceptedFailedThenStopped(t *testing.T) {
	var failing atomic.Bool
	f := newAcceptedFixtureWith(t, interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.Secret); ok && failing.Load() {
				return errors.New("the Secret can't be written")
			}
			return cl.Update(ctx, obj, opts...)
		},
	})
	failing.Store(true)
	f.setRegistry(t, "other")
	_, err := f.r.Reconcile(t.Context(), read(t, f.cl, f.gateway))
	require.ErrorContains(t, err, "the Secret can't be written")
	require.Equal(t, int64(1), f.stored(t).Revision)

	failing.Store(false)
	f.setRegistry(t, "missing")
	f.reconcile(t)
	assert.Equal(t, int64(2), f.stored(t).Revision)
	assert.Contains(t, f.pushedCondition(t).Message, "revision 2, the last gw-admin accepted")
}

// TestServableChanged checks the updates of a gateway that reach the other
// gateways of its GWAdmin: those after which the pods wait for it, or no
// longer do.
func TestServableChanged(t *testing.T) {
	with := func(status metav1.ConditionStatus, reason string) *eventgatewayv1alpha1.OnPremEventGateway {
		gateway := newTestGateway("gateway")
		if status != "" {
			gateway.Status.Conditions = []metav1.Condition{{
				Type: string(eventgatewayv1alpha1.OnPremEventGatewayServableType), Status: status, Reason: reason,
			}}
		}
		return gateway
	}
	notServableReason := string(eventgatewayv1alpha1.OnPremEventGatewayNotServableReason)
	notServedReason := string(eventgatewayv1alpha1.OnPremEventGatewayNotServedReason)
	servableReason := string(eventgatewayv1alpha1.OnPremEventGatewayServableReason)
	for name, tc := range map[string]struct {
		before, after *eventgatewayv1alpha1.OnPremEventGateway
		want          bool
	}{
		"it can no longer be given whole": {with(metav1.ConditionTrue, servableReason), with(metav1.ConditionFalse, notServableReason), true},
		"it can be given whole again":     {with(metav1.ConditionFalse, notServableReason), with(metav1.ConditionTrue, servableReason), true},
		"not told yet, it can't be":       {with("", ""), with(metav1.ConditionFalse, notServableReason), true},
		"not served, it can't be":         {with(metav1.ConditionFalse, notServedReason), with(metav1.ConditionFalse, notServableReason), true},
		"it can't be, not served":         {with(metav1.ConditionFalse, notServableReason), with(metav1.ConditionFalse, notServedReason), true},
		"unchanged":                       {with(metav1.ConditionFalse, notServableReason), with(metav1.ConditionFalse, notServableReason), false},
		"not told yet, it can be":         {with("", ""), with(metav1.ConditionTrue, servableReason), false},
		"it can be, not served":           {with(metav1.ConditionTrue, servableReason), with(metav1.ConditionFalse, notServedReason), false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, servableChanged().Update(event.UpdateEvent{ObjectOld: tc.before, ObjectNew: tc.after}))
		})
	}
	assert.False(t, servableChanged().Create(event.CreateEvent{Object: with(metav1.ConditionFalse, notServableReason)}))
	assert.False(t, servableChanged().Delete(event.DeleteEvent{Object: with(metav1.ConditionFalse, notServableReason)}))
}
