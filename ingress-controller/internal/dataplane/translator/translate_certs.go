package translator

import (
	"bytes"
	"cmp"
	"crypto/tls"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/go-logr/logr"
	"github.com/kong/go-kong/kong"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/logging"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

func getCertFromSecret(secret *corev1.Secret) (string, string, error) {
	certData, okcert := secret.Data[corev1.TLSCertKey]
	keyData, okkey := secret.Data[corev1.TLSPrivateKeyKey]

	if !okcert || !okkey {
		return "", "", fmt.Errorf("no keypair could be found in"+
			" secret '%v/%v'", secret.Namespace, secret.Name)
	}

	cert := bytes.TrimSpace(certData)
	key := bytes.TrimSpace(keyData)

	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return "", "", fmt.Errorf("parsing TLS key-pair in secret '%v/%v': %w",
			secret.Namespace, secret.Name, err)
	}

	return string(cert), string(key), nil
}

type certWrapper struct {
	identifier        string
	cert              kong.Certificate
	snis              []string
	CreationTimestamp metav1.Time
	// inheritedTags are the tags inherited from the Gateways (and their GatewayClasses) that
	// requested the certificate. They are appended to the certificate's own tags and set as the
	// tags of the SNIs the requesters asked for.
	inheritedTags util.InheritedTags
}

func (t *Translator) getGatewayCerts(resolver *inheritedTagResolver) []certWrapper {
	logger := t.logger
	s := t.storer
	certs := []certWrapper{}
	gateways, err := s.ListGateways()
	if err != nil {
		logger.Error(err, "Failed to list Gateways")
		return certs
	}
	// Sort Gateways to make the result, and thereby the merged certificates' inherited tags and the
	// SNI assignment, independent of the store's ordering.
	slices.SortFunc(gateways, func(a, b *gwtypes.Gateway) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	for _, gateway := range gateways {
		gatewayInheritedTags := resolver.forGateway(gateway)
		statuses := make(map[gwtypes.SectionName]gwtypes.ListenerStatus, len(gateway.Status.Listeners))
		for _, status := range gateway.Status.Listeners {
			statuses[status.Name] = status
		}

		certs = append(certs, t.certsForListeners(listenerCertsOptions{
			kind:      "Gateway",
			logKey:    "gateway",
			owner:     gateway,
			namespace: gateway.Namespace,
			listeners: gateway.Spec.Listeners,
			statuses:  statuses,
			usable:    func(gwtypes.ListenerStatus) bool { return true },
			onMissingStatus: func(listener gwtypes.Listener) {
				logger.V(logging.DebugLevel).Info("Listener missing status information",
					"gateway", gateway.Name,
					"listener", listener.Name,
					"listener_protocol", listener.Protocol,
					"listener_port", listener.Port,
				)
			},
			inheritedTags: gatewayInheritedTags,
		})...)

		for _, set := range t.attachedListenerSets(gateway) {
			setStatuses := make(map[gwtypes.SectionName]gwtypes.ListenerStatus)
			for _, status := range gatewayapipkg.ListenerSetListenerStatuses(set) {
				setStatuses[status.Name] = status
			}
			certs = append(certs, t.certsForListeners(listenerCertsOptions{
				kind:      "ListenerSet",
				logKey:    "listenerset",
				owner:     set,
				namespace: set.Namespace,
				listeners: gatewayapipkg.ListenerSetListeners(set),
				statuses:  setStatuses,
				usable:    listenerUsable,
				refAllowed: func(ref gwtypes.SecretObjectReference) bool {
					return t.listenerSetCertRefAllowed(set, ref)
				},
				inheritedTags: gatewayInheritedTags,
			})...)
		}
	}
	return certs
}

// listenerCertsOptions describes one owner's listeners for certsForListeners:
// a Gateway's own listeners, or those of one ListenerSet attached to it.
type listenerCertsOptions struct {
	// kind and logKey name the owner in failure messages and log fields:
	// "Gateway"/"gateway" or "ListenerSet"/"listenerset".
	kind   string
	logKey string
	owner  client.Object
	// namespace is the owner's namespace, the default Secret namespace.
	namespace string
	listeners []gwtypes.Listener
	statuses  map[gwtypes.SectionName]gwtypes.ListenerStatus
	// usable filters a listener by its status; a listener without a status is
	// skipped after onMissingStatus, when set.
	usable          func(gwtypes.ListenerStatus) bool
	onMissingStatus func(gwtypes.Listener)
	// refAllowed checks a cross-namespace certificateRef that needs a
	// ReferenceGrant; nil skips the check.
	refAllowed    func(gwtypes.SecretObjectReference) bool
	inheritedTags util.InheritedTags
}

// certsForListeners returns one Kong certificate per usable TLS listener of
// the owner, taking the Secret from the listener's certificateRef.
func (t *Translator) certsForListeners(opts listenerCertsOptions) []certWrapper {
	logger := t.logger
	s := t.storer
	ownerNN := k8stypes.NamespacedName{Namespace: opts.owner.GetNamespace(), Name: opts.owner.GetName()}

	var certs []certWrapper
	for _, listener := range opts.listeners {
		status, ok := opts.statuses[listener.Name]
		if !ok {
			if opts.onMissingStatus != nil {
				opts.onMissingStatus(listener)
			}
			continue
		}
		if !opts.usable(status) {
			continue
		}
		if listener.TLS == nil || len(listener.TLS.CertificateRefs) == 0 {
			continue
		}
		if len(listener.TLS.CertificateRefs) > 1 {
			// TODO support cert_alt and key_alt if there are 2 SecretObjectReferences
			// https://github.com/Kong/kubernetes-ingress-controller/issues/2604
			t.registerTranslationFailure(fmt.Sprintf(
				"%s %s/%s listener %s has more than one certificateRef, it's not supported",
				opts.kind, ownerNN.Namespace, ownerNN.Name, listener.Name,
			), opts.owner)
			continue
		}

		ref := listener.TLS.CertificateRefs[0]
		namespace := opts.namespace
		if ref.Namespace != nil {
			namespace = string(*ref.Namespace)
		}
		if namespace != opts.namespace && opts.refAllowed != nil && !opts.refAllowed(ref) {
			t.registerTranslationFailure(fmt.Sprintf(
				"%s listener %s/%s references Secret %s/%s without a ReferenceGrant",
				opts.kind, ownerNN.Namespace, ownerNN.Name, namespace, ref.Name,
			), opts.owner)
			continue
		}

		secret, err := s.GetSecret(namespace, string(ref.Name))
		if err != nil {
			logger.Error(err, "Failed to fetch secret",
				opts.logKey, ownerNN.Name,
				"listener", listener.Name,
				"secret_name", string(ref.Name),
				"secret_namespace", namespace,
			)
			continue
		}
		cert, key, err := getCertFromSecret(secret)
		if err != nil {
			t.registerTranslationFailure("failed to construct certificate from secret", secret, opts.owner)
			continue
		}

		hostname := "*"
		if listener.Hostname != nil {
			hostname = string(*listener.Hostname)
		}

		certs = append(certs, certWrapper{
			identifier: cert + key,
			cert: kong.Certificate{
				ID:   new(string(secret.UID)),
				Cert: new(cert),
				Key:  new(key),
				Tags: util.GenerateTagsForObject(secret),
			},
			CreationTimestamp: secret.CreationTimestamp,
			snis:              []string{hostname},
			inheritedTags:     opts.inheritedTags,
		})
	}
	return certs
}

// attachedListenerSets returns the ListenerSets attached to gw that gw allows
// and that are Accepted for their current generation, in listener precedence
// order.
func (t *Translator) attachedListenerSets(gw *gwtypes.Gateway) []*gwtypes.ListenerSet {
	sets, err := t.storer.ListListenerSets()
	if err != nil {
		t.logger.Error(err, "Failed to list ListenerSets")
		return nil
	}
	gatewayNN := k8stypes.NamespacedName{Namespace: gw.Namespace, Name: gw.Name}
	attached := make([]*gwtypes.ListenerSet, 0, len(sets))
	for _, set := range sets {
		if nn, ok := gatewayapipkg.ListenerSetParentNN(set); !ok || nn != gatewayNN {
			continue
		}
		var namespaceLabels map[string]string
		if namespace, err := t.storer.GetNamespace(set.Namespace); err == nil && namespace != nil {
			namespaceLabels = namespace.Labels
		}
		if !gatewayapipkg.ListenerSetAllowedByGateway(gw, set, namespaceLabels) {
			continue
		}
		if gatewayapipkg.ListenerSetAcceptance(set) != metav1.ConditionTrue {
			continue
		}
		attached = append(attached, set)
	}
	gatewayapipkg.SortListenerSets(attached)
	return attached
}

// listenerUsable reports whether a listener status allows its certificate to
// be programmed.
func listenerUsable(status gwtypes.ListenerStatus) bool {
	for _, condition := range status.Conditions {
		switch condition.Type {
		case string(gwtypes.ListenerConditionAccepted):
			if condition.Status == metav1.ConditionFalse {
				return false
			}
		case string(gwtypes.ListenerConditionConflicted):
			if condition.Status == metav1.ConditionTrue {
				return false
			}
		case string(gwtypes.ListenerConditionResolvedRefs):
			if condition.Status == metav1.ConditionFalse {
				return false
			}
		}
	}
	return true
}

// listenerSetCertRefAllowed reports whether a ReferenceGrant permits set to
// reference a Secret in another namespace.
func (t *Translator) listenerSetCertRefAllowed(set *gwtypes.ListenerSet, ref gwtypes.SecretObjectReference) bool {
	grants, err := t.storer.ListReferenceGrants()
	if err != nil {
		t.logger.Error(err, "Failed to list ReferenceGrants")
		return false
	}
	allowed := gatewayapi.GetPermittedForReferenceGrantFrom(t.logger, gwtypes.ReferenceGrantFrom{
		Group:     gwtypes.Group(gwtypes.GroupName),
		Kind:      gwtypes.KindListenerSet,
		Namespace: gwtypes.Namespace(set.Namespace),
	}, grants)

	// The ref is a bare object reference here: apply the defaults the API
	// server would have written.
	ref = *ref.DeepCopy()
	if ref.Group == nil {
		ref.Group = new(gwtypes.Group(""))
	}
	if ref.Kind == nil {
		ref.Kind = new(gwtypes.Kind("Secret"))
	}
	return gatewayapi.NewRefCheckerForRoute(t.logger, set, ref).IsRefAllowedByGrant(allowed)
}

// inheritedTagsForClientCertSecret returns the tags the Kong certificate translated from the Secret
// inherits from the Services referencing it through konghq.com/client-cert: all the Services'
// Gateway tags (in service-name order), followed by all their GatewayClasses' tags, so that the
// result does not depend on the order in which populateServices visited them.
func inheritedTagsForClientCertSecret(clientCertSecretToServices map[string][]clientCertServiceTags, secretKey string) util.InheritedTags {
	services, ok := clientCertSecretToServices[secretKey]
	if !ok {
		return util.InheritedTags{}
	}
	// Clone before sorting to leave the caller's slice untouched.
	services = slices.Clone(services)
	slices.SortFunc(services, func(a, b clientCertServiceTags) int {
		return strings.Compare(a.ServiceName, b.ServiceName)
	})
	var tags util.InheritedTags
	for _, service := range services {
		tags.Append(service.InheritedTags)
	}
	return tags
}

func (t *Translator) getCerts(
	secretsToSNIs SecretNameToSNIs,
	clientCertSecretToServices map[string][]clientCertServiceTags,
) []certWrapper {
	certs := []certWrapper{}

	for secretKey, SNIs := range secretsToSNIs.secretToSNIs {
		namespaceName := strings.Split(secretKey, "/")
		secret, err := t.storer.GetSecret(namespaceName[0], namespaceName[1])
		if err != nil {
			t.registerTranslationFailure(fmt.Sprintf("Failed to fetch the secret (%s)", secretKey), SNIs.Parents()...)
			continue
		}
		cert, key, err := getCertFromSecret(secret)
		if err != nil {
			causingObjects := append(SNIs.Parents(), secret)
			t.registerTranslationFailure("failed to construct certificate from secret", causingObjects...)
			continue
		}
		certs = append(certs, certWrapper{
			identifier: cert + key,
			cert: kong.Certificate{
				ID:   new(string(secret.UID)),
				Cert: new(cert),
				Key:  new(key),
				Tags: util.GenerateTagsForObject(secret),
			},
			CreationTimestamp: secret.CreationTimestamp,
			snis:              SNIs.Hosts(),
			// A Secret referenced through a backend Service's konghq.com/client-cert annotation makes
			// its certificate inherit the tags of the parent Gateways (and their GatewayClasses) of
			// the Gateway API routes using that Service.
			inheritedTags: inheritedTagsForClientCertSecret(clientCertSecretToServices, secretKey),
		})
	}

	return certs
}

type certIDToMergedCertID map[string]string

type identicalCertIDSet struct {
	mergedCertID string
	certIDs      []string
}

func mergeCerts(logger logr.Logger, certLists ...[]certWrapper) ([]kongstate.Certificate, certIDToMergedCertID) {
	// snisSeen maps every SNI to the identifier (cert+key) of the certificate serving it. The identifier, unlike
	// the ID, does not change when certificates with identical content are merged.
	snisSeen := make(map[string]string)
	certsSeen := make(map[string]certWrapper)
	certIDSets := make(map[string]identicalCertIDSet)
	// sniTags holds the inherited tags of every SNI, keyed by certificate identifier and SNI name.
	sniTags := make(map[string]map[string]util.InheritedTags)

	for _, cl := range certLists {
		for _, cw := range cl {
			current, ok := certsSeen[cw.identifier]
			if !ok {
				current = cw
			} else {
				// The Kong certificate is shared by every requester, so it inherits the tags of all of them.
				current.inheritedTags.Append(cw.inheritedTags)

				// multiple Secrets that contain identical certificates are collapsed, because we only create one
				// Kong resource for a given cert+key pair. however, because we reuse the Secret ID, creation time,
				// and tags for the Kong resource equivalents, the selection of those needs to be deterministic to
				// avoid pointless configuration updates
				if current.CreationTimestamp.After(cw.CreationTimestamp.Time) {
					current.cert.ID = cw.cert.ID
					current.cert.Tags = cw.cert.Tags
					current.CreationTimestamp = cw.CreationTimestamp
				} else if current.CreationTimestamp.Time.Equal(cw.CreationTimestamp.Time) && (current.cert.ID == nil || *current.cert.ID > *cw.cert.ID) {
					current.cert.ID = cw.cert.ID
					current.cert.Tags = cw.cert.Tags
					current.CreationTimestamp = cw.CreationTimestamp
				}
			}

			// although we use current in the end, we only warn/exclude on new ones here. SNIs already in the slice
			// have already been vetted by some previous iteration and /are/ in the seen list, but they're in the seen
			// list because the current we retrieved from certsSeen added them
			for _, sni := range cw.snis {
				seen, ok := snisSeen[sni]
				switch {
				case !ok:
					snisSeen[sni] = current.identifier
					current.cert.SNIs = append(current.cert.SNIs, new(sni))
				case seen != current.identifier:
					// TODO this should really log information about the requesting Listener or Ingress-like, which is
					// what binds the SNI to a given Secret. Knowing the Secret ID isn't of great use beyond knowing
					// what cert will be served. however, the secretToSNIs input to getCerts does not provide this info
					// https://github.com/Kong/kubernetes-ingress-controller/issues/2605
					logger.Error(nil, "Same SNI requested for multiple certs, can only serve one cert",
						"served_secret_cert", *certsSeen[seen].cert.ID,
						"requested_secret_cert", *current.cert.ID,
						"sni", sni)
					continue
				}
				// The SNI is served by this certificate, either newly assigned above or already requested by
				// another requester of the same certificate (e.g. an Ingress and a Gateway listener sharing a
				// hostname). It inherits the tags of every requester (e.g. Gateway listener) asking for it.
				if !cw.inheritedTags.IsEmpty() {
					if sniTags[current.identifier] == nil {
						sniTags[current.identifier] = make(map[string]util.InheritedTags)
					}
					tags := sniTags[current.identifier][sni]
					tags.Append(cw.inheritedTags)
					sniTags[current.identifier][sni] = tags
				}
			}
			certsSeen[current.identifier] = current

			idSet := certIDSets[current.identifier]
			idSet.mergedCertID = *current.cert.ID
			idSet.certIDs = append(idSet.certIDs, *cw.cert.ID)
			certIDSets[current.identifier] = idSet

		}
	}
	res := make([]kongstate.Certificate, 0, len(certsSeen))
	for _, cw := range certsSeen {
		sort.SliceStable(cw.cert.SNIs, func(i, j int) bool {
			return strings.Compare(*cw.cert.SNIs[i], *cw.cert.SNIs[j]) < 0
		})
		if !cw.inheritedTags.IsEmpty() {
			// Every Gateway's tags come before every GatewayClass's tags.
			cw.cert.Tags = util.MergeTags(cw.cert.Tags, cw.inheritedTags.Gateway, cw.inheritedTags.GatewayClass)
		}
		var snisTags map[string][]*string
		for sni, tags := range sniTags[cw.identifier] {
			if snisTags == nil {
				snisTags = make(map[string][]*string)
			}
			snisTags[sni] = tags.TagPointers()
		}
		res = append(res, kongstate.Certificate{
			Certificate: cw.cert,
			SNITags:     snisTags,
		})
	}

	idToMergedID := certIDToMergedCertID{}
	for _, idSet := range certIDSets {
		for _, certID := range idSet.certIDs {
			idToMergedID[certID] = idSet.mergedCertID
		}
	}
	return res, idToMergedID
}
