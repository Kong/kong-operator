# How an OnPremEventGateway is configured, and what restarts do

Kong Operator builds the configuration of an `OnPremEventGateway` from its
entities (backend clusters, virtual clusters, listeners, policies, and so on)
and pushes it to every gw-admin pod of its `GWAdmin`. The Event Gateway data
planes (keg) fetch it from gw-admin.

gw-admin and keg keep their configuration in memory only. Kubernetes is the
only durable store: this page describes what Kong Operator keeps there, and
what to expect when a component restarts.

## All or nothing

The configuration of a gateway is pushed only when every object of it is
valid and gw-admin accepts it. Otherwise nothing new is pushed, and the
gateway stays, whole, on the last configuration gw-admin accepted.

An object is invalid when Kong Operator can't build it (its spec, a reference
it can't resolve, a `Secret` it reads that is missing or lacks the key, a
missing `KongReferenceGrant`, a static key whose value changed, an invalid
policy chain), or when gw-admin refuses the configuration. A new object and
one already running are handled alike.

While a gateway is kept on the last configuration accepted:

- Its `ConfigurationPushed` and `Programmed` conditions are `False`. The
  message names the objects that stop the push and the revision the gw-admin
  pods serve.
- Each object at fault has `Programmed=False` with the reason. When gw-admin
  refuses the configuration, the objects it names are marked with its message.
- No other change of the gateway is pushed until the objects are fixed or
  deleted.
- What the configuration accepted uses stays protected from deletion, and so
  does what a gw-admin pod still serves, for as long as gw-admin serves the
  gateway: once the gateway may not use its `GWAdmin` anymore, e.g. its
  `KongReferenceGrant` is deleted, gw-admin stops serving it and only what
  the current objects use stays protected.

A configuration one gw-admin pod accepts and another refuses is kept by the
pod that accepted it. The pod refusing it keeps the last configuration no pod
refused, or is given it when it holds nothing, and what that one uses stays
protected. The configuration only becomes the last one accepted once no pod
refuses it: if the pod that accepted it goes away and those left all refuse
it, the gateway stays on the one they all accepted. Until then the `ConfigurationPushed` condition of the
gateway is `False` and tells a gw-admin pod refuses it, and the objects
gw-admin names have `Programmed=False` with its message.

Three cases don't stop the push:

- An object of another namespace with no `KongReferenceGrant` to its parent
  doesn't belong to the gateway. It is left out.
- An object taking a name another object already has is left out, unless
  gw-admin accepted it before.
- A data plane certificate never stops the push. One deleted stops being
  trusted right away.

An object being deleted stays in the configuration while something
references it. Once nothing does, the configuration is built without it and
the object is released.

## The last configuration accepted

Kong Operator stores the last configuration a gw-admin pod accepted of each
gateway in a `Secret` of the operator namespace, labeled
`eventgateway.konghq.com/accepted-configuration: "true"` and annotated with
the gateway. It holds the entities as they were pushed, with the values read
from the `Secret`s of the gateway (static key values, passwords), which is why
it lives in the operator namespace. It is deleted with the gateway, also when
the gateway was deleted without its cleanup, e.g. its finalizer removed while
Kong Operator didn't run: Kong Operator deletes the `Secret` of a gateway
that doesn't exist.

A configuration too large for a `Secret` (about 1 MiB once compressed) is
pushed, but not stored: a `StoreAcceptedConfigurationFailed` Warning event
tells so. Kong Operator remembers it until it restarts, and deletes the one
stored before, which is no longer the last one accepted.

The `Secret` can be behind what the gw-admin pods hold: when the
configuration was too large to store, when Kong Operator stopped right
after a pod accepted a configuration, before storing it, or when nothing is
stored, e.g. the gateway was pushed by a version that stored none, or the
`Secret` was deleted while Kong Operator didn't run. Once it starts, Kong
Operator reads the newest configuration a gw-admin pod holds, which gw-admin
accepted, and stores it. When no pod holds one, e.g. every gw-admin pod
restarted too, the pods are given the one stored: a pod holding a newer
revision keeps it. With nothing stored either, a pod holding nothing doesn't
serve the gateway until its configuration can be pushed again.

While it runs, Kong Operator writes the `Secret` again when it is deleted or
changed. A `Secret` it can't write doesn't stop the gateway from being
pushed: a `StoreAcceptedConfigurationFailed` Warning event tells so, and the
write is tried again.

## Restarts

| What restarts | What happens |
| ------------- | ------------ |
| Kong Operator | Nothing changes for gw-admin or the data planes. What it needs is in Kubernetes. |
| A gw-admin pod | Kong Operator pushes it the current configuration, or the last one accepted while the gateway is kept on it. The pod turns Ready once it holds every gateway it serves. |
| Kong Operator and every gw-admin pod | The same, from the `Secret`, when it holds the last configuration accepted (see above). |
| A keg pod, or its container | It starts with no configuration and fetches it from gw-admin. It turns Ready once a Ready gw-admin pod serves its gateway. |

A keg that keeps running keeps proxying with the configuration it has while
gw-admin is unavailable or refuses its certificate. Anything that starts a
keg process (a new pod, a container restart) needs a Ready gw-admin pod
serving its gateway.

## Limits

- **Kong Operator down while gw-admin restarts.** Kong Operator is the only
  source of the gw-admin pods. A gw-admin pod started while Kong Operator is
  down stays not Ready until it is back. Running data planes keep proxying.
  A data plane pod started meanwhile waits.
- **A gateway that can't be served whole.** A gateway with no data plane
  certificate gw-admin trusts, or whose configuration can't be pushed with
  none accepted that a pod can be given, reports `Servable=False`. gw-admin
  pods don't wait for it to turn Ready, so that the other gateways of the
  `GWAdmin` are served.
- **A gateway no gw-admin pod serves.** A gateway that may not use its
  `GWAdmin`, or whose `GWAdmin` doesn't exist, reports `Servable=False` with
  the reason `NotServed`: its `GWAdminResolved` condition tells why.

## Revisions

Each configuration of a gateway has a revision, recorded in
`status.configRevision` before it is pushed. gw-admin refuses an older
revision than the one it holds, and a keg served an older revision than the
one it runs keeps the one it runs. Kong Operator reads what every gw-admin
pod holds before it writes to any:

- When a gw-admin pod holds a newer revision than the gateway records, for
  example after its status was restored from a backup, nothing is pushed:
  Kong Operator sets the revision above it and pushes then. A
  `ConfigRevisionRaised` event tells so.
- While the configuration can't be pushed, the revision isn't raised: a
  gw-admin pod holding a newer revision than the last configuration accepted
  keeps it, and every other pod is given the last configuration accepted, so
  that a pod restarted serves the gateway again.
