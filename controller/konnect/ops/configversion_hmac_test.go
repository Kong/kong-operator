package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/Kong/sdk-konnect-go/test/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// testSyncHashKeyMaterial returns deterministic key material: fill repeated
// SyncHashKeyMinLength times.
func testSyncHashKeyMaterial(fill byte) []byte {
	return bytes.Repeat([]byte{fill}, SyncHashKeyMinLength)
}

// testSyncHashKey returns the key used by the keyed golden hash tests.
func testSyncHashKey(t *testing.T) SyncHashKey {
	t.Helper()
	b := make([]byte, SyncHashKeyMinLength)
	for i := range b {
		b[i] = byte(i)
	}
	k, err := NewSyncHashKey(b)
	require.NoError(t, err)
	return k
}

func newTestSyncHashKey(t *testing.T, fill byte) SyncHashKey {
	t.Helper()
	k, err := NewSyncHashKey(testSyncHashKeyMaterial(fill))
	require.NoError(t, err)
	return k
}

func TestIsSecretBearingSyncEntity_Generated(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		e    any
		want bool
	}{
		{
			name: "AI Gateway entity reading a Secret",
			e:    &aiconfigurationv1alpha1.AIGatewayAuthStrategy{},
			want: true,
		},
		{
			name: "AI Gateway entity without Secret data",
			e:    &aiconfigurationv1alpha1.AIGatewayConsumer{},
			want: false,
		},
		{
			name: "Event Gateway entity reading a Secret",
			e:    &configurationv1alpha1.EventGatewayBackendCluster{},
			want: true,
		},
		{
			name: "Event Gateway entity without Secret data",
			e:    &configurationv1alpha1.EventGatewayListener{},
			want: false,
		},
		{
			name: "Kong Gateway entity without Secret data",
			e:    &configurationv1alpha1.KongService{},
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, isSecretBearingSyncEntity(tc.e))
		})
	}
}

func TestNewSyncHashKey(t *testing.T) {
	t.Run("short key is rejected", func(t *testing.T) {
		_, err := NewSyncHashKey(make([]byte, SyncHashKeyMinLength-1))
		require.Error(t, err)
	})

	t.Run("key ID is a stable fingerprint", func(t *testing.T) {
		k := testSyncHashKey(t)
		assert.Regexp(t, `^[0-9a-f]{16}$`, k.ID())
		assert.Equal(t, "19ba7ac4031acc7c", k.ID(), "key ID derivation changed: persisted keyIDs would no longer match")

		other := newTestSyncHashKey(t, 0xff)
		assert.NotEqual(t, k.ID(), other.ID())
	})

	t.Run("key material is copied", func(t *testing.T) {
		b := testSyncHashKeyMaterial(1)
		k, err := NewSyncHashKey(b)
		require.NoError(t, err)
		id := k.ID()
		h := syncHasher{key: &k}.sum([]byte("payload"))

		b[0] = 2
		assert.Equal(t, h, syncHasher{key: &k}.sum([]byte("payload")))
		assert.Equal(t, id, k.ID())
	})

	t.Run("generated key material is usable and random", func(t *testing.T) {
		a, err := GenerateSyncHashKeyMaterial()
		require.NoError(t, err)
		b, err := GenerateSyncHashKeyMaterial()
		require.NoError(t, err)
		assert.Len(t, a, SyncHashKeyMinLength)
		assert.NotEqual(t, a, b)
		_, err = NewSyncHashKey(a)
		require.NoError(t, err)
	})
}

func TestSyncHasher(t *testing.T) {
	data := []byte(`{"key":"secret"}`)

	unkeyed := syncHasher{}
	assert.False(t, unkeyed.keyed())
	assert.Empty(t, unkeyed.keyID())
	assert.Equal(t, hash(sha256.Sum256(data)), unkeyed.sum(data))

	k1, k2 := newTestSyncHashKey(t, 1), newTestSyncHashKey(t, 2)
	keyed1, keyed2 := syncHasher{key: &k1}, syncHasher{key: &k2}
	assert.True(t, keyed1.keyed())
	assert.Equal(t, k1.ID(), keyed1.keyID())
	assert.NotEqual(t, unkeyed.sum(data), keyed1.sum(data), "keyed digest must not be the bare SHA-256")
	assert.NotEqual(t, keyed1.sum(data), keyed2.sum(data), "digests must depend on the key")
	first, second := keyed1.sum(data), keyed1.sum(data)
	assert.Equal(t, first, second, "keyed digests must be deterministic")
}

// keyedOptions returns options holding the given current and previous sync hash keys.
func keyedOptions(current, previous *SyncHashKey) *SyncOptions {
	opts := testSyncOptions()
	if current != nil {
		opts.HashKeys = &SyncHashKeys{Current: *current, Previous: previous}
	}
	return opts
}

// secretBearingSync runs updates of a test entity whose payload is treated as
// secret-bearing, and writes the sync state an update produced to its status.
type secretBearingSync struct {
	t        *testing.T
	opts     *SyncOptions
	services *fakeKonnectServices
	svc      *configurationv1alpha1.KongService
}

func newSecretBearingSync(t *testing.T, opts *SyncOptions) *secretBearingSync {
	return &secretBearingSync{
		t:        t,
		opts:     opts,
		services: newFakeKonnectServices(t),
		svc:      newTestKongService(),
	}
}

// update runs a periodic update and returns its plan and the requests it made.
func (s *secretBearingSync) update() (*syncPlan, syncCalls) {
	s.t.Helper()
	g := newSyncPlan(s.opts, s.svc.GetUID(), testCPID, true, s.svc.GetSyncStatus(), true)
	require.NoError(s.t, updateService(s.t.Context(), s.services.sdk, g, s.svc))
	if g.pendingStatusWrite() {
		s.svc.SetSyncStatus(g.pendingStatus())
	}
	return g, s.services.calls()
}

// makeDueForDriftCheck moves the last verification of the entity out of its drift window.
func (s *secretBearingSync) makeDueForDriftCheck() {
	s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(testDriftCheckPeriod + testDriftCheckPeriod/10)
}

func TestSyncPlanSecretBearingPersistsKeyedHashes(t *testing.T) {
	key := newTestSyncHashKey(t, 1)
	s := newSecretBearingSync(t, keyedOptions(&key, nil))

	g, calls := s.update()
	require.Equal(t, syncOutcomeSent, g.outcome)
	require.Equal(t, 1, calls.upserts)

	status := s.svc.GetSyncStatus()
	require.NotNil(t, status)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.PayloadHash)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.RepresentationHash)
	assert.Equal(t, key.ID(), status.KeyID)
	assert.Equal(t, SyncHashVersion, status.HashVersion)
	assert.NotNil(t, status.LastVerifiedAt)

	unkeyed, err := entityPayloadHash(syncHasher{}, testCPID, s.svc.GetKonnectStatus().GetKonnectID(), "x")
	require.NoError(t, err)
	assert.NotEqual(t, unkeyed.String(), status.PayloadHash)

	t.Run("with the same key the entity skips, then verifies with a GET and is not sent", func(t *testing.T) {
		g, calls := s.update()
		assert.Equal(t, syncOutcomeSkipped, g.outcome)
		assert.Equal(t, syncCalls{}, calls)

		before := *s.svc.GetSyncStatus()
		s.makeDueForDriftCheck()
		g, calls = s.update()
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
		after := s.svc.GetSyncStatus()
		assert.Equal(t, before.PayloadHash, after.PayloadHash)
		assert.Equal(t, before.RepresentationHash, after.RepresentationHash)
		assert.Equal(t, before.KeyID, after.KeyID)
	})
}

func TestSyncPlanSecretBearingKeyRotation(t *testing.T) {
	oldKey, newKey := newTestSyncHashKey(t, 1), newTestSyncHashKey(t, 2)

	t.Run("previous key: verify with a GET, rewrite hashes, no PUT", func(t *testing.T) {
		s := newSecretBearingSync(t, keyedOptions(&oldKey, nil))
		_, calls := s.update()
		require.Equal(t, 1, calls.upserts)
		require.Equal(t, oldKey.ID(), s.svc.GetSyncStatus().KeyID)

		rotated := keyedOptions(&newKey, &oldKey)
		s.opts = rotated
		g, calls := s.update()
		assert.Equal(t, syncOutcomeVerified, g.outcome, "a state hashed with the previous key is verified at once")
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
		status := s.svc.GetSyncStatus()
		require.NotNil(t, status)
		assert.Equal(t, newKey.ID(), status.KeyID)
		assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.PayloadHash)

		// The rewritten state is trusted again: the next periodic update skips.
		g, calls = s.update()
		assert.Equal(t, syncOutcomeSkipped, g.outcome)
		assert.Equal(t, syncCalls{}, calls)

		// Once the previous key is removed, the rewritten status is still usable.
		s.opts = keyedOptions(&newKey, nil)
		s.makeDueForDriftCheck()
		g, calls = s.update()
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
	})

	t.Run("previous key: drift in Konnect is sent", func(t *testing.T) {
		s := newSecretBearingSync(t, keyedOptions(&oldKey, nil))
		s.update()
		s.services.stored.Host = "changed.example.com"

		s.opts = keyedOptions(&newKey, &oldKey)
		g, calls := s.update()
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 1, calls.upserts)
		assert.Equal(t, newKey.ID(), s.svc.GetSyncStatus().KeyID)
	})

	t.Run("previous key: changed payload is sent without a GET", func(t *testing.T) {
		s := newSecretBearingSync(t, keyedOptions(&oldKey, nil))
		s.update()
		s.svc.Spec.Host = "changed.example.com"

		s.opts = keyedOptions(&newKey, &oldKey)
		g, calls := s.update()
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 0, calls.gets)
		assert.Equal(t, 1, calls.upserts)
		assert.Equal(t, newKey.ID(), s.svc.GetSyncStatus().KeyID)
	})

	t.Run("unknown key: one-time re-sync without comparing hashes", func(t *testing.T) {
		s := newSecretBearingSync(t, keyedOptions(&oldKey, nil))
		s.update()

		s.opts = keyedOptions(&newKey, nil)
		g, calls := s.update()
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 0, calls.gets)
		assert.Equal(t, 1, calls.upserts)
		assert.Equal(t, newKey.ID(), s.svc.GetSyncStatus().KeyID)
	})
}

func TestSyncPlanSecretBearingWithoutKey(t *testing.T) {
	key := newTestSyncHashKey(t, 1)
	s := newSecretBearingSync(t, keyedOptions(&key, nil))
	s.update()
	require.NotNil(t, s.svc.GetSyncStatus())

	// Without a key, the PUT clears status.sync instead of persisting unkeyed
	// hashes of secret material, and the stale keyed hashes are not trusted.
	s.opts = keyedOptions(nil, nil)
	g, calls := s.update()
	assert.Equal(t, syncOutcomeSent, g.outcome)
	assert.Equal(t, 0, calls.gets)
	assert.Equal(t, 1, calls.upserts)
	assert.Nil(t, s.svc.GetSyncStatus(), "unkeyed hashes of a secret-bearing entity must not be persisted")

	// Without a sync state the entity is sent on every periodic update.
	g, calls = s.update()
	assert.Equal(t, syncOutcomeSent, g.outcome)
	assert.Equal(t, 0, calls.gets)
	assert.Equal(t, 1, calls.upserts)
}

func TestSyncPlanSecretBearingWithoutKeyRejectsUnkeyedHashes(t *testing.T) {
	// No write path produces unkeyed hashes of a secret-bearing entity, so they
	// are produced here with the same entity treated as unkeyed.
	s := newServiceSync(t)
	s.update(true)
	require.Regexp(t, `^sha256:`, s.svc.GetSyncStatus().PayloadHash)

	keyless := keyedOptions(nil, nil)
	g := newSyncPlan(keyless, s.svc.GetUID(), testCPID, true, s.svc.GetSyncStatus(), true)
	require.NoError(t, updateService(t.Context(), s.services.sdk, g, s.svc))
	assert.Equal(t, syncOutcomeSent, g.outcome, "unkeyed hashes of a secret-bearing entity must not be trusted")
	assert.Equal(t, syncCalls{upserts: 1}, s.services.calls())
	assert.Nil(t, g.pendingStatus(), "the unkeyed hashes must be cleared from status")
}

func TestSyncPlanRejectsMismatchedPersistedHashKind(t *testing.T) {
	key := newTestSyncHashKey(t, 1)

	testCases := []struct {
		name          string
		secretBearing bool
		mutate        func(t *testing.T, s *configurationv1alpha1.SyncStatus)
	}{
		{
			name:          "secret-bearing entity with unkeyed hashes",
			secretBearing: true,
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.PayloadHash = "sha256:" + s.PayloadHash[len(hmacHashPrefix):]
				s.RepresentationHash = "sha256:" + s.RepresentationHash[len(hmacHashPrefix):]
				s.KeyID = ""
			},
		},
		{
			name:          "secret-bearing entity without key ID",
			secretBearing: true,
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.KeyID = ""
			},
		},
		{
			name:          "secret-bearing entity with mixed hash kinds",
			secretBearing: true,
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.RepresentationHash = "sha256:" + s.RepresentationHash[len(hmacHashPrefix):]
			},
		},
		{
			name:          "secret-bearing entity with another key ID",
			secretBearing: true,
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.KeyID = "0123456789abcdef"
			},
		},
		{
			name: "unkeyed entity with keyed hashes",
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.PayloadHash = hmacHashPrefix + s.PayloadHash[len(hashPrefix):]
				s.RepresentationHash = hmacHashPrefix + s.RepresentationHash[len(hashPrefix):]
				s.KeyID = key.ID()
			},
		},
		{
			name: "unkeyed entity with a key ID",
			mutate: func(_ *testing.T, s *configurationv1alpha1.SyncStatus) {
				s.KeyID = key.ID()
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := keyedOptions(&key, nil)
			services := newFakeKonnectServices(t)
			svc := newTestKongService()
			newPlan := func() *syncPlan {
				return newSyncPlan(opts, svc.GetUID(), testCPID, true, svc.GetSyncStatus(), tc.secretBearing)
			}

			g := newPlan()
			require.NoError(t, updateService(t.Context(), services.sdk, g, svc))
			status := g.pendingStatus()
			require.NotNil(t, status)
			tc.mutate(t, status)
			svc.SetSyncStatus(status)
			services.calls()

			g = newPlan()
			require.NoError(t, updateService(t.Context(), services.sdk, g, svc))
			assert.Equal(t, syncOutcomeSent, g.outcome)
			calls := services.calls()
			assert.Equal(t, 0, calls.gets, "hashes of another kind must never be compared")
			assert.Equal(t, 1, calls.upserts)
		})
	}
}

func TestSyncPlanUnkeyedEntityIgnoresSyncHashKeys(t *testing.T) {
	key := newTestSyncHashKey(t, 1)
	opts := keyedOptions(&key, nil)
	services := newFakeKonnectServices(t)
	svc := newTestKongService()

	g := newSyncPlan(opts, svc.GetUID(), testCPID, true, nil, false)
	require.NoError(t, updateService(t.Context(), services.sdk, g, svc))
	status := g.pendingStatus()
	require.NotNil(t, status)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, status.PayloadHash)
	assert.Empty(t, status.KeyID)
}

type fakeKonnectAPIKeys struct {
	sdk     *mocks.MockAPIKeysSDK
	stored  *sdkkonnectcomp.KeyAuth
	gets    int
	upserts int
}

func newFakeKonnectAPIKeys(t *testing.T) *fakeKonnectAPIKeys {
	f := &fakeKonnectAPIKeys{sdk: mocks.NewMockAPIKeysSDK(t)}
	f.sdk.EXPECT().UpsertKeyAuthWithConsumer(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpsertKeyAuthWithConsumerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpsertKeyAuthWithConsumerResponse, error) {
			f.upserts++
			f.stored = &sdkkonnectcomp.KeyAuth{
				ID:       new(req.KeyAuthID),
				Consumer: &sdkkonnectcomp.KeyAuthConsumer{ID: new(req.ConsumerIDForNestedEntities)},
				Key:      req.KeyAuthWithoutParents.Key,
				Tags:     req.KeyAuthWithoutParents.Tags,
			}
			return &sdkkonnectops.UpsertKeyAuthWithConsumerResponse{KeyAuth: new(*f.stored)}, nil
		},
	).Maybe()
	f.sdk.EXPECT().GetKeyAuthWithConsumer(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, sdkkonnectops.GetKeyAuthWithConsumerRequest, ...sdkkonnectops.Option) (*sdkkonnectops.GetKeyAuthWithConsumerResponse, error) {
			f.gets++
			return &sdkkonnectops.GetKeyAuthWithConsumerResponse{KeyAuth: new(*f.stored)}, nil
		},
	).Maybe()
	return f
}

func (f *fakeKonnectAPIKeys) calls() (gets, upserts int) {
	gets, upserts = f.gets, f.upserts
	f.gets, f.upserts = 0, 0
	return gets, upserts
}

func newTestKongCredentialAPIKey() *configurationv1alpha1.KongCredentialAPIKey {
	cred := &configurationv1alpha1.KongCredentialAPIKey{
		Name:      "api-key",
		Namespace: "default",
		UID:       k8stypes.UID("api-key-uid"),
		Spec: configurationv1alpha1.KongCredentialAPIKeySpec{
			KongCredentialAPIKeyAPISpec: configurationv1alpha1.KongCredentialAPIKeyAPISpec{
				Key: "low-entropy-key",
			},
		},
		Status: configurationv1alpha1.KongCredentialAPIKeyStatus{
			Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneAndConsumerRefs{
				ControlPlaneID: testCPID,
				ConsumerID:     "consumer-konnect-id",
			},
		},
	}
	cred.SetKonnectID("api-key-konnect-id")
	cred.Generation = 1
	return cred
}

type fakeKonnectCertificates struct {
	sdk     *mocks.MockCertificatesSDK
	stored  *sdkkonnectcomp.Certificate
	gets    int
	upserts int
}

func newFakeKonnectCertificates(t *testing.T) *fakeKonnectCertificates {
	f := &fakeKonnectCertificates{sdk: mocks.NewMockCertificatesSDK(t)}
	f.sdk.EXPECT().UpsertCertificate(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpsertCertificateRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpsertCertificateResponse, error) {
			f.upserts++
			input := req.CertificateRequest.CertificateWithCertAndKey
			f.stored = &sdkkonnectcomp.Certificate{
				ID:   new(req.CertificateID),
				Cert: input.Cert,
				Key:  input.Key,
				Tags: input.Tags,
			}
			return &sdkkonnectops.UpsertCertificateResponse{Certificate: new(*f.stored)}, nil
		},
	).Maybe()
	f.sdk.EXPECT().GetCertificate(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, sdkkonnectops.GetCertificateRequest, ...sdkkonnectops.Option) (*sdkkonnectops.GetCertificateResponse, error) {
			f.gets++
			return &sdkkonnectops.GetCertificateResponse{Certificate: new(*f.stored)}, nil
		},
	).Maybe()
	return f
}

func (f *fakeKonnectCertificates) calls() (gets, upserts int) {
	gets, upserts = f.gets, f.upserts
	f.gets, f.upserts = 0, 0
	return gets, upserts
}

// newTestKongCertificateFromSecret returns a KongCertificate whose private key
// is read from a Secret, so it is not readable from the KongCertificate itself.
func newTestKongCertificateFromSecret() (*configurationv1alpha1.KongCertificate, *corev1.Secret) {
	secret := &corev1.Secret{
		Name:      "tls",
		Namespace: "default",
		Data: map[string][]byte{
			"tls.crt": []byte("certificate"),
			"tls.key": []byte("private-key"),
		},
	}
	cert := &configurationv1alpha1.KongCertificate{
		Name:      "cert",
		Namespace: "default",
		UID:       k8stypes.UID("cert-uid"),
		Spec: configurationv1alpha1.KongCertificateSpec{
			Type:      new(configurationv1alpha1.KongCertificateSourceTypeSecretRef),
			SecretRef: &commonv1alpha1.NamespacedRef{Name: secret.Name},
		},
		Status: configurationv1alpha1.KongCertificateStatus{
			Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneRef{
				ControlPlaneID: testCPID,
			},
		},
	}
	cert.SetKonnectID("cert-konnect-id")
	cert.Generation = 1
	return cert, secret
}

func TestUpdateSecretBearingEntityPersistsKeyedSyncStatus(t *testing.T) {
	oldKey, newKey := newTestSyncHashKey(t, 1), newTestSyncHashKey(t, 2)
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	certs := newFakeKonnectCertificates(t)
	sdk.CertificatesSDK = certs.sdk
	cert, secret := newTestKongCertificateFromSecret()
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(secret).Build()
	syncPeriod := time.Minute

	_, err := Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, cert, keyedOptions(&oldKey, nil))
	require.NoError(t, err)
	_, upserts := certs.calls()
	assert.Equal(t, 1, upserts)
	status := cert.GetSyncStatus()
	require.NotNil(t, status)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.PayloadHash)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.RepresentationHash)
	assert.Equal(t, oldKey.ID(), status.KeyID)

	// After a key rotation and a restart, the periodic update verifies the
	// entity with the previous key and rewrites its status with the current key.
	rotated := keyedOptions(&newKey, &oldKey)
	cert.Status.Conditions[0].LastTransitionTime = metav1.NewTime(time.Now().Add(-2 * syncPeriod).Truncate(time.Second))
	programmed := cert.Status.Conditions[0]
	res, err := Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, cert, rotated)
	require.NoError(t, err)
	assert.Equal(t, syncPeriod, res.RequeueAfter)
	gets, upserts := certs.calls()
	assert.Equal(t, 1, gets)
	assert.Equal(t, 0, upserts)
	assert.Equal(t, newKey.ID(), cert.GetSyncStatus().KeyID)
	assert.Equal(t, programmed, cert.Status.Conditions[0], "a verification must not touch the Programmed condition")
}

// TestUpdateGeneratedSecretBearingEntityPersistsKeyedSyncStatus covers a
// generated Event Gateway entity whose payload reads a Secret. It verifies
// that the real ops.Update path persists a keyed status.sync, that a restart
// with the same key only verifies the entity with a GET, and that without a
// key the operator clears status.sync instead of persisting an unkeyed hash.
func TestUpdateGeneratedSecretBearingEntityPersistsKeyedSyncStatus(t *testing.T) {
	const (
		gatewayID  = testEventGatewayID
		registryID = "schema-registry-id"
	)
	key := newTestSyncHashKey(t, 1)
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	registries := mocks.NewMockEventGatewaySchemaRegistriesSDK(t)
	sdk.EventGatewaySchemaRegistriesSDK = registries

	secret := &corev1.Secret{
		Name: "registry-auth", Namespace: "default",
		Data: map[string][]byte{"password": []byte("registry-password")},
	}
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(secret).Build()

	registry := testGeneratedEventGatewaySchemaRegistryForSDKOps()
	registry.Spec.APISpec.SchemaRegistryConfluent.Config.Authentication = &configurationv1alpha1.SchemaRegistryConfluentConfigAuthentication{
		Type: configurationv1alpha1.SchemaRegistryConfluentConfigAuthenticationTypeSchemaRegistryAuthenticationBasic,
		SchemaRegistryAuthenticationBasic: &configurationv1alpha1.SchemaRegistryAuthenticationBasic{
			Username: "registry-user",
			Password: configurationv1alpha1.SensitiveDataSource{
				Type: configurationv1alpha1.SensitiveDataSourceTypeSecretRef,
				SecretRef: &configurationv1alpha1.SensitiveDataSecretRef{
					Name: secret.Name,
					Key:  "password",
				},
			},
		},
	}
	registry.SetGatewayID(gatewayID)
	registry.SetKonnectID(registryID)

	var updates, gets int
	registries.EXPECT().UpdateEventGatewaySchemaRegistry(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, sdkkonnectops.UpdateEventGatewaySchemaRegistryRequest, ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewaySchemaRegistryResponse, error) {
			updates++
			return &sdkkonnectops.UpdateEventGatewaySchemaRegistryResponse{
				SchemaRegistry: &sdkkonnectcomp.SchemaRegistry{
					ID:        registryID,
					Name:      "test-schema-registry",
					UpdatedAt: time.Unix(1_700_000_000, 0),
				},
			}, nil
		},
	).Maybe()
	registries.EXPECT().GetEventGatewaySchemaRegistry(mock.Anything, gatewayID, registryID).RunAndReturn(
		func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetEventGatewaySchemaRegistryResponse, error) {
			gets++
			return &sdkkonnectops.GetEventGatewaySchemaRegistryResponse{
				SchemaRegistry: &sdkkonnectcomp.SchemaRegistry{
					ID:        registryID,
					Name:      "test-schema-registry",
					UpdatedAt: time.Unix(1_700_000_000, 0),
				},
			}, nil
		},
	).Maybe()

	// Make the periodic update due, like after a restart and the sync period.
	markProgrammed := func() {
		SetKonnectEntityProgrammedConditionTrue(registry)
		registry.Status.Conditions[0].LastTransitionTime = metav1.NewTime(time.Now().Add(-2 * time.Minute))
	}

	syncPeriod := time.Minute
	markProgrammed()
	_, err := Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, registry, keyedOptions(&key, nil))
	require.NoError(t, err)
	require.Equal(t, 1, updates)
	status := registry.GetSyncStatus()
	require.NotNil(t, status)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.PayloadHash)
	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, status.RepresentationHash)
	assert.Equal(t, key.ID(), status.KeyID)

	// After the drift window, a restart with the same key verifies the persisted
	// hashes with a GET and does not send a PUT or change the hashes.
	before := *registry.GetSyncStatus()
	before.LastVerifiedAt = verifiedAgo(2 * time.Hour)
	registry.SetSyncStatus(&before)
	markProgrammed()
	_, err = Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, registry, keyedOptions(&key, nil))
	require.NoError(t, err)
	assert.Equal(t, 1, gets)
	assert.Equal(t, 1, updates, "no PUT must be sent when the representation matches")
	after := registry.GetSyncStatus()
	require.NotNil(t, after)
	assert.Equal(t, before.PayloadHash, after.PayloadHash)
	assert.Equal(t, before.RepresentationHash, after.RepresentationHash)

	// Without a key, secret-bearing entities must not persist unkeyed hashes:
	// the entity is sent once and status.sync is cleared.
	markProgrammed()
	_, err = Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, registry, testSyncOptions())
	require.NoError(t, err)
	assert.Equal(t, 2, updates)
	assert.Nil(t, registry.GetSyncStatus(), "status.sync must not hold an unkeyed hash of a Secret-bearing payload")
}

// TestUpdateCredentialPersistsUnkeyedSyncStatus checks that a credential, whose
// secret is part of its own spec, keeps unkeyed hashes even with a sync hash key.
func TestUpdateCredentialPersistsUnkeyedSyncStatus(t *testing.T) {
	key := newTestSyncHashKey(t, 1)
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	apiKeys := newFakeKonnectAPIKeys(t)
	sdk.KongCredentialsAPIKeySDK = apiKeys.sdk
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	cred := newTestKongCredentialAPIKey()

	_, err := Update(t.Context(), sdk, time.Minute, cl, &metricsmocks.MockRecorder{}, cred, keyedOptions(&key, nil))
	require.NoError(t, err)
	_, upserts := apiKeys.calls()
	assert.Equal(t, 1, upserts)
	status := cred.GetSyncStatus()
	require.NotNil(t, status)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, status.PayloadHash)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, status.RepresentationHash)
	assert.Empty(t, status.KeyID)
}
