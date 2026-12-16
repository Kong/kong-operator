// Package eventgatewaycheck tells whether Event Gateway entities can be sent,
// on Konnect as on an OnPremEventGateway: their certificates and keys are PEM,
// as Konnect requires and keg reads them, and the rules across two objects
// Konnect or keg hold to are kept.
package eventgatewaycheck

import (
	"cmp"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

// isExpression tells whether the value is a single template expression, e.g.
// ${vault.env["CERT"]}, which keg resolves when it runs: Konnect doesn't
// check it, and neither does the operator. The expression must be the whole
// value, as Konnect takes it: a } in a quoted string doesn't end it, and a
// value with more than one, or anything next to one, even whitespace, is
// checked as PEM, which it isn't. Konnect refuses it too ("expected single
// expression template").
func isExpression(value string) bool {
	rest, ok := strings.CutPrefix(value, "${")
	if !ok {
		return false
	}
	var quote rune
	for i, r := range rest {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '}':
			return i == len(rest)-1
		}
	}
	return false
}

// certificates returns why the value isn't PEM certificates: it holds none,
// or one that doesn't parse. Text around the blocks, and blocks of other
// types, are ignored, as Konnect ignores them.
func certificates(value string) error {
	if isExpression(value) {
		return nil
	}
	rest := []byte(value)
	var found int
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return fmt.Errorf("a certificate of it doesn't parse: %w", err)
		}
		found++
	}
	if found == 0 {
		return errors.New("it holds no PEM certificate")
	}
	return nil
}

// privateKey returns why the value isn't a PEM private key: PKCS #1 RSA,
// SEC 1 EC or PKCS #8, unencrypted, in the first PEM block. Konnect refuses a
// key after another block, e.g. the EC PARAMETERS block openssl ecparam
// writes first, and an encrypted key.
func privateKey(value string) error {
	if isExpression(value) {
		return nil
	}
	block, _ := pem.Decode([]byte(value))
	if block == nil {
		return errors.New("it holds no PEM private key")
	}
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		_, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		_, err = x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		_, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	default:
		return fmt.Errorf("it holds a PEM block of type %q, not an unencrypted private key", block.Type)
	}
	if err != nil {
		return fmt.Errorf("its private key doesn't parse: %w", err)
	}
	return nil
}

// fieldError names the field of the CRD the value comes from.
func fieldError(field string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s isn't PEM: %w", field, err)
}

// The checks below read an SDK request body, the one of a create or of an
// update, as the API reads it: its JSON.

// fieldsOf returns the JSON fields of the request body, or nil when it
// can't be read, which passes the checks: the SDK serializes the body with
// the same MarshalJSON methods, so sending it fails the same way, and tells
// why. Nothing that isn't checked reaches the API.
func fieldsOf(body any) map[string]any {
	data, err := json.Marshal(body)
	if err != nil {
		return nil
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil
	}
	return fields
}

// stringAt returns the string at the path of the fields, if there is one and
// it isn't empty: the API refuses an empty one, and tells why.
func stringAt(fields map[string]any, path ...string) (string, bool) {
	var v any = fields
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return "", false
		}
		v = m[key]
	}
	s, ok := v.(string)
	return s, ok && s != ""
}

// TLSTrustBundle returns why the request of a trust bundle can't be sent: its
// CA isn't PEM, and keg refuses the whole configuration once a listener uses
// it.
func TLSTrustBundle(body any) error {
	fields := fieldsOf(body)
	if ca, ok := stringAt(fields, "config", "trusted_ca"); ok {
		return fieldError("spec.apiSpec.config.trustedCa", certificates(ca))
	}
	return nil
}

// BackendCluster returns why the request of a backend cluster can't be sent:
// its client certificate or key isn't PEM, which Konnect refuses, or, with
// TLS enabled, its CA bundle, on which keg refuses the whole configuration.
// With TLS disabled, keg ignores the CA bundle, and Konnect doesn't check it.
func BackendCluster(body any) error {
	fields := fieldsOf(body)
	tls, _ := fields["tls"].(map[string]any)
	if ca, ok := stringAt(fields, "tls", "ca_bundle"); ok && tls["enabled"] == true {
		if err := fieldError("spec.apiSpec.tls.caBundle", certificates(ca)); err != nil {
			return err
		}
	}
	if cert, ok := stringAt(fields, "tls", "client_identity", "certificate"); ok {
		if err := fieldError("spec.apiSpec.tls.clientIdentity.certificate", certificates(cert)); err != nil {
			return err
		}
	}
	if key, ok := stringAt(fields, "tls", "client_identity", "key"); ok {
		return fieldError("spec.apiSpec.tls.clientIdentity.key", privateKey(key))
	}
	return nil
}

// ListenerPolicy returns why the request of a tlsServer listener policy can't
// be sent: one of its certificates or keys isn't PEM, which Konnect refuses.
func ListenerPolicy(body any) error {
	fields := fieldsOf(body)
	if fields["type"] != "tls_server" {
		return nil
	}
	config, _ := fields["config"].(map[string]any)
	certs, _ := config["certificates"].([]any)
	for i, c := range certs {
		entry, _ := c.(map[string]any)
		field := fmt.Sprintf("spec.apiSpec.tlsServer.config.certificates[%d]", i)
		if cert, ok := stringAt(entry, "certificate"); ok {
			if err := fieldError(field+".certificate", certificates(cert)); err != nil {
				return err
			}
		}
		if key, ok := stringAt(entry, "key"); ok {
			if err := fieldError(field+".key", privateKey(key)); err != nil {
				return err
			}
		}
	}
	return nil
}

// aclModePassthrough is the aclMode of a virtual cluster leaving ACLs to the
// backend cluster (see the enum of the CRD).
const aclModePassthrough configurationv1alpha1.VirtualClusterACLMode = "passthrough"

// allowAnonymous is the value of insecureAllowAnonymousVirtualClusterAuth
// allowing anonymous virtual clusters (see the enum of the CRD).
const allowAnonymous = "Enabled"

// AuthenticatesAnonymously tells whether the virtual cluster lets clients in
// anonymously.
func AuthenticatesAnonymously(vc *configurationv1alpha1.EventGatewayVirtualCluster) bool {
	for _, a := range vc.Spec.APISpec.Authentication {
		if a.Type == configurationv1alpha1.VirtualClusterAuthenticationSchemeTypeAnonymous {
			return true
		}
	}
	return false
}

// AllowsAnonymous tells whether the backend cluster allows virtual clusters
// letting clients in anonymously: keg refuses the whole configuration
// otherwise.
func AllowsAnonymous(bc *configurationv1alpha1.EventGatewayBackendCluster) bool {
	return bc.Spec.APISpec.InsecureAllowAnonymousVirtualClusterAuth == allowAnonymous
}

// IsACLPolicy tells whether the policy is an ACL policy.
func IsACLPolicy(p *configurationv1alpha1.EventGatewayVirtualClusterPolicy) bool {
	return p.Spec.APISpec.EventGatewayVirtualClusterPolicyConfig != nil &&
		p.Spec.APISpec.Type == configurationv1alpha1.EventGatewayVirtualClusterPolicyConfigTypeACLs
}

// IsPassthrough tells whether the virtual cluster leaves ACLs to the backend
// cluster: Konnect refuses an ACL policy on it.
func IsPassthrough(vc *configurationv1alpha1.EventGatewayVirtualCluster) bool {
	return vc.Spec.APISpec.AclMode == aclModePassthrough
}

// Side is one of the two objects a rule spans: the parent, a backend cluster
// or the virtual cluster of an ACL policy, or the child, a virtual cluster or
// an ACL policy.
type Side int

const (
	// Neither of the two is left out.
	Neither Side = iota
	// Parent is left out.
	Parent
	// Child is left out.
	Child
)

// Of two objects breaking a rule, the one that changed since what Konnect or
// gw-admin holds for it is the one left out, as Konnect does for an ACL
// policy: the other one keeps running as it is held. The gateways tell
// whether an object changed each its own way: on Konnect, whether it isn't
// Programmed for its generation; on an OnPremEventGateway, whether it wasn't
// sent with the value the rule reads. Konnect, not read, accepts an anonymous
// virtual cluster on a backend cluster disallowing it: it also keeps from
// sending either one while it may hold the other one breaking the rule (see
// ops.checkEventGatewayBackendCluster).

// ByKey sorts the objects by namespace, then name, and returns them: of two
// objects a message could name, or two reasons to leave an object out, the
// same one is taken from one check to the next.
func ByKey[PT client.Object](objs []PT) []PT {
	slices.SortFunc(objs, func(a, b PT) int {
		return cmp.Or(cmp.Compare(a.GetNamespace(), b.GetNamespace()), cmp.Compare(a.GetName(), b.GetName()))
	})
	return objs
}

// AnonymousLoser returns which of a backend cluster disallowing anonymous
// virtual clusters and a virtual cluster letting clients in anonymously is
// left out: the backend cluster when only it changed, else the virtual
// cluster, also when neither did, as keg refuses the configuration holding
// both.
func AnonymousLoser(parentChanged, childChanged bool) Side {
	if parentChanged && !childChanged {
		return Parent
	}
	return Child
}

// ACLLoser returns which of a virtual cluster with aclMode passthrough and
// an ACL policy of it is left out: neither when neither changed, as keg
// enforces the policy; the virtual cluster when only it changed; else the
// policy.
func ACLLoser(parentChanged, childChanged bool) Side {
	switch {
	case !parentChanged && !childChanged:
		return Neither
	case parentChanged && !childChanged:
		return Parent
	default:
		return Child
	}
}

// The messages below name the other object as it is shown to the reader, e.g.
// "EventGatewayBackendCluster default/kafka".

// AnonymousNotAllowed tells why a virtual cluster letting clients in
// anonymously can't be sent on its backend cluster.
func AnonymousNotAllowed(backendCluster string) string {
	return "it lets clients in anonymously, which its backend cluster, " + backendCluster +
		", doesn't allow (spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth)"
}

// DisallowsAnonymous tells why a backend cluster disallowing virtual clusters
// letting clients in anonymously can't be sent while virtualCluster does.
func DisallowsAnonymous(virtualCluster string) string {
	return "it doesn't allow virtual clusters letting clients in anonymously " +
		"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and " + virtualCluster + " does"
}

// ACLOnPassthrough tells why an ACL policy can't be sent on its virtual
// cluster, which has aclMode passthrough.
func ACLOnPassthrough(virtualCluster string) string {
	return "it is an ACL policy, and its virtual cluster, " + virtualCluster + ", has spec.apiSpec.aclMode passthrough"
}

// PassthroughWithACL tells why a virtual cluster with aclMode passthrough
// can't be sent while policy is an ACL policy of it.
func PassthroughWithACL(policy string) string {
	return "its spec.apiSpec.aclMode is passthrough, and " + policy + " is an ACL policy of it"
}

// Konnect refuses an entity with a value another entity of its gateway has:
// its name among the entities of its kind, the DNS label of a virtual
// cluster, or the name of a policy among every policy of the gateway, whatever
// its kind: the operator doesn't send it, on
// Konnect as on an OnPremEventGateway, and tells why the same way. The value
// goes to the object Konnect or gw-admin holds with it, or else to the oldest
// claiming it (see OlderFirst).

const (
	// NameScope is the scope of the names of the entities of a kind.
	NameScope = "spec.apiSpec.name"
	// DNSLabelScope is the scope of the DNS labels of the virtual clusters.
	DNSLabelScope = "spec.apiSpec.dnsLabel"
	// PolicyNameScope is the scope of the names of the policies.
	PolicyNameScope = "policy name"
)

// TakenFor tells whether the message is the one AlreadyTaken gives for the
// value of the scope, whatever its owner: the object is left out only for
// that value, and still claims it.
func TakenFor(message, scope, value string) bool {
	return strings.HasPrefix(message, AlreadyTaken(scope, value, ""))
}

// ByCreation orders objects from the oldest to the newest, then by name and
// namespace: objects of several namespaces may share a name and a creation
// second, and come from the cache in any order.
func ByCreation(a, b client.Object) int {
	return cmp.Or(
		a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time),
		cmp.Compare(a.GetName(), b.GetName()),
		cmp.Compare(a.GetNamespace(), b.GetNamespace()),
	)
}

// OlderFirst orders the objects claiming a value, of their kinds: by creation
// (see ByCreation), then by kind.
func OlderFirst(a client.Object, aKind string, b client.Object, bKind string) int {
	return cmp.Or(ByCreation(a, b), cmp.Compare(aKind, bKind))
}

// AlreadyTaken tells why an object can't be sent: its value of the scope is
// already the one of owner.
func AlreadyTaken(scope, value, owner string) string {
	return fmt.Sprintf("its %s %q is already the one of %s", scope, value, owner)
}

// UnionName returns the name of a policy or a schema registry, from its API
// spec: the name of the member of the union its type names, e.g. acls.name of
// type acls, or "" when it has none.
func UnionName(apiSpec any) string {
	fields := fieldsOf(apiSpec)
	member, ok := stringAt(fields, "type")
	if !ok {
		return ""
	}
	name, _ := stringAt(fields, member, "name")
	return name
}
