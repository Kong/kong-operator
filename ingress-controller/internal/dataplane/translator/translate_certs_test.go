package translator

import (
	"sort"
	"testing"
	"time"

	"github.com/go-logr/zapr"
	"github.com/kong/go-kong/kong"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/test/helpers/certificate"
)

func TestMergeCerts(t *testing.T) {
	crt1, key1 := certificate.MustGenerateCertPEMFormat(certificate.WithKeyType(certificate.ECDSA), certificate.WithCommonName("foo.com"))
	crt2, key2 := certificate.MustGenerateCertPEMFormat(certificate.WithKeyType(certificate.ECDSA), certificate.WithCommonName("bar.com"))
	testCases := []struct {
		name         string
		certs        []certWrapper
		mergedCerts  []kongstate.Certificate
		idToMergedID certIDToMergedCertID
		// sniConflictLogs is the number of "Same SNI requested for multiple certs" errors expected.
		sniConflictLogs int
	}{
		{
			name: "single certificate",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis: []string{"foo.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					SNIs: kong.StringSlice("foo.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{"certificate-1": "certificate-1"},
		},
		{
			name: "multiple different certificates",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis: []string{"foo.com"},
				},
				{
					identifier: string(crt2) + string(key2),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt2)),
						Key:  new(string(key2)),
					},
					snis: []string{"bar.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					SNIs: kong.StringSlice("foo.com"),
				},
				{
					ID:   new("certificate-2"),
					Cert: new(string(crt2)),
					Key:  new(string(key2)),
					SNIs: kong.StringSlice("bar.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-2",
			},
		},
		{
			name: "multiple certs with same content should be merged",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis: []string{"foo.com"},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis: []string{"baz.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					// SNIs should be sorted
					SNIs: kong.StringSlice("baz.com", "foo.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1":   "certificate-1",
				"certificate-1-1": "certificate-1",
			},
		},
		{
			// Regression test: the merged certificate's Tags must come from the same
			// winning Secret as its ID (earliest CreationTimestamp), not from whichever
			// certWrapper happened to be visited first while merging.
			name: "tags follow the earliest-created winner when the loser is listed first",
			certs: []certWrapper{
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(200, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-2"),
					},
					snis: []string{"foo.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-1"),
					},
					snis: []string{"baz.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("tag-1"),
					SNIs: kong.StringSlice("baz.com", "foo.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
			},
		},
		{
			name: "tags follow the earliest-created winner when the winner is listed first",
			certs: []certWrapper{
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-1"),
					},
					snis: []string{"baz.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(200, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-2"),
					},
					snis: []string{"foo.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("tag-1"),
					SNIs: kong.StringSlice("baz.com", "foo.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
			},
		},
		{
			name: "tags follow the lowest ID when creation timestamps tie",
			certs: []certWrapper{
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-2"),
					},
					snis: []string{"foo.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-1"),
					},
					snis: []string{"baz.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("tag-1"),
					SNIs: kong.StringSlice("baz.com", "foo.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
			},
		},
		{
			name: "tags follow the earliest-created winner across multiple duplicates with winner in the middle",
			certs: []certWrapper{
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(200, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-2"),
					},
					snis: []string{"foo.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-1"),
					},
					snis: []string{"baz.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(300, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-3"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("tag-3"),
					},
					snis: []string{"qux.com"},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("tag-1"),
					SNIs: kong.StringSlice("baz.com", "foo.com", "qux.com"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
				"certificate-3": "certificate-1",
			},
		},
		{
			name: "same certificate requested by an Ingress and Gateway listeners inherits the Gateways' tags",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("secret-1-tag"),
					},
					snis: []string{"ingress.com"},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("secret-2-tag"),
					},
					snis:          []string{"a.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-a"}, GatewayClass: []string{"gwc"}},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-3"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("secret-3-tag"),
					},
					// a.com is also requested by gw-a's listener on the same certificate, so it inherits both.
					snis:          []string{"a.com", "b.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-b"}, GatewayClass: []string{"gwc"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("secret-1-tag", "gw-a", "gw-b", "gwc"),
					SNIs: kong.StringSlice("a.com", "b.com", "ingress.com"),
					SNITags: map[string][]*string{
						"a.com": kong.StringSlice("gw-a", "gw-b", "gwc"),
						"b.com": kong.StringSlice("gw-b", "gwc"),
					},
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
				"certificate-3": "certificate-1",
			},
		},
		{
			name: "SNI requested by an Ingress and a Gateway listener on the same certificate inherits the Gateway's tags",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("ingress-secret-tag"),
					},
					snis: []string{"example.com"},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("gateway-secret-tag"),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw"}, GatewayClass: []string{"gwc"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:      new("certificate-1"),
					Cert:    new(string(crt1)),
					Key:     new(string(key1)),
					Tags:    kong.StringSlice("ingress-secret-tag", "gw", "gwc"),
					SNIs:    kong.StringSlice("example.com"),
					SNITags: map[string][]*string{"example.com": kong.StringSlice("gw", "gwc")},
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
			},
		},
		{
			// The merged certificate switches to the Gateway Secret's ID, which must neither drop the SNI's
			// inherited tags nor be reported as an SNI conflict.
			name: "SNI shared by an Ingress and a Gateway listener keeps the Gateway's tags when the Gateway Secret wins the ID",
			certs: []certWrapper{
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(200, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("ingress-secret-tag"),
					},
					snis: []string{"example.com"},
				},
				{
					identifier:        string(crt1) + string(key1),
					CreationTimestamp: metav1.NewTime(time.Unix(100, 0)),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("gateway-secret-tag"),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw"}, GatewayClass: []string{"gwc"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:      new("certificate-1"),
					Cert:    new(string(crt1)),
					Key:     new(string(key1)),
					Tags:    kong.StringSlice("gateway-secret-tag", "gw", "gwc"),
					SNIs:    kong.StringSlice("example.com"),
					SNITags: map[string][]*string{"example.com": kong.StringSlice("gw", "gwc")},
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-1",
			},
		},
		{
			name: "SNI requested by two Gateway listeners on the same certificate inherits the tags of both",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-a"}, GatewayClass: []string{"gwc"}},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-b"}, GatewayClass: []string{"gwc"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:      new("certificate-1"),
					Cert:    new(string(crt1)),
					Key:     new(string(key1)),
					Tags:    kong.StringSlice("gw-a", "gw-b", "gwc"),
					SNIs:    kong.StringSlice("example.com"),
					SNITags: map[string][]*string{"example.com": kong.StringSlice("gw-a", "gw-b", "gwc")},
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
			},
		},
		{
			// The Ingress' certificate serves the hostname, so the SNI does not inherit the tags of a Gateway
			// whose certificate is not the one served for it.
			name: "SNI requested by an Ingress and a Gateway listener with different certificates stays with the Ingress' certificate",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
						Tags: kong.StringSlice("ingress-secret-tag"),
					},
					snis: []string{"example.com"},
				},
				{
					identifier: string(crt2) + string(key2),
					cert: kong.Certificate{
						ID:   new("certificate-2"),
						Cert: new(string(crt2)),
						Key:  new(string(key2)),
						Tags: kong.StringSlice("gateway-secret-tag"),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw"}, GatewayClass: []string{"gwc"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:   new("certificate-1"),
					Cert: new(string(crt1)),
					Key:  new(string(key1)),
					Tags: kong.StringSlice("ingress-secret-tag"),
					SNIs: kong.StringSlice("example.com"),
				},
				{
					ID:   new("certificate-2"),
					Cert: new(string(crt2)),
					Key:  new(string(key2)),
					Tags: kong.StringSlice("gateway-secret-tag", "gw", "gwc"),
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
				"certificate-2": "certificate-2",
			},
			sniConflictLogs: 1,
		},
		{
			// The tags of several Gateways come before the tags of their GatewayClasses, regardless of
			// which GatewayClass each Gateway belongs to.
			name: "certificate requested by Gateways of different GatewayClasses inherits all Gateways' tags first",
			certs: []certWrapper{
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-1"}, GatewayClass: []string{"gwc-a"}},
				},
				{
					identifier: string(crt1) + string(key1),
					cert: kong.Certificate{
						ID:   new("certificate-1"),
						Cert: new(string(crt1)),
						Key:  new(string(key1)),
					},
					snis:          []string{"example.com"},
					inheritedTags: util.InheritedTags{Gateway: []string{"gw-2"}, GatewayClass: []string{"gwc-b"}},
				},
			},
			mergedCerts: []kongstate.Certificate{
				{
					ID:      new("certificate-1"),
					Cert:    new(string(crt1)),
					Key:     new(string(key1)),
					Tags:    kong.StringSlice("gw-1", "gw-2", "gwc-a", "gwc-b"),
					SNIs:    kong.StringSlice("example.com"),
					SNITags: map[string][]*string{"example.com": kong.StringSlice("gw-1", "gw-2", "gwc-a", "gwc-b")},
				},
			},
			idToMergedID: certIDToMergedCertID{
				"certificate-1": "certificate-1",
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.ErrorLevel)
			mergedCerts, idToMergedID := mergeCerts(zapr.NewLogger(zap.New(core)), tc.certs)
			// sort certs by their IDs to make a stable order of the result merged certs.
			sort.SliceStable(mergedCerts, func(i, j int) bool {
				return *mergedCerts[i].ID < *mergedCerts[j].ID
			})
			require.Equal(t, tc.mergedCerts, mergedCerts)
			require.Equal(t, tc.idToMergedID, idToMergedID)
			require.Equal(t, tc.sniConflictLogs, logs.FilterMessageSnippet("Same SNI requested for multiple certs").Len())
		})
	}
}

func TestGetGatewayCerts_ListenerSet(t *testing.T) {
	secret := func(namespace, name string, uid k8stypes.UID) *corev1.Secret {
		// Every Secret holds distinct certificate material, so separate
		// certificates are kept apart when they serve the same SNI.
		certPEM, keyPEM := certificate.MustGenerateCertPEMFormat(
			certificate.WithKeyType(certificate.ECDSA),
			certificate.WithCommonName(namespace+"."+name),
		)
		return &corev1.Secret{
			Namespace: namespace, Name: name, UID: uid,
			Data: map[string][]byte{
				corev1.TLSCertKey:       certPEM,
				corev1.TLSPrivateKeyKey: keyPEM,
			},
		}
	}
	newGateway := func() *gwtypes.Gateway {
		return &gwtypes.Gateway{
			TypeMeta:  gwtypes.V1GatewayTypeMeta,
			Namespace: "infra", Name: "shared",
			Spec: gwtypes.GatewaySpec{
				AllowedListeners: &gwtypes.AllowedListeners{
					Namespaces: &gwtypes.ListenerNamespaces{From: new(gwtypes.NamespacesFromAll)},
				},
			},
		}
	}
	newSet := func(name string, created time.Time, hostname, secretName string, conditions ...metav1.Condition) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			TypeMeta:          gwtypes.ListenerSetTypeMeta,
			Namespace:         "team-a",
			Name:              name,
			Generation:        1,
			CreationTimestamp: metav1.NewTime(created),
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
				Listeners: []gwtypes.ListenerEntry{{
					Name:     "ls-https",
					Port:     443,
					Protocol: "HTTPS",
					Hostname: new(gwtypes.Hostname(hostname)),
					TLS: &gwtypes.GatewayTLSConfig{
						CertificateRefs: []gwtypes.SecretObjectReference{{Name: gwtypes.ObjectName(secretName)}},
					},
				}},
			},
			Status: gwtypes.ListenerSetStatus{
				Conditions: []metav1.Condition{{
					Type:               string(gwtypes.ListenerSetConditionAccepted),
					Status:             metav1.ConditionTrue,
					ObservedGeneration: 1,
				}},
				Listeners: []gwtypes.ListenerEntryStatus{{Name: "ls-https", Conditions: conditions}},
			},
		}
	}
	getCerts := func(t *testing.T, objs store.FakeObjects) (*Translator, []certWrapper) {
		t.Helper()
		storer, err := store.NewFakeStore(objs)
		require.NoError(t, err)
		tr := mustNewTranslator(t, storer)
		return tr, tr.getGatewayCerts(newInheritedTagResolver(tr.logger, tr.storer))
	}

	t.Run("HTTPS listener certificate is programmed", func(t *testing.T) {
		_, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{newGateway()},
			ListenerSets: []*gwtypes.ListenerSet{newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert")},
			Secrets:      []*corev1.Secret{secret("team-a", "a-cert", "11111111-1111-1111-1111-111111111111")},
		})

		require.Len(t, certs, 1)
		require.Equal(t, []string{"a.example.com"}, certs[0].snis)
		require.Equal(t, "11111111-1111-1111-1111-111111111111", *certs[0].cert.ID)
	})

	t.Run("more than one certificateRef is a translation failure", func(t *testing.T) {
		set := newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert")
		set.Spec.Listeners[0].TLS.CertificateRefs = append(set.Spec.Listeners[0].TLS.CertificateRefs,
			gwtypes.SecretObjectReference{Name: "b-cert"})
		tr, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{newGateway()},
			ListenerSets: []*gwtypes.ListenerSet{set},
		})

		require.Empty(t, certs)
		failures := tr.popTranslationFailures()
		require.Len(t, failures, 1)
		require.Equal(t,
			"ListenerSet team-a/ls listener ls-https has more than one certificateRef, it's not supported",
			failures[0].Message())
	})

	t.Run("a Gateway listener with more than one certificateRef names the Gateway", func(t *testing.T) {
		gw := newGateway()
		gw.Spec.Listeners = []gwtypes.Listener{{
			Name:     "https",
			Port:     443,
			Protocol: gwtypes.HTTPSProtocolType,
			TLS: &gwtypes.GatewayTLSConfig{CertificateRefs: []gwtypes.SecretObjectReference{
				{Name: "a-cert"}, {Name: "b-cert"},
			}},
		}}
		gw.Status.Listeners = []gwtypes.ListenerStatus{{Name: "https"}}
		tr, certs := getCerts(t, store.FakeObjects{Gateways: []*gwtypes.Gateway{gw}})

		require.Empty(t, certs)
		failures := tr.popTranslationFailures()
		require.Len(t, failures, 1)
		require.Equal(t,
			"Gateway infra/shared listener https has more than one certificateRef, it's not supported",
			failures[0].Message())
	})

	t.Run("cross-namespace Secret without a grant is a translation failure", func(t *testing.T) {
		set := newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert")
		set.Spec.Listeners[0].TLS.CertificateRefs[0].Namespace = new(gwtypes.Namespace("certs"))
		newGrant := func(fromKind gwtypes.Kind, fromNamespace string) *gwtypes.ReferenceGrant {
			return &gwtypes.ReferenceGrant{
				Namespace: "certs", Name: "grant",
				Spec: gwtypes.ReferenceGrantSpec{
					From: []gwtypes.ReferenceGrantFrom{{
						Group:     gwtypes.Group(gwtypes.GroupName),
						Kind:      fromKind,
						Namespace: gwtypes.Namespace(fromNamespace),
					}},
					To: []gwtypes.ReferenceGrantTo{{Group: "", Kind: "Secret"}},
				},
			}
		}

		t.Run("grant from the Gateway is not enough", func(t *testing.T) {
			tr, certs := getCerts(t, store.FakeObjects{
				Gateways:        []*gwtypes.Gateway{newGateway()},
				ListenerSets:    []*gwtypes.ListenerSet{set},
				Secrets:         []*corev1.Secret{secret("certs", "a-cert", "22222222-2222-2222-2222-222222222222")},
				ReferenceGrants: []*gwtypes.ReferenceGrant{newGrant(gwtypes.KindGateway, "infra")},
			})

			require.Empty(t, certs)
			failures := tr.popTranslationFailures()
			require.Len(t, failures, 1)
			require.Equal(t, "ls", failures[0].CausingObjects()[0].GetName())
			require.Equal(t,
				"ListenerSet listener team-a/ls references Secret certs/a-cert without a ReferenceGrant",
				failures[0].Message())
		})

		t.Run("grant from the ListenerSet allows the Secret", func(t *testing.T) {
			tr, certs := getCerts(t, store.FakeObjects{
				Gateways:        []*gwtypes.Gateway{newGateway()},
				ListenerSets:    []*gwtypes.ListenerSet{set},
				Secrets:         []*corev1.Secret{secret("certs", "a-cert", "22222222-2222-2222-2222-222222222222")},
				ReferenceGrants: []*gwtypes.ReferenceGrant{newGrant(gwtypes.KindListenerSet, "team-a")},
			})

			require.Empty(t, tr.popTranslationFailures())
			require.Len(t, certs, 1)
			require.Equal(t, "22222222-2222-2222-2222-222222222222", *certs[0].cert.ID)
		})
	})

	t.Run("Gateway that does not allow the set yields no certificate", func(t *testing.T) {
		gw := newGateway()
		gw.Spec.AllowedListeners.Namespaces.From = new(gwtypes.NamespacesFromNone)
		tr, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{gw},
			ListenerSets: []*gwtypes.ListenerSet{newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert")},
			Secrets:      []*corev1.Secret{secret("team-a", "a-cert", "11111111-1111-1111-1111-111111111111")},
		})

		require.Empty(t, certs)
		require.Empty(t, tr.popTranslationFailures())
	})

	t.Run("conflicted listener yields no certificate", func(t *testing.T) {
		conflicted := metav1.Condition{Type: string(gwtypes.ListenerConditionConflicted), Status: metav1.ConditionTrue}
		_, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{newGateway()},
			ListenerSets: []*gwtypes.ListenerSet{newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert", conflicted)},
			Secrets:      []*corev1.Secret{secret("team-a", "a-cert", "11111111-1111-1111-1111-111111111111")},
		})

		require.Empty(t, certs)
	})

	t.Run("a Gateway certificate wins over a set certificate for the same SNI", func(t *testing.T) {
		gw := newGateway()
		gw.Spec.Listeners = []gwtypes.Listener{{
			Name:     "gw-https",
			Port:     443,
			Protocol: "HTTPS",
			Hostname: new(gwtypes.Hostname("a.example.com")),
			TLS: &gwtypes.GatewayTLSConfig{
				CertificateRefs: []gwtypes.SecretObjectReference{{Name: "gw-cert"}},
			},
		}}
		gw.Status.Listeners = []gwtypes.ListenerStatus{{Name: "gw-https"}}
		tr, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{gw},
			ListenerSets: []*gwtypes.ListenerSet{newSet("ls", time.Unix(100, 0), "a.example.com", "a-cert")},
			Secrets: []*corev1.Secret{
				secret("infra", "gw-cert", "33333333-3333-3333-3333-333333333333"),
				secret("team-a", "a-cert", "11111111-1111-1111-1111-111111111111"),
			},
		})

		merged, _ := mergeCerts(tr.logger, certs)
		served := certificateIDForSNI(t, merged, "a.example.com")
		require.Equal(t, "33333333-3333-3333-3333-333333333333", served)
	})

	t.Run("the older set wins for the same SNI", func(t *testing.T) {
		older := newSet("older", time.Unix(100, 0), "a.example.com", "older-cert")
		newer := newSet("newer", time.Unix(200, 0), "a.example.com", "newer-cert")
		tr, certs := getCerts(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{newGateway()},
			ListenerSets: []*gwtypes.ListenerSet{newer, older},
			Secrets: []*corev1.Secret{
				secret("team-a", "older-cert", "44444444-4444-4444-4444-444444444444"),
				secret("team-a", "newer-cert", "55555555-5555-5555-5555-555555555555"),
			},
		})

		merged, _ := mergeCerts(tr.logger, certs)
		served := certificateIDForSNI(t, merged, "a.example.com")
		require.Equal(t, "44444444-4444-4444-4444-444444444444", served)
	})
}

// certificateIDForSNI returns the ID of the merged certificate serving sni.
func certificateIDForSNI(t *testing.T, certs []kongstate.Certificate, sni string) string {
	t.Helper()
	for _, cert := range certs {
		for _, name := range cert.SNIs {
			if name != nil && *name == sni {
				return *cert.ID
			}
		}
	}
	t.Fatalf("no certificate serves SNI %q", sni)
	return ""
}
