package ops

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	sdkkonnectgo "github.com/Kong/sdk-konnect-go"
	"k8s.io/apimachinery/pkg/types"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
)

const (
	// versionReadTimeout bounds the config version read performed around a write.
	// It is deliberately independent from the write request's timeout.
	versionReadTimeout = 2 * time.Second
	// versionReadRetryInterval bounds how long a failed config version read is
	// cached. It is much shorter than the sync period so a config scope returns
	// to skipping unchanged entities quickly after a transient failure.
	versionReadRetryInterval = 5 * time.Second
)

// ConfigVersionTracker avoids enforcing unchanged Kong Gateway, AI Gateway, and Event Gateway entities in Konnect
// on every sync period.
//
// For every entity it remembers the hash of the last request sent to Konnect and the hash of the entity
// representation Konnect returned. For every config scope, a Kong Gateway control plane, an AI Gateway, or an
// Event Gateway, it tracks the expected config version, which changes whenever the configuration of the scope
// changes.
//
// A periodic update of an entity is skipped when the request is unchanged and no external change to its
// config scope was observed since the entity was last checked. When an external change was observed, the
// entity is fetched from Konnect and only updated when its representation differs.
//
// Writes performed by the operator itself also change the config version. They are reported through BeforeWrite and
// AfterWrite, which read the config version right before the first and right after the last of overlapping writes:
// a change before the writes is attributed to an external actor, a change during the writes to the operator.
// Only an external change made while an operator write is in flight goes undetected.
type ConfigVersionTracker struct {
	versionTTL       time.Duration
	driftCheckPeriod time.Duration
	// versionRetryInterval is how long a failed config version read is cached.
	versionRetryInterval time.Duration
	now                  func() time.Time

	mu            sync.Mutex
	rebaselineWG  sync.WaitGroup
	controlPlanes map[string]*controlPlaneConfigVersion
	entities      map[types.UID]entitySyncRecord
	hashKeys      syncHashKeySet
}

// NewConfigVersionTracker returns a ConfigVersionTracker that checks the config version of a control plane
// at most once every versionTTL. When driftCheckPeriod is positive, each entity is also verified with a GET
// at least once per driftCheckPeriod even when the config version did not change.
func NewConfigVersionTracker(versionTTL, driftCheckPeriod time.Duration) *ConfigVersionTracker {
	if driftCheckPeriod < 0 {
		driftCheckPeriod = 0
	}
	retryInterval := versionReadRetryInterval
	if versionTTL > 0 && versionTTL < retryInterval {
		retryInterval = versionTTL
	}
	return &ConfigVersionTracker{
		versionTTL:           versionTTL,
		driftCheckPeriod:     driftCheckPeriod,
		versionRetryInterval: retryInterval,
		now:                  time.Now,
		controlPlanes:        map[string]*controlPlaneConfigVersion{},
		entities:             map[types.UID]entitySyncRecord{},
	}
}

type controlPlaneConfigVersion struct {
	fetchMu sync.Mutex

	// Fields below are guarded by ConfigVersionTracker.mu.
	serverURL             string
	source                versionSource
	fetchedAt             time.Time
	fetchErr              error
	fetchErrRetryInterval time.Duration
	version               string
	changedAt             time.Time
	ownWrite              bool
	writesInFlight        int
}

type entitySyncRecord struct {
	payloadHash hash
	reprHash    hash
	hasReprHash bool
	checkedAt   time.Time
	// keyID identifies the key the hashes were computed with. It is empty for
	// unkeyed SHA-256 hashes.
	keyID string
}

// BeforeWrite must be called before the operator sends a write request to the given config scope:
// a Kong Gateway control plane ID, an AI Gateway scope returned by sdkops.AIGatewayWriteScope, or an
// Event Gateway scope returned by sdkops.EventGatewayWriteScope.
// When no other write is in flight and none happened since the config version was last read, it reads the
// config version first, so that a change made before the write is not attributed to the operator.
func (t *ConfigVersionTracker) BeforeWrite(ctx context.Context, scope string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	cp := t.controlPlane(scope)
	t.observeCurrentSDK(ctx, scope, cp)
	if !cp.hasCleanBaseline() {
		if cp.version == "" {
			// Without a baseline the version read cannot tell an operator write
			// from an external change. Treat the current time as a potential
			// external change so entities checked before it are verified once
			// the version can be read.
			cp.changedAt = t.now()
		}
		cp.ownWrite = true
		cp.writesInFlight++
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	cp.fetchMu.Lock()
	defer cp.fetchMu.Unlock()

	t.mu.Lock()
	clean, source := cp.hasCleanBaseline(), cp.source
	t.mu.Unlock()
	var ok bool
	if clean {
		versionCtx, cancel := versionReadContext(ctx)
		_, ok, _ = t.refresh(versionCtx, cp, scope, source)
		cancel()
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if clean && !ok {
		// We could not establish a clean pre-write baseline. We cannot tell
		// whether a version change after this point came from the operator or
		// from an external actor, so treat the current time as a potential
		// external change. Entities checked before it will be verified.
		cp.changedAt = t.now()
	}
	cp.ownWrite = true
	cp.writesInFlight++
}

// AfterWrite must be called after the operator received the response to a write request to the given config scope.
// When no other write is in flight, it reads the config version, so that a later change is attributed to an
// external actor.
func (t *ConfigVersionTracker) AfterWrite(ctx context.Context, scope string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	cp := t.controlPlane(scope)
	t.observeCurrentSDK(ctx, scope, cp)
	if cp.writesInFlight > 0 {
		cp.writesInFlight--
	}
	if !cp.needsRebaseline() {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	// Do not block the write response on the post-write version read. The
	// rebaseline is bounded by versionReadTimeout and coalesced by
	// needsRebaseline.
	t.rebaselineWG.Go(func() {

		cp.fetchMu.Lock()
		defer cp.fetchMu.Unlock()

		t.mu.Lock()
		rebaseline, source := cp.needsRebaseline(), cp.source
		t.mu.Unlock()
		if !rebaseline {
			return
		}

		versionCtx, cancel := versionReadContext(ctx)
		defer cancel()
		_, _, _ = t.refresh(versionCtx, cp, scope, source)
	})
}

// waitForRebaseline waits for in-flight post-write version reads. It is used by
// tests to make asynchronous rebaselines deterministic.
func (t *ConfigVersionTracker) waitForRebaseline() {
	if t == nil {
		return
	}
	t.rebaselineWG.Wait()
}

// observeCurrentSDK records the SDK used by the current write. The SDK instance
// carries the current token, and its server URL identifies the Konnect instance
// the state belongs to. Reusing a cached SDK would keep using a rotated token.
func (t *ConfigVersionTracker) observeCurrentSDK(ctx context.Context, scope string, cp *controlPlaneConfigVersion) {
	wrapper, ok := sdkops.SDKFromContext(ctx)
	if !ok {
		return
	}
	serverURL := wrapper.GetServerURL()
	if cp.serverURL != "" && cp.serverURL != serverURL {
		// The same config scope is being used against a different Konnect
		// instance. Do not reuse the version state from the previous instance.
		cp.version = ""
		cp.changedAt = time.Time{}
		cp.fetchedAt = time.Time{}
		cp.fetchErr = nil
		cp.fetchErrRetryInterval = 0
	}
	cp.serverURL = serverURL
	if id, ok := sdkops.AIGatewayIDFromWriteScope(scope); ok {
		cp.source = newAIGatewayVersionSource(wrapper.GetAIGatewayNodesSDK(), id)
	} else if id, ok := sdkops.EventGatewayIDFromWriteScope(scope); ok {
		cp.source = newEventGatewayVersionSource(wrapper.GetEventGatewaysSDK(), id)
	} else {
		cp.source = newDPNodesVersionSource(wrapper.GetDPNodesSDK(), scope)
	}
}

// versionReadContext returns a context for a config version read that is not
// canceled when the write request is canceled or times out.
func versionReadContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), versionReadTimeout)
}

func (cp *controlPlaneConfigVersion) hasCleanBaseline() bool {
	return !cp.ownWrite && cp.writesInFlight == 0 && cp.version != "" && cp.source != nil
}

func (cp *controlPlaneConfigVersion) needsRebaseline() bool {
	return cp.ownWrite && cp.writesInFlight == 0 && cp.version != "" && cp.source != nil
}

// Forget drops what is known about the entity with the given UID.
func (t *ConfigVersionTracker) Forget(uid types.UID) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entities, uid)
}

func (t *ConfigVersionTracker) controlPlane(scope string) *controlPlaneConfigVersion {
	cp, ok := t.controlPlanes[scope]
	if !ok {
		cp = &controlPlaneConfigVersion{}
		t.controlPlanes[scope] = cp
	}
	return cp
}

// lastExternalChange returns the time of the last observed external change of the config scope's
// configuration, refreshing the config version when it is older than versionTTL.
// The returned bool is false when the config version could not be retrieved,
// in which case the error is returned too. A failed read is cached for
// versionRetryInterval instead of versionTTL, or for the Retry-After of a rate
// limit response.
func (t *ConfigVersionTracker) lastExternalChange(
	ctx context.Context,
	source versionSource,
	scope string,
) (time.Time, bool, error) {
	t.mu.Lock()
	cp := t.controlPlane(scope)
	t.observeCurrentSDK(ctx, scope, cp)
	if cp.source == nil {
		cp.source = source
	}
	if cp.source == nil {
		t.mu.Unlock()
		return time.Time{}, false, errNoVersionSource
	}
	source = cp.source
	t.mu.Unlock()

	cp.fetchMu.Lock()
	defer cp.fetchMu.Unlock()

	if changedAt, versionOK, err, cached := t.cachedExternalChange(cp); cached {
		return changedAt, versionOK, err
	}

	return t.refresh(ctx, cp, scope, source)
}

// cachedExternalChange returns the cached config version state of the scope
// when it is still fresh. The last bool reports whether the cache is fresh.
func (t *ConfigVersionTracker) cachedExternalChange(
	cp *controlPlaneConfigVersion,
) (changedAt time.Time, versionOK bool, err error, cached bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if cp.fetchedAt.IsZero() {
		return time.Time{}, false, nil, false
	}
	age := t.now().Sub(cp.fetchedAt)
	if cp.fetchErr != nil {
		// A failed read is retried after a short interval, not after the
		// whole sync period, so the scope returns to skipping quickly.
		if age < cp.fetchErrRetryInterval {
			return cp.changedAt, false, cp.fetchErr, true
		}
		return time.Time{}, false, nil, false
	}
	if age < t.versionTTL {
		return cp.changedAt, true, nil, true
	}
	return time.Time{}, false, nil, false
}

// refresh reads the config version of the config scope and records an external change when it differs from
// the previous one and the operator did not write to the config scope in between.
// The caller must hold cp.fetchMu.
func (t *ConfigVersionTracker) refresh(
	ctx context.Context,
	cp *controlPlaneConfigVersion,
	scope string,
	source versionSource,
) (time.Time, bool, error) {
	version, err := fetchExpectedConfigVersion(ctx, source)

	t.mu.Lock()
	defer t.mu.Unlock()

	// The change could have happened any time before the response, so it is
	// timestamped after it: entities checked before are considered stale.
	now := t.now()
	ownWrite := cp.ownWrite
	// A write still in flight may change the version after the response.
	cp.ownWrite = cp.writesInFlight > 0
	cp.fetchedAt = now
	if err != nil {
		log.Debug(ctrllog.FromContext(ctx), "failed to get Konnect expected config version",
			"scope", scope, "error", err.Error(),
		)
		cp.fetchErr = err
		cp.fetchErrRetryInterval = t.failedReadRetryInterval(err)
		return time.Time{}, false, err
	}

	if cp.version != "" && cp.version != version && !ownWrite {
		cp.changedAt = now
	}
	cp.fetchErr = nil
	cp.fetchErrRetryInterval = 0
	cp.version = version

	return cp.changedAt, true, nil
}

// failedReadRetryInterval returns how long a failed config version read is
// cached. A rate limit response is honored for its Retry-After, other failures
// are retried after a short interval.
func (t *ConfigVersionTracker) failedReadRetryInterval(err error) time.Duration {
	if rateLimitErr, ok := asRateLimitError(err); ok {
		return rateLimitErr.RetryAfter
	}
	return t.versionRetryInterval
}

// versionSource reads the expected config version of a config scope.
type versionSource interface {
	expectedConfigVersion(ctx context.Context) (string, error)
}

// dpNodesVersionSource reads the expected config version of a Kong Gateway control plane.
type dpNodesVersionSource struct {
	sdk            sdkkonnectgo.DPNodesSDK
	controlPlaneID string
}

// newDPNodesVersionSource returns the version source of a Kong Gateway control
// plane, or nil when sdk is nil.
func newDPNodesVersionSource(sdk sdkkonnectgo.DPNodesSDK, controlPlaneID string) versionSource {
	if sdk == nil {
		return nil
	}
	return dpNodesVersionSource{sdk: sdk, controlPlaneID: controlPlaneID}
}

func (s dpNodesVersionSource) expectedConfigVersion(ctx context.Context) (string, error) {
	resp, err := s.sdk.GetExpectedConfigVersion(ctx, s.controlPlaneID)
	if err != nil {
		return "", err
	}
	return resp.GetGetExpectedConfigVersionResponse().GetExpectedConfigVersion(), nil
}

// aiGatewayVersionSource reads the expected config version of an AI Gateway.
type aiGatewayVersionSource struct {
	sdk       sdkkonnectgo.AIGatewayNodesSDK
	gatewayID string
}

// newAIGatewayVersionSource returns the version source of an AI Gateway, or
// nil when sdk is nil.
func newAIGatewayVersionSource(sdk sdkkonnectgo.AIGatewayNodesSDK, gatewayID string) versionSource {
	if sdk == nil {
		return nil
	}
	return aiGatewayVersionSource{sdk: sdk, gatewayID: gatewayID}
}

func (s aiGatewayVersionSource) expectedConfigVersion(ctx context.Context) (string, error) {
	resp, err := s.sdk.GetAiGatewayExpectedConfigVersion(ctx, s.gatewayID)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", ErrNilResponse
	}
	return resp.AIGatewayExpectedConfigVersion.GetExpectedConfigVersion(), nil
}

// eventGatewayVersionSource reads the config version of an Event Gateway.
//
// Event Gateways have no expected-config-version endpoint: the tracker reads
// the version field of the gateway itself. The tracker only compares versions
// for equality, so the version format does not matter.
type eventGatewayVersionSource struct {
	sdk       sdkkonnectgo.EventGatewaysSDK
	gatewayID string
}

// newEventGatewayVersionSource returns the version source of an Event Gateway,
// or nil when sdk is nil.
func newEventGatewayVersionSource(sdk sdkkonnectgo.EventGatewaysSDK, gatewayID string) versionSource {
	if sdk == nil {
		return nil
	}
	return eventGatewayVersionSource{sdk: sdk, gatewayID: gatewayID}
}

func (s eventGatewayVersionSource) expectedConfigVersion(ctx context.Context) (string, error) {
	resp, err := s.sdk.GetEventGateway(ctx, s.gatewayID)
	if err != nil {
		return "", err
	}
	if resp == nil || resp.EventGatewayInfo == nil {
		return "", ErrNilResponse
	}
	return resp.EventGatewayInfo.GetVersion(), nil
}

func fetchExpectedConfigVersion(ctx context.Context, source versionSource) (string, error) {
	if source == nil {
		return "", errNoVersionSource
	}
	version, err := source.expectedConfigVersion(ctx)
	if err != nil {
		return "", err
	}
	if version == "" {
		return "", errors.New("empty expected config version")
	}
	return version, nil
}

// errNoVersionSource is returned when no expected config version source is
// available, for example when no SDK is configured.
var errNoVersionSource = errors.New("no expected config version source")

// asRateLimitError returns err as a RateLimitError when it is a Konnect rate
// limit error, keeping its Retry-After.
func asRateLimitError(err error) (RateLimitError, bool) {
	if err == nil {
		return RateLimitError{}, false
	}
	if rateLimitErr, ok := errors.AsType[RateLimitError](err); ok {
		return rateLimitErr, true
	}
	retryAfter, ok := GetRetryAfterFromRateLimitError(err)
	if !ok {
		return RateLimitError{}, false
	}
	return RateLimitError{Err: err, RetryAfter: retryAfter}, true
}

func (t *ConfigVersionTracker) record(uid types.UID) (entitySyncRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.entities[uid]
	return rec, ok
}

func (t *ConfigVersionTracker) store(uid types.UID, rec entitySyncRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entities[uid] = rec
}

// driftCheckDue reports whether the entity should be verified even when no
// control plane config version change was observed.
func (t *ConfigVersionTracker) driftCheckDue(uid types.UID, rec entitySyncRecord) bool {
	if t.driftCheckPeriod <= 0 || rec.checkedAt.IsZero() {
		return false
	}
	return !t.now().Before(rec.checkedAt.Add(t.driftCheckPeriod + t.driftJitter(uid)))
}

// driftJitter returns a deterministic per-entity offset so a large control
// plane does not verify all its entities at the same time.
func (t *ConfigVersionTracker) driftJitter(uid types.UID) time.Duration {
	maxJitter := t.driftCheckPeriod / 10
	if maxJitter <= 0 {
		return 0
	}
	sum := sha256.Sum256([]byte(uid))
	return time.Duration(binary.BigEndian.Uint64(sum[:8]) % uint64(maxJitter))
}

// syncOutcome describes what an update of a Konnect entity guarded by a syncGuard did.
type syncOutcome int

const (
	// syncOutcomeSent means the entity was sent to Konnect.
	syncOutcomeSent syncOutcome = iota
	// syncOutcomeVerified means the entity was fetched from Konnect and found in sync, so it was not sent.
	syncOutcomeVerified
	// syncOutcomeSkipped means the entity was assumed in sync with Konnect and neither fetched nor sent.
	syncOutcomeSkipped
)

// syncGuard decides, for a single update of a Konnect entity, whether the entity has to be sent to Konnect.
// A nil syncGuard always sends.
type syncGuard struct {
	tracker *ConfigVersionTracker
	source  versionSource
	uid     types.UID
	// scope is the config scope of the entity: a Kong Gateway control plane ID,
	// an AI Gateway scope returned by sdkops.AIGatewayWriteScope, or an Event
	// Gateway scope returned by sdkops.EventGatewayWriteScope.
	scope string
	// periodic is true when the update is only due to the sync period having elapsed,
	// in which case it can be skipped or verified with a GET instead of being sent.
	periodic bool
	// persisted is the sync state loaded from the entity status, when present.
	// Its hashes are unverified until a GET confirms them.
	persisted *configurationv1alpha1.SyncStatus
	// hasher computes the hashes of the update. It is keyed for secret-bearing
	// entities when sync hash keys are configured.
	hasher syncHasher
	// previousHasher, when set, verifies hashes persisted with the key that was
	// current before a key rotation.
	previousHasher *syncHasher
	// secretBearing is true when the entity payload or representation can carry
	// secret material, so only keyed hashes may be persisted in status.
	secretBearing bool
	// persistable is false for a secret-bearing entity without a configured
	// sync hash key: its unkeyed hashes must not be persisted in status.
	// The pending record is still committed to memory.
	persistable bool
	// pending is the record produced by a real PUT, or by a GET verification
	// of hashes persisted with the previous key. It is persisted in status by
	// the reconcile and committed to memory only after the status patch succeeds.
	pending *entitySyncRecord

	outcome syncOutcome
}

func (t *ConfigVersionTracker) guard(
	sdk sdkkonnectgo.DPNodesSDK,
	uid types.UID,
	controlPlaneID string,
	periodic bool,
	persisted *configurationv1alpha1.SyncStatus,
) *syncGuard {
	if t == nil || sdk == nil || controlPlaneID == "" || uid == "" {
		return nil
	}
	return &syncGuard{
		tracker:     t,
		source:      newDPNodesVersionSource(sdk, controlPlaneID),
		uid:         uid,
		scope:       controlPlaneID,
		periodic:    periodic,
		persisted:   persisted,
		persistable: true,
	}
}

// aiGatewayGuard returns the guard of an update of an AI Gateway entity. Its
// config scope is the AI Gateway, whose expected config version is read with
// sdk. The sync state of AI Gateway entities is persisted in status.sync.
func (t *ConfigVersionTracker) aiGatewayGuard(
	sdk sdkkonnectgo.AIGatewayNodesSDK,
	uid types.UID,
	gatewayID string,
	periodic bool,
	persisted *configurationv1alpha1.SyncStatus,
) *syncGuard {
	if t == nil || sdk == nil || gatewayID == "" || uid == "" {
		return nil
	}
	return &syncGuard{
		tracker:     t,
		source:      newAIGatewayVersionSource(sdk, gatewayID),
		uid:         uid,
		scope:       sdkops.AIGatewayWriteScope(gatewayID),
		periodic:    periodic,
		persisted:   persisted,
		persistable: true,
	}
}

// eventGatewayGuard returns the guard of an update of an Event Gateway entity.
// Its config scope is the Event Gateway, whose version is read with sdk. The
// sync state of Event Gateway entities is persisted in status.sync.
func (t *ConfigVersionTracker) eventGatewayGuard(
	sdk sdkkonnectgo.EventGatewaysSDK,
	uid types.UID,
	gatewayID string,
	periodic bool,
	persisted *configurationv1alpha1.SyncStatus,
) *syncGuard {
	if t == nil || sdk == nil || gatewayID == "" || uid == "" {
		return nil
	}
	return &syncGuard{
		tracker:     t,
		source:      newEventGatewayVersionSource(sdk, gatewayID),
		uid:         uid,
		scope:       sdkops.EventGatewayWriteScope(gatewayID),
		periodic:    periodic,
		persisted:   persisted,
		persistable: true,
	}
}

// withSecretBearingPayload marks the guarded entity as secret-bearing: its
// payload or Konnect representation can carry secret material.
//
// Its hashes are keyed HMAC-SHA256 digests computed with the tracker's current
// sync hash key. Without a key, the hashes are unkeyed and tracked in memory
// only: they are never persisted in status, where they could be used to brute
// force a low-entropy secret offline.
func (g *syncGuard) withSecretBearingPayload() *syncGuard {
	if g == nil {
		return nil
	}
	g.secretBearing = true
	keys := g.tracker.syncHashKeys()
	if keys.current == nil {
		g.hasher = syncHasher{}
		g.previousHasher = nil
		g.persistable = false
		return g
	}
	g.hasher = syncHasher{key: keys.current}
	g.previousHasher = nil
	if keys.previous != nil {
		g.previousHasher = &syncHasher{key: keys.previous}
	}
	g.persistable = true
	return g
}

// notSent reports whether the guarded update did not send the entity to Konnect.
func (g *syncGuard) notSent() bool {
	return g != nil && g.outcome != syncOutcomeSent
}

// skipped reports whether the guarded update neither fetched nor sent the entity.
func (g *syncGuard) skipped() bool {
	return g != nil && g.outcome == syncOutcomeSkipped
}

// invalidate drops what is known about the guarded entity, forcing it to be sent on the next update.
func (g *syncGuard) invalidate() {
	if g != nil {
		g.tracker.Forget(g.uid)
	}
}

// knownRecord returns what is known about the guarded entity and the hasher
// its hashes were computed with: the in-memory record when present, otherwise
// the record persisted in status.
func (g *syncGuard) knownRecord() (entitySyncRecord, syncHasher, bool) {
	if rec, ok := g.tracker.record(g.uid); ok {
		// Hashes computed with another key cannot be compared with the
		// current ones.
		if rec.keyID != g.hasher.keyID() {
			return entitySyncRecord{}, syncHasher{}, false
		}
		return rec, g.hasher, true
	}
	return g.recordFromStatus()
}

// recordFromStatus returns the persisted sync state as an in-memory record with
// a zero checkedAt, so the first reconcile after a restart verifies the entity
// with a GET instead of trusting it. It also returns the hasher that computed
// the persisted hashes.
//
// Missing hashes and hashes from another scheme are unverified: they produce no
// record, so the entity is sent to Konnect and recorded again. This includes
// unkeyed hashes of a secret-bearing entity, and keyed hashes computed with a
// key that is neither the current nor the previous one.
func (g *syncGuard) recordFromStatus() (entitySyncRecord, syncHasher, bool) {
	if g == nil || g.persisted == nil || g.persisted.HashVersion != SyncHashVersion || !g.persistable {
		return entitySyncRecord{}, syncHasher{}, false
	}
	payloadHash, payloadKeyed, payloadOK := parseHash(g.persisted.PayloadHash)
	reprHash, reprKeyed, reprOK := parseHash(g.persisted.RepresentationHash)
	if !payloadOK || !reprOK || payloadKeyed != reprKeyed || payloadKeyed != g.secretBearing {
		return entitySyncRecord{}, syncHasher{}, false
	}

	var hasher syncHasher
	switch keyID := g.persisted.KeyID; {
	case !payloadKeyed:
		if keyID != "" {
			return entitySyncRecord{}, syncHasher{}, false
		}
		hasher = syncHasher{}
	case keyID != "" && keyID == g.hasher.keyID():
		hasher = g.hasher
	case keyID != "" && g.previousHasher != nil && keyID == g.previousHasher.keyID():
		hasher = *g.previousHasher
	default:
		return entitySyncRecord{}, syncHasher{}, false
	}

	return entitySyncRecord{
		payloadHash: payloadHash,
		reprHash:    reprHash,
		hasReprHash: true,
		keyID:       hasher.keyID(),
	}, hasher, true
}

// pendingStatusWrite reports whether the update produced a record that must
// replace status.sync with pendingStatus. It is true after a real PUT, and
// after a GET verification of hashes persisted with the previous key.
func (g *syncGuard) pendingStatusWrite() bool {
	return g != nil && g.pending != nil
}

// pendingStatus returns the status representation of the pending record. It
// returns nil when there is no pending record, or when the record must not be
// persisted: status.sync is then cleared so it never holds hashes that do not
// describe the last write.
func (g *syncGuard) pendingStatus() *configurationv1alpha1.SyncStatus {
	if g == nil || g.pending == nil || !g.persistable {
		return nil
	}
	keyed := g.pending.keyID != ""
	status := &configurationv1alpha1.SyncStatus{
		PayloadHash: g.pending.payloadHash.format(keyed),
		HashVersion: SyncHashVersion,
		KeyID:       g.pending.keyID,
	}
	if g.pending.hasReprHash {
		status.RepresentationHash = g.pending.reprHash.format(keyed)
	}
	return status
}

// pendingRecord returns the pending in-memory record. It must be committed
// only after the status carrying the same record is persisted.
func (g *syncGuard) pendingRecord() (entitySyncRecord, bool) {
	if g == nil || g.pending == nil {
		return entitySyncRecord{}, false
	}
	return *g.pending, true
}

// upsertUnlessInSync sends the entity to Konnect using upsert, unless the guard determines that Konnect already
// has it. konnectID and payload must contain everything that upsert sends to Konnect.
// get and upsert return the Konnect representation of the entity.
func upsertUnlessInSync[E any](
	ctx context.Context,
	g *syncGuard,
	konnectID string,
	payload any,
	get func(context.Context) (*E, error),
	upsert func(context.Context) (*E, error),
) error {
	if g == nil {
		_, err := upsert(ctx)
		return err
	}

	t := g.tracker
	payloadHash, err := entityPayloadHash(g.hasher, g.scope, konnectID, payload)
	if err != nil {
		t.Forget(g.uid)
		_, err := upsert(ctx)
		return err
	}

	// Fetching the config version before sending ensures a baseline exists before
	// the first write, so that the write is attributed to the operator.
	changedAt, versionOK, versionErr := t.lastExternalChange(ctx, g.source, g.scope)
	if versionErr != nil {
		// A rate limited version read must requeue the entity instead of
		// verifying or sending it, so that the Retry-After is honored for the
		// whole config scope.
		if rateLimitErr, ok := asRateLimitError(versionErr); ok {
			return rateLimitErr
		}
	}

	rec, verifyHasher, ok := g.knownRecord()
	// Hashes persisted with the previous key are compared with hashes computed
	// with the same key, then rewritten with the current key.
	migrating := ok && verifyHasher.keyID() != g.hasher.keyID()
	comparedPayloadHash := payloadHash
	if migrating {
		if comparedPayloadHash, err = entityPayloadHash(verifyHasher, g.scope, konnectID, payload); err != nil {
			ok = false
		}
	}
	if g.periodic && ok && rec.payloadHash == comparedPayloadHash {
		logger := ctrllog.FromContext(ctx)
		// Skipping without a GET requires a successful version read. When the
		// version is unknown, verify the entity with a GET instead of sending
		// it: GETs cost Konnect much less than writes.
		if versionOK && !migrating && !t.driftCheckDue(g.uid, rec) && changedAt.Before(rec.checkedAt) {
			log.Debug(logger, "entity unchanged and no external change in Konnect, skipping update")
			g.outcome = syncOutcomeSkipped
			return nil
		}

		checkedAt := t.now()

		ent, err := get(ctx)
		switch {
		case err != nil:
			if rateLimitErr, ok := asRateLimitError(err); ok {
				return rateLimitErr
			}
			if !ErrIsNotFound(err) {
				// Without a reliable GET we cannot tell whether the entity
				// changed in Konnect. Requeue instead of sending it, because
				// the write would likely fail too.
				log.Debug(logger, "failed to verify entity in Konnect, requeueing",
					"error", err.Error(),
				)
				return err
			}
			log.Debug(logger, "entity not found in Konnect, updating it")
		case ent != nil:
			reprHash, err := representationHash(verifyHasher, ent)
			if err == nil && reprHash == rec.reprHash {
				verified := entitySyncRecord{
					payloadHash: payloadHash,
					reprHash:    reprHash,
					hasReprHash: true,
					checkedAt:   checkedAt,
					keyID:       g.hasher.keyID(),
				}
				if migrating {
					// The entity is verified with the previous key. Rewrite its
					// hashes with the current key without sending it: this is an
					// explicit verification update persisted in status.
					if verified.reprHash, err = representationHash(g.hasher, ent); err == nil {
						log.Debug(logger, "entity unchanged in Konnect, rewriting its sync hashes with the current key")
						g.pending = &verified
						g.outcome = syncOutcomeVerified
						return nil
					}
				} else {
					log.Debug(logger, "entity unchanged in Konnect, skipping update")
					t.store(g.uid, verified)
					g.outcome = syncOutcomeVerified
					return nil
				}
			}
			log.Debug(logger, "entity changed in Konnect, updating it")
		default:
			log.Debug(logger, "entity not found in Konnect, updating it")
		}
	}

	sentAt := t.now()
	ent, err := upsert(ctx)
	if err != nil || ent == nil {
		t.Forget(g.uid)
		return err
	}
	rec = entitySyncRecord{payloadHash: payloadHash, checkedAt: sentAt, keyID: g.hasher.keyID()}
	if reprHash, err := representationHash(g.hasher, ent); err == nil {
		rec.reprHash = reprHash
		rec.hasReprHash = true
	}
	// Do not advance the in-memory record before the status carrying it is
	// persisted. The caller commits it after a successful status patch.
	g.pending = &rec
	g.outcome = syncOutcomeSent
	return nil
}

// syncPayloadWithAssociations is the payload of a guarded update of an entity
// whose associations, such as consumer group membership, are reconciled
// separately from the entity: their resolved state is part of the payload so
// that the entity is sent again when they change.
type syncPayloadWithAssociations struct {
	Request      any            `json:"request"`
	Associations map[string]any `json:"associations"`
}
