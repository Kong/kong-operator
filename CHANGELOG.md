# Changelog

## Table of Contents

- [Unreleased](#unreleased)
- [v2.5.0-rapid.1.0](#v250-rapid10)
- [v2.4.2](#v242)
- [v2.4.1](#v241)
- [v2.4.0](#v240)
- [v2.4.0-rapid.3.1](#v240-rapid31)
- [v2.4.0-rapid.3.0](#v240-rapid30)
- [v2.4.0-rapid.2.0](#v240-rapid20)
- [v2.4.0-rapid.1](#v240-rapid1)
- [v2.3.5](#v235)
- [v2.3.4](#v234)
- [v2.3.3](#v233)
- [v2.3.2](#v232)
- [v2.3.1](#v231)
- [v2.3.0](#v230)
- [v2.2.7](#v227)
- [v2.2.6](#v226)
- [v2.2.5](#v225)
- [v2.2.4](#v224)
- [v2.2.3](#v223)
- [v2.2.2](#v222)
- [v2.2.1](#v221)
- [v2.2.0](#v220)
- [v2.1.13](#v2113)
- [v2.1.12](#v2112)
- [v2.1.11](#v2111)
- [v2.1.10](#v2110)
- [v2.1.9](#v219)
- [v2.1.8](#v218)
- [v2.1.7](#v217)
- [v2.1.6](#v216)
- [v2.1.5](#v215)
- [v2.1.4](#v214)
- [v2.1.3](#v213)
- [v2.1.2](#v212)
- [v2.1.1](#v211)
- [v2.1.0](#v210)
- [v2.0.12](#v2012)
- [v2.0.11](#v2011)
- [v2.0.10](#v2010)
- [v2.0.9](#v209)
- [v2.0.8](#v208)
- [v2.0.7](#v207)
- [v2.0.6](#v206)
- [v2.0.5](#v205)
- [v2.0.4](#v204)
- [v2.0.3](#v203)
- [v2.0.2](#v202)
- [v2.0.1](#v201)
- [v2.0.0](#v200)
- [v1.6.2](#v162)
- [v1.6.1](#v161)
- [v1.6.0](#v160)
- [v1.5.1](#v151)
- [v1.5.0](#v150)
- [v1.4.2](#v142)
- [v1.4.1](#v141)
- [v1.4.0](#v140)
- [v1.3.0](#v130)
- [v1.2.3](#v123)
- [v1.2.2](#v122)
- [v1.2.1](#v121)
- [v1.2.0](#v120)
- [v1.1.0](#v101)
- [v1.0.3](#v103)
- [v1.0.2](#v102)
- [v1.0.1](#v101)
- [v1.0.0](#v100)
- [v0.7.0](#v070)
- [v0.6.0](#v060)
- [v0.5.0](#v050)
- [v0.4.0](#v040)
- [v0.3.0](#v030)
- [v0.2.0](#v020)
- [v0.1.1](#v011)
- [v0.1.0](#v010)

## [Unreleased]

### Added

- Operator now adds the Google Cloud Marketplace consumption tracking label `goog-partner-solution` to the pod template of every workload it creates when the operator runs on GKE. The label value is the Konnect hybrid or Kong Software listing value, depending on whether the workload consumes Konnect.
  [#7189](https://github.com/Kong/kong-operator/pull/7189)

### Fixes

- A `DataPlane` or `ControlPlane` that uses a `KonnectExtension` no longer
  rolls out briefly without the Konnect configuration (for example, the
  cluster certificate volume and the `KONG_CLUSTER_*` environment variables)
  after its spec changes.
  [#7206](https://github.com/Kong/kong-operator/pull/7206)

## [v2.5.0-rapid.1.0]

> Release date: 2026-12-18

### Breaking changes

- AI Gateway: the Redis cloud authentication secrets (AWS `secretAccessKey`,
  Azure `clientSecret` and GCP `serviceAccountJSON`) now accept a
  `SensitiveDataSource`, so they can be read from a Kubernetes Secret or stay
  inline. This covers the `AIGatewayModel` vector database and session-affinity
  Redis, the `AIGatewayModelProvider` and `AIGatewayMCPServer` token-vault
  cache, and the `AIGatewayMCPServer` session Redis.
  **On upgrade, these fields change from a string to an object. A manifest that
  sets `secretAccessKey: x` must use `secretAccessKey: {type: inline, value: x}`.
  Stored objects still decode, because a bare string reads as an inline value,
  but any update must use the object shape.**
  [#6955](https://github.com/Kong/kong-operator/pull/6955)
- `AIGatewayModel` `spec.apiSpec.api.targets` and `spec.apiSpec.model.targets`
  hold at most 64 entries, which keeps the CRD's CEL validation within the
  Kubernetes cost budget. Split a model with more targets into several models
  before upgrading.
  [#6861](https://github.com/Kong/kong-operator/pull/6861)
- `PortalIdentityProviderRequest` `spec.apiSpec.config.oidc.clientSecret` is
  now required and is an object, not a string. Change
  `clientSecret: <secret>` to `clientSecret: {type: inline, value: <secret>}`,
  or use `type: secretRef` with `secretRef` to read it from a Kubernetes
  Secret. Konnect also requires `scopes`, when set, to include `openid`.
  The Go type `PortalOIDCIdentityProviderConfig` is renamed to
  `CreateOIDCIdentityProviderConfig`.
  [#6787](https://github.com/Kong/kong-operator/pull/6787)
- The `AIGatewayAuthStrategy` CRD now matches the validation that Konnect
  already applies: key-auth entries no longer accept the read-only
  `spec.apiSpec.key-auth.config.anonymous`, `principals.directory` must match
  `^[a-zA-Z0-9_-]+$`, and openid-connect `leeway` and `timeout` must not be
  negative. Remove `anonymous` from manifests before upgrading. The Go types
  `AIGWKeyAuthGeneratedConfig*` and `AIGWOpenIDConnectGeneratedConfig*` are
  renamed to `AIGatewayAuthStrategyKeyAuthConfig*` and
  `AIGatewayAuthStrategyOpenIDConnectConfig*`.
  [#6787](https://github.com/Kong/kong-operator/pull/6787)
- A `Gateway` with a `TCP`, `TLS` or `UDP` listener on a port below 1024, or on
  8000, 8100, 8443 or 8444, and another stream listener on the Kong port the
  first one now maps to (`16384 + port`, or 17408 to 17411) keeps only one of
  them: the one its DataPlane already maps to that Kong port, otherwise the
  first in `spec.listeners`. The other one is refused with `Accepted=False`,
  `PortUnavailable` and stops receiving traffic.
  Move one of the two listeners to another port before upgrading.
  [#6847](https://github.com/Kong/kong-operator/issues/6847)
- Event Gateway: the `EventGatewaySchemaRegistry` `endpoint` and the
  `EventGatewayVirtualCluster` OAuth bearer `jwks.endpoint` must be an `http`
  or `https` URL with a host, such as `http://schema-registry:8081`. Konnect
  and gw-admin accepted any value, such as `schema-registry:8081` without a
  scheme.
  **Give such an endpoint a scheme. A stored object holding one can still be
  updated, as long as its endpoint isn't changed to another value that isn't
  such a URL; this relies on CRD validation ratcheting, on by default since
  Kubernetes 1.30.**
  [#7128](https://github.com/Kong/kong-operator/pull/7128)

### Added

- `ListenerSet` resources attached to a Gateway now report their status:
  `Accepted` (`NotAllowed`, `ParentNotAccepted`, `ListenersNotValid`),
  `Programmed`, and per-listener conditions including conflicts with a
  non-identifying message. `Gateway.status.attachedListenerSets` counts the
  accepted sets. `Gateway.status.listeners` is unchanged.
  [#6848](https://github.com/Kong/kong-operator/issues/6848)
- `KongPluginInstallation` has a new `spec.delivery` field. With `ImageVolume`, DataPlanes mount
  the plugin image directly as a Kubernetes image volume, so a plugin can contain any files and
  exceed 1 MiB. Pull credentials come from the DataPlane pod: `imagePullSecrets` set through the
  pod template, its ServiceAccount, or the node. Image volumes need Kubernetes 1.35 or later, or
  the feature gate on 1.33 and 1.34, and a container runtime that supports them. `ConfigMap`, the
  default, keeps the current behavior. Using a `KongPluginInstallation` requires the operator to
  run the KongPluginInstallation controller (`--enable-controller-kongplugininstallation`, disabled
  by default): only that controller writes the Accepted condition DataPlanes wait for. A new
  `spec.pullPolicy` field controls when the plugin image is pulled; only `Always` is supported
  for now, which is also the default.
  [#6903](https://github.com/Kong/kong-operator/pull/6903)
- The Gateway controller now watches `ListenerSet`s: creating, re-parenting or
  deleting a set refreshes the DataPlane ports of the Gateways it attaches to,
  including one that takes sets from a `Selector` and lives in another namespace.
  [#6849](https://github.com/Kong/kong-operator/issues/6849)
- The Kong Ingress Controller resolves Gateway API `ListenerSet` parents and
  listeners behind the `GWAPI_LISTENERSET` switch: routes attach to a set's
  listeners, their status is reported per parent kind, the set's TLS listeners
  are programmed with their certificate SNIs, and translation follows the
  set's ports, protocols, hostnames and Gateway tags. The switch is off by
  default: routes on a set need the ListenerSet status writer, which arrives
  with [#6848](https://github.com/Kong/kong-operator/issues/6848), and stay
  `Pending` until it lands.
  [#6850](https://github.com/Kong/kong-operator/issues/6850)
- The listeners of the `ListenerSet`s attached to a `Gateway` now get a DataPlane
  port and an ingress Service port, after the Gateway's own listeners. They use
  the same Kong port rules, and a listener that collides with a Gateway listener
  is refused with `Accepted=False` instead of serving the wrong traffic.
  [#6910](https://github.com/Kong/kong-operator/pull/6910)
- Add OLM bundle generation for the Red Hat certification. The bundle does not
  carry the AI Gateway, Event Gateway, MCP and gw-admin CRDs. To use these
  features, apply their CRDs and enable their controllers.
  [#6860](https://github.com/Kong/kong-operator/pull/6860)
- Added the `--max-concurrent-reconciles-hybrid-route-controller` flag. It
  sets the number of workers for each Hybrid Gateway route controller. The
  default is 1.
  [#6890](https://github.com/Kong/kong-operator/pull/6890)
- Added the `condition` field to `KongPlugin` and `KongClusterPlugin`. It sets the
  plugin's `condition`, an expression Kong Gateway evaluates for each request
  right before the plugin's `access` phase, skipping the plugin when it is false.
  The field is sent to Kong Gateway by the ingress controller, to Konnect through
  `KongPluginBinding`s and `HTTPRoute`/`GRPCRoute` `ExtensionRef` filters in
  hybrid gateways, and is checked by the admission webhook. Requires Kong
  Gateway 3.14 or later: 3.15 and later use CEL syntax, while 3.14 shipped the
  field as a beta using ATC syntax, which must be rewritten when upgrading.
  On older Kong Gateway versions the ingress controller skips plugins that set
  a condition and records a Warning event on them.
  [#6715](https://github.com/Kong/kong-operator/pull/6715)
- `EventGatewayVirtualClusterProducePolicyChain`s and
  `EventGatewayVirtualClusterConsumePolicyChain`s can reference their virtual
  cluster, and order policies, in another namespace, with a
  `KongReferenceGrant` in its namespace, on both `KonnectEventGateway`s and
  `OnPremEventGateway`s, as the other policy chains can. `KongReferenceGrant`
  accepts both kinds in `spec.from`. A child policy's `parentPolicyRef` naming
  a parent of another namespace is matched by namespace and name.
  [#6746](https://github.com/Kong/kong-operator/pull/6746)
- `AIGatewayAgent`s and `AIGatewayMCPServer`s can address their upstream with
  `targets` (load-balanced upstream addresses) instead of `url`, on both
  Konnect and on-prem gateways. With `targets`, the `balancer` (including
  consistent hashing), `protocol` and `path` fields are also available, and
  exactly one of `url` and `targets` must be set. Failover targets are not
  supported with the `consistent-hashing` balancer. Requires AI Gateway 2.4
  or later.
  [#6869](https://github.com/Kong/kong-operator/pull/6869)
- `AIGatewayModel` datastore references in `spec.apiSpec.{api,model}.datastores`
  accept `purpose`, the model feature that uses the datastore:
  `semantic-balancer` (the default) or `session-affinity`. It is sent to Konnect
  and to on-prem AI Gateways. The Go type of these references is now
  `AIGatewayModelDatastoreNamespacedRef`.
  [#6875](https://github.com/Kong/kong-operator/pull/6875)
- `AIGatewayModel` balancers' `sessionAffinity` Redis storage can read its
  `password` and `sentinel.password` from a Secret (`secretRef`) instead of
  setting them inline, on both Konnect and on-prem gateways.
  [#6933](https://github.com/Kong/kong-operator/pull/6933)
- `GWAdmin`: a `PodDisruptionBudget` of the gw-admin pods can be asked for in
  `spec.resources.podDisruptionBudget`, so that a node drain leaves a gw-admin
  pod serving. Its `unhealthyPodEvictionPolicy` defaults to `AlwaysAllow`: a
  gw-admin pod that isn't Ready serves nothing, and doesn't stop a drain.
  The `ValidatingAdmissionPolicy` warning about a `PodDisruptionBudget` set
  while the replica floor is lower than 2 also covers a `GWAdmin`.
  [#7025](https://github.com/Kong/kong-operator/pull/7025)
- `AIGatewayAuthStrategy` supports specifying `principals.actors` in OIDC
  authentication configuration in `spec.apiSpec.openid-connect.config.principals.actors`.
  [#7066](https://github.com/Kong/kong-operator/pull/7066)
- `OnPremEventGateway`: the last configuration gw-admin accepted of a gateway
  is stored in a `Secret` of the operator namespace. A gateway whose
  configuration can't be pushed stays on it across a restart of the operator
  and of the gw-admin pods. The `Secret` is deleted with its gateway. The
  gateway reports whether a gw-admin pod can be given it whole in its
  `Servable` condition, which a restart of the operator keeps. Two events
  tell of it: `StoreAcceptedConfigurationFailed` when the configuration
  can't be stored, and `ConfigRevisionRaised` when the revision is set above
  one a gw-admin pod holds.
  [#7078](https://github.com/Kong/kong-operator/pull/7078)
- Added the `AIGatewaySetting` CRD, which manages the settings of a
  `KonnectAIGateway`: `observability`, `budgetStatus` and `accessPolicyEngine`.
  Each AI Gateway has one set of settings; they require an AI Gateway with
  `minRuntimeVersion` 2.4 or later. Deleting the resource resets the settings
  to their defaults in Konnect only if they are owned by that resource.
  [#7007](https://github.com/Kong/kong-operator/pull/7007)
  [#7011](https://github.com/Kong/kong-operator/pull/7011)

### Changed

- The default AI Gateway DataPlane image is now `kong/kong-ai-gateway:2.4.0`
  instead of a release candidate.
  [#7154](https://github.com/Kong/kong-operator/pull/7154)
- `GatewayClass` `status.supportedFeatures` is now always populated, since
  the field is standard in Gateway API since v1.4 and no longer experimental.
  The `--enable-gateway-api-experimental` flag is kept for future experimental
  features, but currently has no effect.
  [#7134](https://github.com/Kong/kong-operator/pull/7134)
- The operator now uses the public Konnect SDK (`sdk-konnect-go` v0.96.0).
  `AIGatewayAgent` and `AIGatewayMCPServer` no longer require
  `spec.apiSpec.config.url`, and `PortalCustomization` gains
  `spec.apiSpec.theme.borderRadius`.
  [#7138](https://github.com/Kong/kong-operator/pull/7138)
- Hybrid Gateway route controllers now reconcile routes affected by an
  `EndpointSlice` change before other queued routes. Backend endpoint changes
  thus reach Konnect targets without waiting for the queue to drain. To
  turn this off, set `--enable-hybrid-gateway-endpointslice-priority=false`.
  [#6886](https://github.com/Kong/kong-operator/pull/6886)
- Konnect: Kong Gateway entities are no longer PUT to Konnect on every sync
  period. The operator sends a PUT only when the entity's desired state changes
  in Kubernetes, including referenced objects such as KongPlugins and Secrets.
  Otherwise it polls the control plane's expected config version once per sync
  period. When the version changes because of a write the operator didn't make,
  it GETs each entity and sends a PUT only if the entity drifted.
  [#6741](https://github.com/Kong/kong-operator/pull/6741)
- Konnect: the per-entity sync state is now persisted in the status of Kong
  Gateway configuration entities. After a restart or leader change the
  operator verifies unchanged entities with a GET instead of sending one PUT
  per entity, while keeping the in-memory tracker as the fast path.
  [#6768](https://github.com/Kong/kong-operator/pull/6768)
- Konnect: AI Gateway entities are no longer sent to Konnect on every sync
  period. Like Kong Gateway entities, they are sent only when their desired
  state, including the consumer group membership of `AIGatewayConsumer`s,
  changes, or when the AI Gateway expected config version shows a change made
  outside the operator.
  [#6841](https://github.com/Kong/kong-operator/pull/6841)
- Konnect: unchanged Event Gateway backend clusters, listeners, virtual
  clusters, schema registries, and TLS trust bundles are no longer written on
  every sync period. The operator reads the Event Gateway `version` at most
  once per sync period and verifies each entity periodically to revert drift
  made outside the operator.
  [#6951](https://github.com/Kong/kong-operator/pull/6951)
- Konnect: Event Gateway listener, cluster-level, produce, and consume policy
  chains are no longer PUT to Konnect on every sync period. The operator
  compares the complete remote order with the desired one and writes only when
  they differ. An unchanged chain keeps `Programmed` current and is checked
  again after the sync period.
  [#6943](https://github.com/Kong/kong-operator/pull/6943)
- Konnect: the sync state of AI Gateway and Event Gateway entities is now
  persisted in `status.sync`. After a restart or leader change the operator
  verifies unchanged entities with a GET instead of sending one PUT per
  entity. Entities whose payload reads a value from a `Secret` use keyed
  HMAC-SHA256 hashes, like the Kong Gateway secret-bearing entities.
  [#6954](https://github.com/Kong/kong-operator/pull/6954)
- Konnect: the sync state persisted in the status of `KongPluginBinding`s and
  `KongCertificate`s, whose payload can carry data read from `Secret`s, uses
  keyed HMAC-SHA256 hashes, so the status cannot be used to guess that data.
  The key is stored in an operator-managed `Secret` named by
  `--konnect-sync-hash-key-secret`, created on first start, and can be rotated
  without a PUT of every entity by moving it to the `previousKey` data key.
  [#6833](https://github.com/Kong/kong-operator/pull/6833)
- A `TCP`, `TLS` or `UDP` `Gateway` listener on a port below 1024, or on a port
  Kong itself uses (8000, 8100, 8443, 8444), now gets a Kong port computed from
  its listener port alone: `16384 + port` below 1024, and 17408 to 17411 for
  Kong's own ports. These listeners move once to their new Kong port on
  upgrade, which rolls the DataPlane Pods once; the Service port is unchanged.
  `KONG_PORT_MAPS` is now ordered by Kong port, so a Gateway whose listener
  port order differs from its Kong port order also rolls its Pods once.
  A stream listener on a `Gateway` listener port from 16385 to 17411 that
  another listener already maps to is refused with `Accepted=False`,
  `PortUnavailable`. A `ListenerSet` listener refused the same way gets no
  status entry, so the refusal is silent until ListenerSets get status.
  [#6847](https://github.com/Kong/kong-operator/issues/6847),
  [#6848](https://github.com/Kong/kong-operator/issues/6848)
- Konnect: `KongVault` now uses the control plane config version tracker and
  persists sync state in `status.sync`, skipping periodic PUT requests for
  unchanged vaults and verifying them with a GET across restarts or leader
  changes.
  [#6828](https://github.com/Kong/kong-operator/pull/6828)
- `AIGatewayModel` Gemini targets no longer require
  `spec.apiSpec.model.targets[].config.gemini.gcpEnvironment.apiEndpoint`.
  When it is unset, the data plane derives the Vertex AI endpoint from
  `locationID`, on both Konnect and on-prem gateways. This needs AI Gateway
  2.4 or later data planes: set `apiEndpoint` for older ones, because
  Konnect accepts a target without it regardless of the gateway's
  `minRuntimeVersion`.
  [#6920](https://github.com/Kong/kong-operator/pull/6920)
- `OnPremEventGateway`: an invalid object stops the push of its gateway, which
  stays on the last configuration gw-admin accepted. An object whose `Secret`
  is missing is no longer sent with the value it had, nor is one being
  deleted that lost a `KongReferenceGrant` it needs: it stops the push until
  what uses it is deleted or changed. A configuration gw-admin refuses is
  handled like an invalid object: the objects gw-admin names report
  `Programmed=False`. The entities the last configuration
  accepted uses, and those a gw-admin pod still serves, stay protected from
  deletion along with those the current objects use.
  [#7078](https://github.com/Kong/kong-operator/pull/7078)
- `GWAdmin`: update the default gw-admin image to `kong/kong-gw-admin-cp:1.0.1`.
  [#7126](https://github.com/Kong/kong-operator/pull/7126)

### Fixes

- `KongPluginInstallation` retries a failed plugin image fetch with backoff,
  logs the error, and emits an event on the resource. Updating the referenced
  pull Secret now triggers a reconcile, so rotated credentials recover the
  installation without a restart.
  [#7131](https://github.com/Kong/kong-operator/issues/7131)
- AI Gateway, Event Gateway and Konnect entities no longer lose or move fields
  when a string value equals the name of a sibling field, both in the Konnect
  requests and in the on-prem AI Gateway configuration. Only real union types
  are rewritten to the Konnect shape now. Before this fix, a `name` or
  `displayName` of `config` dropped an `AIGatewayAuthStrategy`'s `config`, and
  an `AIGatewayMCPServer` session with `strategy: client` lost its
  `client.secrets`, which the on-prem `ai-mcp-proxy` plugin rejects.
  [#7089](https://github.com/Kong/kong-operator/issues/7089)
- Fix an operator restart makes `DataPlane`s return `404` for all routes for
  one sync period because configs without routes were pushed after the restart.
  [#7107](https://github.com/Kong/kong-operator/pull/7107)
- A route `parentRef` with an explicitly empty `group` keeps being served and
  is now read the same way by every component: it inherits Gateway tags, counts
  in the operator's `attachedRoutes`, and appears in BackendTLSPolicy ancestors
  and in hybrid mode. This changes in v3.0, when an empty `group` will be the
  core group as the Gateway API defines it and will no longer attach the route
  to a `Gateway`; omitting `group` stays valid.
  [#7002](https://github.com/Kong/kong-operator/pull/7002)
  [#7000](https://github.com/Kong/kong-operator/issues/7000)
- KIC picks the TLS mode of a `TLSRoute` per listener hostname: a route
  attached to both a Terminate and a Passthrough listener now emits separate
  `tls` and `tls_passthrough` routes instead of sending every hostname through
  one mode. A `sectionName` parentRef still pins the mode.
  [#3511](https://github.com/Kong/kubernetes-ingress-controller/issues/3511)
- KIC with `--watch-namespaces` no longer retries a route forever when a
  `parentRef` names a Gateway, or a ListenerSet or its Gateway, in a namespace
  it does not watch: that parent is treated as absent. A KIC instance also no
  longer removes another instance's route status for such a parent.
  [#6850](https://github.com/Kong/kong-operator/issues/6850)
- `HTTPRoute` and `Ingress` paths with the `Exact` or `PathPrefix` match type
  now match literally when they contain regex metacharacters such as `.`, `(`,
  `)`, `*`, `+` or `$`.
  [#6966](https://github.com/Kong/kong-operator/pull/6966)
- Konnect: changes made outside the operator to write-only secret fields of
  AI Gateway entities, such as a model provider auth header value or a
  certificate key, are now detected and reverted. Representation hashes now
  include `updated_at`, which every Konnect write changes even when the secret
  field itself is not returned by a GET.
  [#6916](https://github.com/Kong/kong-operator/issues/6916)
- Konnect: the membership of a `KonnectGatewayControlPlane` group is only sent
  to Konnect when it differs from the current membership. An unchanged group
  is no longer PUT on every sync period, so its expected config version stays
  the same and its data planes no longer resync periodically.
  [#6945](https://github.com/Kong/kong-operator/pull/6945)
- Konnect: when the expected config version of a Kong Gateway control plane
  or AI Gateway cannot be read, unchanged entities are now verified with a GET
  instead of being sent to Konnect. A failed version read is retried after a
  short backoff, rate limits requeue with their `Retry-After`, and a GET error
  other than `404` requeues instead of sending the entity.
  [#6942](https://github.com/Kong/kong-operator/pull/6942)
- `Gateway` listeners with the same hostname on different ports, such as
  `HTTP` on 80 and `HTTPS` on 443, are no longer reported as
  `Conflicted=True`, `HostnameConflict`, and are now `Accepted=True`. On
  hybrid (Konnect) Gateways, routes attached to these listeners are now
  accepted and programmed in Konnect. Listeners now conflict on hostname only
  when they also share port and protocol, as the Gateway API specifies.
  [#6846](https://github.com/Kong/kong-operator/issues/6846)
- Hybrid Gateway route controllers no longer reconcile all routes after each
  periodic Konnect sync. They now ignore updates of generated Kong entities
  in which only the `lastTransitionTime` of a condition changed.
  [#6885](https://github.com/Kong/kong-operator/pull/6885)
- `AIGatewayModel` refuses a target that sets both `upstreamURL` and
  `upstreamBaseURL`, which are mutually exclusive, instead of failing when it
  is sent to Konnect. `llama2` and `vllm` targets, which require `upstreamURL`
  and ignore `upstreamBaseURL`, are unaffected.
  [#6861](https://github.com/Kong/kong-operator/pull/6861)
- Event Gateway CRDs refuse the lists Konnect and gw-admin refuse: an empty
  list where an item is required (e.g. `bootstrapServers: []` or ACL
  `rules: []`), more items than allowed, and items outside the enum, pattern
  or length of the API (e.g. a bootstrap server without a port or
  `tlsVersions: [tls11]`). `EventGatewayListener` `ports` holds at most 64
  entries, and an integer port must be between 1 and 65535. A stored object
  holding a refused value can't change the list holding it until the value is
  fixed.
  [#6823](https://github.com/Kong/kong-operator/pull/6823)
- Event Gateway CRDs and `KonnectEventGateway` refuse the names Konnect
  refuses: a name must start and end with a letter or a digit, non-ASCII
  included, and contain only those, spaces and `_ - . : / + '` (e.g. `bc!` or
  a one-character name is refused). An inline sensitive value
  (`type: inline`), such as a static key, a trust bundle CA, a schema registry
  password or a TLS certificate or key, must not be empty.
  [#6826](https://github.com/Kong/kong-operator/pull/6826)
- Event Gateway CRDs: a union refuses a member other than the one its `type`
  names, such as an `encrypt` block in a `modifyHeaders` policy, which was
  ignored, and refuses a missing member that has required fields or is itself
  a value, such as `paths` of type `expression` without an `expression`. A
  value that names a sibling key, such as a SASL username `password` or a
  topic alias `topic`, no longer breaks the conversion of its entity.
  [#6830](https://github.com/Kong/kong-operator/pull/6830)
- Event Gateway CRDs: a string is only as long as the API allows. Inline
  schemas, expressions such as conditions or `principalMapping`, CA bundles
  and inline sensitive values are no longer capped at 253 or 4096 characters.
  [#6863](https://github.com/Kong/kong-operator/pull/6863)
- Event Gateway CRDs refuse three specs that can't work:
  - an inline static key that isn't a 256-bit key: Konnect refuses it, and
    keg refuses the whole configuration it is in;
  - a change of the type of a policy once it has been created in Konnect,
    which Konnect refuses;
  - `0.0.0.0` or `::` next to other listener addresses.

  An `OnPremEventGateway` no longer pushes a static key from a Secret that
  isn't a 256-bit key: the key reports it, and stops the push.
  [#6891](https://github.com/Kong/kong-operator/pull/6891)
- Event Gateway listeners and listener policies keg can't run are no longer
  sent:
  - a port must be from 1 to 65535, and a range of ports must not start after
    it ends; the CRD checks string ports, now written without leading zeros;
  - two listeners of a gateway can't share a port on overlapping addresses:
    the same address however written, `::`, or `0.0.0.0` for IPv4;
  - two policies of a listener can't both forward by port mapping, even
    disabled, as keg runs only the first.

  Of two that clash, the one already sent with that port or port mapping, or
  else the oldest, is sent. The other one reports why with the reason
  `Invalid`, and is sent once the clash goes. Two that clash and were both
  sent stay as they are. On Konnect, the ports and addresses of a listener,
  and how a policy forwards, can't change once it is in Konnect, nor the
  gateway of a listener: create a new one instead. Two listeners created
  within the same second can both reach Konnect. On an `OnPremEventGateway`,
  a listener or a policy never sent is only left out, with the policies and
  policy chain of the listener, or from the policy chain listing the policy;
  one already sent, or with ports keg can't read, stops the push.
  [#6996](https://github.com/Kong/kong-operator/pull/6996)
- Event Gateway entities that Konnect refuses or keg can't run are no longer
  sent, and report why with the reason `Invalid`: a certificate, key or CA
  that isn't PEM, a virtual cluster letting clients in anonymously on a
  backend cluster that doesn't allow it, and an ACL policy on a virtual
  cluster with `aclMode: passthrough`. On an `OnPremEventGateway`, a
  certificate, key or CA that isn't PEM, or one of these virtual clusters or
  policies already sent, stops the push until it is fixed (an ACL policy and
  its `passthrough` virtual cluster both already sent stay as they are).
  On Konnect, an entity already in Konnect whose change isn't sent no longer
  holds back its child entities: they are sent against the version Konnect
  holds.
  [#7098](https://github.com/Kong/kong-operator/pull/7098)
- The operator now checks the Event Gateway entities of a `KonnectEventGateway`
  for duplicate values before sending them to Konnect, as it already does for
  an `OnPremEventGateway`. Konnect rejects these duplicates within a gateway:
  - two entities of the same kind with the same name (for example two
    `EventGatewayStaticKey` objects both named `orders-key`),
  - two `EventGatewayVirtualCluster` objects with the same DNS label,
  - two policies with the same name, of any policy kind.

  Instead of sending the duplicate and getting an error back from Konnect, the
  operator marks it `Programmed=False` with reason `Invalid` and a message
  naming the object that already uses the value. The value stays with the
  object already in Konnect, or else with the oldest one that can be sent. The
  duplicate is sent once the value is free, for example after the other object
  is renamed or deleted.
  [#7120](https://github.com/Kong/kong-operator/pull/7120)
- The operator no longer sends a `KonnectEventGateway` or one of its Event
  Gateway entities whose labels Konnect would reject. Konnect takes at most 50
  labels per entity, including the 8 the operator adds (such as `k8s-uid` and
  `managed-by`), so an object with more than 42 labels of its own was sent and
  rejected. It is now marked `Programmed=False` with reason `Invalid` and a
  message telling how many labels to remove.
  [#7130](https://github.com/Kong/kong-operator/pull/7130)
- The admission webhook no longer fails or wrongly rejects changes while
  another `Gateway` is starting, for example `KongPlugin` changes failing with
  `internal validation error`. It now validates against a Kong Gateway that
  already received its configuration and license, instead of one still
  waiting for its first sync.
  [#6808](https://github.com/Kong/kong-operator/pull/6808)
- Deleting a Konnect entity whose `controlPlaneRef` was never resolved, for
  example one that references a Control Plane Group or a Control Plane that was
  never programmed, no longer hangs on the `gateway.konghq.com/konnect-cleanup`
  finalizer.
  [#6755](https://github.com/Kong/kong-operator/pull/6755)
- With several on-prem `Gateway`s, the admission webhook accepts a
  `KongPlugin` or `KongClusterPlugin`, or a change to a `Secret` they use, when
  any of the Kong Gateways accepts it. Before, it validated against one
  Gateway picked at random and could reject a plugin meant for another
  Gateway, for example a custom plugin installed on only one of them.
  Gateways that are still starting, or have no running data plane, are only
  used when no ready Gateway can validate.
  [#6893](https://github.com/Kong/kong-operator/pull/6893)
- The operator now creates the configured cluster CA `Secret` before the
  manager starts when the `Secret` is missing. This enables certificate issuance
  and metrics scraping for installations such as OLM that cannot create the
  `Secret` in advance. Existing `Secret`s are never overwritten.
  [#6728](https://github.com/Kong/kong-operator/pull/6728)
- `OnPremEventGateway`: a status the operator computed for an entity is no
  longer written to another entity of the same name created since. A static
  key deleted and created again no longer gets the fingerprint of the value
  of the one it replaces, which stopped the push of its gateway for good.
  [#6764](https://github.com/Kong/kong-operator/pull/6764)
- Konnect entities: a 4xx error that the Konnect SDK does not declare, no longer
  puts the per-request trace ID in the `Programmed` condition.
  [#6797](https://github.com/Kong/kong-operator/pull/6797)
- Konnect entities: when an entity is not found in Konnect and cannot be
  created again because its parent no longer exists in Konnect, the operator
  sets the `Programmed` condition to `False` with the `ParentNotFound` reason.
  [#6798](https://github.com/Kong/kong-operator/pull/6798)
- `AIGatewayModelProvider`: a `gemini` provider with GCP workload identity
  federation now works. On-prem, the operator no longer drops the auth JSON
  and the AWS credentials from the rendered configuration. On Konnect, the
  operator no longer rejects the configuration.
  [#6801](https://github.com/Kong/kong-operator/pull/6801)
- `KegDataPlane`: revoking the `KongReferenceGrant` that lets a data plane of
  another namespace reference its `KonnectEventGateway` or
  `OnPremEventGateway` now also deletes the client certificate `Secret`s the
  operator created for it: the Automatic ones and, for an
  `OnPremEventGateway`, the copies of a Manual one. A `KongReferenceGrant`
  letting the `EventGatewayDataPlaneCertificate`s of that namespace reference
  the gateway still trusts any certificate they register: revoking the data
  planes of a namespace takes deleting that grant too.
  [#6762](https://github.com/Kong/kong-operator/pull/6762), [#6806](https://github.com/Kong/kong-operator/pull/6806)
- An explicit `maxRequestBodySize: 0` (unlimited) on `AIGatewayAgent`,
  `AIGatewayMCPServer` and `AIGatewayModel` is now sent to Konnect and on-prem
  AI Gateways. Before, the operator dropped it, and the 8 MiB default applied.
  [#6788](https://github.com/Kong/kong-operator/pull/6788)
- Reconciles no longer fail with `expected objects with types from the same
  schema` when a CRD the operator manages changes while it compares an object
  with its desired state, for example at startup or during a CRD upgrade. This
  affected the `DataPlane` `Deployment`, `Service` and status, hybrid gateway
  Kong entities, gw-admin, MCP servers, and the status of `OnPremEventGateway`s
  and `OnPremAIGateway`s.
  [#6895](https://github.com/Kong/kong-operator/pull/6895)
- `OnPremEventGateway`: an entity being deleted that can't be read no longer
  stops the push that releases it once nothing of its gateway references it,
  for example a static key deleted with its `Secret` and the policies using
  it, as when their namespace is deleted.
  [#7026](https://github.com/Kong/kong-operator/pull/7026)
- The operator now retries removing the `gateway-operator.konghq.com/wait-for-owner`
  finalizer from DataPlane-owned resources when the object was modified
  concurrently, instead of failing the reconcile with a conflict error.
  [#6790](https://github.com/Kong/kong-operator/pull/6790)
- Konnect: a rate limited (`429`) create, update or delete of a Konnect entity
  no longer makes the operator retry in a tight loop. The `Programmed`
  condition message held the body of the response, which has the remaining wait
  and a trace ID that change on each attempt. Each status update then started a
  new reconcile at once, so the operator sent about 85 requests a second and
  ignored the `Retry-After` wait. The message is now the same on each attempt.
  A `429` that Konnect sends as `application/problem+json`, which the SDK
  returns as a `TooManyRequestsError`, is now also treated as rate limited, so
  the operator waits for `Retry-After` for it.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
- Konnect: the `Programmed` condition message no longer holds the trace ID of
  the failed request for an `Unauthorized`, `Forbidden`, `Gone`,
  `PreconditionFailed`, `UnsupportedMediaType`, `NotImplemented` or
  `APISlugConflict` error from Konnect. The trace ID differs on each attempt.
  Each status update then started a new reconcile at once, so the operator
  sent requests in a tight loop. The message is now the same on each attempt.
  The trace ID stays in the operator logs.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
- Konnect: the error in the `operation in Konnect API failed` log line now
  ends with the trace ID of the Konnect response (its `x-trace-id` header), for
  example `(trace ID: 0123abcd)`. A user can give it to support. The trace ID is
  not in the `Programmed` condition message.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
- `OnPremEventGateway`: a gateway whose gw-admin pod holds a newer revision
  than its status records is pushed again at a higher revision.
  [#7078](https://github.com/Kong/kong-operator/pull/7078)

## [v2.4.2]

> Release date: 2026-12-23

### Added

- On GKE, the Operator adds the Google Cloud Marketplace consumption tracking
  label `goog-partner-solution` to the Pod templates of the workloads it creates.
  The label uses the Konnect hybrid or Kong Software listing value, depending
  on whether the workload consumes Konnect. Adding the label to an existing
  Deployment's Pod template can replace its Pods during rollout.
  [#7189](https://github.com/Kong/kong-operator/pull/7189)
  [#7200](https://github.com/Kong/kong-operator/pull/7200)

## [v2.4.1]

> Release date: 2026-12-22

### Changed

- Konnect: Kong Gateway entities are no longer PUT to Konnect on every sync
  period. The operator sends a PUT only when the entity's desired state changes
  in Kubernetes, including referenced objects such as KongPlugins and Secrets.
  Otherwise it polls the control plane's expected config version once per sync
  period. When the version changes because of a write the operator didn't make,
  it GETs each entity and sends a PUT only if the entity drifted.
  [#6741](https://github.com/Kong/kong-operator/pull/6741)
  [#6809](https://github.com/Kong/kong-operator/pull/6809)
- `GWAdmin`: update the default gw-admin image to `kong/kong-gw-admin-cp:1.0.1`.
  [#7126](https://github.com/Kong/kong-operator/pull/7126)
  [#7142](https://github.com/Kong/kong-operator/pull/7142)

### Fixes

- `OnPremEventGateway`: an entity being deleted that can't be read no longer
  stops the push that releases it once nothing of its gateway references it,
  for example a static key deleted with its `Secret` and the policies using
  it, as when their namespace is deleted.
  [#7026](https://github.com/Kong/kong-operator/pull/7026)
  [#7183](https://github.com/Kong/kong-operator/pull/7183)
- Deleting a Konnect entity whose `controlPlaneRef` was never resolved, for
  example one that references a Control Plane Group or a Control Plane that was
  never programmed, no longer hangs on the `gateway.konghq.com/konnect-cleanup`
  finalizer.
  [#6755](https://github.com/Kong/kong-operator/pull/6755)
  [#7180](https://github.com/Kong/kong-operator/pull/7180)
- `Gateway` listeners with the same hostname on different ports, such as
  `HTTP` on 80 and `HTTPS` on 443, are no longer reported as
  `Conflicted=True`, `HostnameConflict`, and are now `Accepted=True`. On
  hybrid (Konnect) Gateways, routes attached to these listeners are now
  accepted and programmed in Konnect. Listeners now conflict on hostname only
  when they also share port and protocol, as the Gateway API specifies.
  [#6889](https://github.com/Kong/kong-operator/pull/6889)
  [#7178](https://github.com/Kong/kong-operator/pull/7178)
- Reconciles no longer fail with `expected objects with types from the same
  schema` when a CRD the operator manages changes while it compares an object
  with its desired state, for example at startup or during a CRD upgrade. This
  affected the `Deployment`, `Service` and status of `AIGatewayDataPlane`s,
  `KegDataPlane`s and gw-admin, MCP server data planes, hybrid gateway Kong
  entities, and the status of `OnPremEventGateway`s and `OnPremAIGateway`s.
  [#6895](https://github.com/Kong/kong-operator/pull/6895)
  [#7177](https://github.com/Kong/kong-operator/pull/7177)
- The operator now retries removing the `gateway-operator.konghq.com/wait-for-owner`
  finalizer from DataPlane-owned resources when the object was modified
  concurrently, instead of failing the reconcile with a conflict error.
  [#6790](https://github.com/Kong/kong-operator/pull/6790)
  [#7174](https://github.com/Kong/kong-operator/pull/7174)
- `KongPluginInstallation` retries a failed plugin image fetch with backoff,
  logs the error, and emits an event on the resource. Updating the referenced
  pull Secret now triggers a reconcile, so rotated credentials recover the
  installation without a restart.
  [#7139](https://github.com/Kong/kong-operator/pull/7139)
  [#7161](https://github.com/Kong/kong-operator/pull/7161)
- AI Gateway, Event Gateway and Konnect entities no longer lose or move fields
  when a string value equals the name of a sibling field, both in the Konnect
  requests and in the on-prem AI Gateway configuration. Only real union types
  are rewritten to the Konnect shape now. Before this fix, a `name` or
  `displayName` of `config` dropped an `AIGatewayAuthStrategy`'s `config`, and
  an `AIGatewayMCPServer` session with `strategy: client` lost its
  `client.secrets`, which the on-prem `ai-mcp-proxy` plugin rejects.
  [#7089](https://github.com/Kong/kong-operator/pull/7089)
  [#7168](https://github.com/Kong/kong-operator/pull/7168)
- Konnect: the membership of a `KonnectGatewayControlPlane` group is only sent
  to Konnect when it differs from the current membership. An unchanged group
  is no longer PUT on every sync period, so its expected config version stays
  the same and its data planes no longer resync periodically.
  [#6945](https://github.com/Kong/kong-operator/pull/6945)
  [#6953](https://github.com/Kong/kong-operator/pull/6953)
- The admission webhook no longer fails or wrongly rejects changes while
  another `Gateway` is starting, for example `KongPlugin` changes failing with
  `internal validation error`. It now validates against a Kong Gateway that
  already received its configuration and license, instead of one still
  waiting for its first sync.
  [#6808](https://github.com/Kong/kong-operator/pull/6808)
  [#7069](https://github.com/Kong/kong-operator/pull/7069)
- With several on-prem `Gateway`s, the admission webhook accepts a
  `KongPlugin` or `KongClusterPlugin`, or a change to a `Secret` they use, when
  any of the Kong Gateways accepts it. Before, it validated against one
  Gateway picked at random and could reject a plugin meant for another
  Gateway, for example a custom plugin installed on only one of them.
  Gateways that are still starting, or have no running data plane, are only
  used when no ready Gateway can validate.
  [#6893](https://github.com/Kong/kong-operator/pull/6893)
  [#7069](https://github.com/Kong/kong-operator/pull/7069)
- Konnect: when the expected config version of a Kong Gateway control plane
  cannot be read, unchanged entities are now verified with a GET instead of
  being sent to Konnect. A failed version read is retried after a short
  backoff, rate limits requeue with their `Retry-After`, and a GET error other
  than `404` requeues instead of sending the entity.
  [#6942](https://github.com/Kong/kong-operator/pull/6942)
  [#7046](https://github.com/Kong/kong-operator/pull/7046)
- `AIGatewayModelProvider`: a `gemini` provider with GCP workload identity
  federation now works. On-prem, the operator no longer drops the auth JSON
  and the AWS credentials from the rendered configuration. On Konnect, the
  operator no longer rejects the configuration.
  [#6801](https://github.com/Kong/kong-operator/pull/6801)
  [#6804](https://github.com/Kong/kong-operator/pull/6804)
- `OnPremEventGateway`: a status the operator computed for an entity is no
  longer written to another entity of the same name created since. A static
  key deleted and created again no longer gets the fingerprint of the value
  of the one it replaces, which stopped the push of its gateway for good.
  [#6764](https://github.com/Kong/kong-operator/pull/6764)
  [#6794](https://github.com/Kong/kong-operator/pull/6794)
- Konnect entities: a 4xx error that the Konnect SDK does not declare, no longer
  puts the per-request trace ID in the `Programmed` condition.
  [#6797](https://github.com/Kong/kong-operator/pull/6797)
  [#6817](https://github.com/Kong/kong-operator/pull/6817)
- Konnect entities: when an entity is not found in Konnect and cannot be
  created again because its parent no longer exists in Konnect, the operator
  sets the `Programmed` condition to `False` with the `ParentNotFound` reason.
  [#6798](https://github.com/Kong/kong-operator/pull/6798)
  [#6818](https://github.com/Kong/kong-operator/pull/6818)
- Hybrid Gateway route controllers no longer reconcile all routes after each
  periodic Konnect sync. They now ignore updates of generated Kong entities
  in which only the `lastTransitionTime` of a condition changed.
  [#6885](https://github.com/Kong/kong-operator/pull/6885)
  [#6948](https://github.com/Kong/kong-operator/pull/6948)
- `HTTPRoute` and `Ingress` paths with the `Exact` or `PathPrefix` match type
  now match literally when they contain regex metacharacters such as `.`, `(`,
  `)`, `*`, `+` or `$`.
  [#6966](https://github.com/Kong/kong-operator/pull/6966)
  [#6971](https://github.com/Kong/kong-operator/pull/6971)
- The operator now creates the configured cluster CA `Secret` before the
  manager starts when the `Secret` is missing. This enables certificate issuance
  and metrics scraping for installations such as OLM that cannot create the
  `Secret` in advance. Existing `Secret`s are never overwritten.
  [#6728](https://github.com/Kong/kong-operator/pull/6728)
  [#7027](https://github.com/Kong/kong-operator/pull/7027)
- `KegDataPlane`: revoking the `KongReferenceGrant` that lets a data plane of
  another namespace reference its `KonnectEventGateway` or
  `OnPremEventGateway` now also deletes the client certificate `Secret`s the
  operator created for it: the Automatic ones and, for an
  `OnPremEventGateway`, the copies of a Manual one. A `KongReferenceGrant`
  letting the `EventGatewayDataPlaneCertificate`s of that namespace reference
  the gateway still trusts any certificate they register: revoking the data
  planes of a namespace takes deleting that grant too.
  [#6762](https://github.com/Kong/kong-operator/pull/6762), [#6806](https://github.com/Kong/kong-operator/pull/6806)
  [#6822](https://github.com/Kong/kong-operator/pull/6822)
  [#7182](https://github.com/Kong/kong-operator/pull/7182)
- Konnect: a rate limited (`429`) create, update or delete of a Konnect entity
  no longer makes the operator retry in a tight loop. The `Programmed`
  condition message held the body of the response, which has the remaining wait
  and a trace ID that change on each attempt. Each status update then started a
  new reconcile at once, so the operator sent about 85 requests a second and
  ignored the `Retry-After` wait. The message is now the same on each attempt.
  A `429` that Konnect sends as `application/problem+json`, which the SDK
  returns as a `TooManyRequestsError`, is now also treated as rate limited with
  the default 15 s wait, because the operator reads no `Retry-After` for it.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7116](https://github.com/Kong/kong-operator/pull/7116)
- Konnect: the `Programmed` condition message no longer holds the trace ID of
  the failed request for an `Unauthorized`, `Forbidden`, `Gone`,
  `PreconditionFailed`, `UnsupportedMediaType`, `NotImplemented` or
  `APISlugConflict` error from Konnect. The trace ID differs on each attempt.
  Each status update then started a new reconcile at once, so the operator
  sent requests in a tight loop. The message is now the same on each attempt.
  The trace ID stays in the operator logs.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7116](https://github.com/Kong/kong-operator/pull/7116)
- Konnect: the error in the `operation in Konnect API failed` log line now
  ends with the trace ID of the Konnect response (its `x-trace-id` header), for
  example `(trace ID: 0123abcd)`. A user can give it to support. The trace ID is
  not in the `Programmed` condition message.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7116](https://github.com/Kong/kong-operator/pull/7116)
- A `Gateway` no longer clears its `status.addresses` when its `DataPlane` is
  not ready, for example while a Pod restarts, as long as the ingress Service
  keeps its address. Before, one unavailable Pod cleared the addresses and
  external-dns removed the DNS records of all `HTTPRoute`s attached to the
  Gateway.
  [#6989](https://github.com/Kong/kong-operator/pull/6989)
  [#7016](https://github.com/Kong/kong-operator/pull/7016)
- `Gateway` listeners that allow routes from namespaces chosen by a selector
  now count attached routes from every matching namespace in
  `status.listeners[].attachedRoutes`. Before, only one of the matching
  namespaces was counted.
  [#7074](https://github.com/Kong/kong-operator/pull/7074)
  [#7077](https://github.com/Kong/kong-operator/pull/7077)
- Fix an operator restart makes `DataPlane`s return `404` for all routes for
  one sync period because configs without routes were pushed after the restart.
  [#7107](https://github.com/Kong/kong-operator/pull/7107)
  [#7114](https://github.com/Kong/kong-operator/pull/7114)

## [v2.4.0]

> Release date: 2026-11-17

> **Note**: This release also contains every change shipped in
> [v2.4.0-rapid.1](#v240-rapid1) through [v2.4.0-rapid.3.1](#v240-rapid31).
> Users upgrading from v2.3.x should read those sections as well, especially
> their Breaking changes.

### Breaking changes

- A `KegDataPlane` whose `KonnectEventGateway` `serverURL` carries a path is no
  longer reconciled: it keeps serving, but no spec, image or certificate change
  is applied, its certificate is not renewed, and a data plane that was not
  deployed yet is not deployed at all. Its `KonnectEventGatewayResolved`
  condition is `False` with reason `EndpointMismatch`: the Event Gateway
  composes a public Konnect host from the region and the domain and cannot use a
  path. Setting `spec.config.konnect.domain` to a host does not make that
  connection private, it only lets the data plane connect over the public
  internet. A `KONG_KONNECT_DOMAIN` set in
  `spec.deployment.podTemplateSpec` does not count as that override: move the
  value to `spec.config.konnect.domain` to keep the data plane reconciled.
  [#6107](https://github.com/Kong/kong-operator/issues/6107)
- `GWAdmin` now requires `spec.license.secretRef.name` and
  `spec.license.secretRef.key`, identifying the enveloped license in a Secret
  in the same namespace. Existing manifests must include this reference;
  an empty spec is no longer accepted. `spec.license.entitlements` defaults
  to `[event_gateway]`, the only supported entitlement. Kong Operator mounts
  the Secret key in the gw-admin pods and points gw-admin at it with
  `GW_ADMIN_ONPREM_LICENSE_FILE` and `GW_ADMIN_ONPREM_LICENSE_ENTITLEMENTS`;
  a pod template overlay can't replace this volume, mount another one at its
  path, or set these env vars.
  The kubelet updates the mounted file when the Secret changes, and gw-admin
  reads it again on each of its periodic license checks, so a renewed license
  reaches the running pods without a restart. The new `LicenseProvisioned`
  condition reports a missing Secret, or a missing or empty key, and keeps
  `Ready` False. The Deployment is applied anyway: gw-admin refuses to start
  without a valid license. While a `GWAdmin` references the license Secret, the
  `gateway-operator.konghq.com/gwadmin-license-in-use` finalizer delays its
  deletion until no `GWAdmin` references it; update a license in place rather
  than deleting and creating its Secret again. gw-admin, not Kong Operator,
  validates the license.
  [#6567](https://github.com/Kong/kong-operator/issues/6567)
- `KonnectConfigStore.spec.controlPlaneRef` now requires
  `type: konnectNamespacedRef` and `konnectNamespacedRef.name`, matching
  `KongVault` and `KongCertificate`. The `namespacedRef` and `konnectID` formats
  are no longer accepted. Update manifests before upgrading. Programmed
  references remain immutable, so existing resources cannot be migrated by
  renaming fields in place: remove legacy ConfigStores using the previous
  operator, then recreate them with the new format after upgrading. Back up
  and remove stored secret entries before deleting a ConfigStore, and restore
  them after recreation; stores containing secret entries cannot be deleted.
  Go API users must use `konnectv1alpha1.ConfigStoreControlPlaneRef` instead of
  `commonv1alpha1.ObjectRef` for this field.
  [#6566](https://github.com/Kong/kong-operator/issues/6566)
- A data plane whose `KonnectAPIAuthConfiguration` `serverURL` carries a path,
  on a geo that does not return private endpoints yet, is no longer reconciled:
  it keeps serving, but no spec, image or certificate change is applied until
  the geo returns private endpoints. Its `KonnectExtension` reports
  `Ready=False` with reason `EndpointMismatch`. Use a `serverURL` without a path
  to keep the previous behaviour.
  [#6265](https://github.com/Kong/kong-operator/pull/6265)
- AI Gateway: the Redis and Sentinel `password` fields of the OIDC `redis` and
  `clusterCacheRedis` blocks, the vector database passwords of a semantic
  model, the Redis passwords of the token-vault cache, and the proxy basic auth
  `password` now accept a `SensitiveDataSource`. A value can come from a
  Kubernetes Secret or stay inline.
  **On upgrade, the field shape changes from a string to an object. A manifest
  that sets `password: secret` must use `password: value: secret`. Stored
  objects still decode, because a bare string reads as an inline value, but any
  update must use the object shape.**
  [#6433](https://github.com/Kong/kong-operator/pull/6433)
- `EventGatewayVirtualClusterProducePolicy` and
  `EventGatewayVirtualClusterConsumePolicy`: the CRDs reject a `transcode` or
  `maskFields` policy without `parentPolicyRef`, which Konnect refuses.
  [#6491](https://github.com/Kong/kong-operator/pull/6491)
- Event Gateway: references between entities name only the Kubernetes object,
  as `{kind, name, namespace}` (`kind` and `namespace` optional).
  - The Konnect ID and name forms, and the `namespacedRef` wrapper, are
    removed from:
    - `EventGatewayListenerPolicy`: `forwardToVirtualCluster` `destination`
      and `tlsServer` `clientAuthentication.tlsTrustBundles`
    - `EventGatewayVirtualClusterProducePolicy`: the `encrypt` and
      `encryptFields` static `key`, and the `schemaValidation` and
      `transcode` `schemaRegistry`
    - `EventGatewayVirtualClusterConsumePolicy`: the `transcode`
      `schemaRegistry`
  - The `json` `schemaRegistry` of `schemaValidation` policies is removed:
    Konnect and gw-admin refuse a registry there.
  - A `konnectID` parent reference (`gatewayRef`,
    `eventGatewayBackendClusterRef`, `eventGatewayListenerRef`,
    `eventGatewayVirtualClusterRef`), which was never resolved, is rejected. A
    stored object keeping one can still be updated, e.g. to remove its
    finalizer.

  **Migrate every stored reference to the object form before upgrading.**
  After the upgrade:
  - a reference by Konnect ID or by `namespacedRef`, or a schema registry
    reference by Konnect name, loses its name, and the policy fails with
    `reference has no name set`;
  - a reference by Konnect name to a static key, a TLS trust bundle or a
    virtual cluster, `{name: x}`, is read as the name of an object in the
    policy's namespace: if an object of that kind is named `x`, the policy
    uses it, e.g. encrypts with that static key.

  [#6550](https://github.com/Kong/kong-operator/pull/6550)
- `AIGatewayMCPServer`: the `route` field in `config` is now required for four
  types: `conversion-listener`, `listener`, `passthrough-listener` and
  `upstream-server`. The Konnect API now requires this field. The
  `conversion-only` type is not affected. A manifest without `route` fails on
  create. A stored object without `route` fails on the next update. **Add a
  `route` block to each of these MCP servers before you upgrade the CRDs.** Set
  one matcher in the block: `paths`, `hosts`, `methods` or `headers`.
  [#6485](https://github.com/Kong/kong-operator/pull/6485)
- `KongReferenceGrant`: a `to` entry naming `EventGatewayBackendCluster`,
  `EventGatewayListener` or `EventGatewayVirtualCluster` in the
  `konnect.konghq.com` group is rejected. Such an entry never had any effect:
  these kinds are in the `configuration.konghq.com` group, and a grant naming
  them in `konnect.konghq.com` never allowed any reference. A stored grant
  keeping one can still be updated as long as its `to` list is unchanged;
  editing `to` requires changing the group to `configuration.konghq.com`.
  [#6617](https://github.com/Kong/kong-operator/pull/6617)
- AI Gateway: `AIGatewayAgent` `spec.apiSpec.config.caCertificates` and
  `certificates` now reference `AIGatewayCACertificate` and
  `AIGatewayCertificate` objects, with `kind`, `name` and `namespace`, instead
  of naming certificates as plain strings. If a `KongReferenceGrant` in the
  target namespace allows it, a reference on the Konnect path can name an
  object in another namespace. `AIGatewaySNI` accepts a cross-namespace
  certificate reference in the same way. On an `OnPremAIGateway`, a certificate
  reference must name an object in the same namespace.
  **On upgrade, the field shape changes from a list of strings to a list of
  objects. A manifest that sets `caCertificates: [my-ca]` must use
  `caCertificates: [{name: my-ca}]`.**
  [#5257](https://github.com/Kong/kong-operator/issues/5257)
- AI Gateway: `AIGatewayMCPServer` now references TLS certificates as objects.
  `spec.apiSpec.<variant>.config.caCertificates` and `certificates` name
  `AIGatewayCACertificate` and `AIGatewayCertificate` objects, with `kind`,
  `name` and `namespace`. The fields are on the `conversion-listener`,
  `conversion-only`, `passthrough-listener` and `upstream-server` types. On
  the Konnect path, a `KongReferenceGrant` can allow a reference in another
  namespace. On an `OnPremAIGateway`, a reference must stay in the same
  namespace.
  **On upgrade, the field shape changes from a list of strings to a list of
  objects. A manifest that sets `caCertificates: [my-ca]` must use
  `caCertificates: [{name: my-ca}]`.**
  [#5257](https://github.com/Kong/kong-operator/issues/5257)

### Added

- Gateway API: honor `HTTPRoute.spec.rules[].retry.attempts` for
  connection-error retries in standard and hybrid Gateway modes, and advertise
  the `HTTPRouteRetryConnectionError` conformance feature. Kong Gateway retries
  transport-level failures only, so `retry.codes`, `retry.backoff`, and
  `attempts` above Kong's limit are rejected with `Accepted=False` and reason
  `UnsupportedValue`. The `konghq.com/retries` Service annotation takes
  precedence over the native Route setting.
  [#6718](https://github.com/Kong/kong-operator/pull/6718)
- Added `EventGatewayVirtualClusterConsumePolicyChain` to declare Konnect and on-prem
  Consume policy-chain ordering using Kubernetes references to the complete set
  of root and nested policies on one virtual cluster. Parent groups remain
  contiguous without changing `parentPolicyRef`. On-prem assembly uses Kubernetes
  UIDs, with Consume ordering and ownership independent of other policy lists.
  Invalid owning declarations pause the complete gateway push and retain the
  running configuration; deleting a chain restores ordinary parent-before-child
  assembly without deleting policies. Kafka data-path guarantees are not included.
  [#6572](https://github.com/Kong/kong-operator/pull/6572)
  [#6573](https://github.com/Kong/kong-operator/pull/6573)
  [#6575](https://github.com/Kong/kong-operator/pull/6575)
  [#6594](https://github.com/Kong/kong-operator/issues/6594)
  [#6673](https://github.com/Kong/kong-operator/pull/6673)
  [#6674](https://github.com/Kong/kong-operator/pull/6674)
- Added the `EventGatewayVirtualClusterProducePolicyChain` API and CRD, including
  Helm installation artifacts, to declare produce-policy ordering with
  Kubernetes references to the complete set of root and nested policies.
  The operator reconciles this ordering in Konnect, and applies the declared
  order to the gw-admin configuration of an `OnPremEventGateway` with the
  Kubernetes UIDs of the policies. A produce chain owns only the produce list of
  its virtual cluster: cluster-level, consume and listener ordering stay
  independent. An invalid or incomplete owning declaration pauses the gateway's
  configuration updates instead of applying a shortened chain, and deleting the
  chain restores the default policy order without deleting policy entities.
  [#6534](https://github.com/Kong/kong-operator/pull/6534)
  [#6537](https://github.com/Kong/kong-operator/pull/6537)
  [#6538](https://github.com/Kong/kong-operator/pull/6538)
  [#6667](https://github.com/Kong/kong-operator/pull/6667)
- Added the `EventGatewayListenerPolicyChain` API and CRD, including Helm
  installation artifacts, to declare the execution order of all policies on one
  Konnect Event Gateway listener using Kubernetes references.
  [#6501](https://github.com/Kong/kong-operator/pull/6501)
  [#6502](https://github.com/Kong/kong-operator/pull/6502)
- `EventGatewayVirtualClusterPolicyChain` now applies declared cluster-level
  policy ordering to `OnPremEventGateway` configuration, using Kubernetes policy
  references without Konnect IDs. Invalid owning declarations pause the
  gateway's complete configuration updates; unclaimed chains on excluded
  virtual clusters do not block updates. Deleting a virtual cluster removes
  its scope without its surviving chain blocking updates, and deleting a chain
  restores the default policy order without deleting policies. Configuration
  comparison accounts for gw-admin's default cluster-policy condition,
  description and enabled flag to avoid repeatedly pushing an unchanged
  configuration.
  [#6395](https://github.com/Kong/kong-operator/pull/6395)
- `EventGatewayListenerPolicyChain` now orders the policies of the listeners of
  an `OnPremEventGateway` too, as `EventGatewayVirtualClusterPolicyChain` does
  those of its virtual clusters: an invalid owning chain pauses the gateway's
  configuration updates, and deleting it restores the default policy order.
  [#6630](https://github.com/Kong/kong-operator/pull/6630)
- Event Gateway entities can reference their parent, the entities they use
  (schema registries, static keys, TLS trust bundles, parent policies, the
  virtual cluster a listener policy forwards to) and the Secrets they read in
  another namespace, with a `KongReferenceGrant` in its namespace, on both
  `KonnectEventGateway`s and `OnPremEventGateway`s. A
  `KongReferenceGrant` names these kinds under their own group,
  `configuration.konghq.com`.
  Without a `KongReferenceGrant`:
  - an entity that can't reference its parent reports `RefNotPermitted`; on
    an `OnPremEventGateway` it is left out and the configuration is still
    pushed, as the entity doesn't belong to the gateway;
  - an entity that can't reference another entity reports
    `ReferenceNotPermitted`, against Konnect in `KonnectReferencesResolved`
    and on an `OnPremEventGateway` in `Programmed`, and one that can't read a
    Secret `RefNotPermitted`; on an `OnPremEventGateway`, both stop the
    configuration from being pushed, except for an
    `EventGatewayDataPlaneCertificate`, which is only left out, no longer
    trusted;
  - a child policy of another namespace that isn't in Konnect doesn't block
    the deletion of its parent policy;
  - an entity being deleted isn't held back: against Konnect it is still
    deleted, and on an `OnPremEventGateway` one kept for the policies using
    it is sent as it was last, so that deleting a namespace with its
    `KongReferenceGrant`s doesn't stop the push that releases it.
  [#6580](https://github.com/Kong/kong-operator/pull/6580), [#6626](https://github.com/Kong/kong-operator/pull/6626)
- `EventGatewayVirtualClusterPolicyChain`s can reference their virtual
  cluster, and order policies, in another namespace, with a
  `KongReferenceGrant` in its namespace, on both `KonnectEventGateway`s and
  `OnPremEventGateway`s, and so can `EventGatewayListenerPolicyChain`s their
  listener and policies.
  Without a `KongReferenceGrant`:
  - a policy chain that can't order its policies reports
    `ReferenceNotPermitted`, and doesn't claim its virtual cluster or
    listener;
  - a policy chain of another namespace loses its claim on its virtual
    cluster or listener, so that a chain of the namespace of that one can
    claim it.
  [#6582](https://github.com/Kong/kong-operator/pull/6582), [#6631](https://github.com/Kong/kong-operator/pull/6631)
- `KegDataPlane`: `konnectNamespacedRef` and `onpremNamespacedRef` can name a
  gateway in another namespace, with a `KongReferenceGrant` in its namespace
  allowing the `KegDataPlane`, and one allowing its
  `EventGatewayDataPlaneCertificate`, to reference it. Without one, the
  `KegDataPlane` reports `RefNotPermitted`, and has its
  `EventGatewayDataPlaneCertificate`s removed, so that the gateway no longer
  trusts it, until a `KongReferenceGrant` lets it in again.
  [#6583](https://github.com/Kong/kong-operator/pull/6583)
- `KegDataPlane`: the operator deploys a data plane for an
  `onpremNamespacedRef`, which pulls its configuration from the `GWAdmin` of the
  gateway. Its client certificate can be `Automatic` or `Manual`, and `GWAdmin`
  certificate authority rotations wait for the data plane to move to the new
  authority. Its name must be a valid DNS-1035 label of at most 57 characters.
  [#6435](https://github.com/Kong/kong-operator/pull/6435)
- Konnect: the Cloud Gateway resources `KonnectCloudGatewayNetwork`,
  `KonnectCloudGatewayTransitGateway` and
  `KonnectCloudGatewayDataPlaneGroupConfiguration` now send their API calls to
  the global form of the `KonnectAPIAuthConfiguration` `serverURL` (for
  example `https://global.svc.konghq.com/api` for
  `https://us.svc.konghq.com/api`) instead of the public global host, so they
  can be managed over AWS PrivateLink by adding a `GLOBAL` VPC endpoint.
  [#6313](https://github.com/Kong/kong-operator/pull/6313)
- On-prem AI Gateway: an entity with a cross-namespace reference now reports a
  `ResolvedRefs` condition for cross-namespace `aiGatewayRef` and `secretRef`.
  [#6457](https://github.com/Kong/kong-operator/pull/6457)
- Add the CLI argument `--validating-webhook-cert-dir`, which sets the
  directory that holds the validating webhook's TLS certificate (`tls.crt`)
  and key (`tls.key`). It defaults to the current path, so Helm installs are
  unaffected. Deployments through the Operator Lifecycle Manager (OLM), which
  is how operators are certified on OpenShift, can point it at
  `/tmp/k8s-webhook-server/serving-certs`, where OLM mounts the webhook
  certificate without a subfolder.
  [#6515](https://github.com/Kong/kong-operator/pull/6515)
- `EventGatewayVirtualClusterProducePolicy` and
  `EventGatewayVirtualClusterConsumePolicy`: schema registry references.
  - A schema registry is referenced by object, as `{kind, name, namespace}`
    (`kind` and `namespace` optional).
  - `transcode` and `maskFields` policies accept `parentPolicyRef`.
  [#6491](https://github.com/Kong/kong-operator/pull/6491)
- `EventGatewaySchemaRegistry`: a schema registry policies use in Konnect
  isn't deleted until they stop using it: it reports `DeletionBlocked`, naming
  the policies, created in Konnect, that use it.
  [#6529](https://github.com/Kong/kong-operator/pull/6529)
- `OnPremEventGateway`: the schema registries, static keys, TLS trust bundles
  and parent policies its policies use are held by the finalizer
  `gateway-operator.konghq.com/onprem-eventgateway-in-use`: deleted, one stays
  in the configuration, reporting `DeletionBlocked` naming the policies, as
  with Konnect, until they stop using it. A Warning event
  `HoldEntitiesInUseFailed` on the gateway tells when it can't be held. The
  `OnPremEventGateway` controller owns the status of its entities, and clears
  what the Konnect controllers set on them.
  [#6530](https://github.com/Kong/kong-operator/pull/6530)
- `EventGatewayListenerPolicy`: a `forwardToVirtualCluster` policy
  references its virtual cluster by object, with
  `destination: {kind, name, namespace}`. A virtual cluster, or its backend
  cluster, that listener policies forward to isn't deleted until they stop:
  it reports `DeletionBlocked`, naming the policies, created in Konnect, that
  forward to it.
  - `OnPremEventGateway`: the virtual cluster and its backend cluster are held
    by the finalizer `gateway-operator.konghq.com/onprem-eventgateway-in-use`
    while in use.
  [#6492](https://github.com/Kong/kong-operator/pull/6492)
- `OnPremEventGateway`: an entity that can't be sent stops the push of its
  gateway instead of being left out, e.g. a policy whose reference, parent
  policy or Secret doesn't exist, an empty Secret value, or a parent policy
  of another virtual cluster. The gateway reports
  `InvalidEntities`, naming them, and gw-admin keeps the last configuration
  that could be sent until they are fixed or deleted. Every other change of the gateway, deletions included, waits too:
  only a data plane certificate deleted or replaced stops being trusted right
  away. A gw-admin pod that restarts meanwhile gets the last configuration
  again, also after a restart of the operator, read back from a pod that holds
  it. Entities of other namespaces are still only left out, and so is a
  cluster policy chain competing for a virtual cluster another chain owns.
  A name, virtual cluster DNS label or policy name used by two entities of
  the gateway goes to the one sent with it, otherwise the oldest; the other
  is left out, reporting `Invalid` and naming the holder, and stops the
  push only if it was sent before.
  [#6495](https://github.com/Kong/kong-operator/pull/6495)
  [#6671](https://github.com/Kong/kong-operator/pull/6671)
- On-prem AI Gateway: an `AIGatewayConsumerCredential` of one namespace can
  reference an `AIGatewayConsumer` of another namespace, as on a
  `KonnectAIGateway`. A `KongReferenceGrant` in the consumer's namespace must
  permit the reference, or the credential reports `RefNotPermitted`. The
  credential renders inside that consumer's document, and a change to its
  Secret or to the grant re-renders the consumer.
  [#6648](https://github.com/Kong/kong-operator/pull/6648)
- On-prem (self-managed) gateways: Kong entities translated from `HTTPRoute`,
  `GRPCRoute`, `TLSRoute`, `TCPRoute` and `UDPRoute` now also inherit the
  `konghq.com/tags` annotation from the route's parent `Gateway` and from that
  Gateway's `GatewayClass`, as Konnect hybrid gateways already do. This applies
  to services, routes, upstreams, targets, plugins generated from route filters
  or for routes without valid backends, and `KongPlugin`/`KongClusterPlugin`
  instances bound to such routes or services through `konghq.com/plugins`.
  Certificates and SNIs translated from a Gateway listener's TLS configuration
  inherit the tags of that Gateway and its GatewayClass. A Kong certificate
  translated from a Secret referenced through a backend Service's
  `konghq.com/client-cert` annotation inherits the tags of the Gateways (and
  their GatewayClasses) of the routes that use the Service; when several
  Services share one Secret, the tags are the union over those Services.
  Inherited tags are appended after the entity's own tags: when several
  `Gateway`s contribute, all `Gateway`s' tags come first (ordered by namespace
  and name), then all their `GatewayClass`es' tags, regardless of how many
  sources (listeners, routes, Services) contribute, and the result is
  deduplicated. Only `Gateway`s reconciled by this controller, and only
  `GatewayClass`es it controls, contribute tags.
  [#6539](https://github.com/Kong/kong-operator/pull/6539)
- AI Gateway: on an `OnPremAIGateway`, an `AIGatewayMCPServer` can reference an
  `AIGatewayConsumerGroup` of another namespace. The reference is allowed in the
  consumer and OAuth token ACLs, the default tool ACLs and the per-tool ACLs.
  It needs a `KongReferenceGrant` in the consumer group's namespace, as on a
  `KonnectAIGateway`. The consumer group also needs its own grant when it
  references the gateway from another namespace.
  [#5257](https://github.com/Kong/kong-operator/issues/5257)
- AI Gateway: on an `OnPremAIGateway`, an `AIGatewayAgent` and an
  `AIGatewayModel` can reference an `AIGatewayConsumerGroup` of another
  namespace in their ACLs, as on a `KonnectAIGateway`. A `KongReferenceGrant`
  in the consumer group's namespace must permit the reference.
  [#5257](https://github.com/Kong/kong-operator/issues/5257)
- AI Gateway: on an `OnPremAIGateway`, an ACL reference to a consumer group of
  another `OnPremAIGateway` now fails the entity's translation. A
  `KonnectAIGateway` already behaves this way. This covers an `AIGatewayAgent`,
  an `AIGatewayModel` and an `AIGatewayMCPServer`.
  [#5257](https://github.com/Kong/kong-operator/issues/5257)
- `OnPremAIGateway`: added the optional `spec.minRuntimeVersion` field
  (`MAJOR.MINOR`), the oldest AI Gateway release that must accept the generated
  configuration. It is independent of the data plane image tags: changing it
  changes the configuration of every data plane that references the
  `OnPremAIGateway`.
  [#6611](https://github.com/Kong/kong-operator/pull/6611)
- Embedded ingress controller: added Prometheus metrics for uploading the
  configuration to Konnect:
  - `ingress_controller_konnect_configuration_sync_duration_milliseconds`: the
    duration of each synchronization round;
  - `ingress_controller_konnect_configuration_sync_entity_count`: the number of
    entities in the uploaded configuration;
  - `ingress_controller_konnect_configuration_sync_operation_count`: the number
    of create, update and delete operations, labeled by `operation`.
  [#6343](https://github.com/Kong/kong-operator/pull/6343)

### Changed

- On-prem AI Gateway: the operator detects a configuration change made
  directly on a data plane. It records the configuration hash reported by each
  data plane after a successful push. At the next sync, it compares the
  reported hash with the recorded hash. If the hashes differ, it pushes the
  desired configuration again.
  [#6518](https://github.com/Kong/kong-operator/pull/6518)
- Embedded ingress controller: the default DB-less sync detects an out-of-band
  configuration change while the Kubernetes configuration stays the same. If
  the reported hash differs from the hash recorded after the last successful
  push, the sync pushes the configuration again.
  [#6518](https://github.com/Kong/kong-operator/pull/6518)
- DataPlane: make the hardened security context OpenShift compatible.
  Operand containers built with the hardened security context now set
  `seccompProfile: RuntimeDefault` and, on OpenShift, no longer pin
  `runAsUser`/`runAsGroup` to a fixed UID, because the `restricted-v2` SCC
  rejects a UID outside the namespace range and assigns one instead. The
  affected workloads are DataPlanes with `hardened: enabled`, and the AI
  Gateway, Event Gateway, GWAdmin and MCP Server containers, which harden
  unconditionally. The platform is detected by default and can be overridden
  with the new `--platform` flag (`auto`, `openshift`, `kubernetes`).
  **On upgrade, the Deployments of these workloads roll out once to pick up
  the new security context.**
  [#6562](https://github.com/Kong/kong-operator/pull/6562)
- `--gwadmin-ca-ttl` now defaults to 10 years and must be at least 1 hour, as a
  shorter validity could keep the client certificate of an on-prem `KegDataPlane`
  from being issued.
  [#6435](https://github.com/Kong/kong-operator/pull/6435)
- The `AIGatewayModel` alias conflict is now scoped to one route: two models
  sharing an alias on different routes of the same on-prem AI Gateway no longer
  conflict (they share the rendered `ai_models` entity, and each keeps its own
  route and plugin), while two models claiming one alias on the same route
  still exclude the later-created one with `Programmed=False`. A shared
  `ai_models` entity keeps the values of the earliest-created model, so a new
  model cannot change it.
  [#6510](https://github.com/Kong/kong-operator/pull/6510)
- `ControlPlane`, `GatewayConfiguration` and `DataPlane` optional struct fields
  now get API server defaults, so stored objects materialize them instead of
  leaving the parent structs nil: `configDump` (`state` and `dumpSensitive`
  `disabled`), `dataplaneSync` (`reverseSync` `disabled`),
  `network.services.ingress` (`type` `LoadBalancer`), and
  `translation.fallbackConfiguration.useLastValidConfig` (`disabled`, applied
  when `fallbackConfiguration` is set: the parent itself stays unset by
  default).
  `useLastValidConfig` no longer defaults to `enabled`, which made the
  ControlPlane manager fail to start while the `FallbackConfiguration` feature
  gate is disabled: setting it to `enabled` now requires that feature gate,
  enforced by a CEL rule. Existing objects that carry
  `translation.fallbackConfiguration` kept the old `enabled` value: after the
  upgrade, an update that keeps `useLastValidConfig: enabled` without the
  `FallbackConfiguration` feature gate is refused; set the field to `disabled`
  or add the feature gate to update them.
  [#3104](https://github.com/Kong/kong-operator/pull/3104)
- Tags with prefixes reserved for the Kubernetes metadata tags the operator
  attaches to Konnect entities (`k8s-group:`, `k8s-version:`, `k8s-kind:`,
  `k8s-namespace:`, `k8s-name:`, `k8s-uid:`, `k8s-generation:` and `managed-by:`)
  are no longer allowed, because they could make the operator match a Konnect
  entity owned by another object.
  - CRDs with a `tags` field (e.g. `KongService`, `KongRoute`, `KongUpstream`,
    `KongTarget`, `KongPlugin`) reject such tags via CEL validation rules.
  - Existing objects with such tags in `tags` or in the `konghq.com/tags`
    annotation get the `Programmed` condition set to `False` with reason
    `InvalidTags` and are not synced with Konnect until the tags are removed.
  - Such tags in `konghq.com/tags` annotations of Gateway API routes, `Service`s,
    `Secret`s, `Gateway`s and `GatewayClass`es are dropped when generating the
    corresponding Kong entities for hybrid `Gateway`s.
  [#6042](https://github.com/Kong/kong-operator/pull/6042)

### Fixes

- AI Gateway: an `AIGatewayDataPlane` now renders the control plane and
  telemetry endpoints of a control plane reached over PrivateLink, whose values
  carry a path. The port no longer lands inside the path, so the data plane
  connects instead of retrying forever. The `serverURL`-with-a-path mismatch is
  still reported as `KonnectAIGatewayResolved=False` with reason
  `EndpointMismatch`.
  [#6105](https://github.com/Kong/kong-operator/issues/6105)
- `KegDataPlane`: `spec.config.configPollIntervalSeconds` and
  `spec.config.enableDebugEndpoints` no longer stop keg 1.3.0, the default keg,
  from starting. keg 1.3.0 removed both settings, so they are now passed only
  to an older keg, read from the tag of its image, and otherwise ignored with a
  `SettingIgnored` Warning Event on the `KegDataPlane`. An image without a
  version tag, e.g. pinned by digest only, counts as keg 1.3.0 or later, so a
  keg 1.2 pinned that way loses both settings. Both fields are deprecated: a
  `ValidatingAdmissionPolicy` warns when a `KegDataPlane` sets either.
  [#6637](https://github.com/Kong/kong-operator/pull/6637)
- `KonnectConfigStoreSync` now accepts entry values up to 8192 Unicode
  characters, matching the increased Konnect Config Store limit instead of
  rejecting values above 5120 bytes. This allows larger TLS certificate/key
  pairs and certificate chains. `status.entries[].valueBytes` still reports
  the value size in bytes.
  [#6564](https://github.com/Kong/kong-operator/pull/6564)
- A `KonnectExtension` whose Konnect endpoints cannot be used now reports
  `Ready=False` and holds its data plane, instead of letting it reach Konnect
  through the public endpoint: reason `InvalidEndpoint` for a
  `K8SIngressController` endpoint carrying a path, `EndpointMismatch` for a
  `serverURL` carrying a path paired with an endpoint that does not. A
  Konnect-backed `AIGatewayDataPlane` reports `KonnectAIGatewayResolved=False`
  with reason `EndpointMismatch` on the same mismatch.
  [#6265](https://github.com/Kong/kong-operator/pull/6265)
- Generated certificate Secrets now carry the full CA chain in `ca.crt`. The
  value holds the certificate that signs the leaf. It then holds each
  certificate in the `ca.crt` key of the CA Secret that the chain does not
  already hold. An existing certificate Secret with a different bundle is
  re-issued in place, so the Secret keeps its name. On upgrade, the operator
  re-issues every affected certificate Secret once.
  [#6500](https://github.com/Kong/kong-operator/issues/6500)
- A missing CA Secret now reports an error that names the Secret and the
  secret label selector, instead of a bare `not found` message.
  [#6500](https://github.com/Kong/kong-operator/issues/6500)
- `Gateway`: Missing route CRDs are now skipped when counting attached routes, and
  listener `supportedKinds` reflects the route CRDs installed in the cluster.
  Listeners whose protocol has no installed route kind at all report `ResolvedRefs=False`
  with reason `InvalidRouteKinds`, and so do listeners that explicitly allow a
  route kind whose CRD is not installed in the cluster.
  [#6482](https://github.com/Kong/kong-operator/pull/6482)
- Event Gateway, Konnect portal, `KonnectConfigStore` and
  `AIGatewayConsumerCredential` CRDs: an object without a status, e.g. updated
  before its controller wrote one, can be updated again instead of being
  refused with `no such key: status` by the rule keeping its parent reference
  once Programmed.
  [#6550](https://github.com/Kong/kong-operator/pull/6550)
- `OnPremEventGateway`: a static key keeps decrypting the records it encrypted
  when its `EventGatewayStaticKey` is deleted and created again with the same
  value, e.g. by a GitOps tool or a restore from a backup. The id the records
  name the key by is now hashed from the group, kind, namespace and name of
  the key, instead of being the UID of its object. `OnPremEventGateway` has
  only shipped in rapid channel builds, which carry unfinished features, so
  this is not a breaking change: records a rapid build encrypted name the key
  by its UID and are no longer decrypted.
  [#6644](https://github.com/Kong/kong-operator/pull/6644)
- `OnPremEventGateway`: the value of a static key no longer changes under the
  records it encrypted. Once pushed, the fingerprint of its value is recorded
  in `status.createInputsHash`, as for a key created in Konnect, and:
  - its inline value can no longer be changed;
  - a value read otherwise that changes, e.g. its Secret rotated in place, or
    its reference pointed at a Secret with another value, stops the push of
    the gateway: gw-admin and keg keep the value pushed, so the records it
    encrypted are still decrypted. The key reports it in `Programmed`, and in
    `CreateInputsApplied` with reason `ValueChanged`, and every other change
    of the gateway waits until it is resolved;
  - its gateway (`parentRef`) can no longer be changed either, as in Konnect,
    until that gateway is deleted. Deleting the gateway drops the fingerprint:
    a gateway deleted and created again, e.g. by a GitOps tool or a restore,
    pushes the value its static keys have then, so keep their Secrets as they
    are meanwhile;
  - its name, description and labels are still updated in place.

  Don't rotate the Secret of a static key in place, e.g. with External Secrets
  or Vault: to rotate a key, create a new `EventGatewayStaticKey`, point the
  encrypt policies at it, and delete the old one once no record needs it.
  Decrypt policies follow, as each record names the key it was encrypted
  with. Deleting a key, then creating it again with another value, also works.
  As in Konnect, anyone who can read the `EventGatewayStaticKey` can check
  guesses of its value offline against its fingerprint: use random 256-bit
  keys, never a passphrase.
  [#6677](https://github.com/Kong/kong-operator/pull/6677)
- `crd-from-oas`: a union discriminator value built from a variant name now
  lowercases the whole leading initialism. The variant `OIDCIdentityProviderConfig`
  gives `oidc` instead of `oIDC`, and the JSON property follows the value, so
  `config.oIDC` is now `config.oidc`. The enum values of
  `PortalIdentityProviderRequest` are now `oidc` and `saml`. A manifest that
  uses the old spelling stops working. This CRD has only shipped in rapid
  channel builds, so the change is not breaking for a stable release.
  [#5803](https://github.com/Kong/kong-operator/issues/5803)
- `OnPremEventGateway`: a restarted or new gw-admin pod no longer stays
  unready, cutting off the control plane of every gateway of its `GWAdmin`,
  because of one gateway it can't be given whole: one with no data plane
  certificate, all of them rejected, a configuration gw-admin refuses, or
  nothing to push. Such a gateway is left out of the gateways the pod waits
  for, and is never left registered on a pod with no entities, which keg
  would apply by dropping its configuration. A transient failure keeps the
  gateway waited for. Also:
  - an invalid policy chain now stops the push like invalid entities: the
    gateway, its data plane certificates and the last configuration that
    could be sent are still pushed, so a deleted certificate stops being
    trusted;
  - a push blocked by more than one problem reports them all;
  - a gw-admin pod is never pushed an older revision of a gateway than the
    one it holds.
  [#6680](https://github.com/Kong/kong-operator/pull/6680)

- Embedded ingress controller: when several `KongConsumer`s share a `username`
  or a `custom_id`, only one of them is translated: the one created earliest,
  ties broken by namespace and then name. The others get a translation failure.
  Before, all of them were translated and Kong rejected the whole
  configuration. This could happen when the consumers were created before the
  admission webhook could see the first one in Kong, or when the webhook was
  not in use.
  [#6458](https://github.com/Kong/kong-operator/pull/6458)
- `AIGatewayAuthStrategy`: a `key-auth` strategy with `identityRealms: []` now
  sends the empty list to Konnect instead of omitting it, so `principals` can
  be enabled. Before, Konnect applied its default identity realm and rejected
  the request with `400 Bad Request`.
  [#6551](https://github.com/Kong/kong-operator/pull/6551)
- `PortalTeam`: deleting a `PortalTeam` now deletes the team in Konnect. Before,
  the delete call swapped the team and portal IDs, Konnect answered
  `404 Not Found`, and the operator removed the finalizer and left the team in
  Konnect.
  [#6463](https://github.com/Kong/kong-operator/pull/6463)
- `Gateway`: status conditions written by other controllers are no longer
  removed by the operator's status updates. A status patch computed from a
  stale copy of the `Gateway` is now rejected and retried.
  [#6524](https://github.com/Kong/kong-operator/pull/6524)

## [v2.4.0-rapid.3.1]

> Release date: 2026-11-04

### Fixes

- `AIGatewayMCPServer`: an `AIGatewayMCPServer` whose listener access sets
  server-level `access.acls` is no longer refused by Konnect with
  `400 Bad Request`.
  [#6419](https://github.com/Kong/kong-operator/pull/6419)
  [#6418](https://github.com/Kong/kong-operator/pull/6418)
  [#6414](https://github.com/Kong/kong-operator/pull/6414)

## [v2.4.0-rapid.3.0]

> Release date: 2026-11-03

### Fixes

- `KongPlugin` `spec.ordering` is now sent to Konnect. It was dropped for every
  `KongPluginBinding`, and for `KongPlugin`s referenced from `HTTPRoute` and
  `GRPCRoute` `ExtensionRef` filters in hybrid gateways, so dynamic plugin
  ordering only worked with the ingress controller. Konnect supports the
  `access` phase only: an ordering in another phase is reported on the
  `KongPluginBinding` as `Programmed=False` instead of being dropped.
  **On upgrade, existing `access` orderings take effect at the next Konnect
  sync, which can change how plugins behave (for example `rate-limiting`
  ordered before `key-auth` limits by IP instead of by consumer). A plugin
  with an ordering in another phase stops being updated in Konnect, and is no
  longer created for new bindings: the route it is attached to is still
  configured without it, so check orderings of authentication plugins before
  upgrading.**
  [#6321](https://github.com/Kong/kong-operator/pull/6321)
- `KonnectAPIAuthConfiguration` `spec.serverURL` is now checked against the
  domains Kong serves Konnect from. A host outside the list is refused before
  any request is made and reported with an `APIAuthValid=False` condition that
  names the allowed domains, instead of being called and surfacing as an
  authentication error. A deployment pointed at another domain sets it with the
  new `--konnect-server-url-domains` flag, which defaults to
  `konghq.com,konghq.tech` and cannot be emptied.
  [#6222](https://github.com/Kong/kong-operator/pull/6222)
- `KegDataPlane`: the keg pods get a termination grace period covering keg's
  drain, its shutdown timeout and a 5s margin when that exceeds the default of
  30s. They were killed mid-drain before. The timeouts are the ones keg runs
  with: `KEG__RUNTIME__DRAIN_DURATION` and `KEG__RUNTIME__SHUTDOWN_TIMEOUT` in
  the keg container of `spec.deployment.podTemplateSpec`, else
  `spec.config.runtime.drainDurationSeconds` and `shutdownTimeoutSeconds`,
  else keg's defaults of 5s and 10s. An env var from `valueFrom`, or not a
  duration, can't be read by the operator and is skipped: set the grace period
  in `spec.deployment.podTemplateSpec` then. A grace period set in
  `spec.deployment.podTemplateSpec` still wins, and data planes whose timeouts
  fit in the default are unchanged.
  [#6305](https://github.com/Kong/kong-operator/pull/6305)
- An `AIGatewayMCPServer` tool now accepts the OpenAPI `requestBody` and
  `responses` objects, with `content` keyed by media type. The CRD typed these
  fields as `map[string]string`, so a nested object was rejected at apply time
  and the JSON string workaround was rejected by Konnect. A `POST` tool can now
  send a JSON body.
  [#6252](https://github.com/Kong/kong-operator/issues/6252)
- On-prem AI Gateway: an `AIGatewayConsumerCredential` that cannot be
  translated (for example its `secretRef` points at a missing or unlabelled
  Secret) now reports that failure on the credential itself, as
  `Programmed=False` with reason `Invalid`. The failure used to be invisible on
  the credential and to fail the whole `AIGatewayConsumer` instead, which was
  excluded from the rendered configuration together with its healthy
  credentials; the consumer now keeps rendering them. A credential whose
  consumer cannot be rendered by the gateway that still lists it (for example
  the consumer references a policy that failed its own translation, the
  consumer lives in another namespace than the gateway, or the converter drops
  the consumer from the rendered payload) reports the consumer's failure, so
  its status cannot keep claiming a configuration it is no longer part of. A
  credential whose consumer points at an `OnPremAIGateway` that does not exist
  keeps its last reported status, as every other entity of that gateway does.
  The status is cleared again when the consumer the credential belongs to is
  deleted, since nothing renders the credential anymore.
  [#5963](https://github.com/Kong/kong-operator/issues/5963)
- A `KonnectAPIAuthConfiguration` with a private `serverURL` that carries a path
  (for example `https://us.svc.konghq.tech/api`) now authenticates. The identity
  request behind `APIAuthValid` keeps the configured host instead of being sent
  to the public global one, which answered 404 for a private entry point and left
  every resource that depends on the credentials unprogrammed. A `serverURL`
  without a path keeps the previous behaviour, and a development host with an
  explicit port no longer lands on the production global host.
  [#6108](https://github.com/Kong/kong-operator/issues/6108)
- On-prem AI Gateway: two `AIGatewayModel`s declaring the same model alias
  (the same `config.route.model.values` entry, or the same model name when no
  selector is set) no longer make the whole gateway configuration fail to
  push. The operator detects the conflict before the push, excludes the later
  model from the document, and reports the conflict on that model's own
  status (`Programmed=False`) while the rest of the configuration and the
  data planes program normally. The alias is claimed by the earliest-created
  model (ties fall back to namespace/name order); a disabled model claims no
  alias. The conflict is also reported as a Warning event on the
  `OnPremAIGateway`.
  [#6220](https://github.com/Kong/kong-operator/pull/6220)
- On-prem AI Gateway: an `AIGatewayModel` with a semantic load balancer is now
  rendered in the shape `ai-proxy-advanced` accepts, so the data plane no longer
  rejects the whole pushed configuration with HTTP 400 and every entity on the
  gateway no longer goes `Programmed=False`. The vector database strategy field
  and the embeddings model block were passed through in the CRD's (Konnect API)
  shape, which the data plane does not know.
  [#6231](https://github.com/Kong/kong-operator/issues/6231)
- Konnect: a DataPlane attached to a `KonnectExtension` now renders control
  plane and telemetry endpoints that carry a path, as Konnect returns them
  over PrivateLink, in the form Kong Gateway accepts: the port no longer lands
  inside the path. Endpoints that name a DNS host without a port and without a
  path render exactly as before; a value that carried a port previously had a
  second port appended, which is fixed. An endpoint value that cannot be used
  now reports `KonnectExtensionApplied=False` with reason `InvalidEndpoint`
  instead of receiving a rendered value. The other Konnect extension failures
  (`RefNotPermitted`, `InvalidExtension`, `InvalidSecret`,
  `KonnectExtensionNotReady`) now also surface their
  `KonnectExtensionApplied=False` condition on the resource, where the
  condition was previously not written.
  [#6104](https://github.com/Kong/kong-operator/issues/6104)
- A rate limited response from Konnect no longer marks a
  `KonnectAPIAuthConfiguration` as invalid. The credentials are unchanged by a
  429, so the last known status is kept and the controller retries after the
  `Retry-After` delay Konnect asks for. Before, a single 429 flipped
  `APIAuthValid` to `False` on the auth configuration, which cascaded to every
  resource that uses it (`KonnectGatewayControlPlane`, `KonnectExtension`, the
  `DataPlane` and finally the `Gateway`), leaving them unprogrammed while the
  controller retried every 3 seconds and kept the organization rate limited.
  [#6217](https://github.com/Kong/kong-operator/issues/6217)
- An `OnPremAIGateway` with no configuration entities (no `AIGatewayModel`,
  `AIGatewayModelProvider`, `AIGatewayConsumer`, ...) no longer leaves its
  `AIGatewayDataPlane` stuck in `Ready=False`: the control plane pushes a stub
  upstream when the rendered configuration would otherwise be empty, because a
  DB-less Kong Gateway does not report ready while its applied configuration is
  empty. Deleting the last entity consequently no longer takes a ready data plane
  out of service.
  [#6187](https://github.com/Kong/kong-operator/pull/6187)
- HybridGateway root-object controllers (e.g. HTTPRoute) no longer spend several
  seconds per reconcile scanning every managed Kong resource during orphan
  cleanup and status computation. Ownership of child resources is now resolved
  through a cached field index over the hybrid-routes annotations instead of
  broad managed-by label listing with per-item live API reads, so configuration
  changes are reconciled promptly at large entity counts.
  [#6141](https://github.com/Kong/kong-operator/pull/6141)
- Create-only Konnect entities (`EventGatewayStaticKey`,
  `AIGatewayDataPlaneCertificate`, and `AIGatewayConsumerCredential`) now report
  changes to Secret values, inline values, and other create inputs through
  `CreateInputsApplied`, without automatically replacing the entity or marking
  an otherwise healthy entity as unprogrammed. Existing entities establish an
  unverified baseline on upgrade.
  [#6142](https://github.com/Kong/kong-operator/pull/6142)
- The operator's cached client now provides read-your-own-writes consistency. A
  read that follows one of the operator's own successful writes waits for the
  informer cache to observe that write instead of returning a stale object. This
  removes the class of duplicate-create failures where a reconcile that ran
  immediately after a `.status` patch still saw an empty Konnect ID, created the
  entity in Konnect a second time, and got `409 Conflict` back. This is enabled
  by default; set `--enable-read-your-own-writes-consistency=false` (or the
  `KONG_OPERATOR_ENABLE_READ_YOUR_OWN_WRITES_CONSISTENCY` environment variable)
  to disable it.
  [#733](https://github.com/Kong/kong-operator/issues/733)
- Konnect entities that resolve API authentication through a parent chain,
  including EventGateway policies and AI Gateway consumer credentials, no longer
  get stuck terminating when an ancestor has already been deleted. Their cleanup
  finalizer is now released during deletion if an ancestor no longer exists.
  [#6080](https://github.com/Kong/kong-operator/pull/6080)
- Event Gateway `encryptFields` produce policies and `decryptFields` consume
  policies can now reference a `schemaValidation` parent using
  `spec.apiSpec.parentPolicyRef`. The operator waits for the parent to exist
  in Konnect, resolves its ID, and blocks parent deletion while child policy
  objects reference it. The reference is immutable after creation in Konnect
  and is also supported by `modifyHeaders` and consume `skipRecord` policies.
  Admission requires this reference for new `encryptFields` and `decryptFields`
  policies. Existing parent-less policies remain editable and deletable after an
  upgrade, though they cannot be programmed until a parent is added.
  [#6086](https://github.com/Kong/kong-operator/pull/6086)
- AI Gateway: a Konnect entity referencing an entity attached to an
  `OnPremAIGateway`, e.g. an `AIGatewayAgent` listing an `AIGatewayPolicy` of an
  on-prem gateway, now reports the reference as invalid in its
  `KonnectReferencesResolved` condition (reason `ReferenceInvalid`). It used to
  wait for the referenced entity to be programmed in Konnect, which never
  happens, with reason `ReferenceNotProgrammed`.
  [#6119](https://github.com/Kong/kong-operator/pull/6119)
- CRDs generated from the Konnect OpenAPI spec now enforce the `maxProperties`
  constraint of shared label map types (`labels` accept at most 50 entries,
  `managedBy` at most 5). The constraint was previously emitted on the fields
  using the named map types, which controller-gen rejects and silently drops;
  it is now emitted on the type declarations
  (`Labels`, `LabelsUpdate`, `PublicLabels`, ...).
  This is considered a breaking change but it is not stricter than before:
  objects exceeding these limits were already rejected by the Konnect API and
  are now additionally rejected at Kubernetes admission time.
  [#5983](https://github.com/Kong/kong-operator/pull/5983)
- On-prem AI Gateway: entities that the configuration converter drops from the
  pushed configuration now report the drop in their `Programmed` condition
  instead of reporting success while absent from the configuration. A drop that
  cannot be attributed to an entity is logged and surfaced as a warning on the
  gateway.
  [#6115](https://github.com/Kong/kong-operator/pull/6115)
- Konnect payloads for entities whose configuration nests a discriminated union
  now normalize the boolean enum fields (`Enabled`/`Disabled`) inside that union
  to the booleans the Konnect API expects, and rename the nested union's
  discriminator value to snake_case so its variant is selected. Setting such a
  field used to send the enum string and made the create or update fail, e.g.
  `validateKey` on Event Gateway schema-validation consume and produce policies,
  and `base64Decode`, `sslVerify`, `useCache` or `international` on AI Gateway
  models, model providers and MCP servers.
  [#6148](https://github.com/Kong/kong-operator/pull/6148)
- `AIGatewayDataPlane`, `KegDataPlane` and `MCPServerDataPlane`: with
  horizontal scaling configured (`spec.deployment.scaling.horizontal`), the
  operator no longer resets the Deployment's replica count to `minReplicas` on
  every reconcile, which reverted each scale-up done by the
  `HorizontalPodAutoscaler`. The current replica count is now kept, and only
  raised to `minReplicas` when it is below it (including for `DataPlane`).
  Furthermore for autoscaling metrics maximum limit is set to 32 for all
  aforementioned CRs.
  [#6083](https://github.com/Kong/kong-operator/pull/6083)
  [#6084](https://github.com/Kong/kong-operator/pull/6084)
  [#6102](https://github.com/Kong/kong-operator/pull/6102)
- On-prem AI Gateway: adding, changing or deleting an
  `AIGatewayConsumerCredential` now re-renders the configuration of the gateway
  its parent `AIGatewayConsumer` targets. A credential has no `aiGatewayRef` and
  no reconciler of its own - its rendered form is embedded in the parent
  consumer's document - so those changes used to be picked up only when some
  unrelated event happened to re-render the same gateway, leaving the data plane
  with stale credentials.
  [#6185](https://github.com/Kong/kong-operator/pull/6185)
- Hybrid gateway: KongPlugins autogenerated from HTTPRoute and GRPCRoute
  filters which requires paths in matches (like `URLRewrite` filter) in their
  parent rules now include the parent route name and the paths in matches of the
  rule in their generated name.
  Previously the name was derived from the filter contents alone, so two
  routes (or two rules) with identical filters but different match paths
  collided on a single shared KongPlugin whose configuration flipped back and
  forth between the two translations on every reconcile, even though nothing
  changed in the cluster. Existing autogenerated plugins are renamed on
  upgrade; the stale plugins are cleaned up by the operator.
  Until the cleanup deletes the old binding, both bindings coexist and Konnect
  may reject the new binding with a unique-plugin-per-entity error. The affected
  route may run without plugin in the time window between old plugin deleted and
  new plugin created.
  [#6181](https://github.com/Kong/kong-operator/pull/6181)
- Hybridgateway: preserve Gateway API precedence for overlapping path, method,
  and header matches by retaining native PathPrefix matching and generating
  specialized Kong Routes for conflicting match combinations. Specialized
  variants use regex paths so their inherited priorities take effect, including
  when lower-priority variants combine method and header matches.
  User-provided RegularExpression paths and their variants now receive the same
  explicit priority from the original match. Within an HTTPRoute, regex paths
  use implementation-specific ordering ahead of Exact and PathPrefix matches,
  then longer configured patterns, method matches, more headers, and earlier rules,
  matching the precedence-variant generator instead of defaulting to priority 0.
  Representable exact/regex header intersections are narrowed to the exact
  constraint, retaining the higher-priority match's backend and priority.
  Unsupported regex intersection checks fail translation explicitly instead
  of silently omitting a required variant.
  Expansion is limited to 64 variants per original match, including the original;
  exceeding this limit fails translation with a `TranslationFailed` warning event
  instead of silently dropping precedence constraints.
  Hybrid Gateway DataPlanes default to `KONG_ROUTE_MATCH_CALCULATION=strict`
  to avoid the legacy calculation overlapping native match fields with
  `regex_priority`. Explicit user settings are preserved; selecting `original`
  retains legacy precedence limitations.
  The default Kong 3.16 image supports `strict`. Older pinned images that ignore
  this unsupported setting retain their legacy calculation and cannot provide
  corrected precedence; use an image supporting `strict` for these guarantees.
  This enables the `HTTPRouteMethodMatching` Gateway API conformance test for the
  hybrid gateway, without advertising it for standard traditional-compatible
  Gateways. Generated priorities stay below `1 << 20` (`1048576`).
  [#4715](https://github.com/Kong/kong-operator/pull/4715)
- Konnect: fix hot retry loop when Konnect returns 5xx on entity update
  (e.g. Event Gateway update returning 500). The Konnect trace ID is now
  cleared from Konnect 5xx API errors in the `Programmed` condition
  message, and 5xx update errors are returned to controller-runtime so its
  exponential backoff applies.
  [#6008](https://github.com/Kong/kong-operator/pull/6008)
- Konnect: status condition patches no longer drop status conditions that a
  concurrent write set between the operator reading the object and patching it.
  A JSON merge patch replaces the whole `conditions` array, so a patch built
  from a stale cached object could silently remove newer conditions such as
  `Programmed` (for example set right after the entity was created in Konnect).
  Condition patches now carry the optimistic-lock `resourceVersion` and
  conflict instead; the reconciler then requeues and retries on a fresh cache.
  [#5958](https://github.com/Kong/kong-operator/pull/5958) fixed one visible
  symptom of this; this change fixes the root cause in the shared condition
  patch helpers.
  [#5990](https://github.com/Kong/kong-operator/pull/5990)
- Konnect: a `KonnectExtension` now registers the certificate of its
  certificate `Secret` in Konnect again when that certificate changes, for
  example when the `Secret` is deleted and regenerated. Before, the
  `KongDataPlaneClientCertificate` kept the previous certificate (its
  `spec.cert` is immutable) while the `KonnectExtension` stayed ready, so new
  `DataPlane` Pods got `401` from Konnect. The new certificate is registered
  next to the previous one, which is deleted only after managed consumers
  finish migrating and no running or terminating Pod still mounts it.
  Automatically provisioned certificates are renewed using `--cert-ttl`
  and `--cert-expiration-margin`. Manually provisioned certificates use
  immutable owned Secret snapshots so in-place issuer renewal cannot reach
  Pods before Konnect accepts the new certificate. The source Secret remains
  externally managed, and status references the snapshot. Deleting a current
  Manual snapshot creates a replacement and preserves the original mount
  until consumers migrate, without removing the unchanged Konnect registration.
  The extension remains unready until its current certificate is programmed.
  [#5982](https://github.com/Kong/kong-operator/pull/5982)
- `AIGatewayCustomPolicy`: prevent bypassing type immutability by removing
  and re-adding `spec.apiSpec`. Once the type is set, removing `apiSpec` or
  its enclosing `spec` is rejected; changing the type requires recreating
  the resource.
  [#5999](https://github.com/Kong/kong-operator/issues/5999)
- Konnect: the operator now adds its labels (`k8s-uid`, `managed-by`, ...) to
  the Konnect entities of `AIGatewayAuthStrategy`, `AIGatewayModel`,
  `AIGatewayModelProvider`, `AIGatewayMCPServer`, `EventGatewayListenerPolicy`,
  `EventGatewayVirtualClusterPolicy`, `EventGatewayVirtualClusterProducePolicy`
  and `EventGatewayVirtualClusterConsumePolicy`.
  For `AIGatewayAuthStrategy`, `AIGatewayModelProvider` and the three
  `EventGatewayVirtualCluster` policies, the operator could not find the
  Konnect entity it owns, so it could not recover a lost entity ID or clean up
  the entity. It now finds it by its `k8s-uid` label.
  `AIGatewayModel`, `AIGatewayMCPServer`, `AIGatewayConsumer`,
  `AIGatewayConsumerGroup`, `AIGatewayConsumerCredential`,
  `AIGatewayDataPlaneCertificate` and `EventGatewayListenerPolicy` are also
  found by their `k8s-uid` label now, instead of by name (or certificate and
  title), which could match an entity with the same name that the operator did
  not create.
  For the Event Gateway entities (`KonnectEventGateway`, `EventGatewayBackendCluster`,
  `EventGatewayListener`, `EventGatewayVirtualCluster`,
  `EventGatewaySchemaRegistry`, `EventGatewayDataPlaneCertificate` and the
  Event Gateway policies), a create rejected because the name is already taken
  is now handled like a conflict: Konnect reports it as a 400 Bad Request
  (`name: must be unique`) instead of a 409, so the operator previously never
  looked up the entity it had already created.
  `EventGatewayDataPlaneCertificate`s, which have no labels in Konnect, are
  found by their certificate (resolved from its Secret), name and description,
  so one with the same name but another certificate is never taken over.
  Upgrading: Konnect entities created by earlier releases get the labels on
  their next update. `AIGatewayDataPlaneCertificate`s, which Konnect cannot
  update, keep being found by their certificate, title and description when
  they carry no `k8s-uid` label.
  [#5947](https://github.com/Kong/kong-operator/pull/5947)
- Konnect: when looking up the existing Konnect entity of an AI Gateway, Event
  Gateway or Portal object (to recover a lost entity ID, or to delete an
  object without one), the operator now goes through every page of the
  Konnect list instead of only the first one. An entity listed after the
  first page (e.g. with more than 20 Event Gateways in an organization) was
  not found, so the object kept failing to be created, or its entity was left
  behind in Konnect when the object was deleted.
  [#5961](https://github.com/Kong/kong-operator/pull/5961)
- Konnect: when the deletion of an `AIGatewayCustomPolicy` is blocked by
  `AIGatewayPolicy` objects still using it, the operator now names them even
  when the AI Gateway has more than one page of policies. Before, it failed
  to read the second page of policies, so the blocking objects were not
  reported.
  [#5961](https://github.com/Kong/kong-operator/pull/5961)
- On-prem AI Gateway: `AIGatewayConsumer`s referenced by an `OnPremAIGateway`
  are now rendered into the on-prem document, with their
  `AIGatewayConsumerCredential`s embedded and their `secretRef` api keys
  resolved from Secrets. Previously the reconciliation failed for every
  referenced consumer and credential with a "does not have a Konnect ID yet"
  error.
  [#5954](https://github.com/Kong/kong-operator/pull/5954)

### Added

- On-prem AI Gateway: a configuration entity of another namespace can reference an
  `OnPremAIGateway`. Two grants are needed. A `WatchNamespaceGrant` in the entity's
  namespace lets the gateway watch it. A `KongReferenceGrant` in the gateway's
  namespace lets the entity kind of that namespace reference the `OnPremAIGateway`.
  Without the second grant, the entity reports `Programmed=False` and is left out of
  the pushed configuration. The `AIGatewayConsumerCredential` of a consumer in
  another namespace follows its consumer. The grant of the consumer also covers the
  credentials.
  [#5685](https://github.com/Kong/kong-operator/issues/5685)
- Added the `EventGatewayVirtualClusterPolicyChain` CRD to declare the execution
  order of cluster-level policies within an Event Gateway virtual cluster.
  The API requires an explicit policy list and an immutable virtual-cluster CR
  reference; it has no independent Konnect ID.
  [#6188](https://github.com/Kong/kong-operator/pull/6188)
  [#6200](https://github.com/Kong/kong-operator/pull/6200)
- OnPremAIGateway spec: added a `dataplaneSync` field with optional
  `intervalSeconds` and `timeoutSeconds` (non-negative integers, in seconds) to
  tune the cadence of and the timeout for pushing configuration to the data
  planes referencing the gateway.
  [#6081](https://github.com/Kong/kong-operator/pull/6081)
- OnPremAIGateway status: added a `ConfigurationProgrammed` condition reporting
  whether the gateway's configuration entities were successfully translated
  into the declarative payload (aggregating per-entity translation failures,
  with the failure details truncated). Translation failures and the warnings
  reported by the AI Gateway configuration converter are also emitted as
  Warning events on the OnPremAIGateway.
  [#6051](https://github.com/Kong/kong-operator/pull/6051)
- OnPremAIGateway: support for cross-namespace references to Secrets.
  [#6362](https://github.com/Kong/kong-operator/pull/6362)
- Event Gateway: `EventGatewayBackendCluster`, `EventGatewayDataPlaneCertificate`,
  `EventGatewayListener`, `EventGatewaySchemaRegistry`, `EventGatewayStaticKey`
  and `EventGatewayTLSTrustBundle` gained `spec.parentRef`, a reference to the
  gateway (control plane) they belong to by `group`, `kind`, `name` and an
  optional `namespace`. It accepts a `KonnectEventGateway`.
  `spec.gatewayRef` is deprecated and now optional: exactly one of
  `spec.gatewayRef` and `spec.parentRef` must be set, so existing manifests
  keep working unchanged. `spec.gatewayRef` can be replaced by a
  `spec.parentRef` referencing the same gateway, but not the other way around.
  With server-side apply, `spec.gatewayRef` is only removed if the applying
  field manager is its only owner. If the apply is rejected with
  "exactly one of spec.gatewayRef and spec.parentRef must be set", e.g. because
  another tool created the object, switch the object with a single patch
  first, then apply as usual:
  `kubectl patch <kind> <name> --type=merge -p '{"spec":{"gatewayRef":null,"parentRef":{"group":"konnect.konghq.com","kind":"KonnectEventGateway","name":"<gateway>"}}}'`.
  Releases without `spec.parentRef` drop it from objects that use it, so after
  moving an object to `spec.parentRef`, rolling back to such a release
  requires recreating that object. The `EventGatewayDataPlaneCertificate` the
  operator creates for a `KegDataPlane` keeps using `spec.gatewayRef`, so it
  is not affected.
  [#6097](https://github.com/Kong/kong-operator/pull/6097)
- Added `OnPremEventGateway` CRD: an Event Gateway whose control plane is
  gw-admin, running in the cluster, instead of Konnect. `spec.gwAdminRef`
  references the `GWAdmin` that serves the gateway, and can't be changed. A
  `GWAdmin` in another namespace is used only when a `KongReferenceGrant` in
  its namespace allows the `OnPremEventGateway`s of the namespace of the
  gateway to reference it. Its controller is opt in
  (`--enable-controller-onpremeventgateway`).
  [#6114](https://github.com/Kong/kong-operator/pull/6114)
  [#6213](https://github.com/Kong/kong-operator/pull/6213)
  [#6247](https://github.com/Kong/kong-operator/pull/6247)
- Event Gateway: `spec.parentRef` of `EventGatewayBackendCluster`,
  `EventGatewayDataPlaneCertificate`, `EventGatewayListener`,
  `EventGatewaySchemaRegistry`, `EventGatewayStaticKey` and
  `EventGatewayTLSTrustBundle` accepts an `OnPremEventGateway`. The Konnect
  controllers leave these entities alone, and their children too (virtual
  clusters and policies). The kind of the referenced gateway can't be changed:
  an entity can't be moved between a `KonnectEventGateway` and an
  `OnPremEventGateway`. A Konnect entity that references an entity attached to
  an `OnPremEventGateway`, e.g. a listener policy referencing its TLS trust
  bundle, reports the reference as invalid in its `KonnectReferencesResolved`
  condition instead of waiting for it to be programmed in Konnect.
  The parent reference of `EventGatewayVirtualCluster`,
  `EventGatewayListenerPolicy`, `EventGatewayVirtualClusterPolicy`,
  `EventGatewayVirtualClusterConsumePolicy` and
  `EventGatewayVirtualClusterProducePolicy` is now immutable once the entity
  has been created in Konnect (`status.id` set), not only while it is
  `Programmed`, so an entity that exists in Konnect can't be moved under
  another parent.
  [#6119](https://github.com/Kong/kong-operator/pull/6119)
- Added the `GWAdmin` CRD (`gateway-operator.konghq.com/v1alpha1`). A
  `GWAdmin` stands for one gw-admin instance, the in-cluster control plane of
  the next-generation Kong data planes, such as the Kong Event Gateway, when
  they run without Konnect; Kong Gateway 3.x data planes are not supported.
  Its spec configures the gw-admin Deployment, the Service the data planes
  pull the configuration from, and the certificates of its listeners
  (`spec.tls.clientCA` and `spec.tls.cp`, created by Kong Operator or taken
  from user Secrets, e.g. from cert-manager).
  [#6168](https://github.com/Kong/kong-operator/pull/6168)
- `--enable-controller-gwadmin` flag (default `false`, Helm:
  `env.enable_controller_gwadmin`): enables the `GWAdmin` controller. It
  deploys gw-admin (Deployment, optional HorizontalPodAutoscaler, a Service
  per listener) and provisions its mutual TLS from three certificate
  authorities, whose keys stay in the operator namespace. It renews the
  certificates before they expire, and changes a certificate authority only
  once the gw-admin pods and the data planes rolled out with what the change
  depends on. Data planes are the Deployments labelled
  `gateway-operator.konghq.com/gwadmin-namespace` and
  `gateway-operator.konghq.com/gwadmin-name`, in the namespace of the
  `GWAdmin` or in one a `KongReferenceGrant` grants. The
  `gateway-operator.konghq.com/rotate-certificate-authorities` annotation
  rotates the certificate authorities Kong Operator created, and
  `gateway-operator.konghq.com/rotation-skip-data-planes` stops the rotations
  from waiting for the data planes.
  [#6170](https://github.com/Kong/kong-operator/pull/6170)
- `--gwadmin-ca-ttl` (default `8760h`) and `--gwadmin-cert-ttl` (default
  `2160h`) flags: the validity of the certificate authorities and of the
  certificates Kong Operator creates for a `GWAdmin`, each renewed once two
  thirds of it elapsed. Both are at least `10m`, and `--gwadmin-cert-ttl` is
  at most `--gwadmin-ca-ttl`.
  [#6170](https://github.com/Kong/kong-operator/pull/6170)
- `--enable-controller-onpremeventgateway` flag (default `false`): enables the
  `OnPremEventGateway` controller. The `GWAdminResolved` condition tells
  whether the gateway's `GWAdmin` can serve it: reason `NotFound`,
  `RefNotPermitted` (no `KongReferenceGrant` allows the cross-namespace
  reference) or `NotReady` (being deleted, API or TLS material not published,
  or no gw-admin pod). While it is `False`, `Programmed` is `False` with
  reason `DependenciesNotReady`.
  [#6132](https://github.com/Kong/kong-operator/pull/6132)
  [#6218](https://github.com/Kong/kong-operator/pull/6218)
  [#6247](https://github.com/Kong/kong-operator/pull/6247)
- The `OnPremEventGateway` controller pushes each gateway to every gw-admin
  pod of its `GWAdmin` over mTLS, writing only what changed; a new or
  restarted pod gets the full configuration.
  `status.configRevision` and `status.configHash` number the configuration;
  the revision never decreases. Failures are retried with backoff and
  reported in the `ConfigurationPushed` and `Programmed` conditions, with a
  `Warning` event when a pushed gateway stops being pushed.
  `status.serverURL` publishes the cp endpoint of the `GWAdmin`. The
  `gateway-operator.konghq.com/onprem-eventgateway-gw-admin-cleanup`
  finalizer removes a deleted gateway from gw-admin, giving up after 5
  minutes with a `GWAdminCleanupTimedOut` event; a gateway no longer allowed
  to use its `GWAdmin` is removed too.
  [#6247](https://github.com/Kong/kong-operator/pull/6247)
- The `OnPremEventGateway` controller pushes the gateway's
  `EventGatewayBackendCluster`s, `EventGatewayTLSTrustBundle`s,
  `EventGatewaySchemaRegistry`s and `EventGatewayStaticKey`s to gw-admin, the
  `EventGatewayVirtualCluster`s of its backend clusters with their cluster,
  consume and produce policies, and its `EventGatewayListener`s with their
  policies, again when they or their Secrets change. A policy references its
  parent policy, schema registries, static keys and TLS trust bundles by the
  UID of their object, and is sent after its parent; a listener policy names
  the virtual cluster it forwards to, which is sent by its UID. Invalid ones,
  and those whose parent or reference isn't in the configuration, are left
  out; one whose Secret is deleted keeps its last configuration while its
  references stay in the configuration. Their `Programmed`
  and `SecretRefValid` conditions report the outcome; `Programmed` turns
  `Detached` for one that no longer belongs to the gateway, e.g. whose parent
  was deleted, and is `False` with the reason `GatewayNotFound` for one whose
  `OnPremEventGateway` doesn't exist, directly or through its parent
  entities, e.g. one created before its gateway or whose gateway was deleted.
  `KongReferenceGrant` now accepts `EventGatewayBackendCluster`,
  `EventGatewaySchemaRegistry`, `EventGatewayTLSTrustBundle` and
  `EventGatewayListenerPolicy` in `spec.from`, for Secrets in other
  namespaces.
  [#6254](https://github.com/Kong/kong-operator/pull/6254)
  [#6270](https://github.com/Kong/kong-operator/pull/6270)
  [#6276](https://github.com/Kong/kong-operator/pull/6276)
  [#6281](https://github.com/Kong/kong-operator/pull/6281)
  [#6322](https://github.com/Kong/kong-operator/pull/6322)
- `KegDataPlane`: `spec.controlPlaneRef` accepts an `OnPremEventGateway` in
  the same namespace, with `type: onpremNamespacedRef`. The control plane
  reference can't change type, and an `onpremNamespacedRef` can't change;
  with one, `spec.config.konnect.domain` can't be set. This adds the API
  only: the operator doesn't deploy a data plane for an
  `onpremNamespacedRef` yet.
  [#6283](https://github.com/Kong/kong-operator/pull/6283)
- `OnPremEventGateway`: the controller pushes the
  `EventGatewayDataPlaneCertificate`s attached to a gateway to its gw-admin
  pods. On every push it reads the certificates each pod holds for the
  gateway, registers those missing or changed, and deletes those the gateway
  doesn't have anymore, e.g. deleted, left out or moved to another gateway.
  The terminating pods, not pushed to, stop trusting those and those whose
  content changed, as far as they can be reached. A pod that can't be
  reached is told once it is. A certificate is `Programmed` once every
  gw-admin pod reached holds it, whatever the rest of the configuration, and
  reports `NotRegistered` with the pods missing it or whose push failed, or
  `Invalid` with the reason when gw-admin rejects it: a rejected certificate
  doesn't fail the push of the gateway. The entities are sent
  with the version of the configuration, its `status.configRevision`.
  Rotate a data plane certificate with a new
  `EventGatewayDataPlaneCertificate`, deleting the previous one once no data
  plane uses it: a new certificate in the Secret of an existing one replaces
  it on every gw-admin pod at once, and one whose Secret can't be read
  anymore is no longer trusted. Requires a gw-admin serving version 1.11.0
  of its API, which lists the data plane certificates and deletes them with
  their gateway.
  [#6314](https://github.com/Kong/kong-operator/pull/6314)
- `OnPremEventGateway`: the gw-admin pods of a `GWAdmin` no
  `OnPremEventGateway` may use, e.g. one without gateways, one whose gateways
  are all being deleted, or one whose gateways of other namespaces lost their
  `KongReferenceGrant`, are told they serve no gateway. A gw-admin pod only
  turns Ready once told the gateways it serves, so a new or restarted pod of
  such a `GWAdmin` would never turn Ready, and its rollouts, e.g. one rotating
  its certificate authorities, would stall. A pod still starting is tried
  again less and less often, up to every 30s, and one that can't be told is
  tried again with a backoff and reported once, with a
  `GWAdminProvisioningFailed` Warning event on the `GWAdmin`.
  [#6332](https://github.com/Kong/kong-operator/pull/6332)
- `--konnect-list-page-size` flag (default and maximum `100`): the page size
  the operator requests when listing Konnect entities to find the Konnect
  entity of an object, e.g. one whose Konnect ID was lost. It is a fallback in
  case Konnect rejects the default; lower values mean more requests.
  [#5961](https://github.com/Kong/kong-operator/pull/5961)
- EventGateway CRDs: added `EventGatewayTLSTrustBundle` CRD and reconciliation
  logic. Its trusted CA certificates (`spec.apiSpec.config.trustedCa`) can be
  set inline or sourced from a Secret.
  [#5987](https://github.com/Kong/kong-operator/pull/5987)
- `EventGatewayListenerPolicy`: entries of the TLS listener policy's
  `spec.apiSpec.tlsServer.config.clientAuthentication.tlsTrustBundles` can now
  reference an `EventGatewayTLSTrustBundle` in the same namespace via
  `namespacedRef`, resolved to its Konnect ID. Referencing a Konnect trust
  bundle by `id` or `name` keeps working as before. Listener policies now
  report whether their references resolve in a `KonnectReferencesResolved`
  status condition.
  [#5987](https://github.com/Kong/kong-operator/pull/5987)
- `EventGatewayTLSTrustBundle`: deleting a trust bundle while Konnect listener
  policies reference it (by `namespacedRef`, Konnect ID or name) is blocked:
  Konnect would allow it and leave the policies referencing a missing trust
  bundle, failing their next update. The trust bundle keeps its finalizer and
  reports a `DeletionBlocked` `Programmed` condition naming the policies in its
  namespace, and is deleted once none references it anymore: right away when
  the last `EventGatewayListenerPolicy` referencing it through `namespacedRef`
  is deleted, and otherwise within a minute. While it is being
  deleted, listener policies not yet created in Konnect can't reference it.
  [#5987](https://github.com/Kong/kong-operator/pull/5987)
- `KegDataPlane`: added `spec.certificateSecret.{provisioning,secretRef}`,
  letting users supply their own same-namespace TLS Secret for the mTLS client
  certificate instead of relying on operator auto-provisioning, with support
  for switching between `Manual` and `Automatic` provisioning. The operator
  never creates, modifies or deletes the referenced Secret, and in-place edits
  to it roll the Deployment. The Secret must hold a matching certificate and
  key that are currently valid (`CertificateProvisioned=False/InvalidSecret`
  otherwise; a `NotBefore` up to 5 minutes in the future is tolerated for clock
  skew) and must not be an operator-provisioned Secret
  (`CertificateProvisioned=False/SecretRefOperatorManaged`). The operator
  re-checks the certificate when it becomes valid and when it expires.
  [#5976](https://github.com/Kong/kong-operator/pull/5976)
- Hybrid Gateway: Support `konghq.com/konnect-cp-labels` and `konghq.com/konnect-dp-labels`
  annotations in `Gateway`s and `GatewayClass`es to configure Konnect labels of
  control planes and dataplanes. The key and value in the label are separated by
  `=` and multiple labels in an annotation are separated by `,`.
  For example: `konghq.com/konnect-cp-labels: "k1=v1,k2=v2"`.
  The maximum number of labels is limited to 5. If the number of labels in
  `konghq.com/konnect-cp-labels` or `konghq.com/konnect-dp-labels` annotation is
  over 5 in `Gateway` or `GatewayClass`, or the number of combined labels from
  the two parts is over 5, the controller rejects the `Gateway`.
  An invalid annotation (malformed, too many labels, or an invalid label key or
  value) is reported on the `Gateway`'s `KonnectGatewayControlPlaneProgrammed`
  or `KonnectExtensionReady` condition with reason `InvalidKonnectLabels`, and
  the `Gateway` is not retried until the annotation is fixed.
  The labels from annotations of `Gateway`s take precedence over the labels from
  `GatewayClass`es. When they have different values on the same key, the value
  from annotation of `Gateway` is used.
  [#5808](https://github.com/Kong/kong-operator/pull/5808)
  [#6315](https://github.com/Kong/kong-operator/pull/6315)
- Hybrid Gateway: support the `konghq.com/request-buffering`,
  `konghq.com/response-buffering`, `konghq.com/https-redirect-status-code` and
  `konghq.com/path-handling` annotations on `HTTPRoute` and `GRPCRoute`, and
  `konghq.com/preserve-host` on `GRPCRoute`. For `GRPCRoute`, `preserve_host` is
  only set when the annotation is present (otherwise the Kong default `false` is unchanged).
  [#6027](https://github.com/Kong/kong-operator/pull/6027)
- EventGateway CRDs: added `EventGatewayStaticKey` CRD and reconciliation
  logic for Event Gateway static encryption keys.
  - The key value (`spec.apiSpec.value`, a base64-encoded 256-bit key) can be
    set inline or sourced from a Secret. Prefer a Secret: an inline value is
    stored in plain text in the `EventGatewayStaticKey`. A Secret in another
    namespace needs a `KongReferenceGrant` in the Secret's namespace.
  - The value is read only when the key is created in Konnect: changing it,
    or the Secret, afterwards doesn't update the key. A missing Secret doesn't
    affect an existing key (`SecretRefValid` reports it), but a key deleted
    from Konnect out of band is recreated from the Secret's current value.
  - Konnect has no update API for static keys, so `spec.apiSpec` and
    `spec.gatewayRef` are immutable once the key has been created in Konnect:
    to rotate a key, create a new `EventGatewayStaticKey` and point the
    policies at it. If the key is gone from Konnect and can't be recreated
    (e.g. its Secret is gone), delete and recreate the `EventGatewayStaticKey`
    to change them.
  - `spec.apiSpec.name` must follow Konnect's naming rule: at least 2
    characters, starting and ending with a letter or digit, with spaces and
    `_ . : / + ' -` allowed in between.
  [#6007](https://github.com/Kong/kong-operator/pull/6007)
- `EventGatewayVirtualClusterProducePolicy`: the static encryption key of the
  `encrypt` and `encryptFields` policies (`encryptionKey.static.key`) can now
  reference an `EventGatewayStaticKey` in the same namespace via
  `namespacedRef`, resolved to its Konnect ID. Referencing a Konnect static key
  by `id` or `name` keeps working as before. Produce policies now report a
  `KonnectReferencesResolved` condition, and wait for the referenced static key
  to exist in Konnect before being created there. While a static key is being
  deleted, produce policies not yet created in Konnect can't reference it.
  Note that `encryptFields` policies still can't be created through the
  operator, as Konnect requires a parent schema validation policy
  (`parent_policy_id`) which the CRD doesn't expose.
  [#6007](https://github.com/Kong/kong-operator/pull/6007)
- `EventGatewayStaticKey`: Konnect refuses to delete a static key while produce
  policies use it. The static key then keeps its finalizer and reports a
  `DeletionBlocked` `Programmed` condition naming the policies in its
  namespace, and is deleted once none uses it anymore: right away when the
  last `EventGatewayVirtualClusterProducePolicy` referencing it through
  `namespacedRef` is deleted, and otherwise within a minute.
  [#6007](https://github.com/Kong/kong-operator/pull/6007)
- `KongReferenceGrant`: `EventGatewayStaticKey` is now a supported `from` kind,
  to let a static key read its value from a Secret in another namespace.
  Revoking the grant stops the operator from syncing the static key (and from
  recreating it in Konnect); the key itself keeps working in Konnect.
  [#6007](https://github.com/Kong/kong-operator/pull/6007)
- Added `AIGatewayVault` CRD, the AI Gateway counterpart of `KongVault`: a
  vault the configuration entities can reference to keep secrets out of their
  own configuration, backed by `konnect`, `env`, `aws`, `gcp`, `azure`,
  `conjur` or `hcv`. `spec.apiSpec.type` selects the backend and the field
  named after it holds that backend's configuration. The credentials a
  backend needs — the CyberArk Secrets Manager API key, and the HashiCorp
  token, certificate, OAuth client secret, AppRole secret ID, GCP service
  account and static AWS keys — can be given inline or read from a Kubernetes
  Secret. The entity is reconciled for a `KonnectAIGateway`; the vault is
  translated for an `OnPremAIGateway` too, so an on-prem vault is pushed to its
  data planes as a Kong vault entity. `spec.apiSpec.type: konnect` is rejected
  on-prem: a Konnect Config Store has no self-managed gateway equivalent.
  [#6148](https://github.com/Kong/kong-operator/pull/6148)
  [#6159](https://github.com/Kong/kong-operator/pull/6159)
- Konnect hybrid gateways: Kong entities translated from `HTTPRoute`, `GRPCRoute`,
  `TLSRoute`, `TCPRoute` and `UDPRoute` now also inherit the `konghq.com/tags`
  annotation from the route's parent `Gateway` and from that Gateway's
  `GatewayClass`, so a whole Gateway's worth of traffic can be tagged in one
  place. Inherited tags are merged after the entity's own tags (the route's, the
  backend `Service`'s or the referenced `Secret`'s annotation), then the
  Gateway's, then the GatewayClass's; the merged set is deduplicated and capped
  at 20 entries (effectively at most 12 user defined tags, because KO adds 8
  internal tags), dropping from the end, so the least specific tags are lost
  first. This applies to `KongService`, `KongRoute`, `KongUpstream`,
  `KongTarget`, `KongCertificate`, `KongSNI`, `KongPlugin` and
  `KongPluginBinding`. Only parent `Gateway`s that this controller reconciles
  contribute: a route attached to a `Gateway` owned by another implementation
  does not pick up that Gateway's tags. Entities that several routes share - a
  `KongService`, `KongUpstream`, `KongTarget` or generated `KongPlugin` with the
  same backends and ControlPlane - inherit the union over every attached route's
  parents, so the value does not depend on which route is reconciled. Known
  limitation: a route attached to Konnect `Gateway`s on two different
  ControlPlanes gets the union of both Gateways' tags on each ControlPlane's
  entities.
  [#5869](https://github.com/Kong/kong-operator/pull/5869)
- Konnect-backed Gateway HTTPS Listeners can reference an existing
  `configuration.konghq.com/KongCertificate` directly through `certificateRefs`.
  Kong Operator manages the Listener SNI without copying or owning the certificate,
  allowing Vault-backed certificates and cert-manager rotation without a
  placeholder TLS Secret or a manually managed KongSNI. Cross-namespace references
  require both a Gateway API ReferenceGrant and a KongReferenceGrant.
  TLS Passthrough Listeners ignore certificate references without creating or
  waiting for certificate bindings.
  [#6233](https://github.com/Kong/kong-operator/pull/6233)
- Added `AIGatewayDatastore` CRD: a datastore that AI Gateway entities share.
  The backend is Redis CE (`redis-ce`), Redis EE (`redis-ee`), a vector
  database (`vectordb`) or a token vault (`token-vault`). `spec.apiSpec.type`
  selects the backend, and the field named after it holds that backend's
  configuration. Each write-only credential can be given inline or read from a
  Kubernetes Secret. Those credentials are the Redis passwords, the vector
  database password and TLS private key, and the cloud Redis credentials.
  `name` and `type` cannot change after creation, as Konnect requires. The
  entity is reconciled for a `KonnectAIGateway`. Policies, models, model
  providers, auth strategies and MCP servers reference a datastore by its
  Kubernetes name in `datastores`, in the same namespace, and the operator
  sends the referenced datastore's Konnect name. Konnect refuses to delete a
  datastore that they still use: the deletion reports `DeletionBlocked` and
  resumes when the last reference is gone.
  [#6375](https://github.com/Kong/kong-operator/issues/6375)
- On-prem AI Gateway: `AIGatewayDatastore` configuration entities referencing
  an `OnPremAIGateway` are now translated into the pushed configuration
  document. A policy, a model, a model provider, an auth strategy or an MCP
  server that references one resolves the reference to the datastore's name.
  The datastore supplies the connection of the referencing entity. An entity
  referencing a datastore that cannot be translated is left out of the
  document and reports the failure on its own status.
  [#6376](https://github.com/Kong/kong-operator/issues/6376)

- Konnect-backed Gateway API backend Services can select an existing
  `KongCertificate` for upstream mTLS with `konghq.com/client-cert-ref`.
  Namespaced references support Vault-backed client certificates without copying
  or adopting them. References require current readiness, the same remote
  ControlPlane, and KongService-to-certificate cross-namespace authorization.
  Invalid or conflicting direct selections fail closed; `konghq.com/client-cert`
  retains its Secret semantics and legacy-only selection behavior.

### Changed

- Konnect core entities (`KongService`, `KongRoute`, `KongConsumer`,
  `KongConsumerGroup`, `KongPluginBinding`, `KongCertificate`,
  `KongKey`, `KongKeySet`, `KongUpstream`, `KongVault`) are
  now created, read and deleted through the workspace-scoped
  `/v2/control-planes/{controlPlaneId}/core-entities/default/...` endpoints.
  [#6347](https://github.com/Kong/kong-operator/pull/6347)
- On-prem AI Gateway: an `AIGatewayConsumer` with a broken
  `AIGatewayConsumerCredential` now reports `Programmed=True` while its healthy
  credentials keep rendering. The failure of the broken credential reports on
  the credential itself, so the consumer no longer goes `Programmed=False` for
  it.
  [#5963](https://github.com/Kong/kong-operator/issues/5963)
- `BackendTLSPolicy` is now supported in Gateway API `v1` (previously `v1alpha3`)
  and no longer requires the `GatewayAlpha` feature gate. It's enabled by default
  and can be disabled with the `GWAPI_BACKEND_TLS_POLICY` ControlPlane controller.
  The `GatewayAlpha` feature gate is kept for future Gateway API alpha features,
  but currently doesn't enable any feature. Setting it is accepted and has no
  effect, and it's no longer reported in the `ControlPlane`'s `status.featureGates`.
  [#5971](https://github.com/Kong/kong-operator/pull/5971)
- `AIGatewayModel`: `spec.apiSpec.{api,model}.config.route.model.pathParam`
  is the plain name of the regex capture group defined in the route path,
  e.g. route path `~/path/(?<model_name>[^/]+)` with `pathParam: model_name`.
  [#5989](https://github.com/Kong/kong-operator/pull/5989)
- `AIGatewayMCPServer`: conversion-tool and upstream-tool `name` entries
  must now match `^[A-Za-z0-9._-]+$` and be at most 128 characters.
  Existing entries outside these bounds are rejected by the CRD schema.
  [#5989](https://github.com/Kong/kong-operator/pull/5989)
- `AIGatewayModel`: target `config` fields gained bounds: `temperature` 0-5,
  `topK` at most 500 (was 2147483646), `topP` 0-1, cost fields at least 0.
  Existing values outside these bounds are rejected by the CRD schema.
  [#5989](https://github.com/Kong/kong-operator/pull/5989)
- `AIGatewayAuthStrategy`: key-auth and openid-connect `config` schemas were
  updated. Notable
  changes: `openid-connect.config.issuer` is now required, `leeway` and
  `timeout` are numbers instead of integers, and the key-auth/openid-connect
  config gained the new upstream plugin fields. Existing CRs with an empty
  `openid-connect.config.issuer` are rejected by the CRD schema.
  [#6002](https://github.com/Kong/kong-operator/pull/6002)
- On-prem AI Gateway: `AIGatewayAgent` configuration entities
  referencing an `OnPremAIGateway` are now translated into the pushed
  configuration document.
  [#5984](https://github.com/Kong/kong-operator/pull/5984)
- On-prem AI Gateway: `AIGatewayMCPServer` configuration entities
  referencing an `OnPremAIGateway` are now translated into the pushed
  configuration document.
  [#6040](https://github.com/Kong/kong-operator/pull/6040)
- On-prem AI Gateway: `AIGatewayCustomPolicy` configuration entities
  referencing an `OnPremAIGateway` are now translated into the pushed
  configuration document. The entity gains an on-prem reconciler, and
  `spec.aiGatewayRef.kind` now accepts `OnPremAIGateway`.
  [#5967](https://github.com/Kong/kong-operator/pull/5967)
- On-prem AI Gateway: `AIGatewayCertificate` and `AIGatewaySNI` configuration
  entities are now translated into the pushed configuration document, enabling
  TLS certificate/SNI matching configuration for on-prem AI Gateway data
  planes. An SNI's `certificate` reference resolves to the referenced
  certificate's entity name in the same namespace; the referenced certificate
  must target the same `OnPremAIGateway` as the SNI.
  [#5959](https://github.com/Kong/kong-operator/pull/5959)
- `KegDataPlane`: the `EventGatewayDataPlaneCertificate` is renamed from
  `<kegdataplane>` to `<kegdataplane>-<checksum>`, derived from the certificate
  content, and now carries the operator's managed-by labels. Tooling that looks
  it up by the old name must switch to the labels or the owner reference. A
  certificate rotation therefore registers a new Konnect certificate and keeps
  the previous one until the Deployment rollout onto the new one completes.
  The Deployment's Pod template now also carries a certificate checksum
  annotation. **On upgrade, every existing `KegDataPlane` registers a new
  certificate and its Deployment is rolled out once**; the old,
  `KegDataPlane`-named certificate is removed after the rollout completes.
  [#5976](https://github.com/Kong/kong-operator/pull/5976)
- `AIGatewayDataPlane`: a `Manual` `spec.certificateSecret` is now validated
  more strictly: `tls.crt` and `tls.key` must form a matching key pair and the
  certificate must be currently valid (not expired, and a `NotBefore` at most
  5 minutes in the future), otherwise `CertificateProvisioned` goes
  `False/InvalidSecret` (previously only PEM decoding was checked), and the
  condition message now ends with the specific validation failure.
  Referencing an operator-provisioned Secret is rejected with
  `CertificateProvisioned=False/SecretRefOperatorManaged`, since the operator
  would otherwise delete it once the switch to `Manual` completes. The
  operator re-checks the certificate when it becomes valid and when it
  expires. While `CertificateProvisioned` is `False` the Deployment isn't
  updated, so an existing `AIGatewayDataPlane` whose Manual Secret is now
  rejected keeps its current Deployment (ignoring e.g. image or replica
  changes) until the Secret is fixed. `spec.certificateSecret.secretRef.name`
  must now be non-empty (`MinLength=1`), so an empty name is rejected at
  admission instead of leaving the `AIGatewayDataPlane` stuck at
  `SecretRefNotFound`.
  [#5976](https://github.com/Kong/kong-operator/pull/5976)
- On-prem AI Gateway: each `OnPremAIGateway`'s control plane instance now runs
  a Secret watcher that re-renders the configuration when a Secret referenced
  by a configuration entity's `secretRef` changes, instead of waiting for an
  unrelated entity event. The instance's Secret cache mirrors the operator's
  `--secret-label-selector` in the gateway's namespace, so only Secrets
  carrying that selector label (e.g. `konghq.com/secret=true`) are read;
  an existing but unlabeled Secret is reported as not found.
  Cross-namespace references to the `OnPremAIGateway` (and, as before,
  cross-namespace `secretRef`s) are now rejected with a per-entity error
  instead of failing with a confusing not-found error.
  [#5951](https://github.com/Kong/kong-operator/pull/5951)
- `Programmed` conditions set by the operator now preserve their
  `LastTransitionTime` when the condition status does not change, and are
  updated when only the condition message changes (e.g. a per-entity error
  text changing while the condition stays `Failed`).
  [#5930](https://github.com/Kong/kong-operator/pull/5930)
- `DataPlane`: the default `KONG_PROXY_LISTEN` now enables `http2` on the
  plain HTTP proxy, so gRPC over cleartext HTTP/2 (h2c), e.g. for `GRPCRoute`s
  attached to `HTTP` listeners, works without overriding `KONG_PROXY_LISTEN`.
  HTTP/1.1 is still served on the same port. **Existing `DataPlane` `Deployment`s
  that use the default are rolled out on upgrade.**
  The minimum supported `DataPlane` image version is raised from 3.4.1 to 3.6,
  because Kong Gateway before 3.6 can't serve HTTP/1.1 and h2c on the same port.
  The operator doesn't create or update `Deployment`s for `DataPlane`s with older
  images. Kong Gateway versions older than 3.6 (previously 3.4.1) are no longer
  supported by the operator and has to be upgraded.
  [#5925](https://github.com/Kong/kong-operator/pull/5925)
- `DataPlane`s connected to a Konnect hybrid control plane (`KonnectExtension`
  cluster type `ControlPlane` or `ControlPlaneGroup`, including hybrid
  `Gateway`s) no longer expose the Kong Admin API: the admin `Service` and
  admin certificate `Secret` are not created (existing ones are removed on
  upgrade) and `KONG_ADMIN_LISTEN` defaults to `off`. Setting `KONG_ADMIN_LISTEN`
  in the `DataPlane` pod template keeps the admin API, `Service` and
  certificate as before.
  [#6082](https://github.com/Kong/kong-operator/pull/6082)

## [v2.4.0-rapid.2.0]

> Release date: 2026-09-30

### Added

- `DataPlane`: added `ipFamilies` and `ipFamilyPolicy` to
  `spec.network.services.ingress`. The requested setting to these fields must be
  supported by the cluster. When the operator's IP family is dual and both fields
  are unset, the ingress Service defaults to `PreferDualStack`.
  [#5797](https://github.com/Kong/kong-operator/pull/5797)
- `KongLicense` is now handled for the on-prem AI Gateway: the operator picks
  the newest enabled `KongLicense` and propagates it to `AIGatewayDataPlane`
  gateway pods via the `KONG_LICENSE_DATA` environment variable. License
  availability is reported on the `AIGatewayDataPlane` and `OnPremAIGateway`
  status via a new `LicenseValid` condition, which does not gate `Ready`.
  [#5912](https://github.com/Kong/kong-operator/issues/5912)
- The on-prem AI Gateway control plane instances now dynamically discover the
  Admin API endpoints of all `AIGatewayDataPlane`s that reference the gateway
  via `spec.controlPlaneRef.type: onpremNamespacedRef` (through their Admin
  API Services' EndpointSlices) and re-render the configuration when the
  discovered endpoint set changes. Multiple `AIGatewayDataPlane`s can now
  reference the same `OnPremAIGateway`.
  [#5740](https://github.com/Kong/kong-operator/issues/5740)
- The on-prem AI Gateway control plane instances now push the rendered
  configuration to the Admin API of every discovered `AIGatewayDataPlane`
  endpoint over mTLS, using a cluster-CA-signed client certificate Secret
  provisioned per `OnPremAIGateway`. Push failures are reported on the
  gateway's `DataPlanesConfigured` condition and as Warning events, and the
  failed pushes are retried.
  [#5401](https://github.com/Kong/kong-operator/issues/5401)
- Added the `KonnectConfigStoreSync` controller to continuously sync selected
  data from a Kubernetes `Secret` into a Konnect Config Store. It supports
  combined certificate/key and split-entry modes, validates data before
  writing, resolves contested store keys deterministically, and provides
  `Orphan` and `Delete` lifecycle policies without exposing Secret plaintext in
  status, logs, or events.
  [#5773](https://github.com/Kong/kong-operator/pull/5773),
  [#5779](https://github.com/Kong/kong-operator/pull/5779),
  [#5785](https://github.com/Kong/kong-operator/pull/5785)
- `PortalPage`: `spec.apiSpec.parentPageIDRef` can now reference another
  `PortalPage` (by `namespacedRef` or `konnectID`) to build page hierarchies;
  the operator resolves the reference to the parent's Konnect ID and watches
  referenced pages for changes.
  [#5701](https://github.com/Kong/kong-operator/pull/5701)
- Added `AIGatewayCustomPolicy` CRD: manage Konnect AI Gateway custom policies
  (`aiconfiguration.konghq.com/v1alpha1`), parented to `KonnectAIGateway`,
  supporting both `installed` and `streaming` (Lua `schema` and `handler`)
  custom policy types. `OnPremAIGateway` references are not supported yet
  and are rejected at admission.
  [#5896](https://github.com/Kong/kong-operator/pull/5896)
- `AIGatewayCustomPolicy`: `labels` and `managedBy` can now be set on both the
  `installed` and `streaming` custom policy types and are propagated to Konnect.
  The operator now labels custom policies with the owning object's Kubernetes
  metadata and, on a create conflict, only adopts a Konnect custom policy
  carrying the object's UID label (previously it matched by type and name).
  This prevents two objects declaring the same policy name from sharing, and
  overwriting or deleting, the same Konnect custom policy. The custom policy
  `type` is now immutable, as Konnect rejects switching between `installed`
  and `streaming`.
  [#5901](https://github.com/Kong/kong-operator/pull/5901)
- `AIGatewayCustomPolicy`: the Lua `schema` and `handler` sources can be
  provided inline (`type: inline` with `value`) or read from a key of a
  `ConfigMap` in the same namespace (`type: configMapRef` with
  `configMapRef.name` and `configMapRef.key`). The `ConfigMap` must match the
  operator's `--config-map-label-selector` (`konghq.com/configmap: "true"` by
  default). The `ConfigMapRefValid` condition reports missing `ConfigMap`s or
  keys. Changes to a referenced `ConfigMap` are applied to Konnect on the next
  sync (`--konnect-sync-period`).
  [#5907](https://github.com/Kong/kong-operator/pull/5907)
- `AIGatewayPolicy`: added `spec.apiSpec.customPolicyRef` to use an
  `AIGatewayCustomPolicy` from the cluster instead of setting `spec.apiSpec.type`
  to the custom policy's Konnect name. The operator waits until the referenced
  custom policy exists in Konnect and is not being deleted, and sends its
  Konnect name as the policy type. Exactly one of `type` and `customPolicyRef`
  must be set; `type` keeps accepting built-in and custom policy names.
  [#5904](https://github.com/Kong/kong-operator/pull/5904)
- `AIGatewayCustomPolicy`: deleting a custom policy that policies still use is
  blocked (`Programmed=False`, reason `DeletionBlocked`, naming the
  `AIGatewayPolicy` objects using it and any Konnect policies not managed from
  the cluster) and proceeds once they are gone.
  [#5904](https://github.com/Kong/kong-operator/pull/5904)

### Fixes

- Resolving `Secret`-sourced fields no longer writes the resolved values into
  the cached object when they sit under a union variant or in a list.
  [#5907](https://github.com/Kong/kong-operator/pull/5907)
- Gateway: when more than one `ControlPlane` is found for a `Gateway`, the
  extra ones are now deleted and the oldest is kept. Previously, two
  reconciliations running close together could each create a `ControlPlane`.
  The `Gateway` then stayed stuck with `Programmed=False`, while two control
  plane instances served the same ingress class and sent configuration to the
  same `DataPlane`.
  [#5855](https://github.com/Kong/kong-operator/pull/5855)
- Konnect: labels set in an entity's spec can no longer override the labels
  the operator adds to Konnect entities (`k8s-name`, `k8s-namespace`, `k8s-uid`,
  `k8s-generation`, `k8s-kind`, `k8s-group`, `k8s-version` and `managed-by`).
  Previously, a spec label such as `k8s-uid` replaced the operator's value. The
  operator then could not find the entity it owns in Konnect, so it could not
  recover a lost entity ID or delete the entity when the object was deleted.
  [#5917](https://github.com/Kong/kong-operator/pull/5917)
- AI Gateway configuration entities: free-form `config` (e.g. of an
  `AIGatewayPolicy`) is now sent to Konnect verbatim. Previously, config whose
  data looked like a discriminated union (such as a headroom compressor config
  with `provider: headroom` next to a `headroom` block) was flattened, and
  Konnect rejected it with "unknown field" errors.
  [#5888](https://github.com/Kong/kong-operator/pull/5888)

## [v2.4.0-rapid.1]

> Release date: 2026-09-23

### Added

- Added support for AI Gateway runtime `2.1`: `AIGatewayMCPServer`
  `listener`/`conversion-listener` gain `config.allowedVersions` and
  `config.cache.{discover,toolsList}` (cache hints with `cacheScope`/`ttlMs`);
  `AIGatewayPolicy` gains `condition` for conditional plugin execution;
  `KonnectAIGateway` gains `minRuntimeVersion` and `runtimeAutoUpgrade` to
  control and report the control plane's runtime version. Also added:
  `AIGatewayModel` per-modality cost overrides (`inputCostList`,
  `outputCostList`, `cacheReadCostList`); `PortalTeam.konnectManaged`;
  `EventGatewayVirtualClusterPolicy`'s new `requestRuleValidator` config
  type; and `inlineSchema` as a new
  `EventGatewayVirtualCluster{Consume,Produce}Policy` schema-validation
  config type.
  [#5825](https://github.com/Kong/kong-operator/pull/5825)
- `PortalIdentityProviderRequest`: support adopting existing Konnect portal
  identity provider configurations by matching the spec against the remote
  configuration (OIDC: issuer URL and client ID; SAML: whichever of the IdP
  metadata URL and XML the spec sets) when the Konnect ID is not set.
  [#3956](https://github.com/Kong/kong-operator/pull/3956)
- `AIGatewayDataPlane`: add management of admin API service, admin server cert and
  admin listener to AIGatewayDataPlane reconciler.
  [#5734](https://github.com/Kong/kong-operator/pull/5734)
- Added `KonnectConfigStoreSync` CRD (`konnect.konghq.com/v1alpha1`): declares a
  one-way sync from a Kubernetes `Secret` to a Konnect Config Store. This change
  only adds the API types, CEL validation and CRD; it is not reconciled yet.
  [#5773](https://github.com/Kong/kong-operator/pull/5773)
- Added groundwork for the `KonnectConfigStoreSync` controller: key derivation,
  entry resolution, x509 pair validation and value hashing helpers, field
  indexers (including the `(storeID, storeKey)` conflict index), and a
  semantics-accurate fake of the Konnect `ConfigStoreSecrets` SDK for tests.
  [#5710](https://github.com/Kong/kong-operator/issues/5710)
- `AIGatewayMCPServer`: reference fields now carry the referenced CR's
  `metadata.name` and the operator resolves them to the referenced entity's
  Konnect name at reconcile time: `spec.apiSpec.listener.sources` now references
  `AIGatewayMCPServer` CRs, `access.{consumer,oauthAccessToken}.authStrategies`
  reference `AIGatewayAuthStrategy` CRs, and
  `access.{consumer,oauthAccessToken}.{acls,defaultToolAcls}.{allow,deny}` as
  well as `tools[].access.acls.{allow,deny}` reference `AIGatewayConsumerGroup`
  CRs.
- `AIGatewayDataPlane`: `spec.controlPlaneRef` now supports the new
  `onpremNamespacedRef` type, letting a data plane reference an `OnPremAIGateway`
  control plane in the same namespace.
  [#5666](https://github.com/Kong/kong-operator/issues/5666)
- `MCPServerDataPlane`: add support for HPA (horizontal pod autoscaler) autoscaling
  via `spec.deployment.scaling.horizontal`.
  [#5556](https://github.com/Kong/kong-operator/pull/5556)
- Added `OnPremAIGateway` CRD: the on-prem (non-Konnect) control plane for
  `AIGatewayDataPlane`. This change only adds the CRD; it is not reconciled yet.
  [#5567](https://github.com/Kong/kong-operator/issues/5567)
- Added a reconciler for `OnPremAIGateway`, gated behind the new
  `--enable-controller-onpremaigateway` flag (env
  `KONG_OPERATOR_ENABLE_CONTROLLER_ONPREMAIGATEWAY`, default `false`). For now it
  only reports readiness; configuration aggregation and pushing to data planes
  land in a later change.
  [#5567](https://github.com/Kong/kong-operator/issues/5567)
- `AIGatewayDataPlane`: added `spec.certificateSecret.{provisioning,secretRef}`,
  letting users supply their own same-namespace TLS Secret for the mTLS client
  certificate instead of relying on operator auto-provisioning, with support
  for switching between `Manual` and `Automatic` provisioning.
  [#5548](https://github.com/Kong/kong-operator/pull/5548)
- `OnPremAIGateway`: the reconciler now runs an in-process control plane instance
  per resource and tears it down when the resource is deleted. The restart on
  configuration change is wired but not effective yet: the instance configuration
  is not assembled from the spec in this change, so full configuration handling
  (including restarts driven by spec changes) lands in a later change.
  [#5402](https://github.com/Kong/kong-operator/issues/5402)
- Added `AIGatewayCACertificate` CRD: manage Konnect AI Gateway CA
  certificates (`aiconfiguration.konghq.com/v1alpha1`), parented to
  `KonnectAIGateway`, with the certificate PEM sourced from a Kubernetes
  `Secret`.
  [#5656](https://github.com/Kong/kong-operator/pull/5656)
- Added `AIGatewayCertificate` CRD: manage Konnect AI Gateway certificates
  (`aiconfiguration.konghq.com/v1alpha1`), parented to `KonnectAIGateway`,
  with the certificate, private key, and alternate cert/key sourced from a
  Kubernetes `Secret`.
  [#5658](https://github.com/Kong/kong-operator/pull/5658)
- Added `AIGatewaySNI` CRD: manage Konnect AI Gateway SNIs
  (`aiconfiguration.konghq.com/v1alpha1`), parented to `KonnectAIGateway`,
  with the SNI associated to an `AIGatewayCertificate` by certificate reference.
  [#5667](https://github.com/Kong/kong-operator/pull/5667)
- `OnPremAIGateway`: the reconciler now lists the `AIGatewayModel`s referencing it,
  translates each into `github.com/Kong/ai-deck-converter`'s entity model, and
  renders the result into a dbless configuration payload, restarting the control
  plane instance when it changes. The other nine `aiconfiguration` entity kinds
  aren't translated yet, so the rendered payload isn't a complete, pushable
  configuration on its own; pushing it to data planes is also not wired yet.
  [#5661](https://github.com/Kong/kong-operator/pull/5661)
- `KonnectEventGateway` now supports `spec.source: Mirror`, referencing an
  existing Konnect Event Gateway by ID (`spec.mirror.konnect.id`) instead of
  creating one. `Origin` (the default) is unchanged.
- Konnect entities: Added `spec.id` in `KongCACertificate` to specify the ID of
  the created CA certificate in Konnect.
  [#5738](https://github.com/Kong/kong-operator/pull/5738)
- Added IPv6 support for DataPlanes: Kong's proxy, admin, status and stream
  listeners can now bind to IPv6 or dual-stack addresses, controlled by the new
  `--ip-family` flag (`auto`, `ipv4`, `ipv6`, `dual`). The default `auto` detects
  the cluster's IP family from the `default/kubernetes` Service at startup. If
  detection failed, please set `--ip-family` manually.
  [#5499](https://github.com/Kong/kong-operator/pull/5499)
- AI Gateway configuration entities (`AIGatewayModel`, `AIGatewayPolicy`,
  `AIGatewayConsumer`, and the other `aiconfiguration.konghq.com` kinds) target an
  `OnPremAIGateway` via `spec.aiGatewayRef`.
  [#5834](https://github.com/Kong/kong-operator/pull/5834)

### Breaking changes

The following APIs have breaking changes below. All are alpha (`v1alpha1`)
APIs, which carry no backward-compatibility guarantee and are not covered
by the operator's semver:

- `PortalCustomization` (`konnect.konghq.com`)
- `AIGatewayMCPServer` (`aiconfiguration.konghq.com`)
- `KonnectConfigStore` (`konnect.konghq.com`)
- `AIGatewayDataPlane` (`aigateway.konghq.com`)

- `PortalCustomization`: `spec.apiSpec.specRenderer.tryItUiAudience` is removed,
  following its removal from Konnect's public API in this SDK version. Existing
  objects with this field set will have it silently dropped on the next spec
  update, or have `kubectl apply` rejected outright under strict client-side
  validation, depending on tooling.
  [#5825](https://github.com/Kong/kong-operator/pull/5825)
- `AIGatewayMCPServer`: `route` (under the `conversion-listener`/`conversion-only`/
  `listener`/`passthrough-listener`/`upstream-server` `config`) changes from an
  untyped string map to a structured matcher object, with `paths`/`hosts`/`methods`
  as proper lists and `headers` as a map of header name to list of values. The
  previous shape could only hold scalar strings, so `paths`/`hosts`/`methods`
  could never be expressed as the arrays Kong's route matching actually requires,
  and every `AIGatewayMCPServer` with a non-empty `route` failed to reconcile
  (`Programmed=False`/`FailedToCreate`) with an SDK unmarshal error.
  Recovery: change `route.paths`/`route.hosts`/`route.methods` from a bare string
  to a list, e.g. `paths: /mcp/foo` becomes `paths: [/mcp/foo]`.
  [#5804](https://github.com/Kong/kong-operator/pull/5804)
- `KonnectConfigStore`: deleting a `KonnectConfigStore` no longer force-deletes
  the Konnect config store together with all the secret entries it holds
  (previously the delete op passed `Force: true`, so one accidental CR deletion
  instantly removed every stored certificate/key and broke the SNIs referencing
  them). Konnect rejects deleting a non-empty config store, so the operator now
  keeps the CR's cleanup finalizer, sets the `Programmed` condition to `False`
  with reason `DeletionBlocked`, and retries on a fixed interval. Deletion
  proceeds automatically once the entries are removed from the store in
  Konnect.
  Recovery: while deletion is blocked the CR stays in `Terminating` (this also
  blocks deletion of the containing namespace). Either remove the entries from
  the config store in Konnect — the deletion then proceeds on its own — or, to
  abandon the store in Konnect instead, remove the
  `gateway.konghq.com/konnect-cleanup` finalizer from the CR manually, which
  leaves the config store and its entries orphaned in Konnect.
  [#5723](https://github.com/Kong/kong-operator/pull/5723)
- `AIGatewayMCPServer`: reference fields changed from plain string items (holding
  the referenced entity's Konnect name) to ref objects holding the referenced
  CR's `metadata.name`; the operator now resolves them to the referenced
  entity's Konnect name at reconcile time. Affected fields:
  `spec.apiSpec.listener.sources` (now references `AIGatewayMCPServer` CRs),
  `access.{consumer,oauthAccessToken}.authStrategies` (now references
  `AIGatewayAuthStrategy` CRs), and
  `access.{consumer,oauthAccessToken}.{acls,defaultToolAcls}.{allow,deny}` as
  well as `tools[].access.acls.{allow,deny}` (now reference
  `AIGatewayConsumerGroup` CRs).
  On upgrade, existing `AIGatewayMCPServer` objects carrying the old string
  items fail schema validation and fail typed decode in the controller cache.
  Re-apply each affected `AIGatewayMCPServer` with the new object syntax
  (`- name: <metadata.name-of-referenced-CR>`) to repair it.
  [#5737](https://github.com/Kong/kong-operator/pull/5737)
- `AIGatewayDataPlane`: the operator no longer provisions or mounts an mTLS
  client certificate for an `AIGatewayDataPlane` that has no `spec.controlPlaneRef`.
  This corrects a bug where a certificate was previously always auto-provisioned
  and signed by the operator's shared cluster CA (the same one used for
  `ControlPlane`/`DataPlane` hybrid-mode mTLS elsewhere), regardless of whether
  there was any control plane configured to use it. On upgrade, an existing
  `controlPlaneRef`-less `AIGatewayDataPlane` hand-wired (via
  `spec.deployment.podTemplateSpec`) to a same-cluster, operator-managed
  `ControlPlane` loses that auto-issued certificate and must supply its own via
  `spec.deployment.podTemplateSpec`. `spec.certificateSecret` is not a valid
  remedy here: with no `spec.controlPlaneRef` it sets
  `CertificateProvisioned=False/ControlPlaneRefMissing` and the operator stops
  reconciling the Deployment, the HPA and the ingress Service entirely.
  [#5548](https://github.com/Kong/kong-operator/pull/5548)
- `AIGatewayDataPlane`: the Deployment's Pod template now carries a certificate
  checksum annotation. On upgrade, this causes a one-time rolling restart of
  every existing `AIGatewayDataPlane` Deployment that has a `spec.controlPlaneRef`.
  [#5548](https://github.com/Kong/kong-operator/pull/5548)

### Changed

- Security: harden containers for `MCPServerDataPlane`'s `Deployment` with
  a tight security context:
  - disallows privilege escalation
  - drop all capabilities
  - run as non-root user
  - read-only root filesystem
  This change enforces patching of `Deployment`s, which causes
  a rolling restart of the underlying `Pod`s when updating operator to this version.
  [#5771](https://github.com/Kong/kong-operator/pull/5771)
- AI Gateway configuration entities (`AIGatewayModel`, `AIGatewayPolicy`,
  `AIGatewayConsumer`, and the other `aiconfiguration.konghq.com` kinds):
  `spec.aiGatewayRef` now uses a dedicated `AIGatewayRef` type instead of the
  shared `commonv1alpha1.ObjectRef`. And configuration entities can target an
  on-prem `OnPremAIGateway` in addition to a `KonnectAIGateway`.
  [#5788](https://github.com/Kong/kong-operator/pull/5788)

### Fixes

- KonnectExtension: complete certificate cleanup when the referenced ControlPlane
  was deleted before extension status was persisted. Keep shared client-certificate
  Secret finalizers while another extension still uses the Secret or has pending
  certificate cleanup.
  [#5774](https://github.com/Kong/kong-operator/pull/5774)
- KonnectExtension: the extension now gets its `gateway.konghq.com/konnect-cleanup`
  finalizer before the reconciler stamps any cleanup finalizer
  (`gateway.konghq.com/secret-in-use`, `gateway.konghq.com/konnect-cleanup`) on the
  auto-generated certificate Secret. Previously the Secret gained its finalizers on one
  reconcile and the extension gained its own only on the next one, so a deletion in
  between (for example a Gateway torn down mid-provisioning) garbage-collected the
  extension while the Secret kept finalizers that only the extension's reconcile could
  release. The orphaned Secret then kept the whole namespace stuck in `Terminating`,
  and operations waiting for namespace deletion failed with a context deadline.
  [#5837](https://github.com/Kong/kong-operator/pull/5837)
- On-prem gateway: generate a distinct Kong route for each match when its parent
 `HTTPRoute` rule contains `ReplacePrefixMatch` typed `URLRewrite` filter or
 `requestRedirect` filter.
  This change will delete the combined Kong routes created for the matches with
  these filters in their parent rules and create new distinct ones.
 [#5521](https://github.com/Kong/kong-operator/pull/5521)
- Gateway: When using `gateway-operator.konghq.com/static-naming: "true"`, the name of
  the Control Plane created in Konnect is now qualified with the Gateway's namespace
  (`<namespace>_<gateway-name>`), preventing HTTP 409 conflicts between Gateways sharing
  a name across namespaces in the same Konnect organization. The Kubernetes
  `KonnectGatewayControlPlane` resource name is unchanged and still matches the Gateway's
  name. Control Planes already created in Konnect are not renamed.
  Note: Gateways with the same namespace and name deployed to multiple clusters sharing a
  Konnect organization still conflict; use `spec.konnect.mirror` for that scenario.
  [#4079](https://github.com/Kong/kong-operator/issues/4079)
- Konnect-hybrid gateways: resolve `spec.configFrom` and `spec.configPatches` of a
  `KongPlugin` attached to an `HTTPRoute` or `GRPCRoute` through an `ExtensionRef`
  filter. Both fields were previously ignored, so a plugin whose configuration came
  from a `Secret` was pushed to Konnect without it. The referenced `Secret`s are now
  watched, so changing one triggers a reconcile, and a failure to resolve them is
  reported instead of silently yielding an empty configuration.
  [#5600](https://github.com/Kong/kong-operator/pull/5600)
- Konnect reconciler: release the cleanup finalizer with a non-optimistic merge
  patch instead of an optimistic-locked update. A stale cached `resourceVersion`
  could previously make that write conflict, which silently requeued the
  reconcile and deleted the same entity from Konnect a second time.
- MCP server: an advanced-mode `MCPServer` (user-created, not mirrored by the
  operator) was deleted on the first sync after creation, because the control
  plane sync withheld its Konnect ID from the set of servers considered still
  present. It is now kept, and it is annotated with the latest Konnect MCP
  signal and reconciled like a mirrored `MCPServer`.
- MCP server: a new Konnect MCP signal now redeploys the `MCPServerDataPlane`'s
  `Deployment` so its init container re-fetches the updated server code.
  Previously, only a change in the remote MCP server's own version triggered a
  redeploy, so config changes surfaced through the signal API alone were never
  picked up.
  [#5643](https://github.com/Kong/kong-operator/pull/5643)
- On-prem gateway: keep tags of translated Kong certificate stable when multiple
  `Secret`s have the same certificate content. The tags generated from the `Secret`
  with the earliest creation timestamp are chosen, and the one with the lowest
  UID when a tie happens.
  This aligns with choosing ID of the translated certificate.
  [#5657](https://github.com/Kong/kong-operator/pull/5657)
- Fix compatibility with Gateway API in version lower than v1.5.0,
  where `ReferenceGrant` is only served at `v1beta1`.
  [#5683](https://github.com/Kong/kong-operator/pull/5683)
- MCP server: fixed listing MCP servers of a control plane across multiple
  pages. The full `meta.page.next` URI was passed as the `page[after]` request
  parameter instead of only the item cursor it contains, malforming every
  page 2+ request: the fetch loop either retried the rejected request forever,
  never returning any MCP server, or, if Konnect ignored the invalid cursor,
  re-fetched the first page indefinitely. The item cursor is now extracted from
  the next-page URI, and a fetch that cannot follow pagination to the end fails
  and is retried with a backoff instead of returning a truncated list, which
  was treated as authoritative and deleted the in-cluster `MCPServer`s missing
  from it.
  [#5727](https://github.com/Kong/kong-operator/pull/5727)

## [v2.3.5]

> Release date: 2026-12-21

### Changed

- Konnect: Kong Gateway entities are no longer PUT to Konnect on every sync
  period. The operator sends a PUT only when the entity's desired state changes
  in Kubernetes, including referenced objects such as KongPlugins and Secrets.
  Otherwise it polls the control plane's expected config version once per sync
  period. When the version changes because of a write the operator didn't make,
  it GETs each entity and sends a PUT only if the entity drifted.
  [#6741](https://github.com/Kong/kong-operator/pull/6741)
  [#6864](https://github.com/Kong/kong-operator/pull/6864)

### Fixes

- Deleting a Konnect entity whose `controlPlaneRef` was never resolved, for
  example one that references a Control Plane Group or a Control Plane that was
  never programmed, no longer hangs on the `gateway.konghq.com/konnect-cleanup`
  finalizer.
  [#6755](https://github.com/Kong/kong-operator/pull/6755)
  [#7181](https://github.com/Kong/kong-operator/pull/7181)
- `Gateway` listeners with the same hostname on different ports, such as
  `HTTP` on 80 and `HTTPS` on 443, are no longer reported as
  `Conflicted=True`, `HostnameConflict`, and are now `Accepted=True`. On
  hybrid (Konnect) Gateways, routes attached to these listeners are now
  accepted and programmed in Konnect. Listeners now conflict on hostname only
  when they also share port and protocol, as the Gateway API specifies.
  [#6889](https://github.com/Kong/kong-operator/pull/6889)
  [#7179](https://github.com/Kong/kong-operator/pull/7179)
- The operator now retries removing the `gateway-operator.konghq.com/wait-for-owner`
  finalizer from DataPlane-owned resources when the object was modified
  concurrently, instead of failing the reconcile with a conflict error.
  [#6790](https://github.com/Kong/kong-operator/pull/6790)
  [#7175](https://github.com/Kong/kong-operator/pull/7175)
- Konnect entities that resolve API authentication through a parent chain,
  including Event Gateway policies and AI Gateway consumer credentials, no longer
  get stuck terminating when an ancestor has already been deleted. Their cleanup
  finalizer is now released during deletion if an ancestor no longer exists.
  [#6080](https://github.com/Kong/kong-operator/pull/6080)
  [#7172](https://github.com/Kong/kong-operator/pull/7172)
- `KongPluginInstallation` retries a failed plugin image fetch with backoff,
  logs the error, and emits an event on the resource. Updating the referenced
  pull Secret now triggers a reconcile, so rotated credentials recover the
  installation without a restart.
  [#7139](https://github.com/Kong/kong-operator/pull/7139)
  [#7162](https://github.com/Kong/kong-operator/pull/7162)
- Konnect: fix hot retry loop when Konnect returns 5xx on entity update
  (e.g. Event Gateway update returning 500). The Konnect trace ID is now
  cleared from Konnect 5xx API errors in the `Programmed` condition
  message, and 5xx update errors are returned to controller-runtime so its
  exponential backoff applies.
  [#6008](https://github.com/Kong/kong-operator/pull/6008)
  [#6813](https://github.com/Kong/kong-operator/pull/6813)
- Konnect: the membership of a `KonnectGatewayControlPlane` group is only sent
  to Konnect when it differs from the current membership. An unchanged group
  is no longer PUT on every sync period, so its expected config version stays
  the same and its data planes no longer resync periodically.
  [#6945](https://github.com/Kong/kong-operator/pull/6945)
  [#7047](https://github.com/Kong/kong-operator/pull/7047)
- Konnect: when the expected config version of a Kong Gateway control plane
  cannot be read, unchanged entities are now verified with a GET instead of
  being sent to Konnect. A failed version read is retried after a short
  backoff, rate limits requeue with their `Retry-After`, and a GET error
  other than `404` requeues instead of sending the entity.
  [#6942](https://github.com/Kong/kong-operator/pull/6942)
  [#7135](https://github.com/Kong/kong-operator/pull/7135)
- Hybrid Gateway route controllers no longer reconcile all routes after each
  periodic Konnect sync. They now ignore updates of generated Kong entities
  in which only the `lastTransitionTime` of a condition changed.
  [#6885](https://github.com/Kong/kong-operator/pull/6885)
  [#7071](https://github.com/Kong/kong-operator/pull/7071)
- Konnect entities: a 4xx error that the Konnect SDK does not declare, no longer
  puts the per-request trace ID in the `Programmed` condition.
  [#6797](https://github.com/Kong/kong-operator/pull/6797)
  [#6814](https://github.com/Kong/kong-operator/pull/6814)
- Konnect entities: when an entity is not found in Konnect and cannot be
  created again because its parent no longer exists in Konnect, the operator
  sets the `Programmed` condition to `False` with the `ParentNotFound` reason.
  [#6798](https://github.com/Kong/kong-operator/pull/6798)
  [#6815](https://github.com/Kong/kong-operator/pull/6815)
- `HTTPRoute` and `Ingress` paths with the `Exact` or `PathPrefix` match type
  now match literally when they contain regex metacharacters such as `.`, `(`,
  `)`, `*`, `+` or `$`.
  [#6966](https://github.com/Kong/kong-operator/pull/6966)
  [#6973](https://github.com/Kong/kong-operator/pull/6973)
- The admission webhook no longer fails or wrongly rejects changes while
  another `Gateway` is starting, for example `KongPlugin` changes failing with
  `internal validation error`. It now validates against a Kong Gateway that
  already received its configuration and license, instead of one still
  waiting for its first sync.
  [#6808](https://github.com/Kong/kong-operator/pull/6808)
  [#7072](https://github.com/Kong/kong-operator/pull/7072)
- With several on-prem `Gateway`s, the admission webhook accepts a
  `KongPlugin` or `KongClusterPlugin`, or a change to a `Secret` they use, when
  any of the Kong Gateways accepts it. Before, it validated against one
  Gateway picked at random and could reject a plugin meant for another
  Gateway, for example a custom plugin installed on only one of them.
  Gateways that are still starting, or have no running data plane, are only
  used when no ready Gateway can validate.
  [#6893](https://github.com/Kong/kong-operator/pull/6893)
  [#7072](https://github.com/Kong/kong-operator/pull/7072)
- Konnect: a rate limited (`429`) create, update or delete of a Konnect entity
  no longer makes the operator retry in a tight loop. The `Programmed`
  condition message held the body of the response, which has the remaining wait
  and a trace ID that change on each attempt. Each status update then started a
  new reconcile at once, so the operator sent about 85 requests a second and
  ignored the `Retry-After` wait. The message is now the same on each attempt.
  A `429` that Konnect sends as `application/problem+json`, which the SDK
  returns as a `TooManyRequestsError`, is now also treated as rate limited with
  the default 15 s wait, because the operator reads no `Retry-After` for it.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7115](https://github.com/Kong/kong-operator/pull/7115)
- Konnect: the `Programmed` condition message no longer holds the trace ID of
  the failed request for an `Unauthorized`, `Forbidden`, `Gone`,
  `PreconditionFailed`, `UnsupportedMediaType` or `APISlugConflict` error from
  Konnect. The trace ID differs on each attempt.
  Each status update then started a new reconcile at once, so the operator
  sent requests in a tight loop. The message is now the same on each attempt.
  The trace ID stays in the operator logs.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7115](https://github.com/Kong/kong-operator/pull/7115)
- Konnect: the error in the `operation in Konnect API failed` log line now
  ends with the trace ID of the Konnect response (its `x-trace-id` header), for
  example `(trace ID: 0123abcd)`. A user can give it to support. The trace ID is
  not in the `Programmed` condition message.
  [#7088](https://github.com/Kong/kong-operator/pull/7088)
  [#7115](https://github.com/Kong/kong-operator/pull/7115)
- An operator restart no longer makes `DataPlane`s return `404` for all routes
  for one sync period because configs without routes were pushed after the
  restart.
  [#7107](https://github.com/Kong/kong-operator/pull/7107)
  [#7117](https://github.com/Kong/kong-operator/pull/7117)
- `Gateway` listeners that allow routes from namespaces chosen by a selector
  now count attached routes from every matching namespace in
  `status.listeners[].attachedRoutes`. Before, only one of the matching
  namespaces was counted.
  [#7074](https://github.com/Kong/kong-operator/pull/7074)
  [#7076](https://github.com/Kong/kong-operator/pull/7076)
- Konnect: an `AIGatewayMCPServer` passthrough or conversion listener that uses
  `aclAttributeType: oauthAccessToken` no longer fails to program with HTTP
  `400` because the operator sent empty `acls` and `default_tool_acls` objects.
  The objects are now sent only when they contain consumer group references.
  [#6547](https://github.com/Kong/kong-operator/pull/6547)
- Hybrid Gateway cleanup that deletes child resources in several steps now
  continues each step right away instead of waiting for the work queue's
  retry backoff, so deleting a `Gateway` or cleaning up orphans does not slow
  down as the number of steps grows.
  [#6517](https://github.com/Kong/kong-operator/pull/6517)
  [#6542](https://github.com/Kong/kong-operator/pull/6542)

## [v2.3.4]

> Release date: 2026-10-23

### Fixes

- HybridGateway root-object controllers (e.g. HTTPRoute) no longer spend several
  seconds per reconcile scanning every managed Kong resource during orphan
  cleanup and status computation. Ownership of child resources is now resolved
  through a cached field index over the hybrid-routes annotations instead of
  broad managed-by label listing with per-item live API reads, so configuration
  changes are reconciled promptly at large entity counts.
  [#6141](https://github.com/Kong/kong-operator/pull/6141)

## [v2.3.3]

> Release date: 2026-10-12

### Fixed

- Konnect: a `KonnectExtension` now registers the certificate of its
  certificate `Secret` in Konnect again when that certificate changes, for
  example when the `Secret` is deleted and regenerated. Before, the
  `KongDataPlaneClientCertificate` kept the previous certificate (its
  `spec.cert` is immutable) while the `KonnectExtension` stayed ready, so new
  `DataPlane` Pods got `401` from Konnect. The new certificate is registered
  next to the previous one, which is deleted only after managed consumers
  finish migrating and no running or terminating Pod still mounts it.
  Automatically provisioned certificates are renewed using `--cert-ttl`
  and `--cert-expiration-margin`. Manually provisioned certificates use
  immutable owned Secret snapshots so in-place issuer renewal cannot reach
  Pods before Konnect accepts the new certificate. The source Secret remains
  externally managed, and status references the snapshot. Deleting a current
  Manual snapshot creates a replacement and preserves the original mount
  until consumers migrate, without removing the unchanged Konnect registration.
  The extension remains unready until its current certificate is programmed.
  [#5982](https://github.com/Kong/kong-operator/pull/5982)

## [v2.3.2]

> Release date: 2026-09-28

### Breaking changes

- `AIGatewayMCPServer`: `route` (under the `conversion-listener`/`conversion-only`/
  `listener`/`passthrough-listener`/`upstream-server` `config`) changes from an
  untyped string map to a structured matcher object, with `paths`/`hosts`/`methods`
  as proper lists and `headers` as a map of header name to list of values. The
  previous shape could only hold scalar strings, so `paths`/`hosts`/`methods`
  could never be expressed as the arrays Kong's route matching actually requires,
  and every `AIGatewayMCPServer` with a non-empty `route` failed to reconcile
  (`Programmed=False`/`FailedToCreate`) with an SDK unmarshal error.
  Recovery: change `route.paths`/`route.hosts`/`route.methods` from a bare string
  to a list, e.g. `paths: /mcp/foo` becomes `paths: [/mcp/foo]`.
  [#5804](https://github.com/Kong/kong-operator/pull/5804)
  [#5835](https://github.com/Kong/kong-operator/pull/5835)
- `AIGatewayMCPServer`: reference fields changed from plain string items (holding
  the referenced entity's Konnect name) to ref objects holding the referenced
  CR's `metadata.name`; the operator now resolves them to the referenced
  entity's Konnect name at reconcile time. Affected fields:
  `spec.apiSpec.listener.sources` (now references `AIGatewayMCPServer` CRs),
  `access.{consumer,oauthAccessToken}.authStrategies` (now references
  `AIGatewayAuthStrategy` CRs), and
  `access.{consumer,oauthAccessToken}.{acls,defaultToolAcls}.{allow,deny}` as
  well as `tools[].access.acls.{allow,deny}` (now reference
  `AIGatewayConsumerGroup` CRs).
  On upgrade, existing `AIGatewayMCPServer` objects carrying the old string
  items fail schema validation and fail typed decode in the controller cache.
  Re-apply each affected `AIGatewayMCPServer` with the new object syntax
  (`- name: <metadata.name-of-referenced-CR>`) to repair it.
  [#5737](https://github.com/Kong/kong-operator/pull/5737)
  [#5838](https://github.com/Kong/kong-operator/pull/5838)

### Added

- `AIGatewayMCPServer`: reference fields now carry the referenced CR's
  `metadata.name` and the operator resolves them to the referenced entity's
  Konnect name at reconcile time: `spec.apiSpec.listener.sources` now references
  `AIGatewayMCPServer` CRs, `access.{consumer,oauthAccessToken}.authStrategies`
  reference `AIGatewayAuthStrategy` CRs, and
  `access.{consumer,oauthAccessToken}.{acls,defaultToolAcls}.{allow,deny}` as
  well as `tools[].access.acls.{allow,deny}` reference `AIGatewayConsumerGroup`
  CRs.
  [#5737](https://github.com/Kong/kong-operator/pull/5737)
  [#5838](https://github.com/Kong/kong-operator/pull/5838)

### Fixes

- `AIGatewayMCPServer`: fixed `route` (`spec.apiSpec.<variant>.config.route`, in all
  five variants: `conversion-only`, `conversion-listener`, `listener`,
  `passthrough-listener`, `upstream-server`) being generated as an untyped
  `map[string]string` instead of a structured matcher object. Because a string map
  only holds scalar values, `paths`/`hosts`/`methods` could not be expressed as the
  lists Kong's route matching requires: `kubectl apply` accepted the resource, but
  every `AIGatewayMCPServer` with a non-empty `route` then failed to reconcile with
  `Programmed=False`/`FailedToCreate` and an SDK unmarshall error
  (`could not unmarshall ... into any supported union types for
  AIGatewayMCPServerRouteWithMatcher`), making the field unusable in practice. The
  root cause was in `crd-from-oas`, which fell back to `map[string]string` for a
  schema composed via `allOf`; the generator now merges the `allOf` members'
  properties, and the API types, CRDs, chart and docs are regenerated from the
  unchanged OpenAPI spec. See the breaking change entry above for the required
  manifest update.
  [#5804](https://github.com/Kong/kong-operator/pull/5804)
  [#5835](https://github.com/Kong/kong-operator/pull/5835)
- KonnectExtension: complete certificate cleanup when the referenced ControlPlane
  was deleted before extension status was persisted. Keep shared client-certificate
  Secret finalizers while another extension still uses the Secret or has pending
  certificate cleanup.
  [#5774](https://github.com/Kong/kong-operator/pull/5774)
  [#5778](https://github.com/Kong/kong-operator/pull/5778)
- Fix compatibility with Gateway API in version lower than v1.5.0,
  where `ReferenceGrant` is only served at `v1beta1`.
  [#5683](https://github.com/Kong/kong-operator/pull/5683)
  [#5693](https://github.com/Kong/kong-operator/pull/5693)
- Gateway: When using `gateway-operator.konghq.com/static-naming: "true"`, the name of
  the Control Plane created in Konnect is now qualified with the Gateway's namespace
  (`<namespace>_<gateway-name>`), preventing HTTP 409 conflicts between Gateways sharing
  a name across namespaces in the same Konnect organization. The Kubernetes
  `KonnectGatewayControlPlane` resource name is unchanged and still matches the Gateway's
  name. Control Planes already created in Konnect are not renamed.
  Note: Gateways with the same namespace and name deployed to multiple clusters sharing a
  Konnect organization still conflict; use `spec.konnect.mirror` for that scenario.
  [#4079](https://github.com/Kong/kong-operator/issues/4079)
- Konnect-hybrid gateways: resolve `spec.configFrom` and `spec.configPatches` of a
  `KongPlugin` attached to an `HTTPRoute` or `GRPCRoute` through an `ExtensionRef`
  filter. Both fields were previously ignored, so a plugin whose configuration came
  from a `Secret` was pushed to Konnect without it. The referenced `Secret`s are now
  watched, so changing one triggers a reconcile, and a failure to resolve them is
  reported instead of silently yielding an empty configuration.
  [#5600](https://github.com/Kong/kong-operator/pull/5600)
  [#5707](https://github.com/Kong/kong-operator/pull/5707)
- On-prem gateway: keep tags of translated Kong certificate stable when multiple
  `Secret`s have the same certificate content. The tags generated from the `Secret`
  with the earliest creation timestamp are chosen, and the one with the lowest
  UID when a tie happens.
  This aligns with choosing ID of the translated certificate.
  [#5657](https://github.com/Kong/kong-operator/pull/5657)
  [#5733](https://github.com/Kong/kong-operator/pull/5733)
- Fix unnecessary reconciliations caused by incorrect status conditions updates.
  [#5802](https://github.com/Kong/kong-operator/pull/5802)
  [#5820](https://github.com/Kong/kong-operator/pull/5820)

## [v2.3.1]

> Release date: 2026-09-09

### Fixes

- On-prem gateway: generate a distinct Kong route for each match when its parent
 `HTTPRoute` rule contains `ReplacePrefixMatch` typed `URLRewrite` filter or
 `requestRedirect` filter.
  This change will delete the combined Kong routes created for the matches with
  these filters in their parent rules and create new distinct ones.
 [#5521](https://github.com/Kong/kong-operator/pull/5521) [#5542](https://github.com/Kong/kong-operator/pull/5542)

## [v2.3.0]

> Release date: 2026-09-01

### Breaking changes

- A cross-namespace reference from a `KonnectAPIAuthConfiguration` to a `Secret`
  (via `spec.secretRef.namespace`) now requires a `KongReferenceGrant` in the
  Secret's namespace permitting it. Without the grant the configuration reports
  `ResolvedRefs=False` with reason `RefNotPermitted` and is marked invalid.
  Previously such references were allowed with a warning only.
  [#2908](https://github.com/Kong/kong-operator/issues/2908)
- EventGateway CRDs (Tech Preview) which allow referencing a `Secret` through
  `secretRef`, now require the key name to be provided.

  So:

  ```yaml
  type: secretRef
  secretRef:
    name: my-backend-cluster-tls
  ```

  Becomes:

  ```yaml
  type: secretRef
  secretRef:
    name: my-backend-cluster-tls
    key: tls.crt # Key name depends on the type of referenced Secret.
  ```

- All the CRDs generated from Konnect OpenAPISpec with a parent reference now
  have a CEL validation rule which ensures that the parent reference is immutable
  when a resource has `Programmed` condition set to `True` in its status,
  meaning that it is already configured in Konnect.
  This prevents the unsupported scenarios through breaking changes in the already
  released EventGateway CRDs (Tech Preview), including
  - `EventGatewayVirtualCluster`
  - `EventGatewayVirtualClusterConsumePolicy`
  - `EventGatewayVirtualClusterPolicy`
  - `EventGatewayVirtualClusterProducePolicy`
  [#4824](https://github.com/Kong/kong-operator/pull/4824)

### Added

- Kong entities generated by Konnect-hybrid gateways now propagate the
  `konghq.com/tags` annotation to their `spec.tags`. Set it on the backend
  Service (KongService/KongUpstream/KongTarget), the HTTPRoute or TLSRoute
  (KongRoute), or the TLS Secret (KongCertificate/KongSNI).
  [#4924](https://github.com/Kong/kong-operator/pull/4924)
- Konnect: allow root Konnect entities to reference `KonnectAPIAuthConfiguration`
  resources across namespaces using `authRef.namespace` and `KongReferenceGrant`.
  [#4839](https://github.com/Kong/kong-operator/pull/4839)
- API: expose `trafficDistribution` and `internalTrafficPolicy` in `DataPlane`,
  `GatewayConfiguration` and `KegDataPlane` `ServiceOptions`. Both fields are
  propagated to the managed Kubernetes Service during reconciliation.
  [#4610](https://github.com/Kong/kong-operator/pull/4610)
- API: add PrintColumns for KongTarget upstream and target fields.
  [#4576](https://github.com/Kong/kong-operator/pull/4576)
- AIGateway:
  - introduce `AIGatewayDataPlane` CRD with reconciler
  [#4690](https://github.com/Kong/kong-operator/pull/4690), [#4797](https://github.com/Kong/kong-operator/pull/4797)
  - introduce `KonnectAIGateway` CRD with reconciler
  [#4760](https://github.com/Kong/kong-operator/pull/4760), [#4792](https://github.com/Kong/kong-operator/pull/4792), [#4848](https://github.com/Kong/kong-operator/pull/4848)
  - introduce `AIGatewayDataPlaneCertificate` CRD with reconciler
  [#4772](https://github.com/Kong/kong-operator/pull/4772)
  - introduce `AIGatewayPolicy` CRD with reconciler. Configurations can be
    sourced from a key in a Kubernetes `Secret`. The value in secret should
    be valid JSON or YAML format.
  [#4781](https://github.com/Kong/kong-operator/pull/4781)
  [#4856](https://github.com/Kong/kong-operator/pull/4856)
  - introduce `AIGatewayAgent` CRD with reconciler.
  [#4776](https://github.com/Kong/kong-operator/pull/4776)
  - introduce `AIGatewayModelProvider` CRD with reconciler. Credentials can be sourced
    from a Kubernetes `Secret`s.
    [#4793](https://github.com/Kong/kong-operator/pull/4793)
    [#4798](https://github.com/Kong/kong-operator/pull/4798)
  - introduce `AIGatewayConsumer` and `AIGatewayConsumerCredential` CRDs with
  reconcilers. Credentials are modelled as a separate resource referencing the
  consumer, mirroring the Konnect API hierarchy.
  [#4804](https://github.com/Kong/kong-operator/pull/4804)
  - introduce `AIGatewayConsumerGroup` CRD with reconciler.
  [#4822](https://github.com/Kong/kong-operator/pull/4822)
  - allow `AIGatewayConsumer` resources to reference `AIGatewayConsumerGroup`
    resources.
  [#4910](https://github.com/Kong/kong-operator/pull/4910)
  - introduce `AIGatewayIdentityProvider` CRD with reconciler.
  [#4852](https://github.com/Kong/kong-operator/pull/4852)
  - introduce `AIGatewayMCPServer` CRD with reconciler.
  [#4836](https://github.com/Kong/kong-operator/pull/4836)
  - `KonnectAIGateway` now supports `spec.source: Mirror`, referencing an
    existing Konnect AI Gateway by ID (`spec.mirror.konnect.id`) instead of
    creating one. `Origin` (the default) is unchanged.
    [#4928](https://github.com/Kong/kong-operator/pull/4928)
- GRPCRoute: enable GRPCRoute for on-prem gateway
  [#4364](https://github.com/Kong/kong-operator/pull/4364)
- Support `spec.deployment.labels` and `spec.deployment.annotations` for metadata
  of underlying dataplane `Deployment` for:
  - `DataPlane` [#5037](https://github.com/Kong/kong-operator/pull/5037)
  - `AIGatewayDataPlane` [#5081](https://github.com/Kong/kong-operator/pull/5081)
  - `KegDataPlane` [#5088](https://github.com/Kong/kong-operator/pull/5088)
  - `MCPServerDataPlane` [#5150](https://github.com/Kong/kong-operator/issues/5150)
  with safe managed-key removal so operator-managed keys are removed without
  clobbering external labels or annotations. This change causes a rolling
  restart of the underlying `Pod`s when updating operator to this version,
  no matter whether the user has set any labels or annotations.
- EventGateway CRDs: added `EventGatewaySchemaRegistry` CRD and reconciliation logic.
  [#5017](https://github.com/Kong/kong-operator/pull/5017)
- Gateway: Support `TCPRoute` for on-prem gateways.
  [#4207](https://github.com/Kong/kong-operator/pull/4207)
- Gateway: Support `UDPRoute` for on-prem gateways.
  [#4747](https://github.com/Kong/kong-operator/pull/4747)
  [#5028](https://github.com/Kong/kong-operator/pull/5028)
  [#5031](https://github.com/Kong/kong-operator/pull/5031)
  [#5033](https://github.com/Kong/kong-operator/pull/5033)
- `HybridGateway`: add controller and translator support for Gateway API `TCPRoute` resources.
  [#4727](https://github.com/Kong/kong-operator/pull/4727)
  [#5018](https://github.com/Kong/kong-operator/pull/5018)
- Added option to disable `DataPlane`'s probes by specifying it as `{}`.
  Using `{}` previously caused the operator to use default values for the probes
  (no effect), which was not the intended behavior.
  Now, the operator will not set any probes on the `DataPlane` whenever `{}` is specified.
  [#5117](https://github.com/Kong/kong-operator/pull/5117)
- `KongCertificate`: `spec.cert`, `spec.key`, `spec.cert_alt` and `spec.key_alt`
  now explicitly support Kong vault references (e.g.
  `{vault://certvault/my-service-key}`) in addition to inline PEM material, so
  certificate material can be kept out of Kubernetes and resolved by Kong
  Gateway at runtime. Values that start with `{vault:` are validated against the
  vault reference format at admission time, valid references are passed to
  Konnect unchanged.
  [#5159](https://github.com/Kong/kong-operator/pull/5159)
- Added `MCPServerDataPlane` CRD to handle MCPServer's data plane reconciliation.
  [#5134](https://github.com/Kong/kong-operator/pull/5134)

- `HybridGateway`: Support `UDPRoute` for hybrid
  [#5160](https://github.com/Kong/kong-operator/pull/5160)
  [#5163](https://github.com/Kong/kong-operator/pull/5163)
  [#5164](https://github.com/Kong/kong-operator/pull/5164)
- `KongVault`: added `spec.configStoreRef`, which references a `KonnectConfigStore`
  by Kubernetes name instead of requiring the Konnect-generated Config Store ID to
  be copied into `spec.config.config_store_id` by hand. The referenced store's
  Konnect ID is resolved during reconciliation and sent to Konnect as the vault
  backend's `config_store_id`. The field is only accepted when `spec.backend` is
  `konnect` and is mutually exclusive with `config_store_id` in `spec.config`;
  setting `config_store_id` directly keeps working unchanged. A new
  `ConfigStoreRefValid` status condition reports a missing, invalid, or
  not-yet-programmed reference, and the `KongVault` is reconciled automatically
  once the referenced `KonnectConfigStore` is programmed.
  [#5208](https://github.com/Kong/kong-operator/pull/5208)
  [#5211](https://github.com/Kong/kong-operator/pull/5211)
- `MCPServerDataPlane`: added `spec.deployment.podTemplateSpec.metadata.labels`
  and `.annotations`, letting users set custom labels/annotations on the Pods of
  the owned Deployment (as opposed to the Deployment object itself). Keys
  managed by the operator (the `app` selector label, the operator's own labels,
  and the MCP server version annotation) cannot be overridden.
- `KongVault`: `spec.configStoreRef` now requires the referenced namespace to
  permit the reference with a `KongReferenceGrant`. `KongVault` is cluster-scoped,
  so the grant's `from` entry has to use `namespace: ""`, and `KonnectConfigStore`
  is now accepted as a `to` kind. Without a matching grant the `KongVault` reports
  `ConfigStoreRefValid=False` with reason `RefNotPermitted` and is not pushed to
  Konnect.
  [#5221](https://github.com/Kong/kong-operator/pull/5221)
- HybridGateway: Support GRPCRoute for hybrid
  [#5139](https://github.com/Kong/kong-operator/pull/5139)
  [#5141](https://github.com/Kong/kong-operator/pull/5141)
- AIGateway: Support referring to `AIGatewayConsumerGroup`s in ACL allow/deny
  lists in `AIGatewayAgent` and `AIGatewayModel`.
  [#5307](https://github.com/Kong/kong-operator/pull/5307)
- `AIGatewayDataPlane`: added a `ServiceReady` status condition and a
  `status.addresses` field that expose the ingress Service's readiness and
  reachable addresses. For `LoadBalancer`-type Services, `ServiceReady` stays
  `False` until an external address is allocated, which also blocks the overall
  `Ready` condition; `ClusterIP` and `NodePort` Services are always considered
  ready. The external hostname or IP is visible in `status.addresses` once
  allocated.
  [#5391](https://github.com/Kong/kong-operator/pull/5391)
- Added `AIGatewayAuthStrategy` CRD
  [#5405](https://github.com/Kong/kong-operator/pull/5405)
- `AIGatewayDataPlane`: reconcile a `HorizontalPodAutoscaler` from
  `spec.deployment.scaling.horizontal`. When horizontal scaling is configured
  the operator creates and keeps an HPA up to date; when the configuration is
  removed the HPA is deleted so it no longer conflicts with a static replica
  count. The operator's RBAC now includes `create;get;list;patch;watch;delete`
  on `horizontalpodautoscalers` for the AIGatewayDataPlane controller.
  [#5406](https://github.com/Kong/kong-operator/pull/5406)
- `KegDataPlane`: reconcile a `HorizontalPodAutoscaler` from
  `spec.deployment.scaling.horizontal`. When horizontal scaling is configured
  the operator creates and keeps an HPA up to date; when the configuration is
  removed the HPA is deleted so it no longer conflicts with a static replica
  count. The operator's RBAC now includes `create;get;list;patch;watch;delete`
  on `horizontalpodautoscalers` for the KegDataPlane controller.
  [#5456](https://github.com/Kong/kong-operator/pull/5456)
- `KegDataPlane`: added a `ServiceReady` status condition and a
  `status.addresses` field that expose the Kafka Service's readiness and
  reachable addresses. For `LoadBalancer`-type Services, `ServiceReady` stays
  `False` until an external address is allocated, which also blocks the overall
  `Ready` condition; `ClusterIP` and `NodePort` Services are always considered
  ready. The external hostname or IP is visible in `status.addresses` once
  allocated.
  [#5457](https://github.com/Kong/kong-operator/pull/5457)
- `MCPServerDataPlane` exposes `spec.deployment.podTemplateSpec.spec.containers[].resources`
  matched by field `name` to adjust the resource requests and limits of the owned Deployment's
  containers (e.g. `mcp-server` or `init-mcp-server`). Names that don't match a container the
  operator manages are ignored.
- Support using `tags` field in `KongPlugin` and `KongClusterPlugin` to specify
  tags in generated Kong plugins in on-prem gateways and Konnect hybrid gateways.
  [#5325](https://github.com/Kong/kong-operator/pull/5325)
  [#5354](https://github.com/Kong/kong-operator/pull/5354)
- `AIGatewayDataPlane`: made `spec.controlPlaneRef` optional. When omitted, the
  operator performs no `KonnectAIGateway` lookup or certificate registration
  automation, letting the AI Gateway be configured against a manually-managed
  control plane and certificate via `spec.deployment.podTemplateSpec`.
  `controlPlaneRef` is immutable once set: it can be added later, but not
  removed or changed to a different reference.
  [#5470](https://github.com/Kong/kong-operator/pull/5470)

### Changed

- Konnect related fields in `GatewayConfiguration` are immutable now,
  because for underlying `KonnectGatewayControlPlane` these fields
  have been always immutable.
  [#4599](https://github.com/Kong/kong-operator/pull/4599)
- Bump `sigs.k8s.io/gateway-api` from `v1.5.1` to `v1.6.0`.
  [#4639](https://github.com/Kong/kong-operator/pull/4639)
  [#4713](https://github.com/Kong/kong-operator/pull/4713)
- `HybridGateway`: treat malformed annotations as errors
  [#4530](https://github.com/Kong/kong-operator/pull/4530)
- Conformance: enable HTTPRouteBackendTimeout
  [#4714](https://github.com/Kong/kong-operator/pull/4714)
- Conformance: enable `GRPCRoute` conformance tests for on-prem.
  [#4673](https://github.com/Kong/kong-operator/pull/4673)
- Kong Event Gateway: update the default KEG DataPlane image to `kong/kong-event-gateway:1.2.1`.
  [#5137](https://github.com/Kong/kong-operator/pull/5137)
- `AIGateway`: Reference `AIGatewayPolicy` resources by `AIGatewayPolicyRef` in
  the nested fields of `AIGatewayModel` and `AIGatewayMCPServer`.
  [#4990](https://github.com/Kong/kong-operator/pull/4990)
- Security: harden container for `AIGatewayDataPlane` and `KegDataPlane`
  runtime `Deployment` with a tight security context:
  - disallows privilege escalation
  - drop all capabilities (except for `NET_BIND_SERVICE` to allow binding to ports < 1024)
  - run as non-root user
  - read-only root filesystem
  This change enforces patching of `Deployment`s, which causes
  a rolling restart of the underlying `Pod`s when updating operator to this version.
  For `DataPlane`, the same hardening is available but opt-in: set
  `spec.deployment.hardened: Enabled` (or for Gateway-managed `DataPlane`s,
  `spec.dataPlaneOptions.deployment.hardened: Enabled` on the `GatewayConfiguration`)
  to enable it. Note that, after operator upgrade, `DataPlane`s' `Deployment`s
  will be rolled out regardless and `Pod`s will be recreated.
  [#4953](https://github.com/Kong/kong-operator/pull/4953)
- Add timeouts to `ControlPlane`'s health check server
  [#5023](https://github.com/Kong/kong-operator/pull/5023)
- `HybridGateway`: use the shared server-side apply `TypeConverterProvider` /
  `ApplyIfChanged` for state enforcement instead of a bespoke managed-fields
  diff/apply implementation, removing the now unused
  `controller/hybridgateway/managedfields` package.
  [#5052](https://github.com/Kong/kong-operator/pull/5052)
- Deprecate the legacy `AIGateway` CRD in `gateway-operator.konghq.com/v1alpha1`
  and its controller. Use `AIGateway*` CRDs in `konnect.konghq.com/v1alpha1`
  instead.
  [#5114](https://github.com/Kong/kong-operator/pull/5114)
- `Gateway`: update the default `DataPlane` image to `kong/kong-gateway:3.15`.
  [#5095](https://github.com/Kong/kong-operator/pull/5095)
- `MCPServer` CRD is split into `MCPServer` and `MCPServerDataPlane` CRD.
  The latter handles MCPServer's data plane reconciliation.
  [#5134](https://github.com/Kong/kong-operator/pull/5134)
- Konnect entities whose parent reference is derived from the Konnect API path
  now reject changes to that reference once the entity is `Programmed`, matching
  the behavior that already applied to every other Konnect entity.
  [#5207](https://github.com/Kong/kong-operator/pull/5207)
- `AIGateway`: enable AIGatewayAgent and AIGatewayModel to reference IdentityProvider
  [#5265](https://github.com/Kong/kong-operator/pull/5265)
- Enable KONG_USE_STANDARD_GRPC_STATUS_CODES on dataplanes by default and run all
  core level GRPCRoute conformance tests.
  [#5366](https://github.com/Kong/kong-operator/pull/5366)
- Moved `AIGatewayAgent`, `AIGatewayAuthStrategy`, `AIGatewayConsumer`,
  `AIGatewayConsumerCredential`, `AIGatewayConsumerGroup`,
  `AIGatewayIdentityProvider`, `AIGatewayMCPServer`, `AIGatewayModel`,
  `AIGatewayModelProvider` and `AIGatewayPolicy` from the `konnect.konghq.com`
  API group to a new `aiconfiguration.konghq.com` API group.
  [#5407](https://github.com/Kong/kong-operator/pull/5407)
- AIGateway: update the default AI Gateway DataPlane image to
  `kong/kong-ai-gateway-dev:2.0.3`.
  [#5459](https://github.com/Kong/kong-operator/pull/5459)

### Fixes

- `HybridGateway`: fix `HTTPRoute` and `TLSRoute` finalizer getting permanently
  stuck when the Konnect controller updated a child resource (`KongRoute`, `KongService`,
  `KongUpstream`) between Phase 4b's GET and its optimistic-lock PATCH, causing
  a conflict error and requeue. If a route deletion event was processed before the
  requeue fired, `HandleOrphanedResource` found the `hybrid-routes` annotation
  absent and skipped cleanup, leaving the finalizer blocked indefinitely. The fix
  bakes the annotation into the SSA Apply in Phase 4, eliminating the separate
  Phase 4b PATCH and the race window it created.
  [#4944](https://github.com/Kong/kong-operator/pull/4944)
- AIGateway/EventGateway: fix `AIGatewayDataPlane` and `KegDataPlane` not setting
  `Ready=False` when a dependency condition is unmet. `ensureReadyStatus` was only
  called on the happy path, so early-return branches (e.g. referenced
  `KonnectAIGateway` not found) left the `Ready` condition unset. The call is now
  deferred so it always runs, and a fast-path scan sets `Ready=False/DependenciesNotReady`
  immediately when any other condition is already `False`.
  [#4918](https://github.com/Kong/kong-operator/pull/4918)
- DataPlane: fix false-positive warnings about operator-managed environment
  variables (`KONG_CLUSTER_CERT`, `KONG_CLUSTER_CERT_KEY`) being set by the
  user. The Konnect extension processor injects these variables into the
  in-memory DataPlane spec as a staging area for deployment generation; the
  check now runs before that mutation so it only inspects what the user
  actually wrote to the DataPlane object in Kubernetes.
  [#4888](https://github.com/Kong/kong-operator/pull/4888)
- `Gateway`: stop overwriting the user-configured `KONG_STREAM_LISTEN` for TLS
  listeners. The operator now enforces only the listen port and the `ssl` token,
  preserving the bind address (e.g. `[::]` for IPv6) and any listen options
  (`reuseport`, `backlog=...`) set on the `GatewayConfiguration` DataPlane pod
  template. Multiple bind addresses (dual-stack, e.g.
  `0.0.0.0:<port> ssl reuseport, [::]:<port> ssl reuseport`) are preserved for each
  listener port. Defaults to `0.0.0.0` and `reuseport` when unset.
  [#4755](https://github.com/Kong/kong-operator/pull/4755)
- `Konnect`: prevent orphaned and duplicate Konnect entities when reconciliation
  races with the cached client. The cleanup finalizer is now added before the entity
  is created in Konnect, and the freshly created Konnect ID is kept in an in-memory
  store until the cached status reflects it. This lets deletion recover a missing
  Konnect ID (falling back to probing Konnect by Kubernetes UID, or by name for the
  tag-less Cloud Gateway types `KonnectCloudGatewayNetwork` and
  `KonnectCloudGatewayTransitGateway`) so an entity can still be cleaned up after an
  operator restart, and prevents creating a duplicate entity when a stale cached
  status has not yet caught up to the persisted Konnect ID.
  [#4650](https://github.com/Kong/kong-operator/pull/4650)
- `HybridGateway`: merge duplicate `KongTarget`s when multiple `backendRef`s in
  an `HTTPRoute` or `TLSRoute` rule resolve to the same pod IP and port.
  Previously one target per backendRef per endpoint was created, causing Konnect
  400 uniqueness-constraint rejections that left targets stuck in
  `Programmed=False`. The operator now creates one `KongTarget` per unique
  endpoint address, summing the weights of all contributing backendRefs.
  On upgrade, existing targets are looked up by address and reused to avoid
  duplicate conflicts.
  [#4509](https://github.com/Kong/kong-operator/pull/4509)
- Konnect: requeue `HybridGateway` managed resources on reference-only 400 errors
  with a fixed 5 s delay. `ERROR_TYPE_REFERENCE` uniqueness conflicts are
  transient (stale entity not yet cleaned up, or referenced entity not yet
  propagated); previously they fell through to exponential backoff or were
  silently dropped. For user-created resources the same error shape is still
  suppressed as it may indicate a permanent misconfiguration.
  [#4509](https://github.com/Kong/kong-operator/pull/4509)
- `HybridGateway`: prevent traffic drops when an `HTTPRoute` spec change rotates
  resource names. A cleanup-time gate defers orphan deletion until every desired
  `KongRoute` is confirmed bound to its new `KongService` in Konnect, and an
  enforce-time gate delays `KongService` creation until its `KongUpstream` and
  all desired `KongTarget`s are Programmed.
  [#4577](https://github.com/Kong/kong-operator/pull/4577)
- `HTTPRoute`: traditional route translation now treats header match names
  case-insensitively and ignores later equivalent duplicates, aligning with
  Gateway API matching semantics.
  [#4597](https://github.com/Kong/kong-operator/pull/4597)
- Traditional router: Kong routes translated from `HTTPRoute` matches are now
  assigned a compact `regex_priority` derived from the match's Gateway API
  precedence traits (hostname specificity, path type and length, method,
  header and query parameter counts) plus, within a single `HTTPRoute`, the
  rule and match order. This ensures overlapping matches of different
  specificity, and overlapping matches within one `HTTPRoute`, are evaluated
  in the order required by the Gateway API specification. Adding or removing
  `HTTPRoute`s whose match shapes already exist does not renumber unrelated
  routes; introducing a new precedence class may. Equally
  specific matches from different `HTTPRoute`s share the same priority and
  their relative order remains unspecified, as before. `HTTPRoute` matches
  with multiple header matches using equivalent, case-insensitive names no
  longer fail translation: only the first entry is used and the subsequent
  ones are ignored, as required by the Gateway API specification.
  [#4563](https://github.com/Kong/kong-operator/pull/4563)
- `HybridGateway`: release Gateway API route finalizers once generated Kong
  resource delete requests have been issued, so immediate same-name route
  re-creates are not blocked by child resource finalizers.
  [#4465](https://github.com/Kong/kong-operator/pull/4465)
- `HybridGateway`: deduplicate generated Kong resources within a single
  HTTPRoute/TLSRoute translation when multiple rules reference the same backend.
  [#4567](https://github.com/Kong/kong-operator/pull/4567)
- `HybridGateway`: reconcile shared hybrid-routes annotations with optimistic-lock
  updates so concurrent Routes do not clobber each other's route references, and
  orphan cleanup does not delete resources that changed after the cleanup
  decision. If a shared Kong resource is concurrently deleted before a Route
  records itself, the Route requeues to recreate it instead of stalling.
  [#4567](https://github.com/Kong/kong-operator/pull/4567)
- `HybridGateway`: use route-scoped `KongService` names for `HTTPRoute` rules
  whose backendRefs resolve to no valid targets. This avoids Konnect name
  conflicts with valid backend services while keeping normally generated service
  names unchanged.
  [#4437](https://github.com/Kong/kong-operator/pull/4437)
- Prevent recreating consumer credentials on every Konnect sync when running in
  "KIC in Konnect" mode with on prem `ControlPlane`.
  [#4622](https://github.com/Kong/kong-operator/pull/4622)
- `HybridGateway`: merge `HTTPRoute` filters that map to the same Kong plugin type
  (for example a `URLRewrite` and a `RequestHeaderModifier`, both of which
  translate to `request-transformer`) into a single `KongPlugin` per rule. This
  avoids attaching two plugins of the same type to the same route, which Konnect
  rejects with a `unique-plugin-per-entity` constraint error.
  [#4658](https://github.com/Kong/kong-operator/pull/4658)
- Fix the issue that the `ResolvedRef` condition for cross-namespace reference
  is not removed when a resource is updated to remove the cross-namespace
  reference.
  [#4663](https://github.com/Kong/kong-operator/pull/4663)
- `HybridGateway`: order overlapping header-only `HTTPRoute` matches by Gateway API
  specificity. Header-only matches are translated to `KongRoute`s with a catch-all
  regex path so Kong's `regex_priority` becomes effective, and a per-match priority
  derived from method and header specificity keeps more specific header matches
  ahead of less specific ones. This enables the `HTTPRouteHeaderMatching` Gateway API
  conformance test for the hybrid gateway.
  Generated header-only priorities stay below `1 << 20` (`1048576`), while generated
  path-based priorities start at that value. Use custom `KongRoute` priorities below
  or above that boundary depending on whether they should sort before or after
  generated path-based routes.
  [#4640](https://github.com/Kong/kong-operator/pull/4640)
- Fix routes become unaccepted and removed from `DataPlane` unexpectedly
  [#4521](https://github.com/Kong/kong-operator/pull/4521)
- `EventGateway` and `MCPServer`: fix Server-Side Apply (SSA) permanently failing with
  "no corresponding type" for operator-owned CRD kinds (`KegDataPlane`, etc.).
  The `managedfields.TypeConverter` was built once at startup from the API
  server's `/openapi/v3` endpoint, which publishes CRD schemas asynchronously
  (up to ~60 s debounce). CRDs that were not yet published were silently skipped,
  permanently breaking SSA — including status writes — until the next restart.
  The converter is now built in-process from the live CRD objects (apiserver-style,
  zero debounce latency) and atomically refreshed by a dedicated CRD controller
  whenever a relevant CRD changes at runtime.
  [#4795](https://github.com/Kong/kong-operator/pull/4795)
- Dataplane: Fixed the method to compare whether dataplane options are deep
  equal to ensure that `HorizontalPodAutoscaler` is updated when it is changed
  in `GatewayConfiguration`. Also fixed the calculation of the spec hash in the
  `Deployment` to skip reconciliation of deployments if only `deployment.scaling`
  is changed in dataplane options.
  [#5003](https://github.com/Kong/kong-operator/pull/5003)
- Accept `DataPlane` image references whose registry host contains
  a port (e.g. `registry.example.com:5000/kong/kong-gateway:3.10`). The tag is
  now split at the last `:` instead of every `:`, so a host-port colon is no
  longer misread as the tag separator. Without this fix, DataPlane Deployment
  provisioning silently failed with
  `expected "<image>:<tag>" format, got: <full-ref>`.
  [#5036](https://github.com/Kong/kong-operator/pull/5036)
- Hybridgateway: an `HTTPRoute` rule with omitted or empty `backendRefs` now
  responds with `500` instead of Kong's default `503` for an empty upstream, by
  binding a `request-termination` plugin to the generated Kong service. Rules
  that already produce a response via a `RequestRedirect` filter are excluded.
  This fixes the `HTTPRouteNoBackendRefs` Gateway API conformance test for the
  hybrid gateway.
  [#5066](https://github.com/Kong/kong-operator/pull/5066)
- `Gateway`: Support watching both `v1` and `v1beta1` versions of `ReferenceGrant`
  to ensure compatibility with gateway API 1.3 and 1.4.
  [#5091](https://github.com/Kong/kong-operator/pull/5091)
- Admission webhook maintains its semantic to provide best effort validation
  to not block potentially valid `Ingress` or `HTTPRoute` resources when the
  webhook is not able to reach Kong Gateway.
  [#5095](https://github.com/Kong/kong-operator/pull/5095)
- `HybridGateway`: fix KongRoute created without updating KongService's hybrid-route annotation
  [#5136](https://github.com/Kong/kong-operator/pull/5136)
- `HybridGateway`: shared Kong resources now converge when referenced by Routes
  attached to multiple Gateways, and SSA no-op detection correctly handles
  preserve-unknown fields. This prevents repeated apply loops from blocking
  stale resource cleanup after workload rollout.
  [#5410](https://github.com/Kong/kong-operator/pull/5410)
- `EventGatewayBackendCluster`, `EventGatewaySchemaRegistry`,
  `EventGatewayListenerPolicy`, `EventGatewayDataPlaneCertificate` and
  `AIGatewayDataPlaneCertificate` now require a `KongReferenceGrant` for
  a cross-namespace `secretRef`, matching every other entity that references
  Secrets. Previously these five kinds were not recognized as using the
  generated sensitive-data Secret mechanism and skipped the grant check.
  An existing object with `secretRef.namespace` set and no matching
  `KongReferenceGrant` reports `ResolvedRefs=False/RefNotPermitted` on
  upgrade until a grant is added.
  [#5407](https://github.com/Kong/kong-operator/pull/5407)
- Konnect entities whose cross-namespace `controlPlaneRef` was permitted by
  a `KongReferenceGrant` no longer get stuck during deletion when that grant is
  removed first. The grant is now enforced only while the entity is not being
  deleted, allowing its Konnect counterpart and cleanup finalizer to be removed.
  [#5229](https://github.com/Kong/kong-operator/pull/5229)
- `DataPlaneMetricsExtension`: the reconciler now returns an error (and gets
  requeued with backoff) when it fails to create, update or delete the
  Prometheus `KongPlugin` for a Service, instead of logging and giving up.
  Previously a single transient failure (e.g. a rejected admission webhook
  call) left the Service without its `konghq.com/plugins` annotation
  indefinitely, since nothing else would trigger another reconcile.
- Fix Gateway API routes becoming transiently unaccepted and removed from dataplane
  when listener is intermittently marked as Programmed=False.
  [#5237](https://github.com/Kong/kong-operator/pull/5237)
- Konnect entities: Fix truncating of tags to cut at 128 unicode runes
  (UTF8 code points).
  [#5306](https://github.com/Kong/kong-operator/pull/5306)
- Hybrid gateway: Propagate tags in the annotation `konghq.com/tags` in `KongPlugin`s
  to the copies when attached to `HTTPRoute`s and `GRPCRoute`s to propagate the
  tags in `KongPlugin`s' annotation to plugins in Konnect.
  [#5280](https://github.com/Kong/kong-operator/pull/5280)
  [#5284](https://github.com/Kong/kong-operator/pull/5284)
- AIGatewayDataPlane: fix the `Ready` condition to reflect a fully completed
  Deployment rollout instead of flipping `True` as soon as any pod (old or
  new) was ready.
  [#5365](https://github.com/Kong/kong-operator/pull/5365)
- `KegDataPlane`: the `Ready` condition no longer flips `True` mid-rollout.
  Previously it became `True` as soon as any replica was ready, even while an
  old pod was still being replaced. It now uses `DeploymentRolloutComplete`,
  which requires the controller to have observed the current generation and all
  desired replicas to be updated and available.
  [#5425](https://github.com/Kong/kong-operator/pull/5425)

## [v2.2.7]

> Release date: 2026-10-23

### Fixes

- Konnect: a `KonnectExtension` now registers the certificate of its
  certificate `Secret` in Konnect again when that certificate changes, for
  example when the `Secret` is deleted and regenerated. Before, the
  `KongDataPlaneClientCertificate` kept the previous certificate (its
  `spec.cert` is immutable) while the `KonnectExtension` stayed ready, so new
  `DataPlane` Pods got `401` from Konnect. The new certificate is registered
  next to the previous one, which is deleted only after managed consumers
  finish migrating and no running or terminating Pod still mounts it.
  Automatically provisioned certificates are renewed using `--cert-ttl`
  and `--cert-expiration-margin`. Manually provisioned certificates use
  immutable owned Secret snapshots so in-place issuer renewal cannot reach
  Pods before Konnect accepts the new certificate. The source Secret remains
  externally managed, and status references the snapshot. Deleting a current
  Manual snapshot creates a replacement and preserves the original mount
  until consumers migrate, without removing the unchanged Konnect registration.
  The extension remains unready until its current certificate is programmed.
  [#5982](https://github.com/Kong/kong-operator/pull/5982)
  [#6045](https://github.com/Kong/kong-operator/pull/6045)

## [v2.2.6]

> Release date: 2026-09-28

### Fixes

- Fix compatibility with Gateway API in version lower than v1.5.0,
  where `ReferenceGrant` is only served at `v1beta1`.
  [#5724](https://github.com/Kong/kong-operator/pull/5724)
- KonnectExtension: complete certificate cleanup when the referenced ControlPlane
  was deleted before extension status was persisted. Keep shared client-certificate
  Secret finalizers while another extension still uses the Secret or has pending
  certificate cleanup.
  [#5774](https://github.com/Kong/kong-operator/pull/5774)
  [#5767](https://github.com/Kong/kong-operator/pull/5767)
- On-prem gateway: keep tags of translated Kong certificate stable when multiple
  `Secret`s have the same certificate content. The tags generated from the `Secret`
  with the earliest creation timestamp are chosen, and the one with the lowest
  UID when a tie happens.
  This aligns with choosing ID of the translated certificate.
  [#5657](https://github.com/Kong/kong-operator/pull/5657)
  [#5735](https://github.com/Kong/kong-operator/pull/5735)
- Konnect-hybrid gateways: resolve `spec.configFrom` and `spec.configPatches` of a
  `KongPlugin` attached to an `HTTPRoute` through an `ExtensionRef`
  filter. Both fields were previously ignored, so a plugin whose configuration came
  from a `Secret` was pushed to Konnect without it. The referenced `Secret`s are now
  watched, so changing one triggers a reconcile, and a failure to resolve them is
  reported instead of silently yielding an empty configuration.
  [#5600](https://github.com/Kong/kong-operator/pull/5600)
  [#5712](https://github.com/Kong/kong-operator/pull/5712)
- Fix unnecessary reconciliations caused by incorrect status conditions updates.
  [#5820](https://github.com/Kong/kong-operator/pull/5820)
  [#5823](https://github.com/Kong/kong-operator/pull/5823)

## [v2.2.5]

> Release date: 2026-09-09

### Fixes

- On-prem gateway: generate a distinct Kong route for each match when its parent
 `HTTPRoute` rule contains `ReplacePrefixMatch` typed `URLRewrite` filter or
 `requestRedirect` filter.
  This change will delete the combined Kong routes created for the matches with
  these filters in their parent rules and create new distinct ones.
 [#5521](https://github.com/Kong/kong-operator/pull/5521) [#5559](https://github.com/Kong/kong-operator/pull/5559)
- HybridGateway: merge the current Route reference with existing
  `hybrid-routes` annotations during state enforcement so Routes that share a
  Kong resource no longer overwrite each other's references and continuously
  reapply the resource.
  [#4944](https://github.com/Kong/kong-operator/pull/4944) [#5441](https://github.com/Kong/kong-operator/pull/5441)
- HybridGateway: fix KongRoute created without updating KongService's
  `hybrid-routes` annotation.
  [#5136](https://github.com/Kong/kong-operator/pull/5136) [#5442](https://github.com/Kong/kong-operator/pull/5442)
- HybridGateway: shared Kong resources now converge when referenced by Routes
  attached to multiple Gateways, and SSA no-op detection correctly handles
  preserve-unknown fields. This prevents repeated apply loops from blocking
  stale resource cleanup after workload rollouts.
  [#5410](https://github.com/Kong/kong-operator/pull/5410) [#5429](https://github.com/Kong/kong-operator/pull/5429)

## [v2.2.4]

> Release date: 2026-08-27

### Fixes

- Konnect entities whose cross-namespace `controlPlaneRef` was permitted by a
  `KongReferenceGrant` no longer get stuck during deletion when that grant is
  removed first. The grant is now enforced only while the entity is not being
  deleted, allowing its Konnect counterpart and cleanup finalizer to be removed.
  [#5229](https://github.com/Kong/kong-operator/pull/5229) [#5232](https://github.com/Kong/kong-operator/pull/5232)
- DataPlaneMetricsExtension: the reconciler now returns an error (and gets
  requeued with backoff) when it fails to create, update or delete the
  Prometheus `KongPlugin` for a Service, instead of logging and giving up.
  Previously a single transient failure (e.g. a rejected admission webhook
  call) left the Service without its `konghq.com/plugins` annotation
  indefinitely, since nothing else would trigger another reconcile.
  [#5210](https://github.com/Kong/kong-operator/pull/5210) [#5217](https://github.com/Kong/kong-operator/pull/5217)
- Dataplane: Fixed the method to compare whether dataplane options are deep
  equal to ensure that `HorizontalPodAutoscaler` is updated when it is changed
  in `GatewayConfiguration`. Also fixed the calculation of the spec hash in the
  `Deployment` to skip reconciliation of deployments if only `deployment.scaling`
  is changed in dataplane options.
  [#5003](https://github.com/Kong/kong-operator/pull/5003) [#5104](https://github.com/Kong/kong-operator/pull/5104)
- Hybrid gateway: Propagate tags in the annotation `konghq.com/tags` in `KongPlugin`s
  to the copies when attached to `HTTPRoute`s and `GRPCRoute`s to propagate the
  tags in `KongPlugin`s' annotation to plugins in Konnect.
  [#5280](https://github.com/Kong/kong-operator/pull/5280)
  [#5284](https://github.com/Kong/kong-operator/pull/5284)
  [#5334](https://github.com/Kong/kong-operator/pull/5334)
- Konnect entities: Fix truncating of tags to cut at 128 unicode runes
  (UTF8 code points).
  [#5306](https://github.com/Kong/kong-operator/pull/5306) [#5370](https://github.com/Kong/kong-operator/pull/5370)

## [v2.2.3]

> Release date: 2026-07-14

### Fixes

- Hybridgateway: Wait for cleanup of all child resources before removing the
  finalizers of the parent resource
  [#4785](https://github.com/Kong/kong-operator/pull/4785) [#4892](https://github.com/Kong/kong-operator/pull/4892)
- [CVE-2026-16543](https://www.cve.org/CVERecord?id=CVE-2026-16543) Preserve only one CA certificate from secrets if there are
   multiple ones with the duplicate IDs.
  [#4877](https://github.com/Kong/kong-operator/pull/4877)

## [v2.2.2]

> Release date: 2026-07-06

### Fixes

- Gateway: stop overwriting the user-configured `KONG_STREAM_LISTEN` for TLS
  listeners. The operator now enforces only the listen port and the `ssl` token,
  preserving the bind address (e.g. `[::]` for IPv6) and any listen options
  (`reuseport`, `backlog=...`) set on the `GatewayConfiguration` DataPlane pod
  template. Multiple bind addresses (dual-stack, e.g.
  `0.0.0.0:<port> ssl reuseport, [::]:<port> ssl reuseport`) are preserved for each
  listener port. Defaults to `0.0.0.0` and `reuseport` when unset.
  [#4755](https://github.com/Kong/kong-operator/pull/4755) [#4767](https://github.com/Kong/kong-operator/pull/4767)

## [v2.2.1]

> Release date: 2026-07-01

### Fixes

- HTTPRoute: traditional route translation now treats header match names
  case-insensitively and ignores later equivalent duplicates, aligning with
  Gateway API matching semantics.
  [#4597](https://github.com/Kong/kong-operator/pull/4597)
- Hybridgateway: release Gateway API route finalizers once generated Kong
  resource delete requests have been issued, so immediate same-name route
  re-creates are not blocked by child resource finalizers.
  [#4465](https://github.com/Kong/kong-operator/pull/4465) [#4543](https://github.com/Kong/kong-operator/pull/4543)
- Hybridgateway: use route-scoped `KongService` names for `HTTPRoute` rules
  whose backendRefs resolve to no valid targets. This avoids Konnect name
  conflicts with valid backend services while keeping normally generated service
  names unchanged.
  [#4437](https://github.com/Kong/kong-operator/pull/4437) [#4559](https://github.com/Kong/kong-operator/pull/4559)
- Prevent recreating consumer credentials on every Konnect sync when running in
  "KIC in Konnect" mode with on prem `ControlPlane`.
  [#4622](https://github.com/Kong/kong-operator/pull/4622)
- Hybridgateway: fix `KongTarget` stuck in `Programmed=False` when multiple
  backendRef Services in an HTTPRoute or TLSRoute rule resolve to the same pod
  IP and port. The operator now creates one `KongTarget` per unique endpoint
  address across all backendRefs in a rule, merging duplicate endpoints and
  summing their weights, instead of attempting to create one per backendRef per
  endpoint which violated Konnect's upstream/target uniqueness constraint.
  **Note:** the `KongTarget` naming scheme has changed and the backendRef is no
  longer part of the name hash. All existing `KongTarget` resources will be
  orphaned and recreated on the first reconciliation after upgrading. During
  the transition, both old and new entries may be present in Konnect
  simultaneously as creation and orphan cleanup are not synchronized.
  [#4509](https://github.com/Kong/kong-operator/pull/4509)
- Hybridgateway: prevent traffic drops when an `HTTPRoute` spec change rotates
  resource names. A cleanup-time gate defers orphan deletion until every desired
  `KongRoute` is confirmed bound to its new `KongService` in Konnect, and an
  enforce-time gate delays `KongService` creation until its `KongUpstream` and
  all desired `KongTarget`s are Programmed.
  [#4577](https://github.com/Kong/kong-operator/pull/4577)
- Konnect: prevent orphaned and duplicate Konnect entities when reconciliation
  races with the cached client. The cleanup finalizer is now added before the entity
  is created in Konnect, and the freshly created Konnect ID is kept in an in-memory
  store until the cached status reflects it. This lets deletion recover a missing
  Konnect ID (falling back to probing Konnect by Kubernetes UID, or by name for the
  tag-less Cloud Gateway types `KonnectCloudGatewayNetwork` and
  `KonnectCloudGatewayTransitGateway`) so an entity can still be cleaned up after an
  operator restart, and prevents creating a duplicate entity when a stale cached
  status has not yet caught up to the persisted Konnect ID.
  [#4650](https://github.com/Kong/kong-operator/pull/4650)
- Hybridgateway: merge `HTTPRoute` filters that map to the same Kong plugin type
  (for example a `URLRewrite` and a `RequestHeaderModifier`, both of which
  translate to `request-transformer`) into a single `KongPlugin` per rule. This
  avoids attaching two plugins of the same type to the same route, which Konnect
  rejects with a `unique-plugin-per-entity` constraint error.
  [#4658](https://github.com/Kong/kong-operator/pull/4658)
- Fix the issue that the `ResolvedRef` condition for cross-namespace reference
  is not removed when a resource is updated to remove the cross-namespace
  reference.
  [#4663](https://github.com/Kong/kong-operator/pull/4663)

## [v2.2.0]

> Release date: 2026-06-05

### Added

- Add `--enable-controller-kegdataplane` flag (env
  `KONG_OPERATOR_ENABLE_CONTROLLER_KEGDATAPLANE`, default `false`) to enable
  the KEG (Kong Event Gateway) DataPlane controller.
  [#4391](https://github.com/Kong/kong-operator/pull/4391)
- Support wildcard TLS SNI matching in Kong routes for Kong 3.7.0 and above in
  on-prem gateways.
  [#4389](https://github.com/Kong/kong-operator/pull/4389)
- DataPlane: extend Kong image validation to support sha256 digest
  [#4356](https://github.com/Kong/kong-operator/pull/4356)
- Konnect: support `KongCertificate` ref in `KongUpstream`
  [#4305](https://github.com/Kong/kong-operator/pull/4305)
- `KongTarget`: support cross-namespace `spec.upstreamRef` to reference a
  `KongUpstream` in a different namespace. A `KongReferenceGrant` in the
  upstream's namespace is required to permit the reference. The `KongTarget`
  status reflects `KongUpstreamRefValid=False/RefNotPermitted` when no grant
  is present and clears once the grant is in place.
  [#4263](https://github.com/Kong/kong-operator/pull/4263)
- `KongSNI`: support cross-namespace `spec.certificateRef` to reference a
  `KongCertificate` in a different namespace. A `KongReferenceGrant` in the
  target namespace is required to permit the reference. The `KongSNI` status
  reflects `ResolvedRefs=False/RefNotPermitted` when no grant is present and
  `ResolvedRefs=True` once the grant is in place.
  [#4235](https://github.com/Kong/kong-operator/pull/4235)
- Hybridgateway: add support for `konghq.com/path` service annotation
  [#4100](https://github.com/Kong/kong-operator/pull/4100)
- Hybridgateway: add support for `konghq.com/tls-verify` service annotation
  [#4105](https://github.com/Kong/kong-operator/pull/4105)
- Hybridgateway: add support for `konghq.com/tls-verify-depth` service annotation
  [#4099](https://github.com/Kong/kong-operator/pull/4099)
- Hybridgateway: add support for `konghq.com/connect-timeout` service annotation
  [#4101](https://github.com/Kong/kong-operator/pull/4101)
- Hybridgateway: add support for `konghq.com/read-timeout` service annotation
  [#4102](https://github.com/Kong/kong-operator/pull/4102)
- Hybridgateway: add support for `konghq.com/write-timeout` service annotation
  [#4103](https://github.com/Kong/kong-operator/pull/4103)
- Hybridgateway: add support for `konghq.com/retries` service annotation
  [#4104](https://github.com/Kong/kong-operator/pull/4104)
- Hybridgateway: add support for `konghq.com/host-header` service annotation
  [#4108](https://github.com/Kong/kong-operator/pull/4108)
- Hybridgateway: add support for `konghq.com/client-cert` service annotation.
  [#4352](https://github.com/Kong/kong-operator/pull/4352)
- Konnect: support `KongCertificate` and `KongCACertificate` refs in `KongService`
  [#4240](https://github.com/Kong/kong-operator/pull/4240)
- Hybridgateway: add error logs when annotations are malformed
  [#4143](https://github.com/Kong/kong-operator/issues/4143)
- Add the following headers in requests of `ingress-controller` sent to Konnect
  for uploading configuration for tracing:
  - `X-Kic-Konnect-Sync-Instance-Id` for instance ID of Konnect config synchronizer.
    It is set to use the `ControlPlane`'s instance ID.
  - `X-Kic-Konnect-Sync-Serial-Number` for serial number of config sync round.
  - `X-Kic-Konnect-Sync-Start-Timestamp` for the timestamp of starting the config sync round.
  - `X-Kic-Konnect-Sync-Round-Id` for the ID to mark the config sync round.
  [#4062](https://github.com/Kong/kong-operator/pull/4062)
- Hybridgateway: support `konghq.com/upstream-policy` service annotation to set `KongUpstream` specs
  [#4040](https://github.com/Kong/kong-operator/pull/4040)
- Add `spec.konnect.configUploadConcurrency` to set the concurrency of uploading
  configuration to Konnect in the on-prem gateway integration wit Konnect and
  decrease the default concurrency to `4` to reduce the possibility of triggering
  rate limiting of Konnect API service.
  [#3959](https://github.com/Kong/kong-operator/pull/3959)
- KegDataplane: Implement the `KegDataPlane` reconciler (`eventgateway.konghq.com/v1alpha1`)
  which manages the full lifecycle of Kong Event Gateway (KEG) DataPlane workloads.
  [#3914](https://github.com/Kong/kong-operator/pull/3891)
- TLSRoute support: Move `TLSRoute` controller out of `GatewayAlpha` feature gate
  in controlplane controller managers and migrate the controller to reconcile
  `TLSRoute`s in gateway API `v1` instead of `v1alpha2`.
  Note: This may be incompatible when migrating the management of `TLSRoute`
  from Kong ingress controller to Kong operator.
  [#3812](https://github.com/Kong/kong-operator/pull/3812)
- TLSRoute support: Add `TLSRoute` reconciler in hybrid gateway controllers
  and add translator of `TLSRoute`.
  [#3763](https://github.com/Kong/kong-operator/pull/3763)
- EventGatewayDataPlane: introduces the eventgateway.konghq.com/v1alpha1 API group with
  a new KegDataPlane kind that manages a keg binary Deployment connecting to Konnect
  via a referenced KonnectEventGateway resource.
  [#3765](https://github.com/Kong/kong-operator/pull/3765)
- TLSRoute support: Configure DataPlaneOption in created `DataPlane` to
  configure Kong DataPlane deployment and ingress service for listeners with
  `TLS` protocol.
  [#3493](https://github.com/Kong/kong-operator/pull/3493)
- Allow cross-namespace reference for `KonnectAPIAuthConfiguration` from
  `GatewayConfiguration` using `KongReferenceGrant`. When a user creates a
  `KongReferenceGrant` allowing `GatewayConfiguration` to reference a
  `KonnectAPIAuthConfiguration` in another namespace, the Gateway controller
  automatically creates a managed `KongReferenceGrant` for the corresponding
  `KonnectGatewayControlPlane`. This managed grant is removed when the user
  grant is deleted or the Gateway is deleted.
  [#3258](https://github.com/Kong/kong-operator/pull/3258)
- Added leader election configuration through the following flags:
  - `--leader-election-lease-duration`
  - `--leader-election-renew-deadline`
  - `--leader-election-retry-period`
  [#3345](https://github.com/Kong/kong-operator/pull/3345)
- Support `Gateway.spec.infrastructure.labels` and `Gateway.spec.infrastructure.annotations`.
  Labels and annotations set on a Gateway's infrastructure are now propagated to the
  DataPlane's ingress `Service` metadata and `Deployment` pod template metadata.
  When both a `GatewayConfiguration` and `Gateway.spec.infrastructure` specify the same
  key, the infrastructure value takes precedence.
  [#3412](https://github.com/Kong/kong-operator/pull/3412)
- Propagate the GEP-1762 `gateway.networking.k8s.io/gateway-name` label to all
  operator-level resources created by the Gateway controller: `DataPlane`'s `Service` and `Pods`, as well as
  `DataPlane` it self, `ControlPlane`, `KonnectGatewayControlPlane`, `KonnectExtension`, and
  `NetworkPolicy`. This changes enforces patching of the `DataPlane` deployment to add the label, which causes
  a rolling restart of the `DataPlane` Pods.
  [#3531](https://github.com/Kong/kong-operator/pull/3531)
- Added `--konnect-request-timeout` flag to control Konnect API calls timeout.
  Be default that is set to 10 seconds.
  [#3513](https://github.com/Kong/kong-operator/pull/3513)
- Added `sticky_sessions_cookie` and `sticky_sessions_cookie_path` fields to
  `KongUpstream` CRD, enabling sticky session configuration for Kong Gateway 3.11+
  upstreams synced to Konnect. A CEL validation rule enforces that
  `sticky_sessions_cookie` is set when `algorithm` is `sticky-sessions`.
  [#3555](https://github.com/Kong/kong-operator/pull/3555)
- Fix license storage not being enabled for `ControlPlane`s, license decoding
  from `Secret`s and not setting the `Secret` label selector labels on license `Secret`s.
  [#3610](https://github.com/Kong/kong-operator/pull/3610)
- Added `MCPServer` CRD (`konnect.konghq.com/v1alpha1`) for declarative management
  of MCP (Managed Control Plane) servers in Konnect. Supports Mirror mode configuration
  to reference existing Konnect control planes by ID.
  [#3612](https://github.com/Kong/kong-operator/pull/3612)
- Added `managed-by:kong-operator` tag to all Konnect entities to allow
  filtering resources managed by Kong Operator in Konnect.
  [#3609](https://github.com/Kong/kong-operator/pull/3609)
- Added MCP ControlPlane signalling controller: a new `MCPServerCPReconciler` watches
  `KonnectGatewayControlPlane` resources and, via a `SignalManager`, maintains per-control-plane
  background goroutines that poll the Konnect MCP server signal API. This enables the operator
  to react in near-real-time to Konnect-side configuration changes affecting `MCPServer` objects
  linked to a control plane. The feature is gated behind the `MCPController` feature gate.
  [#3677](https://github.com/Kong/kong-operator/pull/3677)
- Added `MCPServer` entity controller that reconciles `MCPServer` custom resources
  against the Konnect API. The controller sets status conditions and the Konnect entity ID
  on the resource. The feature is gated behind the `MCPController` feature gate.
  [#3739](https://github.com/Kong/kong-operator/pull/3739)
- Added `MCPServer` reconciler that manages owned Kubernetes workloads (Deployments
  and Services) for `MCPServer` resources. The reconciler fetches MCP server configuration
  from Konnect via the signal manager and reconciles the corresponding local resources.
  The feature is gated behind the `MCPController` feature gate.
  [#3755](https://github.com/Kong/kong-operator/pull/3755)
- Added Kong entity reconciliation for `MCPServer`: the reconciler now fetches
  `KongService` and `KongRoute` definitions from the Konnect API and ensures
  matching Kubernetes CRs exist in the cluster. The `KongService` host is set to
  the in-cluster Service DNS name. Stale resources are garbage-collected.
  [#3831](https://github.com/Kong/kong-operator/pull/3831)
- Added per-version workload status reporting for `MCPServer`: after each
  reconcile the controller walks the Deployment's ReplicaSets, classifies every
  Pod as ready, starting, or failing, and posts the aggregated
  `MCPServerVersionStatus` to the Konnect API. A Pod watch is added so that
  status is updated in near-real-time during rolling updates.
  [#3850](https://github.com/Kong/kong-operator/pull/3850)
- Hybridgateway: add support for `konghq.com/protocol` service annotation
  [#3847](https://github.com/Kong/kong-operator/pull/3847)
- Automatic rotation of certificates issued by the operator and used internally,
  configured via `--cert-ttl` and `--cert-expiration-margin` flags. The operator will
  automatically renew certificates before they expire, ensuring secure communication. Short downtime during rotation is expected.
  [#3745](https://github.com/Kong/kong-operator/pull/3745)
- Added support for using `KonnectGatewayControlPlane` of type group with `KonnectExtension`s.
  [#3711](https://github.com/Kong/kong-operator/pull/3711)
- `MCPServer`: set `KongRoute` and `KongService` Konnect IDs during
  reconciliation.
  [#3904](https://github.com/Kong/kong-operator/pull/3904)
- `MCPServer`: set MCPServer ID as the name identifier for the Kubernetes resource and store
  the Konnect name in the `MCPServer` CRD status.
  [#3904](https://github.com/Kong/kong-operator/pull/3904)
- `MCPServer`: reconcile the owned `Deployment` and `Service` via Server-Side
  Apply so the full spec is enforced on every reconcile, and set the init and
  runner container images (`kong/mcp-server-init`, `kong/mcp-server-runner`) to
  the versions returned by Konnect.
  [#3943](https://github.com/Kong/kong-operator/pull/3943)
- `MCPServer`: provision the `ai-mcp-proxy` `KongPlugin` and attach it to the
  owned `KongService` via a dedicated `KongPluginBinding`.
  [#4188](https://github.com/Kong/kong-operator/pull/4188)

### Changed

- HybridGateway: Changed the annotation on generate Kubernetes resources
  (Konnect entities) to mark the parent route. Now the format of the annotation
  key is changed to `konghq.com/hybrid-route-<routeKind>` to support multiple
  kinds of routes. If the route kind is `HTTPRoute`, the key format remains
  unchanged.
  [#3905](https://github.com/Kong/kong-operator/pull/3905)
- Increase default interval of uploading configuration and node status to the
  read-only Konnect control plane (The legacy KIC type CP) to 3 minutes to
  decrease the API calls to Konnect.
  [#3969](https://github.com/Kong/kong-operator/pull/3969)
- HybridGateway: generate one KongRoute per HTTPRouteMatch to honor Gateway API OR semantics across matches within a rule.
  This enables the `HTTPRouteMatching` conformance test for Hybrid mode.
  Note: routes count per rule may increase.
  [#3577](https://github.com/Kong/kong-operator/pull/3577)
- Upgrade Gateway API to v1.5.1, it requires manual step of installing
  new CRDs before the upgrade, see [UPGRADE](charts/kong-operator/UPGRADE.md).
  [#3596](https://github.com/Kong/kong-operator/pull/3596)
  [#3599](https://github.com/Kong/kong-operator/pull/3599)
- Bump Kong Gateway to 3.14 and double the default CPU (now `2000m`) and memory limits (now `2000Mi`)
  for the `DataPlane` deployment.
  [#3995](https://github.com/Kong/kong-operator/pull/3995)

### Fixes

- Hybridgateway: fix `KongRoute` name collisions when an `HTTPRoute` attaches
  to multiple listener-scoped `ParentRef`s on the same `Gateway`, enabling the
  `HTTPRouteListenerHostnameMatching` Gateway API conformance test for Hybrid
  Gateway. Only affected multi-parent translated routes are renamed.
  [#4423](https://github.com/Kong/kong-operator/pull/4423)
- Hybridgateway: fix `KongCertificate` name collisions when a `Gateway` has
  multiple listeners using the same port by including listener identity in
  generated certificate names.
  **Attention**: This will re-create CA certificates in Konnect,
  as it changes the names of the generated `KongCertificate`s.
  [#4382](https://github.com/Kong/kong-operator/pull/4382)
- `Gateway`: Pick the intersection of spec's `hostnames` and parent listener's
  `hostname` as the hostnames in `TLSRoute` for translation in on-prem gateways.
  [#4369](https://github.com/Kong/kong-operator/pull/4369)
- `Gateway`: conflicting listeners (port/protocol or hostname conflict) now have
  `Accepted=False` with the conflict reason, per Gateway API spec rule that
  "ALL indistinct Listeners must not be accepted for processing".
  Additionally, TLS listeners that share a port with another listener are now
  marked `Conflicted=True/ProtocolConflict` (and therefore not accepted).
  [#4309](https://github.com/Kong/kong-operator/pull/4309)
- Add `ResolvedRefs` condition update for `TLSRoute`s and enable `ReferenceGrant`
  to control the cross-namespace reference from `TLSRoute`s to their backendRefs
  in on-prem `TLSRoute` controller.
  [#4292](https://github.com/Kong/kong-operator/pull/4292)
- `KongRoute`: when a cross-namespace `serviceRef` has no `KongReferenceGrant`, the
  `Programmed` condition now transitions to `False` in the same reconcile pass that sets
  `ResolvedRefs=False/RefNotPermitted`. Previously `Programmed` remained `Unknown`
  because the reconciler returned early before calling
  `patchWithProgrammedStatusConditionBasedOnOtherConditions`.
  [#4318](https://github.com/Kong/kong-operator/pull/4318)
- `KongPluginBinding`: the `PluginRefValid` status condition is now set promptly
  when the referenced `KongPlugin` does not exist (same-namespace or cross-namespace)
  or when a cross-namespace `KongReferenceGrant` is deleted. Previously the binding
  could take up to the full sync period (~60 s) to reflect these changes because the
  check lived in the Konnect SDK ops layer. The check is now a pre-ops handler that
  runs early in the reconcile loop and reacts immediately to watch-triggered enqueues.
  [#4312](https://github.com/Kong/kong-operator/pull/4312)
- Add `KongReferenceGrant` watch to `KongVault` and `KongConsumerGroup` reconcilers.
  Previously, creating or deleting a grant would not trigger re-reconciliation of these
  resources until the next full resync cycle. Grant changes now immediately re-queue
  affected objects.
  [#4219](https://github.com/Kong/kong-operator/pull/4219)
- Fix cross-namespace `KongRoute → KongService` reference resolution: `handleKongServiceRef`
  and `GetAPIAuthRefNN` (serviceRef branch) now derive the `KongService` namespace from
  `serviceRef.namespace` instead of always using the route's namespace, so a cross-namespace
  serviceRef with a valid `KongReferenceGrant` correctly reaches `Programmed=True`.
  The `kongRouteRefersToKongService` index key and `enqueueKongRouteForKongService` watch
  handler are also fixed to use the service's namespace, ensuring cross-namespace routes are
  re-queued immediately when the referenced service changes rather than waiting for a full resync.
  [#4212](https://github.com/Kong/kong-operator/pull/4212)
- Use the ControlPlane's own namespace when resolving its `KonnectAPIAuthConfiguration`
  reference and when checking the `KongReferenceGrant`. Previously the namespace of the
  requesting entity was used, which caused resources that resolve their CP through a
  parent ref (`KongRoute` via `serviceRef`, `KongCredential*` via `consumerRef`) to
  silently fail when the parent's `controlPlaneRef` was cross-namespace.
  [#4210](https://github.com/Kong/kong-operator/pull/4210)
- More robust validation for `HTTPRoute`, when an unsupported feature is used, and the route refers
  to existing and non-existing `Gateway`, it will be rejected.
  [#4131](https://github.com/Kong/kong-operator/pull/4131)
- Sanitize the plugin configuration when `ControlPlane`'s `configDump.dumpSensitive` isn't enabled.
  [#4045](https://github.com/Kong/kong-operator/pull/4045)
- More robust validation for `GatewayConfiguration` - fields `konnect` and `extensions` are mutually exclusive.
  [#4213](https://github.com/Kong/kong-operator/pull/4213)
- Deletion of obsolete `KonnectControlPlane` in version `v1alpha1` (available only when conversion webhook is enabled)
  does not leave orphaned `KonnectGatewayControlPlane` in Konnect.
  [#4267](https://github.com/Kong/kong-operator/pull/4267)
- Fixed KonnectExtension changes won't trigger ControlPlane reconciliations.
  [#4361](https://github.com/Kong/kong-operator/pull/4361)
- Revert plugin config sanitization when `ControlPlane`'s `configDump.dumpSensitive` isn't enabled.
  Due to plugin configuration being dependent on plugin type controller is not
  able to make an informed decision whether a field is sensitive or not and more
  importantly whether it has a constrained set of allowed values like e.g. HTTP methods.
  Users are suggested to block network access to debug endpoints (which are disabled
  by default) if plugin configuration can contain sensitive information.
  [#4467](https://github.com/Kong/kong-operator/pull/4467)
- Hybridgateway: fix `KongTarget` stuck in `Programmed=False` when multiple
  backendRef Services in an HTTPRoute or TLSRoute rule resolve to the same pod
  IP and port. The operator now creates one `KongTarget` per unique endpoint
  address across all backendRefs in a rule, merging duplicate endpoints and
  summing their weights, instead of attempting to create one per backendRef per
  endpoint which violated Konnect's upstream/target uniqueness constraint.
  **Note:** the `KongTarget` naming scheme has changed and the backendRef is no
  longer part of the name hash. All existing `KongTarget` resources will be
  orphaned and recreated on the first reconciliation after upgrading. During
  the transition, both old and new entries may be present in Konnect
  simultaneously as creation and orphan cleanup are not synchronized.
  [#4509](https://github.com/Kong/kong-operator/pull/4509)

## [v2.1.13]

> Release date: 2026-10-23

### Fixes

- Bump dependencies and Golang to 1.26.10

## [v2.1.12]

> Release date: 2026-09-28

### Fixes

- On-prem gateway: keep tags of translated Kong certificate stable when multiple
  `Secret`s have the same certificate content. The tags generated from the `Secret`
  with the earliest creation timestamp are chosen, and the one with the lowest
  UID when a tie happens.
  This aligns with choosing ID of the translated certificate.
  [#5657](https://github.com/Kong/kong-operator/pull/5657)
  [#5736](https://github.com/Kong/kong-operator/pull/5736)

## [v2.1.11]

> Release date: 2026-09-09

### Fixes

- On-prem gateway: generate a distinct Kong route for each match when its parent
 `HTTPRoute` rule contains `ReplacePrefixMatch` typed `URLRewrite` filter or
 `requestRedirect` filter.
  This change will delete the combined Kong routes created for the matches with
  these filters in their parent rules and create new distinct ones.
 [#5521](https://github.com/Kong/kong-operator/pull/5521) [#5562](https://github.com/Kong/kong-operator/pull/5562)

## [v2.1.10]

> Release date: 2026-08-27

### Fixes

- Dataplane: Fixed the method to compare whether dataplane options are deep
  equal to ensure that `HorizontalPodAutoscaler` is updated when it is changed
  in `GatewayConfiguration`. Also fixed the calculation of the spec hash in the
  `Deployment` to skip reconciliation of deployments if only `deployment.scaling`
  is changed in dataplane options.
  [#5003](https://github.com/Kong/kong-operator/pull/5003) [#5105](https://github.com/Kong/kong-operator/pull/5105)
- Konnect entities: Fix truncating of tags to cut at 128 unicode runes
  (UTF8 code points).
  [#5306](https://github.com/Kong/kong-operator/pull/5306) [#5371](https://github.com/Kong/kong-operator/pull/5371)
- Hybrid gateway: Propagate tags in the annotation `konghq.com/tags` in `KongPlugin`s
  to the copies when attached to `HTTPRoute`s and `GRPCRoute`s to propagate the
  tags in `KongPlugin`s' annotation to plugins in Konnect.
  [#5280](https://github.com/Kong/kong-operator/pull/5280)
  [#5284](https://github.com/Kong/kong-operator/pull/5284)
  [#5400](https://github.com/Kong/kong-operator/pull/5400)

## [v2.1.9]

> Release date: 2026-07-14

### Fixes

- [CVE-2026-16543](https://www.cve.org/CVERecord?id=CVE-2026-16543) Preserve only one CA certificate from secrets if there are
   multiple ones with the duplicate IDs.
  [#4876](https://github.com/Kong/kong-operator/pull/4876)

## [v2.1.8]

> Release date: 2026-07-01

### Fixes

- Prevent recreating consumer credentials on every Konnect sync when running in
  "KIC in Konnect" mode with on prem `ControlPlane`.
  [#4623](https://github.com/Kong/kong-operator/pull/4622) [#4624](https://github.com/Kong/kong-operator/pull/4624)
- Hybridgateway: merge `HTTPRoute` filters that map to the same Kong plugin type
  (for example a `URLRewrite` and a `RequestHeaderModifier`, both of which
  translate to `request-transformer`) into a single `KongPlugin` per rule. This
  avoids attaching two plugins of the same type to the same route, which Konnect
  rejects with a `unique-plugin-per-entity` constraint error.
  [#4658](https://github.com/Kong/kong-operator/pull/4658)
- Hybridgateway: fix `KongTarget` stuck in `Programmed=False` when multiple
  backendRef Services in an HTTPRoute or TLSRoute rule resolve to the same pod
  IP and port. The operator now creates one `KongTarget` per unique endpoint
  address across all backendRefs in a rule, merging duplicate endpoints and
  summing their weights, instead of attempting to create one per backendRef per
  endpoint which violated Konnect's upstream/target uniqueness constraint.
  **Note:** the `KongTarget` naming scheme has changed and the backendRef is no
  longer part of the name hash. All existing `KongTarget` resources will be
  orphaned and recreated on the first reconciliation after upgrading. During
  the transition, both old and new entries may be present in Konnect
  simultaneously as creation and orphan cleanup are not synchronized.
  [#4509](https://github.com/Kong/kong-operator/pull/4509)
- Hybridgateway: prevent traffic drops when an `HTTPRoute` spec change rotates
  resource names. A cleanup-time gate defers orphan deletion until every desired
  `KongRoute` is confirmed bound to its new `KongService` in Konnect, and an
  enforce-time gate delays `KongService` creation until its `KongUpstream` and
  all desired `KongTarget`s are Programmed.
  [#4577](https://github.com/Kong/kong-operator/pull/4577)

## [v2.1.7]

> Release date: 2026-06-04

### Fixes

- Hybridgateway: fix `KongCertificate` name collisions when a `Gateway` has
  multiple listeners using the same port by including listener identity in
  generated certificate names.
  **Attention**: This will re-create CA certificates in Konnect,
  as it changes the names of the generated `KongCertificate`s.
  [#4382](https://github.com/Kong/kong-operator/pull/4382) [#4394](https://github.com/Kong/kong-operator/pull/4394)
- Fixed KonnectExtension changes won't trigger ControlPlane reconciliations.
  [#4361](https://github.com/Kong/kong-operator/pull/4361) [#4371](https://github.com/Kong/kong-operator/pull/4371)
- Revert plugin config sanitization when `ControlPlane`'s `configDump.dumpSensitive` isn't enabled.
  Due to plugin configuration being dependent on plugin type controller is not
  able to make an informed decision whether a field is sensitive or not and more
  importantly whether it has a constrained set of allowed values like e.g. HTTP methods.
  Users are suggested to block network access to debug endpoints (which are disabled
  by default) if plugin configuration can contain sensitive information.
  [#4499](https://github.com/Kong/kong-operator/pull/4499)
- Use the ControlPlane's own namespace when resolving its `KonnectAPIAuthConfiguration`
  reference and when checking the `KongReferenceGrant`. Previously the namespace of the
  requesting entity was used, which caused resources that resolve their CP through a
  parent ref (`KongRoute` via `serviceRef`, `KongCredential*` via `consumerRef`) to
  silently fail when the parent's `controlPlaneRef` was cross-namespace.
  [#4210](https://github.com/Kong/kong-operator/pull/4210)
- Fix cross-namespace `KongRoute → KongService` reference resolution: `handleKongServiceRef`
  and `GetAPIAuthRefNN` (serviceRef branch) now derive the `KongService` namespace from
  `serviceRef.namespace` instead of always using the route's namespace, so a cross-namespace
  serviceRef with a valid `KongReferenceGrant` correctly reaches `Programmed=True`.
  The `kongRouteRefersToKongService` index key and `enqueueKongRouteForKongService` watch
  handler are also fixed to use the service's namespace, ensuring cross-namespace routes are
  re-queued immediately when the referenced service changes rather than waiting for a full resync.
  [#4212](https://github.com/Kong/kong-operator/pull/4212)
- Add `KongReferenceGrant` watch to `KongVault` and `KongConsumerGroup` reconcilers.
  Previously, creating or deleting a grant would not trigger re-reconciliation of these
  resources until the next full resync cycle. Grant changes now immediately re-queue
  affected objects.
  [#4219](https://github.com/Kong/kong-operator/pull/4219)
- `KongRoute`: when a cross-namespace `serviceRef` has no `KongReferenceGrant`, the
  `Programmed` condition now transitions to `False` in the same reconcile pass that sets
  `ResolvedRefs=False/RefNotPermitted`. Previously `Programmed` remained `Unknown`
  because the reconciler returned early before calling
  `patchWithProgrammedStatusConditionBasedOnOtherConditions`.
  [#4318](https://github.com/Kong/kong-operator/pull/4318)

## [v2.1.6]

> Release date: 2026-05-12

### Fixes

- TLSRoute readiness by preserving TLSServerName when a ready Admin API client
  is demoted back to pending
  [#4024](https://github.com/Kong/kong-operator/pull/4024) [#4028](https://github.com/Kong/kong-operator/pull/4028)
- Fix endless reconciliation in Konnect controllers when referenced parent objects
  are not marked as Ready yet.
  [#4048](https://github.com/Kong/kong-operator/pull/4048) [#4060](https://github.com/Kong/kong-operator/pull/4060)
- Sanitize the plugin configuration when `ControlPlane`'s `configDump.dumpSensitive` isn't enabled.
  [#4119](https://github.com/Kong/kong-operator/pull/4119) [#4194](https://github.com/Kong/kong-operator/pull/4194)
- **Changed (potentially breaking):** As part of our secure-by-default initiative, everything out of the box relies on
  defaults from Kong Gateway. It may break existing configurations that relied on previous implicit protocol behavior
  (access via http will result `426` status code.), when version of Kong Gateway changes.
  - For `HTTPRoute`, protocol now matches the attached Gateway listener protocol (and when `parentRef.sectionName` is set, it must match that specific listener). When `parentRef.sectionName` is not specified it binds to all `Gateway`s listeners.
  - For `Ingress`, default protocol relies on Kong Gateway, can be set explicitly via `konghq.com/protocols: "http"` (or `https`)
    annotation on particular `Ingress`.
  [#4067](https://github.com/Kong/kong-operator/pull/4067)
  [#4245](https://github.com/Kong/kong-operator/pull/4245)

## [v2.1.5]

> Release date: 2026-04-24

### Fixes

- Fix Gateway reconcile storm on topologies with multiple listeners sharing the
  same port and HTTPRoutes with multiple `sectionName`-scoped `parentRefs`.
  The HTTPRoute watch on the Gateway controller now uses
  `GenerationChangedPredicate` to ignore status-only updates.
  [#4005](https://github.com/Kong/kong-operator/pull/4005) [#4017](https://github.com/Kong/kong-operator/pull/4017)
- Fix counting of route attached to a listener by taking into account hostname intersection between the listener and the route.
  [#3490](https://github.com/Kong/kong-operator/pull/3490) [4020](https://github.com/Kong/kong-operator/pull/4020)

## [v2.1.4]

> Release date: 2026-04-23

### Fixes

- Fix a hot loop in the `KonnectExtension` reconciler when two
  `KonnectExtension`s share the same client-certificate `Secret`: the
  `KongDataPlaneClientCertificate` CR is now named after the `KonnectExtension`
  instead of the `Secret`, so each extension gets its own CR in its own Konnect
  ControlPlane and the reconciler no longer retries `Create` on every loop or
  falls back to Konnect's `dp-client-certificates` List API.
  [#3961](https://github.com/Kong/kong-operator/pull/3961) [#3973](https://github.com/Kong/kong-operator/pull/3973)
- Fix the hybrid gateway translator to set `protocols` in translated KongRoutes
  to `http,https` to avoid 426 errors from Konnect hybrid gateways.
  [#3753](https://github.com/Kong/kong-operator/pull/3753) [3759](https://github.com/Kong/kong-operator/pull/3759)
- Revert change in configuring SNIs in ingress-controller when running with local controlplane.
  [#3761](https://github.com/Kong/kong-operator/pull/3761) [3764](https://github.com/Kong/kong-operator/pull/3764)
- Fix `KongPlugin` admission validation when multiple Kong Gateway Admin API
  clients are discovered: probe plugin schema on every gateway (order-independent),
  validate only on gateways that expose the plugin, and fall back to the previous
  single-client behavior when none match. Partial probe failures on one gateway do
  not reject admission if another gateway exposes the plugin. Avoids false rejections
  when plugin bundles differ across gateways.
  [#3754](https://github.com/Kong/kong-operator/pull/3754) [#3835](https://github.com/Kong/kong-operator/pull/3835)
- Fix `ResolvedRefs` status condition on `HTTPRoute` not being updated when a
  referenced `KongPlugin` is deleted in self-managed ControlPlane mode.
  [#3206](https://github.com/Kong/kong-operator/pull/3206) [#3836](https://github.com/Kong/kong-operator/pull/3836)
- Fix incorrect Konnect API used for target lookup
  [#3910](https://github.com/Kong/kong-operator/pull/3910) [#3938](https://github.com/Kong/kong-operator/pull/3938)
- HybridGateway: fix `HTTPRoute` hostname intersection with `Gateway`
  listeners to follow Gateway API semantics. Routes that specify no
  hostnames now inherit the matching listeners' hostnames instead of being
  dropped, wildcard hostnames (`*` and `*.example.com`) are supported and
  intersected with listener hostnames, and wildcards no longer match the
  bare apex domain. This enables the `HTTPRouteHostnameIntersection`
  Gateway API conformance test for Hybrid mode.
  [#4077](https://github.com/Kong/kong-operator/pull/4077)

## [v2.1.3]

> Release date: 2026-03-25

### Fixes

- Admission webhook now validates HTTPRoute regex patterns before sending
  configuration to the Admin API.
  [#3213](https://github.com/Kong/kong-operator/pull/3213) [#3666](https://github.com/Kong/kong-operator/pull/3666)
- Do not try to list `Gateway`s for namespaces that are not being watched by controller
  [#3625](https://github.com/Kong/kong-operator/pull/3625) [#3629](https://github.com/Kong/kong-operator/pull/3629)
- Fix `ensureGatewayReferenceStatusRemoved` and `routeHasKongParentStatus` not
  scoping to the specific Gateway when `GatewayNN` is set.
  This could cause one ingress-controller instance to erroneously remove route
  parent statuses set by another instance managing a different Gateway,
  breaking cross-namespace HTTPRoute backend references via `ReferenceGrant`.
  [#3524](https://github.com/Kong/kong-operator/pull/3524) [#3561](https://github.com/Kong/kong-operator/pull/3561)
- Fix `KonnectGatewayControlPlane` not setting `Programmed=False` when its
  `KonnectAPIAuthConfiguration` reference cannot be resolved (e.g. the auth
  config does not exist, or a cross-namespace reference lacks a
  `KongReferenceGrant`). Both `APIAuthResolvedRef` and `Programmed` conditions
  are now set to `False` atomically.
  [#3526](https://github.com/Kong/kong-operator/pull/3526) [#3640](https://github.com/Kong/kong-operator/pull/3640)
- Fix configuring SNIs in ingress-controller when running with local controlplane.
  [#3554](https://github.com/Kong/kong-operator/pull/3554) [#3667](https://github.com/Kong/kong-operator/pull/3667)
- Fix reducing `Secret`s with in use finalizers.
  [#3506](https://github.com/Kong/kong-operator/pull/3506)[#3670](https://github.com/Kong/kong-operator/pull/3670)
- Fix KongUpstream and KongService names in hybrid mode not taking into account
  backendless rules. When a rule has no BackendRefs, the generated KongUpsteam and KongService names
  now include a hash of rule's other field to avoid naming collisions with other
  rules that also have no BackendRefs.
  [#3576](https://github.com/Kong/kong-operator/pull/3576) [#3675](https://github.com/Kong/kong-operator/pull/3675)
- Fix the on-prem translator to set `protocols` in translated Kong routes to
  `http,https`.
  [#3587](https://github.com/Kong/kong-operator/pull/3587) [#3681](https://github.com/Kong/kong-operator/pull/3681)

## [v2.1.2]

> Release date: 2026-03-05

### Fixes

- Fix handling removal of annotations for DataPlane's Services
  [#3402](https://github.com/Kong/kong-operator/pull/3402) [#3420](https://github.com/Kong/kong-operator/pull/3420)
- Fix Gateway controller deleting all DataPlanes when KonnectExtension's
  `ControlPlaneRefValid` condition is temporarily False due to transient Konnect
  API failures. DataPlanes now continue serving traffic during Konnect
  connectivity issues. Added `NotProgrammed` condition reason to differentiate
  transient failures from permanent reference errors.
  [#3463](https://github.com/Kong/kong-operator/pull/3463) [#3495](https://github.com/Kong/kong-operator/pull/3495)

## [v2.1.1]

> Release date: 2026-02-19

### Fixes

- Fix setting up indices for HTTPRoute and Gateway when Konnect controllers are disabled.
  [#3229](https://github.com/Kong/kong-operator/pull/3229) [#3234](https://github.com/Kong/kong-operator/pull/3234)
- Fix v2 module
  [#3346](https://github.com/Kong/kong-operator/pull/3346) [#3353](https://github.com/Kong/kong-operator/pull/3353)
- Bump Go to 1.25.7
  [#3230](https://github.com/Kong/kong-operator/pull/3230) [#3235](https://github.com/Kong/kong-operator/pull/3235)
- Name of Konnect Gateway Control Plane resource created in Konnect matches
  the name of the corresponding `KonnectGatewayControlPlane` resource in Kubernetes
  (the same random suffix is added). It prevents collisions in Konnect.
  [#3357](https://github.com/Kong/kong-operator/pull/3357) [#3368](https://github.com/Kong/kong-operator/pull/3368)
- Use the same defaults for `preserve_host` and `strip_path` in for Konnect Gateway Control Plane
  as in self-managed.
  [#3366](https://github.com/Kong/kong-operator/pull/3366) [#3377](https://github.com/Kong/kong-operator/pull/3377)
- Fix not resetting resource errors in ControlPlane's DB mode from previous `Update()`
  calls to prevent stale errors from leaking into subsequent calls.
  [#3315](https://github.com/Kong/kong-operator/pull/3315) [#3369](https://github.com/Kong/kong-operator/pull/3369)

## [v2.1.0]

> Release date: 2026-02-05

### Added

- Gateway: Added support for static naming of Gateway resources via the
  `konghq.com/operator-static-naming` annotation. When set to `true`, the
  DataPlane, ControlPlane, and KonnectGatewayControlPlane resources will be
  named exactly as the Gateway resource instead of using auto-generated names.
  [#3015](https://github.com/Kong/kong-operator/issues/3015)
- HybridGateway: Added support to PathPrefixMatch for the `URLRewrite` `HTTPRoute` filter.
  [#3039](https://github.com/Kong/kong-operator/pull/3039)
- HybridGateway: Added comprehensive HTTPRoute converter tests to improve translation stability.
  [#3111](https://github.com/Kong/kong-operator/pull/3111)
- Support cross namespace references from `KongPluginBinding` to `KongPlugin`.
  For this reference to be allowed, a `KongReferenceGrant` resource must be created
  in the namespace of the `KongPlugin`, allowing access for the `KongPluginBinding`.
  [#3108](https://github.com/Kong/kong-operator/pull/3108)
- HybridGateway: Added support to PathPrefixMatch for the `RequestRedirect` `HTTPRoute` filter.
  [#3065](https://github.com/Kong/kong-operator/pull/3065)
- Support cross namespace references from `KongRoute` to `KongService`.
  For this reference to be allowed, a `KongReferenceGrant` resource must be created
  in the namespace of the `KongService`, allowing access for the `KongRoute`.
  [#3125](https://github.com/Kong/kong-operator/pull/3125)
- Gracefully handle network errors when communicating with Konnect API.
  When a network error occurs during Konnect API operations, the operator
  will patch the resource status conditions to indicate the failure and
  requeue the reconciliation for a later retry.
  [#3184](https://github.com/Kong/kong-operator/pull/3184)
- `DataPlane`: Enable incremental config sync by default when using Konnect as control plane.
  This improves performance of config syncs for large configurations.
  [#2759](https://github.com/Kong/kong-operator/pull/2759)
- `KongCertificate`: Add support for sourcing certificates from Kubernetes Secrets.
  This allows users to define KongCertificates that reference existing Kubernetes
  Secrets containing TLS certificate and key data, instead of embedding them inline.
  [#2802](https://github.com/Kong/kong-operator/pull/2802)
- `KongCACertificate`: Add support for sourcing CA certificates from Kubernetes Secrets.
  This allows users to define KongCACertificates that references existing Kubernetes
  Secrets containing TLS CA certificate instead of embedding them inline
  [#2482](https://github.com/Kong/kong-operator/pull/2842)
- `KongReferenceGrant` CRD has been added to allow cross-namespace references
  among Konnect entities API. This new resource is to be intended as the Kong
  version of the original Gateway API `ReferenceGrant` CRD.
  [#2855](https://github.com/Kong/kong-operator/pull/2855)
- Hybrid Gateway: specify the protocol field of the generated `KongService` resources
  [#2872](https://github.com/Kong/kong-operator/pull/2872)
- Hybrid Gateway: the creation and deletion of the Kong resources derived from `HTTPRoute`s is now
  performed in multiple steps that account for dependencies among the generated resources.
  [#2857](https://github.com/Kong/kong-operator/pull/2857)
- Added support for cross namespace references between the following Konnect
  entities and `KonnectGatewayControlPlane`

  - `KongService`
  - `KongRoute`
  - `KongUpstream`
  - `KongCertificate`
  - `KongCACertificate`
  - `KongConsumer`
  - `KongConsumerGroup`
  - `KongKey`
  - `KongKeySet`
  - `KongVault`
  - `KongDataPlaneClientCertificate`

  To allow these references, users need to define a `KongReferenceGrant` resource
  in the namespace of the referenced resource, allowing access to the
  `KonnectGatewayControlPlane`.
  [#2892](https://github.com/Kong/kong-operator/pull/2892)
  [#2913](https://github.com/Kong/kong-operator/pull/2913)
  [#3033](https://github.com/Kong/kong-operator/pull/3033)
  [#3040](https://github.com/Kong/kong-operator/pull/3040)
  [#3044](https://github.com/Kong/kong-operator/pull/3044)
  [#3064](https://github.com/Kong/kong-operator/pull/3064)
  [#3069](https://github.com/Kong/kong-operator/pull/3069)
  [#3052](https://github.com/Kong/kong-operator/pull/3052)
  [#3082](https://github.com/Kong/kong-operator/pull/3082)
  [#3086](https://github.com/Kong/kong-operator/pull/3086)
- Added support for cross namespace references between the following Konnect
  entities and `core` `Secret`

  - `KongCertificate`
  - `KongCACertificate`

  To allow these references, users need to define a `KongReferenceGrant` resource
  in the namespace of the referenced resource, allowing access to the
  `Secret`.
  [#2904](https://github.com/Kong/kong-operator/pull/2904)
- Hybrid Gateway: The operator now supports configuring TLS termination on Gateway listeners
  in hybrid mode.When you define a TLS listener on a Gateway resource, the operator will
  automatically create the necessary KongCertificate and KongSNI resources to configure the data plane.
  This allows for managing TLS certificates for Gateways in a Kubernetes-native way.
  [#2915](https://github.com/Kong/kong-operator/pull/2915)
- Cross-namespace references from `KonnectGatewayControlPlane` to
  `KonnectAPIAuthConfiguration` are allowed now and require `KongReferenceGrant`.
  Similarly cross-namespace references from `HTTPRoute` to `Service` are also
  supported and require `ReferenceGrant` in place.
  [#2483](https://github.com/Kong/kong-operator/issues/2483)
- Hybrid Gateway support: Gateway API objects bound to `Gateway`s programmed in Konnect
  are converted into Konnect entities and used to configure the hybrid `DataPlane`.
  [#2134](https://github.com/Kong/kong-operator/pull/2134)
  [#2143](https://github.com/Kong/kong-operator/pull/2143)
  [#2177](https://github.com/Kong/kong-operator/pull/2177)
  [#2260](https://github.com/Kong/kong-operator/pull/2260)
- Add comprehensive HTTPRoute reconciliation that translates Gateway API
  HTTPRoutes into Kong-specific resources for hybrid gateway deployments.
  [#2308](https://github.com/Kong/kong-operator/pull/2308)
- Hybrid Gateway: add support to HTTPRoute hostnames translation
  [#2346](https://github.com/Kong/kong-operator/pull/2346)
  - Enforce state and cleanup for Kong entities
  - Introduced managedfields package for structured merge diff, including compare, extract, prune, and schema utilities with comprehensive tests.
  - Refactored builder and converter logic for KongRoute, KongService, KongTarget, KongUpstream, and HTTPRoute.
  - Enhanced metadata labeling and reconciliation logic for HTTPRoute; added resource ownership tracking via watches.
  - Added generated schema in zz_generated_schema.go for resource types.
  - Improved and extended unit tests for hybridgateway components.
  [2355](https://github.com/Kong/kong-operator/pull/2355)
- Hybrid Gateway: add Konnect specific fields to `GatewayConfiguration` CRD.
  [#2390](https://github.com/Kong/kong-operator/pull/2390)
  [#2405](https://github.com/Kong/kong-operator/pull/2405)
- Hybrid Gateway: implement granular accepted and programmed conditions for HTTPRoute status
  This commit introduces comprehensive support for "Accepted" and "Programmed" status conditions
  on HTTPRoute resources in the hybridgateway controller. The new logic evaluates each ParentReference
  for controller ownership, Gateway/GatewayClass support, listener matching, and resource programming
  status. For every relevant Kong resource (KongRoute, KongService, KongTarget, KongUpstream, KongPlugin, KongPluginBinding),
  the controller sets detailed programmed conditions, providing clear feedback on which resources are operational
  and which are not.
  The update also refactors builder and metadata logic to ensure labels and annotations are correctly set for
  all managed resources, and improves test coverage for label, annotation, and hostname intersection handling.
  Legacy status controller code is removed, and the reconciliation flow is streamlined to use the new status
  enforcement and translation logic.
  This enables more robust troubleshooting and visibility for users, ensuring HTTPRoute status accurately reflects
  the readiness and configuration of all associated Kong resources.
  [#2400](https://github.com/Kong/kong-operator/pull/2400)
- ManagedFields: improve pruning of empty fields in unstructured objects
  - Enhance pruneEmptyFields to recursively remove empty maps from slices and maps, including those that become empty after nested pruning.
  - Update logic to remove empty slices and zero-value fields more robustly.
  - Expand and refine unit tests in prune_test.go to cover all edge cases, including:
    - Nested empty maps and slices
    - Removal of empty maps from slices
    - Handling of mixed-type slices
    - Deeply nested pruning scenarios
    - Preservation of non-map elements in slices
  [#2413](https://github.com/Kong/kong-operator/pull/2413)
- Entity Adoption support: support adopting an existing entity from Konnect to
  a Kubernetes custom resource for managing the existing entity by KO.
  - Add adoption options to the CRDs supporting adopting entities from Konnect.
    [#2336](https://github.com/Kong/kong-operator/pull/2336)
  - Add `adopt.mode` field to the CRDs that support adopting existing entities.
    Supported modes:
    - `match`: read-only adoption. The operator adopts the referenced remote entity
      only when this CR's spec matches the remote configuration
      (no writes to the remote system).
      If they differ, adoption fails and the operator does not take ownership until
      the spec is aligned.
    - `override`: The operator overrides the remote entity with the spec in the CR.
    [#2421](https://github.com/Kong/kong-operator/pull/2421)
    [#2424](https://github.com/Kong/kong-operator/pull/2424)
  - Implement the general handling process of adopting an existing entity and
    adoption procedure for `KongService`s in `match` and `override` mode.
    [#2424](https://github.com/Kong/kong-operator/pull/2424)
  - Implement the Match mode for adoption for Konnect cloud gateway entities
    [#2429](https://github.com/Kong/kong-operator/pull/2429)
  - Implement adoption support for `KongCertificate`, `KongCACertificate` and `KongSNI`
    [#2484](https://github.com/Kong/kong-operator/pull/2484)
  - Implement adoption support for `KongVault`.
    [#2490](https://github.com/Kong/kong-operator/pull/2490)
  - Implement adoption for `KongKey` and `KongKeySet` resources
    [#2487](https://github.com/Kong/kong-operator/pull/2487)
  - Implement adoption support for `KongConsumer` and `KongConsumerGroup`
    [#2493](https://github.com/Kong/kong-operator/pull/2493)
  - Implement adoption for `KongPluginBinding`.
    [#2492](https://github.com/Kong/kong-operator/pull/2492)
  - Implement adoption support for `KongCredentialAPIKey`, `KongCredentialBasicAuth`, `KongCredentialACL`, `KongCredentialJWT`, and `KongCredentialHMAC`
    [#2494](https://github.com/Kong/kong-operator/pull/2494)
  - Implement adoption support for `KongDataPlaneClientCertificate`.
    [#2678](https://github.com/Kong/kong-operator/pull/2678)
- HybridGateway:
  - Added controller-runtime watches for Gateway and GatewayClass resources to the hybridgateway controller.
  - HTTPRoutes are now reconciled when related Gateway or GatewayClass resources change.
  - Improved event mapping and indexing logic for efficient reconciliation.
  - Added unit tests for new watch and index logic.
  [#2419](https://github.com/Kong/kong-operator/pull/2419)
- Provision hybrid Gateway: implement support for provisioning hybrid Gateways with
  gateway api `Gateway` and `GatewayConfiguration` resources.
  [#2457](https://github.com/Kong/kong-operator/pull/2457)
- Add support to HTTPRoute RequestRedirect filter
  [#2470](https://github.com/Kong/kong-operator/pull/2470)
- Add CLI flag `--enable-fqdn-mode` to enable Fully Qualified Domain Name (FQDN)
  mode for service discovery. When enabled, Kong targets are configured to use
  service FQDNs (e.g., `service.namespace.svc.cluster.local`) instead of
  individual pod endpoint IPs.
  [#2607](https://github.com/Kong/kong-operator/pull/2607)
- Gateway: support per-Gateway infrastructure configuration
  [GEP-1867](https://gateway-api.sigs.k8s.io/geps/gep-1867/) via
  `GatewayConfiguration` CRD.
  [#2653](https://github.com/Kong/kong-operator/pull/2653)
- HybridGateway: reworked generated resources lifecycle management. HTTPRoute ownership on the resources
  is now tracked through the `gateway-operator.konghq.com/hybrid-routes` annotation. The same generated
  resource can now be shared among different HTTPRoutes.
  [#2656](https://github.com/Kong/kong-operator/pull/2656)
- HybridGateway: implemented `ExtensionRef` filters to allow reference of self-managed plugins from
  `HTTPRoute`s' filters.
  [#2715](https://github.com/Kong/kong-operator/pull/2715)
- `KonnectAPIAuthConfiguration` resources now have automatic finalizer management
  to prevent deletion when they are actively referenced by other Konnect resources
  (`KonnectGatewayControlPlane`, `KonnectCloudGatewayNetwork`, `KonnectExtension`).
  The finalizer `konnect.konghq.com/konnectapiauth-in-use` is automatically added
  when references exist and removed when all referencing resources are deleted.
  [#2726](https://github.com/Kong/kong-operator/pull/2726)
- Add the following configuration flags for setting the maximum number of concurrent
  reconciliation requests that can be processed by each controller group:
  - `--max-concurrent-reconciles-dataplane-controller` for DataPlane controllers.
  - `--max-concurrent-reconciles-controlplane-controller` for ControlPlane controllers.
  - `--max-concurrent-reconciles-gateway-controller` for Gateway controllers.

  NOTE: Konnect entities controllers still respect the
  `--konnect-controller-max-concurrent-reconciles` flag.
  [#2652](https://github.com/Kong/kong-operator/pull/2652)

### Changed

- Removed the `KonnectID` type of control plane reference in CRDs for Konnect
  entities as it is not supported.
  [#2966](https://github.com/Kong/kong-operator/pull/2966)
- Move management of bootstrapping CA certificate (that is used for signing
  certificates for ControlPlane - DataPlane communication) to Helm Chart,
  deprecate flags `--cluster-ca-key-type` and  `--cluster-ca-key-size` now
  those values are inferred automatically based on the CA certificate Secret.
  Read more in Helm Chart release notes.
  [#3084](https://github.com/Kong/kong-operator/pull/3084)
- HybridGateway: Include readable backend context in generated KongService and
  KongUpstream names (with stable hashes) to improve UX in Konnect.
  [#3121](https://github.com/Kong/kong-operator/pull/3121)
- kong/kong-gateway v3.12 is the default proxy image. [#2391](https://github.com/Kong/kong-operator/pull/2391)
- For Hybrid `Gateway`s the operator does not run the `ControlPlane` anymore, as
  the `DataPlane` is configured to use `Koko` as Konnect control plane.
  [#2253](https://github.com/Kong/kong-operator/pull/2253)
- HybridGateway auto-generated resource names has been revised.
  [#2566](https://github.com/Kong/kong-operator/pull/2566)
- Update Gateway API to 1.4.0 and k8s libraries to 1.34.
  [#2451](https://github.com/Kong/kong-operator/pull/2451)
- `DataPlane`'s `spec.network.services.ingress.ports` now allows up to 64 ports
  to be specified. This aligns `DataPlane` with Gateway APIs' `Gateway`.
  [#2722](https://github.com/Kong/kong-operator/pull/2722)
- In Konnect controllers, ignore `NotFound` errors when removing the finalizer
  from the resource.
  [#2911](https://github.com/Kong/kong-operator/pull/2911)

### Fixes

- Fix validation logic for dataplane ports in admission policy.
  [#3031](https://github.com/Kong/kong-operator/pull/3031)
- Add maxLength and pattern validations for `KongConsumer` and `KongConsumerGroup` fields.
  [#3109](https://github.com/Kong/kong-operator/pull/3109)
- Gateway: Sort Gateway/DataPlane status addresses deterministically with hostname-first priority.
  [#3110](https://github.com/Kong/kong-operator/pull/3110)
- HybridGateway: Fixed the logic of translating `HTTPRoute` path matches to
  paths in the generated `KongRoute`.
  [#2996](https://github.com/Kong/kong-operator/pull/2996)
- HybridGateway: Add the `~*` prefix to mark the header should be matched by
  regular expression in the translated `KongRoute` when the `HTTPRoute`'s header
  match has the `RegularExpression` type.
  [#2995](https://github.com/Kong/kong-operator/pull/2995)
- Fixes a panic in KonnectExtension controller when Control Plane is not found.
  [#3054](https://github.com/Kong/kong-operator/pull/3054)
- Fixed an issue where users could set the secret of configmap label selectors
  to empty when the other one was left non-empty.
  [#2810](https://github.com/Kong/kong-operator/pull/2810)
- Handle Konnect API 429 rate limit responses by requeuing resources with
  the appropriate retry-after duration from the response header.
  [#2856](https://github.com/Kong/kong-operator/pull/2856)
- Hybrid Gateway: generate a single KongRoute for each HTTPRoute Rule
  [#2417](https://github.com/Kong/kong-operator/pull/2417)
- Fix issue with deletion of `KonnectExtension` when the referenced
  `KonnectGatewayControlPlane` is deleted (it used to hang indefinitely).
  [#2423](https://github.com/Kong/kong-operator/pull/2423)
- Hybrid Gateway: add watchers for KongPlugin and KongPluginBinding
  [#2427](https://github.com/Kong/kong-operator/pull/2427)
- Hybrid Gateway: attach KongService generation to BackendRefs and fix filter/plugin conversion.
  [#2456](https://github.com/Kong/kong-operator/pull/2456)
- Translate `healthchecks.threshold` in `KongUpstreamPolicy` to the
  `healthchecks.threshold` field in Kong upstreams.
  [#2662](https://github.com/Kong/kong-operator/pull/2662)
- Reject CA Secrets with multiple PEM certs.
  [#2671](https://github.com/Kong/kong-operator/pull/2671)
- Fix the default values of `combinedServicesFromDifferentHTTPRoutes` and
  `drainSupport` in `ControlPlaneTranslationOptions` not being set correctly.
  [#2589](https://github.com/Kong/kong-operator/pull/2589)
- Fix random, unexpected and invalid validation error during validation of `HTTPRoute`s
  for `Gateway`s configured in different namespaces with `GatewayConfiguration` that
  has field `spec.controlPlaneOptions.watchNamespaces.type` set to `own`.
  [#2717](https://github.com/Kong/kong-operator/pull/2717)
- Gateway controllers now watch changes on Secrets referenced by
  `spec.listeners.tls.certificateRef`, ensuring Gateway status conditions
  are updated when referenced certificates change.
  [#2661](https://github.com/Kong/kong-operator/pull/2661)

## [v2.0.12]

> Release date: 2026-08-27

### Fixes

- Konnect entities: Fix truncating of tags to cut at 128 unicode runes
  (UTF8 code points).
  [#5306](https://github.com/Kong/kong-operator/pull/5306) [#5372](https://github.com/Kong/kong-operator/pull/5372)
- Dataplane: Fixed the method to compare whether dataplane options are deep
  equal to ensure that `HorizontalPodAutoscaler` is updated when it is changed
  in `GatewayConfiguration`. Also fixed the calculation of the spec hash in the
  `Deployment` to skip reconciliation of deployments if only `deployment.scaling`
  is changed in dataplane options.
  [#5003](https://github.com/Kong/kong-operator/pull/5003) [#5373](https://github.com/Kong/kong-operator/pull/5373)

## [v2.0.11]

> Release date: 2026-07-21

### Fixes

- [CVE-2026-16543](https://www.cve.org/CVERecord?id=CVE-2026-16543) Preserve only one CA certificate from secrets if there are
   multiple ones with the duplicate IDs.
  [#4875](https://github.com/Kong/kong-operator/pull/4875)

## [v2.0.10]

> Release date: 2026-06-04

### Fixes

- Fixed KonnectExtension changes won't trigger ControlPlane reconciliations.
  [#4361](https://github.com/Kong/kong-operator/pull/4361) [#4370](https://github.com/Kong/kong-operator/pull/4370)

## [v2.0.9]

> Release date: 2026-04-23

### Fixed

- Fix a hot loop in the `KonnectExtension` reconciler when two
  `KonnectExtension`s share the same client-certificate `Secret`: the
  `KongDataPlaneClientCertificate` CR is now named after the `KonnectExtension`
  instead of the `Secret`, so each extension gets its own CR in its own Konnect
  ControlPlane and the reconciler no longer retries `Create` on every loop or
  falls back to Konnect's `dp-client-certificates` List API.
  [#3961](https://github.com/Kong/kong-operator/pull/3961) [#3978](https://github.com/Kong/kong-operator/pull/3978)
- Fix incorrect Konnect API used for target lookup
  [#3910](https://github.com/Kong/kong-operator/pull/3910) [#3939](https://github.com/Kong/kong-operator/pull/3939)

## [v2.0.8]

> Release date: 2026-03-24

### Fixed

- Do not try to list `Gateway`s for namespaces that are not being watched by controller
  [#3625](https://github.com/Kong/kong-operator/pull/3625)
- Fix the on-prem translator to set `protocols` in translated Kong routes to
  `http,https`.
  [#3587](https://github.com/Kong/kong-operator/pull/3587)

## [v2.0.7]

> Release date: 2026-02-19

### Fixed

- Fixed an issue where users could set the secret of configmap label selectors
  to empty when the other one was left non-empty.
  [#2815](https://github.com/Kong/kong-operator/pull/2815)
- Bump Go to 1.25.7 and fix v2 module
  [#3355](https://github.com/Kong/kong-operator/pull/3355)

## [v2.0.6]

> Release date: 2025-12-01

### Fixes

- Translate `healtchchecks.thershold` in `KongUpstreamPolicy` to the
  `healthchecks.thershold` field in Kong upstreams.
  [#2662](https://github.com/Kong/kong-operator/pull/2662)
- Fix random, unexpected and invalid validation error during validation of `HTTPRoute`s
  for `Gateway`s configured in different namespaces with `GatewayConfiguration` that
  has field `spec.controlPlaneOptions.watchNamespaces.type` set to `own`.
  [#2717](https://github.com/Kong/kong-operator/pull/2717)
- Reject CA Secrets with multiple PEM certs.
  [#2671](https://github.com/Kong/kong-operator/pull/2671)
- Gateway controllers now watch changes on Secrets referenced by
  `spec.listeners.tls.certificateRef`, ensuring Gateway status conditions
  are updated when referenced certificates change.
  [#2661](https://github.com/Kong/kong-operator/pull/2661)
- Trigger reconciliation events on `KongPlugin`s upon changes on `KongPluginBinding`.
  [#2637](https://github.com/Kong/kong-operator/pull/2637)

## [v2.0.5]

> Release date: 2025-10-17

### Fixes

- Fix `DataPlane`'s volumes and volume mounts patching when specified by user
  [#2425](https://github.com/Kong/kong-operator/pull/2425)
- Do not cleanup `null`s in the configuration of plugins with Kong running in
  DBLess mode in the translator of ingress-controller. This enables user to use
  explicit `null`s in plugins.
  [#2459](https://github.com/Kong/kong-operator/pull/2459)

## [v2.0.4]

> Release date: 2025-10-03

### Fixes

- Fix problem with starting operator when Konnect is enabled and conversion webhook disabled.
  [#2392](https://github.com/Kong/kong-operator/issues/2392)

## [v2.0.3]

> Release date: 2025-09-30

### Fixes

- Do not validate `Secret`s and `ConfigMap`s that are used internally by the operator.
  This prevents issues when those resources are created during bootstrapping of the
  operator, before the validating webhook is ready.
  [#2356](https://github.com/Kong/kong-operator/pull/2356)
- Add the `status.clusterType` in `KonnectGatewayControlPlane` and set it when
  KO attached the `KonnectGatewayControlPlane` with the control plane in
  Konnect. The `KonnectExtension` now get the cluster type to fill its
  `status.konnect.clusterType` from the `statusType` of `KonnectGatewayControlPlane`
  to fix the incorrect cluster type filled in the status when the control plane
  is mirrored from an existing control plane in Konnect.
  [#2343](https://github.com/Kong/kong-operator/pull/2343)

## [v2.0.2]

> Release date: 2025-09-22

### Fixes

- Cleanup old objects when new `ControlPlane` is ready.
  Remove old finalizers from `ControlPlane` when cleanup is done.
  [#2317](https://github.com/Kong/kong-operator/pull/2317)
- Mark `Gateway`'s listeners as Programmed when `DataPlane` and its `Services` are ready.
  This prevents downtime during KGO -> KO upgrades and in upgrades between KO versions.
  [#2317](https://github.com/Kong/kong-operator/pull/2317)

## [v2.0.1]

> Release date: 2025-09-17

### Fixes

- Fix incorrect error handling during cluster CA secret creation.
  [#2250](https://github.com/Kong/kong-operator/pull/2250)
- `DataPlane` is now marked as ready when `status.AvailableReplicas` is at least equal to `status.Replicas`.
  [#2291](https://github.com/Kong/kong-operator/pull/2291)

## [v2.0.0]

> Release date: 2025-09-09

> KGO becomes KO, which stands for Kong Operator. Kubernetes Gateway Operator and Kubernetes Ingress Controller
> become a single product. Furthermore, Kong Operator provides all features that used to be reserved for the
> Enterprise flavor of Kong Gateway Operator.

### Breaking Changes

- `KonnectExtension` has been bumped to `v1alpha2` and the Control plane reference via plain `KonnectID`
  has been removed. `Mirror` `GatewayControlPlane` resource is now the only way to reference remote
  control planes in read-only.
  [#1711](https://github.com/kong/kong-operator/pull/1711)
- Rename product from Kong Gateway Operator to Kong Operator.
  [#1767](https://github.com/Kong/kong-operator/pull/1767)
- Add `--cluster-domain` flag and set default to `'cluster.local'`
  This commit introduces a new `--cluster-domain` flag to the KO binary, which is now propagated to the ingress-controller.
  The default value for the cluster domain is set to `'cluster.local'`, whereas previously it was an empty string (`''`).
  This is a breaking change, as any code or configuration relying on the previous default will now use `'cluster.local'`
  unless explicitly overridden.
  [#1870](https://github.com/Kong/kong-operator/pull/1870)
- Introduce `ControlPlane` in version `v2alpha1`
  - Usage of the last valid config for fallback configuration is enabled by default,
    can be adjusted in the `spec.translation.fallbackConfiguration.useLastValidConfig` field.
    [#1939](https://github.com/Kong/kong-operator/issues/1939)
- `ControlPlane` `v2alpha1` has been replaced by `ControlPlane` `v2beta1`.
  `GatewayConfiguration` `v2alpha1` has been replaced by `GatewayConfiguration` `v2beta1`.
  [#2008](https://github.com/Kong/kong-operator/pull/2008)
- Add flags `--secret-label-selector` and `--config-map-label-selector` to
  filter watched `Secret`s and `ConfigMap`s. Only secrets or configMaps with
  the given label to `true` are reconciled by the controllers.
  For example, if `--secret-label-selector` is set to `konghq.com/secret`,
  only `Secret`s with the label `konghq.com/secret=true` are reconciled.
  The default value of the two labels are set to `konghq.com/secret` and
  `konghq.com/configmap`.
  [#1922](https://github.com/Kong/kong-operator/pull/1922)
- `GatewayConfiguration` `v1beta1` has been replaced by the new API version `v2alpha1`.
  The `GatewayConfiguration` `v1beta1` is still available but has been marked as
  deprecated.
  [#1792](https://github.com/Kong/kong-operator/pull/1972)
- Removed `KongIngress`, `TCPIngress` and `UDPIngress` CRDs together with their controllers.
  For migration guidance from these resources to Gateway API, please refer to the
  [migration documentation](https://developer.konghq.com/kubernetes-ingress-controller/migrate/ingress-to-gateway/).
  [#1971](https://github.com/Kong/kong-operator/pull/1971)
- Change env vars prefix from `GATEWAY_OPERATOR_` to `KONG_OPERATOR_`.
  `GATEWAY_OPERATOR_` prefixed env vars are still accepted but reported as deprecated.
  [#2004](https://github.com/Kong/kong-operator/pull/2004)

### Added

- Support for `cert-manager` certificate provisioning for webhooks in Helm Chart.
  [#2122](https://github.com/Kong/kong-operator/pull/2122)
- Support specifying labels to filter watched `Secret`s and `ConfigMap`s of
  each `ControlPlane` by `spec.objectFilters.secrets.matchLabels` and
  `spec.objectFilters.configMaps.matchLabels`. Only secrets or configmaps that
  have the labels matching the specified labels in spec are reconciled.
  If Kong operator has also flags `--secret-label-selector` or
  `--config-map-label-selector` set, the controller for each `ControlPlane` also
  requires reconciled secrets or configmaps to set the labels given in the flags
  to `true`.
  [#1982](https://github.com/Kong/kong-operator/pull/1982)
- Add conversion webhook for `KonnectGatewayControlPlane` to support seamless conversion
  between old `v1alpha1` and new `v1alpha2` API versions.
  [#2023](https://github.com/Kong/kong-operator/pull/2023)
- Add Konnect related configuration fields to `ControlPlane` spec, allowing fine-grained
  control over Konnect integration settings including consumer synchronization, licensing
  configuration, node refresh periods, and config upload periods.
  [#2009](https://github.com/Kong/kong-operator/pull/2009)
- Added `OptionsValid` condition to `ControlPlane`s' status. The status is set to
  `True` if the `ControlPlane`'s options in its `spec` is valid and set to `False`
  if the options are invalid against the operator's configuration.
  [#2070](https://github.com/Kong/kong-operator/pull/2070)
- Added `APIConversion` interface to bootstrap Gateway API support in Konnect hybrid
  mode.
  [#2134](https://github.com/Kong/kong-operator/pull/2134)
- Move implementation of ControlPlane Extensions mechanism and DataPlaneMetricsExtension from EE.
  [#1583](https://github.com/kong/kong-operator/pull/1583)
- Move implementation of certificate management for Konnect DPs from EE.
  [#1590](https://github.com/kong/kong-operator/pull/1590)
- `ControlPlane` status fields `controllers` and `featureGates` are filled in with
  actual configured values based on the defaults and the `spec` fields.
  [#1771](https://github.com/kong/kong-operator/pull/1771)
- Added the following CLI flags to control operator's behavior:
  - `--cache-sync-timeout` to control controller-runtime's time limit set to wait for syncing caches.
    [#1818](https://github.com/kong/kong-operator/pull/1818)
  - `--cache-sync-period` to control controller-runtime's cache sync period.
    [#1846](https://github.com/kong/kong-operator/pull/1846)
- Support the following configuration for running control plane managers in
  the `ControlPlane` CRD:
  - Specifying the delay to wait for Kubernetes object caches sync before
    updating dataplanes by `spec.cache.initSyncDuration`
    [#1858](https://github.com/Kong/kong-operator/pull/1858)
  - Specifying the period and timeout of syncing Kong configuration to dataplanes
    by `spec.dataplaneSync.interval` and `spec.dataplaneSync.timeout`
    [#1886](https://github.com/Kong/kong-operator/pull/1886)
  - Specifying the combined services from HTTPRoutes feature via
    by `spec.translation.combinedServicesFromDifferentHTTPRoutes`
    [#1934](https://github.com/Kong/kong-operator/pull/1934)
  - Specifying the drain support by `spec.translation.drainSupport`
    [#1940](https://github.com/Kong/kong-operator/pull/1940)
- Introduce flags `--apiserver-host` for API, `--apiserver-qps` and
  `--apiserver-burst` to control the QPS and burst (rate-limiting) for the
  Kubernetes API server client.
  [#1887](https://github.com/Kong/kong-operator/pull/1887)
- Introduce the flag `--emit-kubernetes-events` to enable/disable the creation of
  Kubernetes events in the `ControlPlane`. The default value is `true`.
  [#1888](https://github.com/Kong/kong-operator/pull/1888)
- Added the flag `--enable-controlplane-config-dump` to enable debug server for
  dumping Kong configuration translated from `ControlPlane`s and flag
  `--controlplane-config-dump-bind-address` to set the bind address of server.
  You can access `GET /debug/controlplanes` to list managed `ControlPlane`s and
  get response like `{"controlPlanes":[{"namespace":"default","name":"kong-12345","id":"abcd1234-..."}]}`
  listing the namespace, name and UID of managed `ControlPlane`s.
  Calling `GET /debug/controlplanes/namespace/{namespace}/name/{name}/config/{req_type}`
  can dump Kong configuration of a specific `ControlPlane`. This endpoint is
  only available when the `ControlPlane`'s `spec.configDump.state` is set to `enabled`.
  The `{req_type}` stands for the request type of dumping configuration.
  Supported `{req_type}`s are:
  - `successful` for configuration in the last successful application.
  - `failed` for configuration in the last failed application.
  - `fallback` for configuration applied in the last fallback procedure.
  - `raw-error` for raw errors returned from the dataplane in the last failed
     application.
  - `diff-report` for summaries of differences between the last applied
     configuration and the confiugration in the dataplane before that application.
     It requires the `ControlPlane` set `spec.configDump.dumpSensitive` to `enabled`.
  [#1894](https://github.com/Kong/kong-operator/pull/1894)
- Introduce the flag `--watch-namespaces` to specify which namespaces the operator
  should watch for configuration resources.
  The default value is `""` which makes the operator watch all namespaces.
  This flag is checked against the `ControlPlane`'s `spec.watchNamespaces`
  field during `ControlPlane` reconciliation and if incompatible, `ControlPlane`
  reconciliation returns with an error.
  [#1958](https://github.com/Kong/kong-operator/pull/1958)
  [#1974](https://github.com/Kong/kong-operator/pull/1974)
- Refactored Konnect extension processing for `ControlPlane` and `DataPlane` resources
  by introducing the `ExtensionProcessor` interface.
  This change enables KonnecExtensions for `ControlPlane v2alpha1`.
  [#1978](https://github.com/Kong/kong-operator/pull/1978)

### Changes

- `ControlPlane` provisioned conditions' reasons have been renamed to actually reflect
  the new operator architecture. `PodsReady` is now `Provisioned` and `PodsNotReady`
  is now `ProvisioningInProgress`.
  [#1985](https://github.com/Kong/kong-operator/pull/1985)
- Vendor gateway-operator CRDs locally and switch Kustomize to use the vendored source.
  [#2195](https://github.com/Kong/kong-operator/pull/2195)
- `kong/kong-gateway` v3.11 is the default proxy image.
  [#2212](https://github.com/Kong/kong-operator/pull/2212)

### Fixes

- Do not check "Programmed" condition in status of `Gateway` listeners in
  extracting certificates in controlplane's translation of Kong configuration.
  This fixes the disappearance of certificates when deployment status of
  `DataPlane` owned by the gateway (including deletion of pods, rolling update
  of dataplane deployment, scaling of dataplane and so on).
  [#2038](https://github.com/Kong/kong-operator/pull/2038)
- Correctly assume default Kong router flavor is `traditional_compatible` when
  `KONG_ROUTER_FLAVOR` is not set. This fixes incorrectly populated
  `GatewayClass.status.supportedFeatures` when the default was assumed to be
  `expressions`.
  [#2043](https://github.com/Kong/kong-operator/pull/2043)
- Support setting exposed nodeport of the dataplane service for `Gateway`s by
  `nodePort` field in `spec.listenersOptions`.
  [#2058](https://github.com/Kong/kong-operator/pull/2058)
- Fixed lack of `instance_name` and `protocols` reconciliation for `KongPluginBinding` when reconciling against Konnect.
  [#1681](https://github.com/kong/kong-operator/pull/1681)
- The `KonnectExtension` status is kept updated when the `KonnectGatewayControlPlane` is deleted and
  re-created. When this happens, the `KonnectGatewayControlPlane` sees its Konnect ID changed, as well
  as the endpoints. All this data is constantly enforced into the `KonnectExtension` status.
  [#1684](https://github.com/kong/kong-operator/pull/1684)
- Fix the issue that invalid label value causing ingress controller fails to
  store the license from Konnect into `Secret`.
  [#1976](https://github.com/Kong/kong-operator/pull/1976)
- Fixed a missing watch in `GatewayClass` reconciler for related `GatewayConfiguration` resources.
  [#2161](https://github.com/Kong/kong-operator/pull/2161)

## [v1.6.2]

> Release date: 2025-07-11

### Fixes

- Ignore the `ForbiddenError` in `sdk-konnect-go` returned from running CRUD
  operations against Konnect APIs. This prevents endless reconciliation when an
  operation is not allowed (due to e.g. exhausted quota).
  [#1811](https://github.com/Kong/kong-operator/pull/1811)

## [v1.6.1]

> Release date: 2025-05-22

## Changed

- Allowed the `kubectl rollout restart` operation for Deployment resources created via DataPlane CRD.
  [#1660](https://github.com/kong/kong-operator/pull/1660)

## [v1.6.0]

> Release date: 2025-05-07

### Added

- In `KonnectGatewayControlPlane` fields `Status.Endpoints.ControlPlaneEndpoint`
  and `Status.Endpoints.TelemetryEndpoint` are filled with respective values from Konnect.
  [#1415](https://github.com/kong/kong-operator/pull/1415)
- Add `namespacedRef` support for referencing networks in `KonnectCloudGatewayDataPlaneGroupConfiguration`
  [#1423](https://github.com/kong/kong-operator/pull/1423)
- Introduced new CLI flags:
  - `--logging-mode` (or `GATEWAY_OPERATOR_LOGGING_MODE` env var) to set the logging mode (`development` can be set
    for simplified logging).
  - `--validate-images` (or `GATEWAY_OPERATOR_VALIDATE_IMAGES` env var) to enable ControlPlane and DataPlane image
    validation (it's set by default to `true`).
  [#1435](https://github.com/kong/kong-operator/pull/1435)
- Add support for `-enforce-config` for `ControlPlane`'s `ValidatingWebhookConfiguration`.
  This allows to use operator's `ControlPlane` resources in AKS clusters.
  [#1512](https://github.com/kong/kong-operator/pull/1512)
- `KongRoute` can be migrated from serviceless to service bound and vice versa.
  [#1492](https://github.com/kong/kong-operator/pull/1492)
- Add `KonnectCloudGatewayTransitGateway` controller to support managing Konnect
  transit gateways.
  [#1489](https://github.com/kong/kong-operator/pull/1489)
- Added support for setting `PodDisruptionBudget` in `GatewayConfiguration`'s `DataPlane` options.
  [#1526](https://github.com/kong/kong-operator/pull/1526)
- Added `spec.watchNamespace` field to `ControlPlane` and `GatewayConfiguration` CRDs
  to allow watching resources only in the specified namespace.
  When `spec.watchNamespace.type=list` is used, each specified namespace requires
  a `WatchNamespaceGrant` that allows the `ControlPlane` to watch resources in the specified namespace.
  Aforementioned list is extended with `ControlPlane`'s own namespace which doesn't
  require said `WatchNamespaceGrant`.
  [#1388](https://github.com/kong/kong-operator/pull/1388)
  [#1410](https://github.com/kong/kong-operator/pull/1410)
  [#1555](https://github.com/kong/kong-operator/pull/1555)
  For more information on this please see: https://developer.konghq.com/operator/reference/control-plane-watch-namespaces/#controlplane-s-watchnamespaces-field
- Implemented `Mirror` and `Origin` `KonnectGatewayControlPlane`s.
  [#1496](https://github.com/kong/kong-operator/pull/1496)

### Changes

- Deduce `KonnectCloudGatewayDataPlaneGroupConfiguration` region based on the attached
  `KonnectAPIAuthConfiguration` instead of using a hardcoded `eu` value.
  [#1409](https://github.com/kong/kong-operator/pull/1409)
- Support `NodePort` as ingress service type for `DataPlane`
  [#1430](https://github.com/kong/kong-operator/pull/1430)
- Allow setting `NodePort` port number for ingress service for `DataPlane`.
  [#1516](https://github.com/kong/kong-operator/pull/1516)
- Updated `kubernetes-configuration` dependency for adding `scale` subresource for `DataPlane` CRD.
  [#1523](https://github.com/kong/kong-operator/pull/1523)
- Bump `kong/kubernetes-configuration` dependency to v1.4.0
  [#1574](https://github.com/kong/kong-operator/pull/1574)

### Fixes

- Fix setting the defaults for `GatewayConfiguration`'s `ReadinessProbe` when only
  timeouts and/or delays are specified. Now the HTTPGet field is set to `/status/ready`
  as expected with the `Gateway` scenario.
  [#1395](https://github.com/kong/kong-operator/pull/1395)
- Fix ingress service name not being applied when using `GatewayConfiguration`.
  [#1515](https://github.com/kong/kong-operator/pull/1515)
- Fix ingress service port name setting.
  [#1524](https://github.com/kong/kong-operator/pull/1524)

## [v1.5.1]

> Release date: 2025-04-01

### Added

- Add `namespacedRef` support for referencing networks in `KonnectCloudGatewayDataPlaneGroupConfiguration`
  [#1425](https://github.com/kong/kong-operator/pull/1425)
- Set `ControlPlaneRefValid` condition to false when reference to `KonnectGatewayControlPlane` is invalid
  [#1421](https://github.com/kong/kong-operator/pull/1421)

### Changes

- Deduce `KonnectCloudGatewayDataPlaneGroupConfiguration` region based on the attached
  `KonnectAPIAuthConfiguration` instead of using a hardcoded `eu` value.
  [#1417](https://github.com/kong/kong-operator/pull/1417)
- Bump `kong/kubernetes-configuration` dependency to v1.3.

## [v1.5.0]

> Release date: 2025-03-11

### Breaking Changes

- Added check of whether using `Secret` in another namespace in `AIGateway`'s
  `spec.cloudProviderCredentials` is allowed. If the `AIGateway` and the `Secret`
  referenced in `spec.cloudProviderCredentials` are not in the same namespace,
  there MUST be a `ReferenceGrant` in the namespace of the `Secret` that allows
  the `AIGateway`s to reference the `Secret`.
  This may break usage of `AIGateway`s that is already using `Secret` in
  other namespaces as AI cloud provider credentials.
  [#1161](https://github.com/kong/kong-operator/pull/1161)
- Migrate KGO CRDs to the kubernetes-configuration repo.
  With this migration process, we have removed the `api` and `pkg/clientset` from the KGO repo.
  This is a breaking change which requires manual action for projects that use operator's Go APIs.
  In order to migrate please use the import paths from the [kong/kubernetes-configuration][kubernetes-configuration] repo instead.
  For example:
  `github.com/kong/kong-operator/api/v1beta1` becomes
  `github.com/kong/kubernetes-configuration/api/gateway-operator/v1beta1`.
  [#1148](https://github.com/kong/kong-operator/pull/1148)
- Support for the `konnect-extension.gateway-operator.konghq.com` CRD has been interrupted. The new
  API `konnect-extension.konnect.konghq.com` must be used instead. The migration path is described in
  the [Kong documentation](https://developer.konghq.com/operator/konnect/reference/migrate-1.4-1.5/).
  [#1183](https://github.com/kong/kong-operator/pull/1183)
- Migrate KGO CRDs conditions to the kubernetes-configuration repo.
  With this migration process, we have moved all conditions from the KGO repo to [kubernetes-configuration][kubernetes-configuration].
  This is a breaking change which requires manual action for projects that use operator's Go conditions types.
  In order to migrate please use the import paths from the [kong/kubernetes-configuration][kubernetes-configuration] repo instead.
  [#1281](https://github.com/kong/kong-operator/pull/1281)
  [#1305](https://github.com/kong/kong-operator/pull/1305)
  [#1306](https://github.com/kong/kong-operator/pull/1306)
  [#1318](https://github.com/kong/kong-operator/pull/1318)

[kubernetes-configuration]: https://github.com/Kong/kubernetes-configuration

### Added

- Added `Name` field in `ServiceOptions` to allow specifying name of the
  owning service. Currently specifying ingress service of `DataPlane` is
  supported.
  [#966](https://github.com/kong/kong-operator/pull/966)
- Added support for global plugins with `KongPluginBinding`'s `scope` field.
  The default value is `OnlyTargets` which means that the plugin will be
  applied only to the targets specified in the `targets` field. The new
  alternative is `GlobalInControlPlane` that will make the plugin apply
  globally in a control plane.
  [#1052](https://github.com/kong/kong-operator/pull/1052)
- Added `-cluster-ca-key-type` and `-cluster-ca-key-size` CLI flags to allow
  configuring cluster CA private key type and size. Currently allowed values:
  `rsa` and `ecdsa` (default).
  [#1081](https://github.com/kong/kong-operator/pull/1081)
- The `GatewayClass` Accepted Condition is set to `False` with reason `InvalidParameters`
  in case the `.spec.parametersRef` field is not a valid reference to an existing
  `GatewayConfiguration` object.
  [#1021](https://github.com/kong/kong-operator/pull/1021)
- The `SupportedFeatures` field is properly set in the `GatewayClass` status.
  It requires the experimental version of Gateway API (as of v1.2.x) installed in
  your cluster, and the flag `--enable-gateway-api-experimental` set.
  [#1010](https://github.com/kong/kong-operator/pull/1010)
- Added support for `KongConsumer` `credentials` in Konnect entities support.
  Users can now specify credentials for `KongConsumer`s in `Secret`s and reference
  them in `KongConsumer`s' `credentials` field.
  - `basic-auth` [#1120](https://github.com/kong/kong-operator/pull/1120)
  - `key-auth` [#1168](https://github.com/kong/kong-operator/pull/1168)
  - `acl` [#1187](https://github.com/kong/kong-operator/pull/1187)
  - `jwt` [#1208](https://github.com/kong/kong-operator/pull/1208)
  - `hmac` [#1222](https://github.com/kong/kong-operator/pull/1222)
- Added prometheus metrics for Konnect entity operations in the metrics server:
  - `gateway_operator_konnect_entity_operation_count` for number of operations.
  - `gateway_operator_konnect_entity_operation_duration_milliseconds` for duration of operations.
  [#953](https://github.com/kong/kong-operator/pull/953)
- Added support for `KonnectCloudGatewayNetwork` CRD which can manage Konnect
  Cloud Gateway Network entities.
  [#1136](https://github.com/kong/kong-operator/pull/1136)
- Reconcile affected `KonnectExtension`s when the `Secret` used as Dataplane
  certificate is modified. A secret must have the `konghq.com/konnect-dp-cert`
  label to trigger the reconciliation.
  [#1250](https://github.com/kong/kong-operator/pull/1250)
- When the `DataPlane` is configured in Konnect, the `/status/ready` endpoint
  is set as the readiness probe.
  [#1235](https://github.com/kong/kong-operator/pull/1253)
- Added support for `KonnectDataPlaneGroupConfiguration` CRD which can manage Konnect
  Cloud Gateway DataPlane Group configurations entities.
  [#1186](https://github.com/kong/kong-operator/pull/1186)
- Supported `KonnectExtension` to attach to Konnect control planes by setting
  namespace and name of `KonnectGatewayControlPlane` in `spec.konnectControlPlane`.
  [#1254](https://github.com/kong/kong-operator/pull/1254)
- Added support for `KonnectExtension`s on `ControlPlane`s.
  [#1262](https://github.com/kong/kong-operator/pull/1262)
- Added support for `KonnectExtension`'s `status` `controlPlaneRefs` and `dataPlaneRefs`
  fields.
  [#1297](https://github.com/kong/kong-operator/pull/1297)
- Added support for `KonnectExtension`s on `Gateway`s via `GatewayConfiguration`
  extensibility.
  [#1292](https://github.com/kong/kong-operator/pull/1292)
- Added `-enforce-config` flag to enforce the configuration of the `ControlPlane`
  and `DataPlane` `Deployment`s.
  [#1307](https://github.com/kong/kong-operator/pull/1307)
- Added Automatic secret provisioning for `KonnectExtension` certificates.
  [#1304](https://github.com/kong/kong-operator/pull/1304)

### Changed

- `KonnectExtension` does not require `spec.serverHostname` to be set by a user
  anymore - default is set to `konghq.com`.
  [#947](https://github.com/kong/kong-operator/pull/947)
- Support KIC 3.4
  [#972](https://github.com/kong/kong-operator/pull/972)
- Allow more than 1 replica for `ControlPlane`'s `Deployment` to support HA deployments of KIC.
  [#978](https://github.com/kong/kong-operator/pull/978)
- Removed support for the migration of legacy labels so upgrading the operator from 1.3 (or older) to 1.5.0,
  should be done through 1.4.1
  [#976](https://github.com/kong/kong-operator/pull/976)
- Move `ControlPlane` `image` validation to CRD CEL rules.
  [#984](https://github.com/kong/kong-operator/pull/984)
- Remove usage of `kube-rbac-proxy`.
  Its functionality of can be now achieved by using the new flag `--metrics-access-filter`
  (or a corresponding `GATEWAY_OPERATOR_METRICS_ACCESS_FILTER` env).
  The default value for the flag is `off` which doesn't restrict the access to the metrics
  endpoint. The flag can be set to `rbac` which will configure KGO to verify the token
  sent with the request.
  For more information on this migration please consult
  [kubernetes-sigs/kubebuilder#3907][kubebuilder_3907].
  [#956](https://github.com/kong/kong-operator/pull/956)
- Move `DataPlane` ports validation to `ValidationAdmissionPolicy` and `ValidationAdmissionPolicyBinding`.
  [#1007](https://github.com/kong/kong-operator/pull/1007)
- Move `DataPlane` db mode validation to CRD CEL validation expressions.
  With this change only the `KONG_DATABASE` environment variable directly set in
  the `podTemplateSpec` is validated. `EnvFrom` is not evaluated anymore for this validation.
  [#1049](https://github.com/kong/kong-operator/pull/1049)
- Move `DataPlane` promotion in progress validation to CRD CEL validation expressions.
  This is relevant for `DataPlane`s with BlueGreen rollouts enabled only.
  [#1054](https://github.com/kong/kong-operator/pull/1054)
- Move `DataPlane`'s rollout strategy validation of disallowed `AutomaticPromotion`
  to CRD CEL validation expressions.
  This is relevant for `DataPlane`s with BlueGreen rollouts enabled only.
  [#1056](https://github.com/kong/kong-operator/pull/1056)
- Move `DataPlane`'s rollout resource strategy validation of disallowed `DeleteOnPromotionRecreateOnRollout`
  to CRD CEL validation expressions.
  This is relevant for `DataPlane`s with BlueGreen rollouts enabled only.
  [#1065](https://github.com/kong/kong-operator/pull/1065)
- The `GatewayClass` Accepted Condition is set to `False` with reason `InvalidParameters`
  in case the `.spec.parametersRef` field is not a valid reference to an existing
  `GatewayConfiguration` object.
  [#1021](https://github.com/kong/kong-operator/pull/1021)
- Validating webhook is now disabled by default. At this point webhook doesn't
  perform any validations.
  These were all moved either to CRD CEL validation expressions or to the
  `ValidationAdmissionPolicy`.
  Flag remains in place to not cause a breaking change for users that rely on it.
  [#1066](https://github.com/kong/kong-operator/pull/1066)
- Remove `ValidatingAdmissionWebhook` from the operator.
  As of now, all the validations have been moved to CRD CEL validation expressions
  or to the `ValidationAdmissionPolicy`.
  All the flags that were configuring the webhook are now deprecated and do not
  have any effect.
  They will be removed in next major release.
  [#1100](https://github.com/kong/kong-operator/pull/1100)
- Konnect entities that are attached to a Konnect CP through a `ControlPlaneRef`
  do not get an owner relationship set to the `ControlPlane` anymore hence
  they are not deleted when the `ControlPlane` is deleted.
  [#1099](https://github.com/kong/kong-operator/pull/1099)
- Remove the owner relationship between `KongService` and `KongRoute`.
  [#1178](https://github.com/kong/kong-operator/pull/1178)
- Remove the owner relationship between `KongTarget` and `KongUpstream`.
  [#1279](https://github.com/kong/kong-operator/pull/1279)
- Remove the owner relationship between `KongCertificate` and `KongSNI`.
  [#1285](https://github.com/kong/kong-operator/pull/1285)
- Remove the owner relationship between `KongKey`s and `KongKeysSet`s and `KonnectGatewayControlPlane`s.
  [#1291](https://github.com/kong/kong-operator/pull/1291)
- Check whether an error from calling Konnect API is a validation error by
  HTTP status code in Konnect entity controller. If the HTTP status code is
  `400`, we consider the error as a validation error and do not try to requeue
  the Konnect entity.
  [#1226](https://github.com/kong/kong-operator/pull/1226)
- Credential resources used as Konnect entities that are attached to a `KongConsumer`
  resource do not get an owner relationship set to the `KongConsumer` anymore hence
  they are not deleted when the `KongConsumer` is deleted.
  [#1259](https://github.com/kong/kong-operator/pull/1259)

[kubebuilder_3907]: https://github.com/kubernetes-sigs/kubebuilder/discussions/3907

### Fixes

- Fix `DataPlane`s with `KonnectExtension` and `BlueGreen` settings. Both the Live
  and preview deployments are now customized with Konnect-related settings.
  [#910](https://github.com/kong/kong-operator/pull/910)
- Remove `RunAsUser` specification in jobs to create webhook certificates
  because Openshift does not specifying `RunAsUser` by default.
  [#964](https://github.com/kong/kong-operator/pull/964)
- Fix watch predicates for types shared between KGO and KIC.
  [#948](https://github.com/kong/kong-operator/pull/948)
- Fix unexpected error logs caused by passing an odd number of arguments to the logger
  in the `KongConsumer` reconciler.
  [#983](https://github.com/kong/kong-operator/pull/983)
- Fix checking status when using a `KonnectGatewayControlPlane` with KIC CP type
  as a `ControlPlaneRef`.
  [#1115](https://github.com/kong/kong-operator/pull/1115)
- Fix setting `DataPlane`'s readiness probe using `GatewayConfiguration`.
  [#1118](https://github.com/kong/kong-operator/pull/1118)
- Fix handling Konnect API conflicts.
  [#1176](https://github.com/kong/kong-operator/pull/1176)

## [v1.4.2]

> Release date: 2025-01-23

### Fixes

- Bump `kong/kubernetes-configuration` dependency to v1.0.8 that fixes the issue with `spec.headers`
  in `KongRoute` CRD by aligning to the expected schema (instead of `map[string]string`, it should be
  `map[string][]string`).
  Please make sure you update the KGO channel CRDs accordingly in your cluster:
  `kustomize build github.com/Kong/kubernetes-configuration/config/crd/gateway-operator\?ref=v1.0.8 | kubectl apply -f -`
  [#1072](https://github.com/kong/kong-operator/pull/1072)

## [v1.4.1]

> Release date: 2024-11-28

### Fixes

- Fix setting the `ServiceAccountName` for `DataPlane`'s `Deployment`.
  [#897](https://github.com/kong/kong-operator/pull/897)
- Fixed setting `ExternalTrafficPolicy` on `DataPlane`'s ingress `Service` when
  the requested value is empty.
  [#898](https://github.com/kong/kong-operator/pull/898)
- Set 0 members on `KonnectGatewayControlPlane` which type is set to group.
  [#896](https://github.com/kong/kong-operator/pull/896)
- Fixed a `panic` in `KonnectAPIAuthConfigurationReconciler` occurring when nil
  response was returned by Konnect API when fetching the organization information.
  [#901](https://github.com/kong/kong-operator/pull/901)
- Bump sdk-konnect-go version to 0.1.10 to fix handling global API endpoints.
  [#894](https://github.com/kong/kong-operator/pull/894)

## [v1.4.0]

> Release date: 2024-10-31

### Added

- Proper `User-Agent` header is now set on outgoing HTTP requests.
  [#387](https://github.com/kong/kong-operator/pull/387)
- Introduce `KongPluginInstallation` CRD to allow installing custom Kong
  plugins distributed as container images.
  [#400](https://github.com/kong/kong-operator/pull/400), [#424](https://github.com/kong/kong-operator/pull/424), [#474](https://github.com/kong/kong-operator/pull/474), [#560](https://github.com/kong/kong-operator/pull/560), [#615](https://github.com/kong/kong-operator/pull/615), [#476](https://github.com/kong/kong-operator/pull/476)
- Extended `DataPlane` API with a possibility to specify `PodDisruptionBudget` to be
  created for the `DataPlane` deployments via `spec.resources.podDisruptionBudget`.
  [#464](https://github.com/kong/kong-operator/pull/464)
- Add `KonnectAPIAuthConfiguration` reconciler.
  [#456](https://github.com/kong/kong-operator/pull/456)
- Add support for Konnect tokens in `Secrets` in `KonnectAPIAuthConfiguration`
  reconciler.
  [#459](https://github.com/kong/kong-operator/pull/459)
- Add `KonnectControlPlane` reconciler.
  [#462](https://github.com/kong/kong-operator/pull/462)
- Add `KongService` reconciler for Konnect control planes.
  [#470](https://github.com/kong/kong-operator/pull/470)
- Add `KongUpstream` reconciler for Konnect control planes.
  [#593](https://github.com/kong/kong-operator/pull/593)
- Add `KongConsumer` reconciler for Konnect control planes.
  [#493](https://github.com/kong/kong-operator/pull/493)
- Add `KongRoute` reconciler for Konnect control planes.
  [#506](https://github.com/kong/kong-operator/pull/506)
- Add `KongConsumerGroup` reconciler for Konnect control planes.
  [#510](https://github.com/kong/kong-operator/pull/510)
- Add `KongCACertificate` reconciler for Konnect CA certificates.
  [#626](https://github.com/kong/kong-operator/pull/626)
- Add `KongCertificate` reconciler for Konnect Certificates.
  [#643](https://github.com/kong/kong-operator/pull/643)
- Added command line flags to configure the certificate generator job's images.
  [#516](https://github.com/kong/kong-operator/pull/516)
- Add `KongPluginBinding` reconciler for Konnect Plugins.
  [#513](https://github.com/kong/kong-operator/pull/513), [#535](https://github.com/kong/kong-operator/pull/535)
- Add `KongTarget` reconciler for Konnect Targets.
  [#627](https://github.com/kong/kong-operator/pull/627)
- Add `KongVault` reconciler for Konnect Vaults.
  [#597](https://github.com/kong/kong-operator/pull/597)
- Add `KongKey` reconciler for Konnect Keys.
  [#646](https://github.com/kong/kong-operator/pull/646)
- Add `KongKeySet` reconciler for Konnect KeySets.
  [#657](https://github.com/kong/kong-operator/pull/657)
- Add `KongDataPlaneClientCertificate` reconciler for Konnect DataPlaneClientCertificates.
  [#694](https://github.com/kong/kong-operator/pull/694)
- The `KonnectExtension` CRD has been introduced. Such a CRD can be attached
  to a `DataPlane` via the extensions field to have a konnect-flavored `DataPlane`.
  [#453](https://github.com/kong/kong-operator/pull/453),
  [#578](https://github.com/kong/kong-operator/pull/578),
  [#736](https://github.com/kong/kong-operator/pull/736)
- Entities created in Konnect are now labeled (or tagged for those that does not
  support labels) with origin Kubernetes object's metadata: `k8s-name`, `k8s-namespace`,
  `k8s-uid`, `k8s-generation`, `k8s-kind`, `k8s-group`, `k8s-version`.
  [#565](https://github.com/kong/kong-operator/pull/565)
- Add `KongService`, `KongRoute`, `KongConsumer`, and `KongConsumerGroup` watchers
  in the `KongPluginBinding` reconciler.
  [#571](https://github.com/kong/kong-operator/pull/571)
- Annotating the following resource with the `konghq.com/plugins` annotation results in
  the creation of a managed `KongPluginBinding` resource:
  - `KongService` [#550](https://github.com/kong/kong-operator/pull/550)
  - `KongRoute` [#644](https://github.com/kong/kong-operator/pull/644)
  - `KongConsumer` [#676](https://github.com/kong/kong-operator/pull/676)
  - `KongConsumerGroup` [#684](https://github.com/kong/kong-operator/pull/684)
  These `KongPluginBinding`s are taken by the `KongPluginBinding` reconciler
  to create the corresponding plugin objects in Konnect.
- `KongConsumer` associated with `ConsumerGroups` is now reconciled in Konnect by removing/adding
  the consumer from/to the consumer groups.
  [#592](https://github.com/kong/kong-operator/pull/592)
- Add support for `KongConsumer` credentials:
  - basic-auth [#625](https://github.com/kong/kong-operator/pull/625)
  - API key [#635](https://github.com/kong/kong-operator/pull/635)
  - ACL [#661](https://github.com/kong/kong-operator/pull/661)
  - JWT [#678](https://github.com/kong/kong-operator/pull/678)
  - HMAC Auth [#687](https://github.com/kong/kong-operator/pull/687)
- Add support for `KongRoute`s bound directly to `KonnectGatewayControlPlane`s (serviceless routes).
  [#669](https://github.com/kong/kong-operator/pull/669)
- Allow setting `KonnectGatewayControlPlane`s group membership
  [#697](https://github.com/kong/kong-operator/pull/697)
- Apply Konnect-related customizations to `DataPlane`s that properly reference `KonnectExtension`
  resources.
  [#714](https://github.com/kong/kong-operator/pull/714)
- The KonnectExtension functionality is enabled only when the `--enable-controller-konnect`
  flag or the `GATEWAY_OPERATOR_ENABLE_CONTROLLER_KONNECT` env var is set.
  [#738](https://github.com/kong/kong-operator/pull/738)

### Fixes

- Fixed `ControlPlane` cluster wide resources not migrating to new ownership labels
  (introduced in 1.3.0) when upgrading the operator from 1.2 (or older) to 1.3.0.
  [#369](https://github.com/kong/kong-operator/pull/369)
- Requeue instead of reporting an error when a finalizer removal yields a conflict.
  [#454](https://github.com/kong/kong-operator/pull/454)
- Requeue instead of reporting an error when a GatewayClass status update yields a conflict.
  [#612](https://github.com/kong/kong-operator/pull/612)
- Guard object counters with checks whether CRDs for them exist
  [#710](https://github.com/kong/kong-operator/pull/710)
- Do not reconcile Gateways nor assign any finalizers when the referred GatewayClass is not supported.
  [#711](https://github.com/kong/kong-operator/pull/711)
- Fixed setting `ExternalTrafficPolicy` on `DataPlane`'s ingress `Service` during update and patch operations.
  [#750](https://github.com/kong/kong-operator/pull/750)
- Fixed setting `ExternalTrafficPolicy` on `DataPlane`'s ingress `Service`.
  Remove the default value (`Cluster`). Prevent setting this field for `ClusterIP` `Service`s.
  [#812](https://github.com/kong/kong-operator/pull/812)

### Changes

- Default version of `ControlPlane` is bumped to 3.3.1
  [#580](https://github.com/kong/kong-operator/pull/580)
- Default version of `DataPlane` is bumped to 3.8.0
  [#572](https://github.com/kong/kong-operator/pull/572)
- Gateway API has been bumped to v1.2.0
  [#674](https://github.com/kong/kong-operator/pull/674)

## [v1.3.0]

> Release date: 2024-06-24

### Added

- Add `ExternalTrafficPolicy` to `DataPlane`'s `ServiceOptions`
  [#241](https://github.com/kong/kong-operator/pull/241)

### Breaking Changes

- Changes project layout to match `kubebuilder` `v4`. Some import paths (due to dir renames) have changed
  `apis` -> `api` and `controllers` -> `controller`.
  [#84](https://github.com/kong/kong-operator/pull/84)

### Changes

- `Gateway` do not have their `Ready` status condition set anymore.
  This aligns with Gateway API and its conformance test suite.
  [#246](https://github.com/kong/kong-operator/pull/246)
- `Gateway`s' listeners now have their `attachedRoutes` count filled in in status.
  [#251](https://github.com/kong/kong-operator/pull/251)
- Detect when `ControlPlane` has its admission webhook disabled via
  `CONTROLLER_ADMISSION_WEBHOOK_LISTEN` environment variable and ensure that
  relevant webhook resources are not created/deleted.
  [#326](https://github.com/kong/kong-operator/pull/326)
- The `OwnerReferences` on cluster-wide resources to indicate their owner are now
  replaced by a proper set of labels to identify `kind`, `namespace`, and
  `name` of the owning object.
  [#259](https://github.com/kong/kong-operator/pull/259)
- Default version of `ControlPlane` is bumped to 3.2.0
  [#327](https://github.com/kong/kong-operator/pull/327)

### Fixes

- Fix enforcing up to date `ControlPlane`'s `ValidatingWebhookConfiguration`
  [#225](https://github.com/kong/kong-operator/pull/225)

## [v1.2.3]

### Fixes

> Release date: 2024-04-23

- Fixes an issue where managed `Gateway`s controller wasn't able to reduce
  the created `DataPlane` objects when too many have been created.
  [#43](https://github.com/kong/kong-operator/pull/43)
- `Gateway` controller will no longer set `DataPlane` deployment's replicas
  to default value when `DataPlaneOptions` in `GatewayConfiguration` define
  scaling strategy. This effectively allows users to use `DataPlane` horizontal
  autoscaling with `GatewayConfiguration` as the generated `DataPlane` deployment
  will no longer be rejected.
  [#79](https://github.com/kong/kong-operator/pull/79)
- Make creating a `DataPlane` index conditional based on enabling the `ControlPlane`
  controller. This allows running KGO without `ControlPlane` CRD with its controller
  disabled.
  [#103](https://github.com/kong/kong-operator/pull/103)

## [v1.2.2]

> Release date: 2024-04-23

### **NOTE: Retracted**

[v1.2.2][rel_122] was retracted due to a misplaced git tag.
Due to [golang proxy caching modules indefinitely][goproxy] we needed to retract this version.
[v1.2.3][rel_123] contains all the changes that v1.2.2 intended to contain.

[goproxy]: https://sum.golang.org/#faq-retract-version
[rel_122]: https://github.com/kong/kong-operator/releases/tag/v1.2.2
[rel_123]: https://github.com/kong/kong-operator/releases/tag/v1.2.3

## [v1.2.1]

> Release date: 2024-03-19

### Fixes

- Fixed an issue where operator wasn't able to update `ControlPlane` `ClusterRole` or `ClusterRoleBinding`
  when they got out of date.
  [#11](https://github.com/kong/kong-operator/pull/11)

### Changes

- KGO now uses `GATEWAY_OPERATOR_` prefix for all flags, including the `zap` related logging flags.
  This means that the following can now be set:
  - `-zap-devel` (env: `GATEWAY_OPERATOR_ZAP_DEVEL`)
  - `-zap-encoder` (env: `GATEWAY_OPERATOR_ZAP_ENCODER`)
  - `-zap-log-level` (env: `GATEWAY_OPERATOR_ZAP_LOG_LEVEL`)
  - `-zap-stacktrace-level` (env: `GATEWAY_OPERATOR_ZAP_STACKTRACE_LEVEL`)
  - `-zap-time-encoding` (env: `GATEWAY_OPERATOR_ZAP_TIME_ENCODING`)

  For more details about those please consult [`zap.Options` pkg.go.dev][zap_bindflags]

[zap_bindflags]: https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.17.2/pkg/log/zap#Options.BindFlags

## [v1.2.0]

> Release date: 2024-03-15

## Highlights

- 🎓 The Managed `Gateway`s feature is now GA.
- 🎓 `ControlPlane` and `GatewayConfig` APIs have been promoted to `v1beta1`.
- ✨ `DataPlane`s managed by `Gateway`s can be now scaled horizontally through the
  `GatewayConfiguration` API.
- ✨ `Gateway` listeners are dynamically mapped to the `DataPlane` proxy service ports.
- 🧠 The new feature `AIGateway` has been released in `alpha` stage.

## Added

- Added support for specifying command line flags through environment
  variables having the `GATEWAY_OPERATOR_` prefix. For example, you can specify the
  value of flag `--controller-name` through the environment variable `GATEWAY_OPERATOR_CONTROLLER_NAME`.
  [kong/kong-operator-archive#1616](https://github.com/kong/kong-operator-archive/pull/1616)
- Add horizontal autoscaling for `DataPlane`s using its `scaling.horizontal` spec
  field.
  [kong/kong-operator-archive#1281](https://github.com/kong/kong-operator-archive/pull/1281)
- `ControlPlane`s now use Gateway Discovery by default, with Service DNS Strategy.
  Additionally, the `DataPlane` readiness probe has been changed to `/status/ready`
  when the `DataPlane` is managed by a `Gateway`.
  [kong/kong-operator-archive#1261](https://github.com/kong/kong-operator-archive/pull/1261)
- `Gateway`s and `Listener`s `Accepted` and `Conflicted` conditions are now set
  and enforced based on the Gateway API specifications.
  [kong/kong-operator-archive#1398](https://github.com/kong/kong-operator-archive/pull/1398)
- `ControlPlane` `ClusterRole`s and `ClusterRoleBinding`s are enforced and kept
  up to date by the `ControlPlane` controller.
  [kong/kong-operator-archive#1259](https://github.com/kong/kong-operator-archive/pull/1259)
- The `Gateway` listeners are now dynamically mapped to `DataPlane` ingress service
  ports. This means that the change of a `Gateway` spec leads to a `DataPlane` reconfiguration,
  along with an ingress service update.
  [kong/kong-operator-archive#1363](https://github.com/kong/kong-operator-archive/pull/1363)
- `--enable-controller-gateway` and `--enable-controller-controlplane` command
  line flags are set to `true` by default to enable controllers for `Gateway`s
  and `ControlPlane`s.
  [kong/kong-operator-archive#1519](https://github.com/kong/kong-operator-archive/pull/1519)
- When the `Gateway` controller provisions a `ControlPlane`, it sets the `CONTROLLER_GATEWAY_TO_RECONCILE`
  env variable to let the `ControlPlane` reconcile
  that specific `Gateway` only.
  [kong/kong-operator-archive#1529](https://github.com/kong/kong-operator-archive/pull/1529)
- `ControlPlane` is now deployed with a validating webhook server turned on. This
  involves creating `ValidatingWebhookConfiguration`, a `Service` that exposes the
  webhook and a `Secret` that holds a TLS certificate. The `Secret` is mounted in
  the `ControlPlane`'s `Pod` for the webhook server to use it.
  [kong/kong-operator-archive#1539](https://github.com/kong/kong-operator-archive/pull/1539)
  [kong/kong-operator-archive#1545](https://github.com/kong/kong-operator-archive/pull/1545)
- Added `konnectCertificate` field to the DataPlane resource.
  [kong/kong-operator-archive#1517](https://github.com/kong/kong-operator-archive/pull/1517)
- Added `v1alpha1.AIGateway` as an experimental API. This can be enabled by
  manually deploying the `AIGateway` CRD and enabling the feature on the
  controller manager with the `--enable-controller-aigateway` flag.
  [kong/kong-operator-archive#1399](https://github.com/kong/kong-operator-archive/pull/1399)
  [kong/kong-operator-archive#1542](https://github.com/kong/kong-operator-archive/pull/1399)
- Added validation on checking if ports in `KONG_PORT_MAPS` and `KONG_PROXY_LISTEN`
  environment variables of deployment options in `DataPlane` match the `ports`
  in the ingress service options of the `DataPlane`.
  [kong/kong-operator-archive#1521](https://github.com/kong/kong-operator-archive/pull/1521)

### Changes

- The `GatewayConfiguration` API has been promoted from `v1alpha1` to `v1beta1`.
  [kong/kong-operator-archive#1514](https://github.com/kong/kong-operator-archive/pull/1514)
- The `ControlPlane` API has been promoted from `v1alpha1` to `v1beta1`.
  [kong/kong-operator-archive#1523](https://github.com/kong/kong-operator-archive/pull/1523)
- The CRD's shortname of `ControlPlane` has been changed to `kocp`.
  The CRD's shortname of `DataPlane` has been changed to `kodp`.
  The CRD's shortname of `GatewayConfiguration` has been changed to `kogc`.
  [kong/kong-operator-archive#1532](https://github.com/kong/kong-operator-archive/pull/1532)
- `ControlPlane` (Kong Ingress Controller) default and minimum version has been
  bumped to 3.1.2.
  [kong/kong-operator-archive#1586](https://github.com/kong/kong-operator-archive/pull/1586)
- `DataPlane` (Kong Gateway) default version has been bumped to `v3.6.0`.
  [kong/kong-operator-archive#1577](https://github.com/kong/kong-operator-archive/pull/1577)

### Fixes

- Fixed a problem where the operator would not set the defaults to `PodTemplateSpec`
  patch and because of that it would detect a change and try to reconcile the owned
  resource where in fact the change was not there.
  One of the symptoms of this bug could have been a `StartupProbe` set in `PodSpec`
  preventing the `DataPlane` from getting correct status information.
  [kong/kong-operator-archive#1224](https://github.com/kong/kong-operator-archive/pull/1224)
- If the Gateway controller is enabled, `DataPlane` and `ControlPlane` controllers
  get enabled as well.
  [kong/kong-operator-archive#1242](https://github.com/kong/kong-operator-archive/pull/1242)
- Fix applying the `PodTemplateSpec` patch so that it's not applied when the
  calculated patch (resulting from the generated manifest and current in-cluster
  state) is empty.
  One of the symptoms of this bug was that when users tried to apply a `ReadinessProbe`
  which specified a port name instead of a number (which is what's generated by
  the operator) it would never reconcile and the status conditions would never get
  up to date `ObservedGeneration`.
  [kong/kong-operator-archive#1238](https://github.com/kong/kong-operator-archive/pull/1238)
- Fix manager RBAC permissions which prevented the operator from being able to
  create `ControlPlane`'s `ClusterRole`s, list pods or list `EndpointSlices`.
  [kong/kong-operator-archive#1255](https://github.com/kong/kong-operator-archive/pull/1255)
- `DataPlane`s with BlueGreen rollout strategy enabled will now have its Ready status
  condition updated to reflect "live" `Deployment` and `Service`s status.
  [kong/kong-operator-archive#1308](https://github.com/kong/kong-operator-archive/pull/1308)
- The `ControlPlane` `election-id` has been changed so that every `ControlPlane`
  has its own `election-id`, based on the `ControlPlane` name. This prevents `pod`s
  belonging to different `ControlPlane`s from competing for the same lease.
  [kong/kong-operator-archive#1349](https://github.com/kong/kong-operator-archive/pull/1349)
- Fill in the defaults for `env` and `volumes` when comparing the in-cluster spec
  with the generated spec.
  [kong/kong-operator-archive#1446](https://github.com/kong/kong-operator-archive/pull/1446)
- Do not flap `DataPlane`'s `Ready` status condition when e.g. ingress `Service`
  can't get an address assigned and `spec.network.services.ingress.`annotations`
  is non-empty.
  [kong/kong-operator-archive#1447](https://github.com/kong/kong-operator-archive/pull/1447)
- Update or recreate a `ClusterRoleBinding` for control planes if the existing
  one does not contain the `ServiceAccount` used by `ControlPlane`, or
  `ClusterRole` is changed.
  [kong/kong-operator-archive#1501](https://github.com/kong/kong-operator-archive/pull/1501)
- Retry reconciling `Gateway`s when provisioning owned `DataPlane` fails.
  [kong/kong-operator-archive#1553](https://github.com/kong/kong-operator-archive/pull/1553)

## [v1.1.0]

> Release date: 2023-11-20

### Added

- Add support for `ControlPlane` `v3.0` by updating the generated `ClusterRole`.
  [kong/kong-operator-archive#1189](https://github.com/kong/kong-operator-archive/pull/1189)

### Changes

- Bump `ControlPlane` default version to `v3.0`.
  [kong/kong-operator-archive#1189](https://github.com/kong/kong-operator-archive/pull/1189)
- Bump Gateway API to v1.0.
  [kong/kong-operator-archive#1189](https://github.com/kong/kong-operator-archive/pull/1189)

### Fixes

- Operator `Role` generation is fixed. As a result it contains now less rules
  hence the operator needs less permissions to run.
  [kong/kong-operator-archive#1191](https://github.com/kong/kong-operator-archive/pull/1191)

## [v1.0.3]

> Release date: 2023-11-06

### Fixes

- Fix an issue where operator is upgraded from an older version and it orphans
  old `DataPlane` resources.
  [kong/kong-operator-archive#1155](https://github.com/kong/kong-operator-archive/pull/1155)
  [kong/kong-operator-archive#1161](https://github.com/kong/kong-operator-archive/pull/1161)

### Added

- Setting `spec.deployment.podTemplateSpec.spec.volumes` and
  `spec.deployment.podTemplateSpec.spec.containers[*].volumeMounts` on `ControlPlane`s
  is now allowed.
  [kong/kong-operator-archive#1175](https://github.com/kong/kong-operator-archive/pull/1175)

## [v1.0.2]

> Release date: 2023-10-18

### Fixes

- Bump dependencies

## [v1.0.1]

> Release date: 2023-10-02

### Fixes

- Fix flapping of `Gateway` managed `ControlPlane` `spec` field when applied without
  `controlPlaneOptions` set.
  [kong/kong-operator-archive#1127](https://github.com/kong/kong-operator-archive/pull/1127)

### Changes

- Bump `ControlPlane` default version to `v2.12`.
  [kong/kong-operator-archive#1118](https://github.com/kong/kong-operator-archive/pull/1118)
- Bump `WebhookCertificateConfigBaseImage` to `v1.3.0`.
  [kong/kong-operator-archive#1130](https://github.com/kong/kong-operator-archive/pull/1130)

## [v1.0.0]

> Release date: 2023-09-26

### Changes

- Operator managed subresources are now labelled with `gateway-operator.konghq.com/managed-by`
  additionally to the old `konghq.com/gateway-operator` label.
  The value associated with this label stays the same and it still indicates the
  type of a resource that owns the subresrouce.
  The old label should not be used as it will be deleted in the future.
  [kong/kong-operator-archive#1098](https://github.com/kong/kong-operator-archive/pull/1098)
- Enable `DataPlane` Blue Green rollouts controller by default.
  [kong/kong-operator-archive#1106](https://github.com/kong/kong-operator-archive/pull/1106)

### Fixes

- Fixes handling `Volume`s and `VolumeMount`s when customizing through `DataPlane`'s
  `spec.deployment.podTemplateSpec.spec.containers[*].volumeMounts` and/or
  `spec.deployment.podTemplateSpec.spec.volumes`.
  Sample manifests are updated accordingly.
  [kong/kong-operator-archive#1095](https://github.com/kong/kong-operator-archive/pull/1095)

## [v0.7.0]

> Release date: 2023-09-13

### Added

- Added `gateway-operator.konghq.com/service-selector-override` as the dataplane
  annotation to override the default `Selector` of both the admin and proxy services.
  [kong/kong-operator-archive#921](https://github.com/kong/kong-operator-archive/pull/921)
- Added deploying of preview Admin API service when Blue Green rollout strategy
  is enabled for `DataPlane`s.
  `DataPlane`'s `status.rollout.service` is updated accordingly.
  [kong/kong-operator-archive#931](https://github.com/kong/kong-operator-archive/pull/931)
- Added `gateway-operator.konghq.com/promote-when-ready` `DataPlane` annotation to allow
  users to signal the operator should proceed with promoting the new resources when
  `BreakBeforePromotion` promotion strategy is used.
  [kong/kong-operator-archive#938](https://github.com/kong/kong-operator-archive/pull/938)
- Added deploying of preview Deployment when Blue Green rollout strategy
  is enabled for `DataPlane`s.
  [kong/kong-operator-archive#930](https://github.com/kong/kong-operator-archive/pull/930)
- Added appropriate label selectors to `DataPlane`s with enabled Blue Green rollout
  strategy. Now Admin Service and `DataPlane` Deployments correctly select their
  Pods.
  Added `DataPlane`'s `status.selector` and `status.rollout.deployment.selector` fields.
  [kong/kong-operator-archive#951](https://github.com/kong/kong-operator-archive/pull/951)
- Added setting rollout status with `RolledOut` condition
  [kong/kong-operator-archive#960](https://github.com/kong/kong-operator-archive/pull/960)
- Added deploying of preview ingress service for Blue Green rollout strategy.
  [kong/kong-operator-archive#956](https://github.com/kong/kong-operator-archive/pull/956)
- Implemented an actual promotion of a preview deployment to live state when BlueGreen
  rollout strategy is used.
  [kong/kong-operator-archive#966](https://github.com/kong/kong-operator-archive/pull/966)
- Added `PromotionFailed` condition which is set on `DataPlane`s with Blue Green
  rollout strategy when promotion related activities (like updating `DataPlane`
  service selector) fail.
  [kong/kong-operator-archive#1005](https://github.com/kong/kong-operator-archive/pull/1005)
- Added `spec.deployment.rollout.strategy.blueGreen.resources.plan.deployment`
  which controls how operator manages `DataPlane` `Deployment`'s during and after
  a rollout. This can currently take 1 value:
  - `ScaleDownOnPromotionScaleUpOnRollout` which will scale down the `DataPlane`
  preview deployment to 0 replicas before a rollout is triggered via a spec change.
  [kong/kong-operator-archive#1000](https://github.com/kong/kong-operator-archive/pull/1000)
- Added admission webhook validation on of `DataPlane` spec updates when the
  Blue Green promotion is in progress.
  [kong/kong-operator-archive#1051](https://github.com/kong/kong-operator-archive/pull/1051)
- Added `gateway-operator.konghq.com/wait-for-owner` finalizer to all dependent
  resources owned by `DataPlane` to prevent them from being mistakenly deleted.
  [kong/kong-operator-archive#1052](https://github.com/kong/kong-operator-archive/pull/1052)

### Fixes

- Fixes setting `status.ready` and `status.conditions` on the `DataPlane` when
  it's waiting for an address to be assigned to its LoadBalancer Ingress Service.
  [kong/kong-operator-archive#942](https://github.com/kong/kong-operator-archive/pull/942)
- Correctly set the `observedGeneration` on `DataPlane` and `ControlPlane` status
  conditions.
  [kong/kong-operator-archive#944](https://github.com/kong/kong-operator-archive/pull/944)
- Added annotation `gateway-operator.konghq.com/last-applied-annotations` to
  resources (e.g, Ingress `Services`s) owned by `DataPlane`s to store last
   applied annotations to the owned resource. If an annotation is present in the
  `gateway-operator.konghq.com/last-applied-annotations` annotation of an
  ingress `Service` but not present in the current specification of ingress
  `Service` annotations of the owning `DataPlane`, the annotation will be removed
  in the ingress `Service`.
  [kong/kong-operator-archive#936](https://github.com/kong/kong-operator-archive/pull/936)
- Correctly set the `Ready` condition in `DataPlane` status field during Blue
  Green promotion. The `DataPlane` is considered ready whenever it has its
  Deployment's `AvailableReplicas` equal to desired number of replicas (as per
  `spec.replicas`) and its Service has an IP assigned if it's of type `LoadBalancer`.
  [kong/kong-operator-archive#986](https://github.com/kong/kong-operator-archive/pull/986)
- Properly handles missing CRD during controller startup. Now whenever a CRD
  is missing during startup a clean log entry will be printed to inform a user
  why the controller was disabled.
  Additionally a check for `discovery.ErrGroupDiscoveryFailed` was added during
  CRD lookup.
  [kong/kong-operator-archive#1059](https://github.com/kong/kong-operator-archive/pull/1059)

### Changes

- Default the leader election namespace to controller namespace (`POD_NAMESPACE` env)
  instead of hardcoded "kong-system"
  [kong/kong-operator-archive#927](https://github.com/kong/kong-operator-archive/pull/927)
- Renamed `DataPlane` proxy service name and label to ingress
  [kong/kong-operator-archive#971](https://github.com/kong/kong-operator-archive/pull/971)
- Removed `DataPlane` `status.ready` as it couldn't be used reliably to represent
  `DataPlane`'s status. Users should now use `status.conditions`'s `Ready` condition
  and compare its `observedGeneration` with `DataPlane` `metadata.generation`
  to get an accurate representation of `DataPlane`'s readiness.
  [kong/kong-operator-archive#989](https://github.com/kong/kong-operator-archive/pull/989)
- Disable `ControlPlane` and `Gateway` controllers by default.
  Users who want to enable those can use the command line flags:
  - `-enable-controller-controlplane` and
  - `-enable-controller-gateway`
  At this time, the Gateway API and `ControlPlane` resources that these
  flags are considered a feature preview, and are not supported. Use these
  only in non-production scenarios until these features are graduated to GA.
  [kong/kong-operator-archive#1026](https://github.com/kong/kong-operator-archive/pull/1026)
- Bump `ControlPlane` default version to `v2.11.1` and remove support for older versions.
  To satisfy this change, use `Programmed` condition instead of `Ready` in Gateway
  Listeners status conditions to make `ControlPlane` be able to attach routes
  to those listeners.
  This stems from the fact that KIC `v2.11` bumped support for Gateway API to `v0.7.1`.
  [kong/kong-operator-archive#1041](https://github.com/kong/kong-operator-archive/pull/1041)
- Bump Gateway API to v0.7.1.
  [kong/kong-operator-archive#1047](https://github.com/kong/kong-operator-archive/pull/1047)
- Operator doesn't change the `DataPlane` resource anymore by filling it with
  Kong Gateway environment variables. Instead this is now happening on the fly
  so the `DataPlane` resources applied by users stay as submitted.
  [kong/kong-operator-archive#1034](https://github.com/kong/kong-operator-archive/pull/1034)
- Don't use `Provisioned` status condition type on `DataPlane`s.
  From now on `DataPlane`s are only expressing their status through `Ready` status
  condition.
  [kong/kong-operator-archive#1043](https://github.com/kong/kong-operator-archive/pull/1043)
- Bump default `DataPlane` image to 3.4
  [kong/kong-operator-archive#1067](https://github.com/kong/kong-operator-archive/pull/1067)
- When rollout strategy is removed from a `DataPlane` spec, preview subresources
  are removed.
  [kong/kong-operator-archive#1066](https://github.com/kong/kong-operator-archive/pull/1066)

## [v0.6.0]

> Release date: 2023-07-20

### Added

- Added `Ready`, `ReadyReplicas` and `Replicas` fields to `DataPlane`'s Status
  [kong/kong-operator-archive#854](https://github.com/kong/kong-operator-archive/pull/854)
- Added `Rollout` field to `DataPlane` CRD. This allows specification of rollout
  strategy and behavior (e.g. to enable blue/green rollouts for upgrades).
  [kong/kong-operator-archive#879](https://github.com/kong/kong-operator-archive/pull/879)
- Added `Rollout` status fields to `DataPlane` CRD.
  [kong/kong-operator-archive#896](https://github.com/kong/kong-operator-archive/pull/896)

### Changes

> **WARN**: Breaking changes included

- Renamed `Services` options in `DataPlaneOptions` to `Network` options, which
  now includes `IngressService` as one of the sub-attributes.
  This is a **breaking change** which requires some renaming and reworking of
  struct attribute access.
  [kong/kong-operator-archive#849](https://github.com/kong/kong-operator-archive/pull/849)
- Bump Gateway API to v0.6.2 and enable Gateway API conformance testing.
  [kong/kong-operator-archive#853](https://github.com/kong/kong-operator-archive/pull/853)
- Add `PodTemplateSpec` to `DeploymentOptions` to allow applying strategic merge
  patcher on top of `Pod`s generated by the operator.
  This is a **breaking change** which requires manual porting from `Pods` field
  to `PodTemplateSpec`.
  More info on strategic merge patch can be found in official Kubernetes docs at
  [sig-api-machinery/strategic-merge-patch.md][strategic-merge-patch].
  [kong/kong-operator-archive#862](https://github.com/kong/kong-operator-archive/pull/862)
- Added `v1beta1` version of the `DataPlane` API, which replaces the `v1alpha1`
  version. The `v1alpha1` version of the API has been removed entirely in favor
  of the new version to reduce maintenance costs.
  [kong/kong-operator-archive#905](https://github.com/kong/kong-operator-archive/pull/905)

[strategic-merge-patch]: https://github.com/kubernetes/community/blob/master/contributors/devel/sig-api-machinery/strategic-merge-patch.md

### Fixes

- Fixes setting `Affinity` when generating `Deployment`s for `DataPlane`s
  `ControlPlane`s which caused 2 `ReplicaSet`s to be created where the first
  one should already have the `Affinity` set making the update unnecessary.
  [kong/kong-operator-archive#894](https://github.com/kong/kong-operator-archive/pull/894)

## [v0.5.0]

> Release date: 2023-06-20

### Added

- Added `AddressSourceType` to `DataPlane` status `Address`
  [kong/kong-operator-archive#798](https://github.com/kong/kong-operator-archive/pull/798)
- Add pod Affinity field to `PodOptions` and support for both `DataPlane` and `ControlPlane`
- Add Kong Gateway enterprise image - `kong/kong-gateway` - to the set of supported
  `DataPlane` images.
  [kong/kong-operator-archive#749](https://github.com/kong/kong-operator-archive/pull/749)
- Moved pod related options in `DeploymentOptions` to `PodsOptions` and added pod
  labels option.
  [kong/kong-operator-archive#742](https://github.com/kong/kong-operator-archive/pull/742)
- Added `Volumes` and `VolumeMounts` field in `DeploymentOptions` of `DataPlane`
  specs. Users can attach custom volumes and mount the volumes to proxy container
  of pods in `Deployments` of dataplanes.
  Note: `Volumes` and `VolumeMounts` are not supported for `ControlPlane` specs now.
  [kong/kong-operator-archive#681](https://github.com/kong/kong-operator-archive/pull/681)
- Added possibility to replicas on `DataPlane` deployments
  This allows users to define `DataPlane`s - without `ControlPlane` - to be
  horizontally scalable.
  [kong/kong-operator-archive#737](https://github.com/kong/kong-operator-archive/pull/737)
- Added possibility to specify `DataPlane` proxy service type
  [kong/kong-operator-archive#739](https://github.com/kong/kong-operator-archive/pull/739)
- Added possibility to specify resources through `DataPlane` and `ControlPlane`
  `spec.deployment.resources`
  [kong/kong-operator-archive#712](https://github.com/kong/kong-operator-archive/pull/712)
- The `DataPlane` spec has been updated with a new field related
  to the proxy service. By using such a field, it is possible to
  specify annotations to be set on the `DataPlane` proxy service.
  [kong/kong-operator-archive#682](https://github.com/kong/kong-operator-archive/pull/682)

### Changed

- Bumped default ControlPlane image to 2.9.3
  [kong/kong-operator-archive#712](https://github.com/kong/kong-operator-archive/pull/712)
  [kong/kong-operator-archive#719](https://github.com/kong/kong-operator-archive/pull/719)
- Bumped default DataPlane image to 3.2.2
  [kong/kong-operator-archive#728](https://github.com/kong/kong-operator-archive/pull/728)
- Bumped Gateway API to 0.6.1. Along with it, the deprecated `Gateway`
  `scheduled` condition has been replaced by the `accepted` condition.
  [kong/kong-operator-archive#618](https://github.com/kong/kong-operator-archive/issues/618)
- `ControlPlane` and `DataPlane` specs have been refactored by explicitly setting
  the deployment field (instead of having it inline).
  [kong/kong-operator-archive#725](https://github.com/kong/kong-operator-archive/pull/725)
- `ControlPlane` and `DataPlane` specs now require users to provide `containerImage`
  and `version` fields.
  This is being enforced in the admission webhook.
  [kong/kong-operator-archive#758](https://github.com/kong/kong-operator-archive/pull/758)
- Validation for `ControlPlane` and `DataPlane` components no longer has a
  "ceiling", or maximum version. This due to popular demand, but now puts more
  emphasis on the user to troubleshoot when things go wrong. It's no longer
  possible to use a tag that's not semver compatible (e.g. 2.10.0) for these
  components (for instance, a branch such as `main`) without enabling developer
  mode.
  [kong/kong-operator-archive#819](https://github.com/kong/kong-operator-archive/pull/819)
- `ControlPlane` and `DataPlane` image validation now supports enterprise image
  flavours, e.g. `3.3.0-ubuntu`, `3.2.0.0-rhel` etc.
  [kong/kong-operator-archive#830](https://github.com/kong/kong-operator-archive/pull/830)

### Fixes

- Fix admission webhook certificates Job which caused TLS handshake errors when
  webhook was being called.
  [kong/kong-operator-archive#716](https://github.com/kong/kong-operator-archive/pull/716)
- Include leader election related role when generating `ControlPlane` RBAC
  manifests so that Gateway Discovery can be used by KIC.
  [kong/kong-operator-archive#743](https://github.com/kong/kong-operator-archive/pull/743)

## [v0.4.0]

> Release date: 2022-01-25

### Added

- Added machinery for ControlPlanes to communicate with DataPlanes
  directly via Pod IPs. The Admin API has been removed from the LoadBalancer service.
  [kong/kong-operator-archive#609](https://github.com/kong/kong-operator-archive/pull/609)
- The Gateway Listeners status is set and kept up to date by the Gateway controller.
  [kong/kong-operator-archive#627](https://github.com/kong/kong-operator-archive/pull/627)

## [v0.3.0]

> Release date: 2022-11-30

> Maturity: ALPHA

### Changed

- Bumped DataPlane default image to 3.0.1
  [kong/kong-operator-archive#561](https://github.com/kong/kong-operator-archive/pull/561)

### Added

- Gateway statuses now include all addresses from their DataPlane Service.
  [kong/kong-operator-archive#535](https://github.com/kong/kong-operator-archive/pull/535)
- DataPlane Deployment strategy enforced as RollingUpdate.
  [kong/kong-operator-archive#537](https://github.com/kong/kong-operator-archive/pull/537)

### Fixes

- Regenerate DataPlane's TLS secret upon deletion
  [kong/kong-operator-archive#500](https://github.com/kong/kong-operator-archive/pull/500)
- Gateway statuses no longer list cluster IPs if their DataPlane Service is a
  LoadBalancer.
  [kong/kong-operator-archive#535](https://github.com/kong/kong-operator-archive/pull/535)

## [v0.2.0]

> Release date: 2022-10-26

> Maturity: ALPHA

### Added

- Updated default Kong version to 3.0.0
- Updated default Kubernetes Ingress Controller version to 2.7
- Update DataPlane and ControlPlane Ready condition when underlying Deployment
  changes Ready condition
  [kong/kong-operator-archive#451](https://github.com/kong/kong-operator-archive/pull/451)
- Update DataPlane NetworkPolicy to match KONG_PROXY_LISTEN and KONG_ADMIN_LISTEN
  environment variables set in DataPlane
  [kong/kong-operator-archive#473](https://github.com/kong/kong-operator-archive/pull/473)
- Added Container image and version validation for ControlPlanes and DataPlanes.
  The operator now only supports the Kubernetes-ingress-controller (2.7) as
  the ControlPlane, and Kong (3.0) as the DataPlane.
  [kong/kong-operator-archive#490](https://github.com/kong/kong-operator-archive/pull/490)
- DataPlane resources get a new `Status` field: `Addresses` which will contain
  backing service addresses.
  [kong/kong-operator-archive#483](https://github.com/kong/kong-operator-archive/pull/483)

## [v0.1.1]

> Release date:  2022-09-24

> Maturity: ALPHA

### Added

- `HTTPRoute` support was added. If version of control plane image is at
  least 2.6, the `Gateway=true` feature gate is enabled, so the
  control plane can pick up the `HTTPRoute` and configure it on data plane.
  [kong/kong-operator-archive#302](https://github.com/kong/kong-operator-archive/pull/302)

## [v0.1.0]

> Release date: 2022-09-15

> Maturity: ALPHA

This is the initial release which includes basic functionality at an alpha
level of maturity and includes some of the fundamental APIs needed to create
gateways for ingress traffic.

### Initial Features

- The `GatewayConfiguration` API was added to enable configuring `Gateway`
  resources with the options needed to influence the configuration of
  the underlying `ControlPlane` and `DataPlane` resources.
  [kong/kong-operator-archive#43](https://github.com/kong/kong-operator-archive/pull/43)
- `GatewayClass` support was added to delineate which `Gateway` resources the
  operator supports.
  [kong/kong-operator-archive#22](https://github.com/kong/kong-operator-archive/issues/22)
- `Gateway` support was added: used to create edge proxies for ingress traffic.
  [kong/kong-operator-archive#6](https://github.com/kong/kong-operator-archive/issues/6)
- The `ControlPlane` API was added to deploy Kong Ingress Controllers which
  can be attached to `DataPlane` resources.
  [kong/kong-operator-archive#5](https://github.com/kong/kong-operator-archive/issues/5)
- The `DataPlane` API was added to deploy Kong Gateways.
  [kong/kong-operator-archive#4](https://github.com/kong/kong-operator-archive/issues/4)
- The operator manages certificates for control and data plane communication
  and configures mutual TLS between them. It cannot yet replace expired
  certificates.
  [kong/kong-operator-archive#103](https://github.com/kong/kong-operator-archive/issues/103)

### Known issues

When deploying the gateway-operator through the bundle, there might be some
leftovers from previous operator deployments in the cluster. The user needs to delete all the cluster-wide leftovers
(clusterrole, clusterrolebinding, validatingWebhookConfiguration) before
re-installing the operator through the bundle.

[unreleased]: https://github.com/Kong/kong-operator/compare/v2.5.0-rapid.1.0..main
[v2.5.0-rapid.1.0]: https://github.com/Kong/kong-operator/compare/v2.4.0..v2.5.0-rapid.1.0
[v2.4.2]: https://github.com/Kong/kong-operator/compare/v2.4.1..v2.4.2
[v2.4.1]: https://github.com/Kong/kong-operator/compare/v2.4.0..v2.4.1
[v2.4.0]: https://github.com/Kong/kong-operator/compare/v2.4.0-rapid.3.1..v2.4.0
[v2.4.0-rapid.3.1]: https://github.com/Kong/kong-operator/compare/v2.4.0-rapid.3.0..v2.4.0-rapid.3.1
[v2.4.0-rapid.3.0]: https://github.com/Kong/kong-operator/compare/v2.4.0-rapid.2.0..v2.4.0-rapid.3.0
[v2.4.0-rapid.2.0]: https://github.com/Kong/kong-operator/compare/v2.4.0-rapid.1..v2.4.0-rapid.2.0
[v2.4.0-rapid.1]: https://github.com/Kong/kong-operator/compare/v2.3.1..v2.4.0-rapid.1
[v2.3.5]: https://github.com/Kong/kong-operator/compare/v2.3.4..v2.3.5
[v2.3.4]: https://github.com/Kong/kong-operator/compare/v2.3.3..v2.3.4
[v2.3.3]: https://github.com/Kong/kong-operator/compare/v2.3.2..v2.3.3
[v2.3.2]: https://github.com/Kong/kong-operator/compare/v2.3.1..v2.3.2
[v2.3.1]: https://github.com/Kong/kong-operator/compare/v2.3.0..v2.3.1
[v2.3.0]: https://github.com/Kong/kong-operator/compare/v2.2.4..v2.3.0
[v2.2.7]: https://github.com/Kong/kong-operator/compare/v2.2.6..v2.2.7
[v2.2.6]: https://github.com/Kong/kong-operator/compare/v2.2.5..v2.2.6
[v2.2.5]: https://github.com/Kong/kong-operator/compare/v2.2.4..v2.2.5
[v2.2.4]: https://github.com/Kong/kong-operator/compare/v2.2.3..v2.2.4
[v2.2.3]: https://github.com/Kong/kong-operator/compare/v2.2.2..v2.2.3
[v2.2.2]: https://github.com/Kong/kong-operator/compare/v2.2.1..v2.2.2
[v2.2.1]: https://github.com/Kong/kong-operator/compare/v2.2.0..v2.2.1
[v2.2.0]: https://github.com/Kong/kong-operator/compare/v2.1.7..v2.2.0
[v2.1.13]: https://github.com/Kong/kong-operator/compare/v2.1.12..v2.1.13
[v2.1.12]: https://github.com/Kong/kong-operator/compare/v2.1.11..v2.1.12
[v2.1.11]: https://github.com/Kong/kong-operator/compare/v2.1.10..v2.1.11
[v2.1.10]: https://github.com/Kong/kong-operator/compare/v2.1.9..v2.1.10
[v2.1.9]: https://github.com/Kong/kong-operator/compare/v2.1.8..v2.1.9
[v2.1.8]: https://github.com/Kong/kong-operator/compare/v2.1.7..v2.1.8
[v2.1.7]: https://github.com/Kong/kong-operator/compare/v2.1.6..v2.1.7
[v2.1.6]: https://github.com/Kong/kong-operator/compare/v2.1.5..v2.1.6
[v2.1.5]: https://github.com/Kong/kong-operator/compare/v2.1.4..v2.1.5
[v2.1.4]: https://github.com/Kong/kong-operator/compare/v2.1.3..v2.1.4
[v2.1.3]: https://github.com/Kong/kong-operator/compare/v2.1.2..v2.1.3
[v2.1.2]: https://github.com/Kong/kong-operator/compare/v2.1.1..v2.1.2
[v2.1.1]: https://github.com/Kong/kong-operator/compare/v2.1.0..v2.1.1
[v2.1.0]: https://github.com/Kong/kong-operator/compare/v2.0.5..v2.1.0
[v2.0.12]: https://github.com/Kong/kong-operator/compare/v2.0.11..v2.0.12
[v2.0.11]: https://github.com/Kong/kong-operator/compare/v2.0.10..v2.0.11
[v2.0.10]: https://github.com/Kong/kong-operator/compare/v2.0.9..v2.0.10
[v2.0.9]: https://github.com/Kong/kong-operator/compare/v2.0.8..v2.0.9
[v2.0.8]: https://github.com/Kong/kong-operator/compare/v2.0.7..v2.0.8
[v2.0.7]: https://github.com/Kong/kong-operator/compare/v2.0.6..v2.0.7
[v2.0.6]: https://github.com/Kong/kong-operator/compare/v2.0.5..v2.0.6
[v2.0.5]: https://github.com/Kong/kong-operator/compare/v2.0.4..v2.0.5
[v2.0.4]: https://github.com/Kong/kong-operator/compare/v2.0.3..v2.0.4
[v2.0.3]: https://github.com/Kong/kong-operator/compare/v2.0.2..v2.0.3
[v2.0.2]: https://github.com/Kong/kong-operator/compare/v2.0.1..v2.0.2
[v2.0.1]: https://github.com/Kong/kong-operator/compare/v2.0.0..v2.0.1
[v2.0.0]: https://github.com/Kong/kong-operator/compare/v1.6.2..v2.0.0
[v1.6.2]: https://github.com/Kong/kong-operator/compare/v1.6.1..v1.6.2
[v1.6.1]: https://github.com/Kong/kong-operator/compare/v1.6.0..v1.6.1
[v1.6.0]: https://github.com/Kong/kong-operator/compare/v1.5.1..v1.6.0
[v1.5.1]: https://github.com/kong/kong-operator/compare/v1.5.0..v1.5.1
[v1.5.0]: https://github.com/kong/kong-operator/compare/v1.4.2..v1.5.0
[v1.4.2]: https://github.com/kong/kong-operator/compare/v1.4.1..v1.4.2
[v1.4.1]: https://github.com/kong/kong-operator/compare/v1.4.0..v1.4.1
[v1.4.0]: https://github.com/kong/kong-operator/compare/v1.3.0..v1.4.0
[v1.3.0]: https://github.com/kong/kong-operator/compare/v1.2.3..v1.3.0
[v1.2.3]: https://github.com/kong/kong-operator/compare/v1.2.2..v1.2.3
[v1.2.2]: https://github.com/kong/kong-operator/compare/v1.2.1..v1.2.2
[v1.2.1]: https://github.com/kong/kong-operator/compare/v1.2.0..v1.2.1
[v1.2.0]: https://github.com/kong/kong-operator/compare/v1.1.0..v1.2.0
[v1.1.0]: https://github.com/kong/kong-operator/compare/v1.0.3..v1.1.0
[v1.0.3]: https://github.com/kong/kong-operator/compare/v1.0.2..v1.0.3
[v1.0.2]: https://github.com/kong/kong-operator/compare/v1.0.1..v1.0.2
[v1.0.1]: https://github.com/kong/kong-operator/compare/v1.0.0..v1.0.1
[v1.0.0]: https://github.com/kong/kong-operator/compare/v0.7.0..v1.0.0
[v0.7.0]: https://github.com/kong/kong-operator/compare/v0.6.0..v0.7.0
[v0.6.0]: https://github.com/kong/kong-operator/compare/v0.5.0..v0.6.0
[v0.5.0]: https://github.com/kong/kong-operator/compare/v0.4.0..v0.5.0
[v0.4.0]: https://github.com/kong/kong-operator/compare/v0.3.0..v0.4.0
[v0.3.0]: https://github.com/kong/kong-operator/compare/v0.2.0..v0.3.0
[v0.2.0]: https://github.com/kong/kong-operator/compare/v0.1.0..v0.2.0
[v0.1.1]: https://github.com/kong/kong-operator/compare/v0.0.1..v0.1.1
[v0.1.0]: https://github.com/kong/kong-operator/compare/v0.0.0..v0.1.0
