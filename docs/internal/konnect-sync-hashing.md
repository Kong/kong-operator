# Konnect Sync Hashing Contract

This document defines the canonicalization, hashing, SDK-coupling, and `hashVersion` migration contract for `status.sync` (`configurationv1alpha1.SyncStatus`) used by `ConfigVersionTracker` in `controller/konnect/ops/`.

## Scope

The sync state guard (`upsertUnlessInSync`) covers the 18 Kong Gateway configuration entity types:

- `KongService`
- `KongRoute` (`RouteJSON` and `RouteExpression`)
- `KongPluginBinding`
- `KongConsumer` (request plus resolved consumer group IDs and invalid group refs)
- `KongConsumerGroup`
- `KongUpstream`
- `KongTarget`
- `KongVault`
- `KongCACertificate`
- `KongCertificate`
- `KongSNI`
- `KongKey`
- `KongKeySet`
- `KongCredentialBasicAuth`
- `KongCredentialAPIKey`
- `KongCredentialACL`
- `KongCredentialJWT`
- `KongCredentialHMAC`

It also covers the Konnect AI Gateway and Event Gateway entity types whose generated update opts into
`ops.skipUnchangedUpdates`. Their sync state is persisted in `status.sync`, like Kong Gateway entities.
See [AI Gateway Entities](#ai-gateway-entities) and [Event Gateway Entities](#event-gateway-entities).

## Two-Layer Design

Hashing in `controller/konnect/ops/configversion_hash.go` is split into two layers:

1. **Canonical JSON encoding** (`canonicalPayloadJSON`, `canonicalRepresentationJSON`): turns strongly-typed SDK request/response structs into deterministic canonical JSON bytes.
2. **Digest computation** (`syncHasher`, `entityPayloadHash`, `representationHash`): hashes the canonical bytes, either as an unkeyed SHA-256 digest (`sha256:<hex>`) or, for secret-bearing entities, as a keyed HMAC-SHA256 digest (`hmac-sha256:<hex>`).
   See [Keyed HMAC-SHA256 Hashes](#keyed-hmac-sha256-hashes). Both digests use the same canonical bytes.

## Canonicalization Rules

Both desired payloads and Konnect representations go through JSON serialization followed by `json.Decoder` with `UseNumber()` and recursive canonicalization:

- **Recursive key sorting**: Every JSON object at every depth (including Go structs, SDK unions, nested maps such as `Plugin.Config`, and header maps) is decoded into `map[string]any` and re-encoded with `encoding/json`, which sorts object keys lexicographically.
- **Exact numeric preservation**: `json.Decoder.UseNumber()` preserves exact JSON number tokens so large `int64` values do not lose precision via `float64`.
- **Arrays keep their order**: No array is reordered, at any depth. A different order means a different payload or representation:
  - Payloads are built deterministically, so equal desired states produce equal arrays. For example, `GenerateTagsForObject` sorts tags, and `consumerSyncPayload` sorts the resolved consumer group IDs and invalid references.
  - Representations are compared with representations only, and Konnect returns arrays in the same order on PUT and GET (see below).
- **Volatile representation fields**: When hashing Konnect entity representations, the fields listed in `volatileRepresentationFields` (`created_at`) are removed from the top-level object only.
  - They are server-managed fields of the entity itself. `TestRepresentationTypesHaveTopLevelTimestampsOnly` checks that no guarded representation type has them below the top level.
  - A nested key with the same name is user data, for example a route header, a plugin `config` field, or a label, and is kept so that a change to it is detected.
  - A field missing from the list costs a PUT whenever the entity is verified with a GET, not a missed change.

### Why `updated_at` Is Hashed

`created_at` does not change after creation, so it carries no drift signal and is removed before hashing.
`updated_at` is kept, even though it is also server-managed.

Konnect does not return write-only secret fields of AI Gateway entities, neither in the update response nor in a GET.
Measured against Konnect, these fields are affected:

- `AIGatewayModelProvider`: `config.auth.headers[].value`
- `AIGatewayCertificate`: `key`
- `AIGatewayVault` (`conjur`): `config.api_key`
- `AIGatewayDatastore` (`redis-ce`): `config.password`
- `AIGatewayAuthStrategy` (`openid-connect`): `config.client_secret`

Event Gateway `sasl_plain` backend cluster authentication has the same write-only `password` property.
If `updated_at` were removed from the hash, a change to one of these fields in Konnect would be invisible to both the verification GET and the drift check: the GET response would be identical to the recorded update response, and the entity would never be sent again.
Keeping `updated_at` makes such a change visible, because every write of the entity changes it.

Measured against Konnect, for Kong Gateway, AI Gateway, and Event Gateway entities:

- Every write of an entity changes its `updated_at`. Currently this includes a no-op update.
- The update response and a following GET return the same `updated_at`, so an entity the operator just wrote stays in sync without another PUT.
- Writes the operator makes to related entities do not change the `updated_at` of the entity, for example adding or removing a consumer group member (consumer and consumer group), a key-auth credential (consumer), a route or plugin of a service (service), a plugin of a consumer group (consumer group), a target (upstream), or a key in a key set (key set).
  The same holds for AI Gateway consumer group membership and model writes, and for Event Gateway backend cluster, listener, and virtual cluster writes.

Consequences:

- Any write of the entity outside the operator that changes its `updated_at`, currently including a no-op one, causes one update. This is harmless.
- A write outside the operator in the same second as an operator write of the same entity is not detected. Kong Gateway and AI Gateway timestamps have a precision of one second; Event Gateway timestamps have microseconds.
- The rule applies uniformly to all guarded entity types. Plugin configs vary and there is no per-type check that Konnect returns every field, so a uniform rule is safer and simpler.

The hash relies on two properties only: a write that changes the entity changes its `updated_at`, and the update response and a following GET return the same `updated_at`.
It does not rely on how Konnect handles no-op updates.
Konnect currently changes only `updated_at` on a no-op update of a Kong Gateway or AI Gateway entity, and does not change the expected config version.
This is a server-side mitigation, not an API contract, and Konnect may remove it:

- If a no-op update stops changing `updated_at`, a no-op write outside the operator no longer causes an update.
- If a no-op update starts changing the expected config version, a no-op write outside the operator causes one verification GET, and the operator's own writes are still recognized by reading the version before and after each write.

### Verified Konnect PUT vs GET Behavior

Empirical PUT vs GET checks against Konnect across all guarded entity types confirm:

- After stripping `created_at`, PUT and GET responses have identical canonical representations for all guarded entity types: `updated_at` is the same on both, and no other field changes between them.
- Konnect normalizes some arrays on write, for example `protocols` sent as `["https","http"]` is stored as `["http","https"]`, and returns the normalized order on both PUT and GET.
  Other arrays, such as `tags` and `paths`, keep the request order on both. Hashes never compare a request with a response, so arrays need no sorting.
- `KeyAuth.ttl` is a live server-side countdown when set (for example `3600` on PUT, `3598` on GET two seconds later).
  Because `KongCredentialAPIKeySpec` does not expose `ttl`, operator-managed API keys omit `ttl` on both PUT and GET and match cleanly.
  Keeping `ttl` hashed ensures external TTL modifications in Konnect are detected as drift.
  If `KongCredentialAPIKeySpec` adds `ttl` support in the future, `KeyAuth.ttl` must be excluded or handled separately in representation canonicalization, accompanied by a `SyncHashVersion` bump.

## SDK-Coupling Contract and Golden Hash Tests

Payload and representation hashes are computed from the serialized JSON of `github.com/Kong/sdk-konnect-go` request and response types. This deliberately couples persisted `status.sync` digests to SDK JSON serialization (field names, `default` tags, `omitempty` behavior, and union marshaling).

To prevent silent hash drift during `sdk-konnect-go` upgrades or canonicalization refactors, `TestEntitySyncHashesPerType` in `controller/konnect/ops/configversion_tracker_entity_hashes_test.go` pins exact golden SHA-256 hashes for all 18 entity types (including both `RouteJSON` and `RouteExpression`).
It also pins keyed HMAC-SHA256 golden hashes, computed with a fixed test key, for the secret-bearing entity types (`KongPluginBinding` and `KongCertificate`), and fails when an entity type's secret-bearing classification does not match its golden fixtures.

When `TestEntitySyncHashesPerType` fails in CI:

1. Identify why the canonical JSON changed (for example an `sdk-konnect-go` default change, new serialized field, or canonicalization update).
2. Never update the golden hashes silently for a released `SyncHashVersion` without assessing the upgrade impact on existing clusters.
3. If the change alters hashes produced by an already-released `SyncHashVersion`, follow the `hashVersion` migration policy below and update the golden hashes in the same PR.

## `hashVersion` Migration Contract

`SyncHashVersion` (in `controller/konnect/ops/configversion_hash.go`) is stored alongside `payloadHash` and `representationHash` in `status.sync.hashVersion`.

- **No cross-version comparison**: `syncGuard.recordFromStatus()` rejects any persisted `SyncStatus` whose `HashVersion != SyncHashVersion`. Hashes produced by different schemes are never compared directly.
- **Default migration path (documented one-time re-sync)**: When `SyncHashVersion` is bumped (for example `"v1"` -> `"v2"`), each existing entity's persisted status is treated as unverified on the first reconcile after upgrade.
  The entity is sent to Konnect once via PUT and updated in `status.sync` with the new `SyncHashVersion` and digests.
  Subsequent reconciles return to skipping unchanged entities and GET-verifying across restarts.
- **When to consider N-1 dual-verification**: If a future breaking hash change would cause an unacceptable one-time PUT burst on large control planes, retain the N-1 canonicalizer/hasher for one release.
  GET-verify existing entities with the N-1 scheme first, then rewrite `status.sync` to the new `SyncHashVersion` without sending a PUT.
- **Release notes**: Any `SyncHashVersion` bump between releases must be noted in `CHANGELOG.md` so operators know to expect a one-time re-sync on upgrade.

## CRDs Without `status.sync`

An operator can run against CRDs that predate `status.sync`, for example after an operator upgrade without a CRD
upgrade. The API server then prunes `status.sync` from every status write, and the operator keeps the sync state
in the in-memory tracker only. This applies to every kind that persists `status.sync`, including the generated
AI Gateway and Event Gateway kinds.

- The record of a real PUT is committed to the in-memory tracker after the status patch that carries it succeeds.
  A pruned `status.sync` does not make the patch fail, so the record is committed.
- Periodic reconciles of an unchanged entity use the in-memory record: they skip the update, or verify the entity
  with a GET, as with a CRD that has `status.sync`. A skipped update, or a verification against hashes persisted
  with the current key, does not write status, so the operator does not retry the pruned `status.sync` write on
  every reconcile. A verification against hashes persisted with the previous key rewrites `status.sync` once, as
  described in [Key Rotation](#key-rotation); with a CRD without `status.sync`, that write is pruned and not
  repeated on later reconciles.
- After a restart or a leader change, there is no persisted record to verify, so each entity is sent to Konnect
  once and recorded in memory again. With a current CRD, the entity would only be verified with a GET.

`TestKongServiceSyncStatusWithoutCRDField` in `test/envtest/konnect-api-gw/` removes `status.sync` from the
`KongService` CRD and covers this behavior: one PUT on the first reconcile and after each restart, then no PUT,
GET, or status write while the entity is unchanged.

## Keyed HMAC-SHA256 Hashes

`status.sync` is readable by anyone who can read the entity, which is often a wider audience than the one that can read the Secrets the entity is built from.
An unkeyed SHA-256 digest of a payload that contains data read from a Secret lets such a reader test guesses of that data offline, which is practical for low-entropy secrets such as passwords.
The sync hashes of secret-bearing entities are therefore keyed HMAC-SHA256 digests computed with an operator-managed key.

### Secret-Bearing Entity Types

An entity type is secret-bearing when its Konnect payload can carry secret material read from a Secret that is not readable from the entity itself.
Only then does a keyed digest protect anything: a hash cannot expose more than the entity it is stored in.
`isSecretBearingSyncEntity` in `controller/konnect/ops/configversion_hmac.go` lists these types:

- `KongPluginBinding`: plugin configuration can be sourced from Secrets through the `KongPlugin` `configFrom` and `configPatches` fields. Neither the binding nor the `KongPlugin` contains these values.
- `KongCertificate`: the private key can be read from a Secret through `secretRef` and `secretRefAlt`. Inline certificates are keyed too, so the hash kind of an entity does not depend on its source type.
- Generated entities whose `skipUnchangedUpdates` update can send values read from a Secret, such as
  `AIGatewayAuthStrategy`, `AIGatewayModelProvider`, `AIGatewayDatastore`, `AIGatewayCertificate`, `AIGatewayVault`,
  `EventGatewayBackendCluster`, `EventGatewaySchemaRegistry`, and `EventGatewayTLSTrustBundle`. Their generated
  `IsKonnectSyncPayloadSecretBearing` method is derived from the `dataSources` entries in `crd-from-oas/config.yaml`.

The other guarded types keep unkeyed SHA-256 digests:

- `KongCredentialBasicAuth`, `KongCredentialAPIKey`, `KongCredentialJWT`, `KongCredentialHMAC`, and `KongKey` carry secrets, but in their own spec. Credentials created from `KongConsumer` credential Secrets get the Secret data copied into their spec as well.
  Anyone who can read their `status.sync` can read the secret itself, so a keyed digest adds no protection. If one of these types gains a reference to a Secret, it becomes secret-bearing.
- `KongCACertificate`: a CA certificate is public even when it is read from a Secret.
- `KongVault`: `spec.config` is inline on the resource and `spec.configStoreRef` only resolves to the Konnect Config Store ID (`config_store_id`), not Kubernetes Secret data.

When a new entity type is guarded by `upsertUnlessInSync`, decide whether it is secret-bearing and add the keyed golden hashes to `TestEntitySyncHashesPerType` if it is.

### Status Format

- `payloadHash` and `representationHash` use the `hmac-sha256:` prefix instead of `sha256:`. The prefix is part of the comparison: a keyed and an unkeyed digest are never compared.
- `keyID` identifies the key: the first 16 hex characters of `HMAC-SHA256(key, "kong-operator/konnect-sync-hash-key-id")`. It does not reveal the key. It is empty for unkeyed digests.
- `hashVersion` keeps identifying the canonicalization scheme only. The key is identified by `keyID`.

`syncGuard.recordFromStatus()` only accepts persisted hashes whose kind matches the entity type:
unkeyed hashes without `keyID` for unkeyed types, and keyed hashes whose `keyID` is the current or the previous key for secret-bearing types.
Anything else is unverifiable and the entity is sent to Konnect once more.

### Key Secret

The key is stored in an operator-managed Secret in the operator namespace, named by `--konnect-sync-hash-key-secret` (default `kong-operator-konnect-sync-hash-key`, environment variable `KONG_OPERATOR_KONNECT_SYNC_HASH_KEY_SECRET`):

| Data key      | Required | Description                                                                         |
|---------------|----------|-------------------------------------------------------------------------------------|
| `key`         | Yes      | The current key, at least 32 bytes. New hashes are computed with it.                |
| `previousKey` | No       | The key that was current before a rotation, at least 32 bytes. Used for migration. |

- `EnsureKonnectSyncHashKeys` in `modules/manager/konnect_sync_hash_key.go` reads the Secret before the controllers start, so the first reconcile after a restart can already verify persisted hashes.
  When the Secret does not exist, it creates one with 32 random bytes in `key`. Replicas racing to create it handle `AlreadyExists` by reading the Secret created first.
- An existing Secret is never overwritten. An invalid `key` is an error, and an invalid `previousKey` is ignored with an error log.
- The keys are read once at startup. A change to the Secret takes effect when the operator restarts.
- The created Secret carries the `--secret-label-selector` label, like the cluster CA Secret.
- RBAC: the operator already has cluster-wide `get` and `create` permissions on Secrets, so neither the generated RBAC nor the Helm chart needs a change. The chart does not manage the Secret, so `helm uninstall` keeps it and a reinstall reuses it.
- The key and the raw payloads are never logged or persisted. Logs only carry the key IDs.

### Key Unavailable

When the Secret cannot be read or created, for example because RBAC was restricted, the operator logs an error and still starts.
Secret-bearing entities then fall back to the in-memory tracker with unkeyed digests that never leave the process:
a real PUT clears `status.sync` instead of persisting unkeyed hashes, and the entities are sent to Konnect once after every restart.
Unkeyed entity types are not affected.

### Key Rotation

Rotation is explicit and needs a restart of every operator replica, for example with `kubectl rollout restart`:

- **Without a PUT burst (recommended)**: move the current `key` to `previousKey`, write 32 new random bytes to `key`, and restart the operator.
  On the first periodic reconcile, each secret-bearing entity whose `keyID` is the previous key is compared using the previous key and verified with a GET.
  When it is in sync, its hashes are rewritten with the current key without a PUT. This is a documented explicit verification status write, one per entity.
  Entities that changed in Kubernetes or drifted in Konnect are sent. Remove `previousKey` once the entities were reconciled, at the latest after the drift check period.
- **With a one-time re-sync**: replace `key`, or delete the Secret so the operator creates a new one. Every secret-bearing entity is sent to Konnect once, and its status is rewritten with the new key.

Restoring entities from a backup without the key Secret, or with a different one, behaves like the one-time re-sync.

## AI Gateway Entities

Konnect AI Gateway entities (`aiconfiguration.konghq.com`) skip unchanged periodic updates like Kong Gateway entities, with the same guard (`upsertUnlessInSync`) and canonicalization.

### Config Scopes

`ConfigVersionTracker` tracks the expected config version per config scope:

- A Kong Gateway control plane, keyed by its ID, read with `GET /v2/control-planes/{id}/expected-config-version`.
- An AI Gateway, keyed by `sdkops.AIGatewayWriteScope` (`ai-gateways/<id>`), read with `GET /v1/ai-gateways/{id}/expected-config-version`.
- An Event Gateway, keyed by `sdkops.EventGatewayWriteScope` (`event-gateways/<id>`), read from the `version` field
  of `GET /v1/event-gateways/{id}`. Event Gateways have no expected-config-version endpoint. The tracker only
  compares versions for equality, so the version format does not matter.

A write that changes an entity changes the version of its scope.
Konnect currently does not change it for a no-op write, and may not change it for a change of a field that is not sent to data planes, such as `description`.
The operator relies on neither: it recognizes its own writes by reading the version before and after each write, and the drift check verifies each entity at least once per drift check period, which detects a change that does not change the version.
The write observer transport reports writes to `/v2/control-planes/{id}`, `/v1/ai-gateways/{id}`, and
`/v1/event-gateways/{id}`, and the paths below them, to the matching scope. The operator's own writes are therefore
not mistaken for external changes.

### Version Read and Verification Failures

A periodic update whose payload hash matches the recorded hash is skipped only when the expected config version was read successfully and no external change was observed.
When the version read fails, `upsertUnlessInSync` verifies the entity with a GET instead of sending it. GETs cost Konnect much less than writes and the entity is only sent when the GET shows that it changed.
The same fallback applies to the first reconcile after a restart, where the persisted `status.sync` provides a record but the in-memory config version state is empty.

- A failed version read is cached for a short retry interval (`versionReadRetryInterval`, 5 seconds) and then retried. It is not cached for the whole sync period, so a scope returns to skipping unchanged entities quickly. At most one version read is in flight per config scope.
- A `429` from the version read or from the GET verification returns a `RateLimitError` carrying the `Retry-After` of the response. The entity is requeued and is neither verified nor sent.
- A GET `404` means the entity no longer exists in Konnect: it is sent as before.
- Any other GET error is returned so the entity is requeued. It is not sent, because the write would likely fail too.
- An update with a changed payload, or an entity without a record, is still sent when the version read fails. Only skipping and verification depend on the version read.

### Generated Guard

`ops.skipUnchangedUpdates` in `crd-from-oas/config.yaml` makes the generated `update<Entity>` function take the sync guard from `UpdateGeneratedOps`:

- The payload is the SDK update request, with the Kubernetes metadata labels.
- For entities with an ID, the GET-verification uses the GET-by-ID operation from the item path.
- The generator refuses the option unless the entity has a single `KonnectAIGateway` or `KonnectEventGateway` parent,
  a GET-by-ID operation (or a GET on the singleton path), GET and update operations returning the same schema,
  and no `ops.responseStatusFields`.
  For an entity whose immediate parent differs, such as an Event Gateway virtual cluster referenced by an
  `EventGatewayBackendCluster`, the config scope is the outermost ancestor (`KonnectEventGateway`).
- A singleton without an ID, such as `AIGatewaySetting` (`/v1/ai-gateways/{gatewayId}/settings`), is read and updated
  by its parent ID only, with the GET on its own path. The generated GET passes `nil` for the optional parameters of
  the SDK method (the settings `view`, which defaults to the stored settings). The parent ID scopes the guard, so no
  Konnect ID is part of the payload hash.
  Every settings write changes the AI Gateway expected config version, even when nothing changed, so the guard is
  what keeps a periodic reconcile from pushing a new configuration to the data planes.
- `generatedAIGatewaySyncScope` and `generatedEventGatewaySyncScope` tell `ops.Update` which entities are guarded.

### Associations

An entity with `associations`, such as the consumer groups of `AIGatewayConsumer`, needs two more hand-written helpers per association:

- `syncState<Entity><Field>` returns the resolved association state, which is part of the payload (`syncPayloadWithAssociations`). The entity is sent again when the association, or the validity of a reference, changes.
  When the state cannot be resolved, the update is not guarded and always sends.
- `enforce<Entity><Field>IfDrifted` is called when the entity was verified with a GET. It reads the association in Konnect and only writes it when it drifted.
  A skipped update does not enforce the association. A sent update enforces it like before.

### Persistence

The generator emits `status.sync` (`configurationv1alpha1.SyncStatus`) in the CRD of every entity that opts into
`ops.skipUnchangedUpdates`, together with the `GetSyncStatus` and `SetSyncStatus` methods used by `ops.Update`.
`ops.Update` reads the persisted record into the sync guard, and persists the record produced by a real PUT with the
rest of the status. After a restart or a leader change, a persisted record is verified with a GET before it is
trusted, exactly like a Kong Gateway entity.

The generator also emits `IsKonnectSyncPayloadSecretBearing`, derived from the entity's `dataSources` entries in
`crd-from-oas/config.yaml`. Entities whose payload reads any value from a Secret use keyed HMAC-SHA256 hashes;
the others use unkeyed SHA-256 hashes. `isSecretBearingSyncEntity` in
`controller/konnect/ops/configversion_hmac.go` consults the generated method.

When a CRD installed in the cluster predates the generated `status.sync` field, the API server prunes it. The operator
then falls back to the in-memory tracker: the entity is sent once after every restart instead of once per sync
period. See [CRDs Without `status.sync`](#crds-without-statussync).

The generated kinds are covered by `TestGeneratedEntitySyncHashesPerType` in
`controller/konnect/ops/configversion_tracker_generated_hashes_test.go`. It pins the unkeyed and, for secret-bearing
kinds, keyed hashes of every generated request and representation, and follows the same `hashVersion` migration
contract as `TestEntitySyncHashesPerType`.

## Event Gateway Entities

Konnect Event Gateway entities (`configuration.konghq.com`) skip unchanged periodic updates with the same guard and
canonicalization as AI Gateway entities.

### Config Version and Drift Check

For the Event Gateway entity kinds guarded here (backend clusters, listeners, virtual clusters, schema registries,
and TLS trust bundles), the gateway `version` changes on configuration writes, including a no-op write.
Two kinds do not change it:

- `EventGatewayDataPlaneCertificate`: no write changes `version`, not even a real change, and a deletion does not
  either. It is therefore not guarded in phase 1a: a certificate deleted outside the operator would not be recreated
  until the drift check (one hour by default), and a restarted data plane could fail to connect meanwhile. It stays
  on the periodic write path until a cheap existence check is added, together with `KonnectEventGateway`.
- `KonnectEventGateway` itself: its periodic update is not guarded yet.

The sync state is persisted in `status.sync`, like AI Gateway entities. After a restart or a leader change, an
unchanged entity is verified with a GET and is not written, so it does not increment `version`.

## Event Gateway Policy Chains

Konnect Event Gateway policy chains are orderings of existing policies, not entities with a sync hash. Four hand-written apply functions reconcile them:

- `EventGatewayListenerPolicyChain`
- `EventGatewayVirtualClusterPolicyChain` (cluster level)
- `EventGatewayVirtualClusterProducePolicyChain`
- `EventGatewayVirtualClusterConsumePolicyChain`

Each function GETs the complete remote chain and validates that the desired list references every remote policy ID exactly once. Konnect only reorders a complete policy set, so a partial or empty list is rejected instead of clearing the chain. When the remote order already equals the desired order, the function sends no PUT and reports that it did not write.

`ops.Update` handles that case uniformly for all four chains:

- It refreshes `Programmed` only when the condition is missing, not `True`, or observed an older generation. A GET-only check therefore does not cause a status watch loop.
- It requeues after the configured sync period. These chains are excluded from the `shouldUpdate` fast path and are checked on every reconciliation, including reference and scope watches within the sync period, so an external reorder or an incomplete remote set is detected without waiting for the period.
- A real drift is still written. The next periodic check then sends a single GET instead of a GET and a PUT.

These chains are not tracked in `ConfigVersionTracker`. The Event Gateway `version` field is not needed for them; only the periodic writes are removed.

