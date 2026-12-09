package ops

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
)

// SyncOptions configures the skip of periodic updates of entities that are in
// sync with Konnect. A nil value always sends the entity.
type SyncOptions struct {
	// DriftCheckPeriod is the time after which an unchanged entity is verified
	// with a GET, because a change made outside the operator produces no event.
	DriftCheckPeriod time.Duration
	// HashKeys are the keys used to compute keyed hashes of secret-bearing
	// entities.
	HashKeys *SyncHashKeys
}

// syncOutcome describes what an update of a Konnect entity guarded by a syncPlan did.
type syncOutcome int

const (
	// syncOutcomeSent means the entity was sent to Konnect.
	syncOutcomeSent syncOutcome = iota
	// syncOutcomeVerified means the entity was fetched from Konnect and found in sync, so it was not sent.
	syncOutcomeVerified
	// syncOutcomeSkipped means the entity was assumed in sync with Konnect and neither fetched nor sent.
	syncOutcomeSkipped
)

// syncPlan decides, for a single update of a Konnect entity, whether the entity has to be sent to Konnect.
// The entity status is the only sync state: the plan reads it and reports the
// state to write back. A nil syncPlan always sends.
type syncPlan struct {
	// uid identifies the entity. It spreads the drift verifications over the
	// drift check period.
	uid types.UID
	// scope is the config scope of the entity: a Kong Gateway control plane ID,
	// an AI Gateway scope returned by AIGatewayWriteScope, or an Event Gateway
	// scope returned by EventGatewayWriteScope. It is part of the payload hash.
	scope string
	// periodic is true when the update is only due to the sync period having
	// elapsed, in which case it can be skipped or verified with a GET instead of
	// being sent. Any other update is always sent.
	periodic bool
	// driftCheckPeriod is the time after the last verification after which the
	// entity is verified with a GET.
	driftCheckPeriod time.Duration
	// hasher computes the hashes written to status. It is keyed for
	// secret-bearing entities when sync hash keys are configured.
	hasher syncHasher
	// previousHasher, when set, verifies hashes persisted with the key that was
	// current before a key rotation.
	previousHasher *syncHasher
	// persistable is false when the hashes of the update must not be persisted
	// in status: a secret-bearing entity without a configured sync hash key.
	persistable bool
	// known is the persisted sync state, when status holds a usable one: hashes
	// of the current hash version, computed with a known key of the expected kind.
	// It is nil otherwise, so the entity is sent.
	known *knownSyncState
	// pending is the sync state produced by a real PUT, or by a GET verification.
	// It is nil when the update was skipped.
	pending *configurationv1alpha1.SyncStatus

	outcome syncOutcome
}

// knownSyncState is the usable sync state read from the entity status.
type knownSyncState struct {
	// hasher computed the persisted hashes. It differs from the plan hasher
	// when the entity was last hashed with the previous sync hash key.
	hasher         syncHasher
	payloadHash    hash
	reprHash       hash
	lastVerifiedAt time.Time
}

// newSyncPlan returns the plan of an update of an entity in the given config
// scope, or nil when the entity cannot be identified.
func newSyncPlan(
	opts *SyncOptions,
	uid types.UID,
	scope string,
	periodic bool,
	persisted *configurationv1alpha1.SyncStatus,
	secretBearing bool,
) *syncPlan {
	if opts == nil || uid == "" || scope == "" {
		return nil
	}
	p := &syncPlan{
		uid:              uid,
		scope:            scope,
		periodic:         periodic,
		driftCheckPeriod: opts.DriftCheckPeriod,
		persistable:      true,
	}
	if secretBearing {
		// The hashes of a secret-bearing entity are keyed HMAC-SHA256 digests,
		// so a hash readable in status cannot be used to brute force a
		// low-entropy secret offline. Without a key they stay unkeyed and are
		// never persisted, which also means the entity is sent on every update.
		if keys := opts.HashKeys; keys != nil {
			p.hasher = syncHasher{key: &keys.Current}
			if keys.Previous != nil {
				p.previousHasher = &syncHasher{key: keys.Previous}
			}
		} else {
			p.persistable = false
		}
	}
	p.readStatus(persisted)
	return p
}

// readStatus reads the persisted sync state when status holds a usable one.
//
// Missing hashes and hashes from another scheme are unusable, so the entity is
// sent to Konnect and its status is written again. This also covers unkeyed
// hashes of a secret-bearing entity, and keyed hashes computed with a key that
// is neither the current nor the previous one.
func (p *syncPlan) readStatus(persisted *configurationv1alpha1.SyncStatus) {
	if persisted == nil || !p.persistable || persisted.HashVersion != SyncHashVersion {
		return
	}
	payloadHash, payloadKeyed, payloadOK := parseHash(persisted.PayloadHash)
	reprHash, reprKeyed, reprOK := parseHash(persisted.RepresentationHash)
	if !payloadOK || !reprOK || payloadKeyed != reprKeyed || payloadKeyed != p.hasher.keyed() {
		return
	}
	hasher := p.hasher
	if persisted.KeyID != hasher.keyID() {
		// Hashes of the previous key are verified with that key, then rewritten
		// with the current key.
		if p.previousHasher == nil || persisted.KeyID != p.previousHasher.keyID() {
			return
		}
		hasher = *p.previousHasher
	}
	known := &knownSyncState{
		hasher:      hasher,
		payloadHash: payloadHash,
		reprHash:    reprHash,
	}
	if persisted.LastVerifiedAt != nil {
		known.lastVerifiedAt = persisted.LastVerifiedAt.Time
	}
	p.known = known
}

// matchesPayload reports whether the request is the one whose payload hash is
// persisted in status.
func (p *syncPlan) matchesPayload(known *knownSyncState, konnectID string, payload any, payloadHash hash) bool {
	if known.hasher.keyID() == p.hasher.keyID() {
		return payloadHash == known.payloadHash
	}
	// Hashes persisted with the previous key are compared with hashes computed
	// with the same key.
	compared, err := entityPayloadHash(known.hasher, p.scope, konnectID, payload)
	return err == nil && compared == known.payloadHash
}

// driftCheckDue reports whether the entity must be verified with a GET because
// the drift window after its last verification elapsed. The window is the drift
// check period plus a deterministic per-entity offset, so a large control plane
// does not verify all its entities at the same time.
func (p *syncPlan) driftCheckDue(known *knownSyncState) bool {
	driftWindow := p.driftCheckPeriod + driftJitter(p.uid, p.driftCheckPeriod)
	return !time.Now().Before(known.lastVerifiedAt.Add(driftWindow))
}

func driftJitter(uid types.UID, driftCheckPeriod time.Duration) time.Duration {
	maxJitter := driftCheckPeriod / 10
	if maxJitter <= 0 {
		return 0
	}
	sum := sha256.Sum256([]byte(uid))
	return time.Duration(binary.BigEndian.Uint64(sum[:8]) % uint64(maxJitter))
}

// notSent reports whether the update did not send the entity to Konnect.
func (p *syncPlan) notSent() bool {
	return p != nil && p.outcome != syncOutcomeSent
}

// skipped reports whether the update neither fetched nor sent the entity.
func (p *syncPlan) skipped() bool {
	return p != nil && p.outcome == syncOutcomeSkipped
}

// invalidate drops the sync state produced by this update, so an update that
// failed after it sent or verified the entity is not recorded as in sync.
func (p *syncPlan) invalidate() {
	if p != nil {
		p.pending = nil
	}
}

// pendingStatusWrite reports whether the update produced a sync state that must
// replace status.sync. It is true after a real PUT and after a GET verification.
func (p *syncPlan) pendingStatusWrite() bool {
	return p != nil && p.pending != nil
}

// pendingStatus returns the sync state to write to status.sync. It returns nil
// when the update produced none, or when the state must not be persisted: the
// status is then cleared so it never holds unkeyed hashes of a secret-bearing
// entity.
func (p *syncPlan) pendingStatus() *configurationv1alpha1.SyncStatus {
	if p == nil || !p.persistable {
		return nil
	}
	return p.pending
}

// status returns the sync state to persist after Konnect returned the entity
// at verifiedAt. A zero reprHash is left out, so the status is unusable and the
// entity is sent again on a later update.
func (p *syncPlan) status(payloadHash, reprHash hash, verifiedAt time.Time) *configurationv1alpha1.SyncStatus {
	sync := &configurationv1alpha1.SyncStatus{
		PayloadHash:    payloadHash.format(p.hasher.keyed()),
		HashVersion:    SyncHashVersion,
		KeyID:          p.hasher.keyID(),
		LastVerifiedAt: &metav1.Time{Time: verifiedAt},
	}
	if reprHash != (hash{}) {
		sync.RepresentationHash = reprHash.format(p.hasher.keyed())
	}
	return sync
}

const aiGatewayScopePrefix = "ai-gateways/"

// AIGatewayWriteScope returns the config scope of the AI Gateway with the given ID.
func AIGatewayWriteScope(gatewayID string) string {
	return aiGatewayScopePrefix + gatewayID
}

const eventGatewayScopePrefix = "event-gateways/"

// EventGatewayWriteScope returns the config scope of the Event Gateway with the given ID.
func EventGatewayWriteScope(gatewayID string) string {
	return eventGatewayScopePrefix + gatewayID
}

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

// upsertUnlessInSync sends the entity to Konnect using upsert, unless the plan determines that Konnect already
// has it. konnectID and payload must contain everything that upsert sends to Konnect.
// get and upsert return the Konnect representation of the entity.
func upsertUnlessInSync[E any](
	ctx context.Context,
	p *syncPlan,
	konnectID string,
	payload any,
	get func(context.Context) (*E, error),
	upsert func(context.Context) (*E, error),
) error {
	if p == nil {
		_, err := upsert(ctx)
		return err
	}

	payloadHash, err := entityPayloadHash(p.hasher, p.scope, konnectID, payload)
	if err != nil {
		// Nothing can be recorded without the hash: send the entity.
		_, err := upsert(ctx)
		return err
	}

	if p.periodic && p.known != nil {
		known := p.known
		if p.matchesPayload(known, konnectID, payload, payloadHash) {
			migrating := known.hasher.keyID() != p.hasher.keyID()
			// A state hashed with the previous key is verified at once, so that
			// its hashes are rewritten with the current key.
			if !migrating && !p.driftCheckDue(known) {
				log.Debug(ctrllog.FromContext(ctx), "entity unchanged and verified recently, skipping update")
				p.outcome = syncOutcomeSkipped
				return nil
			}

			logger := ctrllog.FromContext(ctx)
			ent, err := get(ctx)
			switch {
			case err != nil:
				if rateLimitErr, ok := asRateLimitError(err); ok {
					// Honor Retry-After for the whole config scope.
					return rateLimitErr
				}
				if !ErrIsNotFound(err) {
					// Without a reliable GET we cannot tell whether the entity
					// changed in Konnect. Requeue instead of sending it, because
					// the write would likely fail too.
					log.Debug(logger, "failed to verify entity in Konnect, requeueing", "error", err.Error())
					return err
				}
				log.Debug(logger, "entity not found in Konnect, updating it")
			case ent != nil:
				reprHash, err := representationHash(known.hasher, ent)
				if err == nil && reprHash == known.reprHash {
					log.Debug(logger, "entity unchanged in Konnect, skipping update")
					p.pending = p.status(payloadHash, p.representationHash(ent), time.Now())
					p.outcome = syncOutcomeVerified
					return nil
				}
				log.Debug(logger, "entity changed in Konnect, updating it")
			default:
				log.Debug(logger, "entity not found in Konnect, updating it")
			}
		}
	}

	sentAt := time.Now()
	ent, err := upsert(ctx)
	if err != nil || ent == nil {
		return err
	}
	p.pending = p.status(payloadHash, p.representationHash(ent), sentAt)
	p.outcome = syncOutcomeSent
	return nil
}

// representationHash returns the hash of the Konnect representation of the entity.
// It is zero when the representation cannot be hashed.
func (p *syncPlan) representationHash(ent any) hash {
	reprHash, err := representationHash(p.hasher, ent)
	if err != nil {
		return hash{}
	}
	return reprHash
}

// syncPayloadWithAssociations is the payload of a guarded update of an entity
// whose associations, such as consumer group membership, are reconciled
// separately from the entity: their resolved state is part of the payload so
// that the entity is sent again when they change.
type syncPayloadWithAssociations struct {
	Request      any            `json:"request"`
	Associations map[string]any `json:"associations"`
}
