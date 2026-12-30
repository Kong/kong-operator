package ops

import (
	"reflect"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

// TestGeneratedEntitySyncHashesPerType pins the canonical payload and
// representation hashes of the entities whose update is generated with
// ops.skipUnchangedUpdates. Like TestEntitySyncHashesPerType, it fails when an
// sdk-konnect-go upgrade or a canonicalization change alters the serialized
// request or representation of a generated entity.
//
// The samples are produced by reflection from the SDK types, so every field of
// the request and representation takes part in the hash without a hand-written
// fixture per SDK version.
func TestGeneratedEntitySyncHashesPerType(t *testing.T) {
	const (
		scope = "scope-id"
		id    = "entity-id"
	)

	testCases := []struct {
		name        string
		entity      any
		payload     any
		wrapPayload func(any) any
		repr        any
		golden      generatedHashes
	}{
		{
			name:    "AIGatewayAgent",
			entity:  &aiconfigurationv1alpha1.AIGatewayAgent{},
			payload: &sdkkonnectcomp.UpdateAIGatewayAgentRequest{},
			repr:    &sdkkonnectcomp.AIGatewayAgent{},
			golden: generatedHashes{
				payload:      "sha256:47c57dc9c4e9fec1d8f5d0188e17762ce5504a9f2f4d9a0009ba3c37fedc21fd",
				repr:         "sha256:51c60e01dc69400edde61f098d20e51a1542a1e2d2129fb30da5236d8aa172a3",
				keyedPayload: "hmac-sha256:9f8e6a958750af19bf0c09fee73d3b8e9c9207b42514d5d6c3b0127d7d1f0c38",
				keyedRepr:    "hmac-sha256:91e9d307487b44c6838112b2dcbf13937ca0397a6348e80350db63ddcb012ccc",
			},
		},
		{
			name:    "AIGatewayAuthStrategy",
			entity:  &aiconfigurationv1alpha1.AIGatewayAuthStrategy{},
			payload: &sdkkonnectcomp.UpdateAIGatewayAuthStrategyRequest{},
			repr:    &sdkkonnectcomp.AIGatewayAuthStrategy{},
			golden: generatedHashes{
				payload:      "sha256:ef549f39e3684d0ecfc59d8f7b6f5939750f7930bc31895e9f255b51114b4bed",
				repr:         "sha256:1d8021922e350d21353ce60ddeefdad365b3b9e4d38110ead423bdb708cbe910",
				keyedPayload: "hmac-sha256:391d143381c42d1123440eb354d575326b0fa96dd900d968922bf23aab977a36",
				keyedRepr:    "hmac-sha256:7c7833b06a660bc36e8440d5f9e84794cfae45561a7e924d7f23ba75248ad5ae",
			},
		},
		{
			name:    "AIGatewayCACertificate",
			entity:  &aiconfigurationv1alpha1.AIGatewayCACertificate{},
			payload: &sdkkonnectcomp.UpdateAIGatewayCACertificateRequest{},
			repr:    &sdkkonnectcomp.AIGatewayCACertificate{},
			golden: generatedHashes{
				payload:      "sha256:303021274351f3ba46554c77094a453d36f9471842cbbf2d7eee1e6619cf5f26",
				repr:         "sha256:5ae1eec74ba36cbf7c4044eed3a74906f0614c66265fbecc588f18b89dd331a0",
				keyedPayload: "hmac-sha256:17e198b3ced3a02bcfd4bf30670e54e55f957c565dc118dbd28171fa72f10821",
				keyedRepr:    "hmac-sha256:3a170ec4ef52f19c75172cb7ecc489d4e8fb8e27c06e79114b15afb76cf93d12",
			},
		},
		{
			name:    "AIGatewayCertificate",
			entity:  &aiconfigurationv1alpha1.AIGatewayCertificate{},
			payload: &sdkkonnectcomp.UpdateAIGatewayCertificateRequest{},
			repr:    &sdkkonnectcomp.AIGatewayCertificate{},
			golden: generatedHashes{
				payload:      "sha256:ae854a9b69a5a81fe366c0eaf6a8b090024be271e70ff9a8c86abbbed3d33800",
				repr:         "sha256:d85852bc94ce7347fe0260d375ec7e6ff3108fb18a2a8a0794553f83bfdfbb35",
				keyedPayload: "hmac-sha256:a42453580511c2a5f2836d184345f1cb5b6f84e1efb0e0915e467f9f351321e1",
				keyedRepr:    "hmac-sha256:5c0ba3144747ba7bc533fff0ffaf54013c206a76861fd04d0247a5f97e401463",
			},
		},
		{
			name:    "AIGatewayConsumer",
			entity:  &aiconfigurationv1alpha1.AIGatewayConsumer{},
			payload: &sdkkonnectcomp.UpdateAIGatewayConsumerRequest{},
			repr:    &sdkkonnectcomp.AIGatewayConsumer{},
			// The generated update sends the request wrapped with the resolved
			// consumer group membership, so the persisted hash covers both.
			wrapPayload: func(req any) any {
				return syncPayloadWithAssociations{
					Request: req,
					Associations: map[string]any{
						"ConsumerGroups": aiGatewayConsumerGroupsSyncState{
							Names: []string{"group-b", "group-a"},
							Invalid: []invalidAIGatewayConsumerGroupRef{{
								Name:   "missing-group",
								Reason: "not found",
							}},
						},
					},
				}
			},
			golden: generatedHashes{
				payload: "sha256:e64de77b319aa49fb0e6c852f80a80e4612786e7a3503b575e713abcf68c00ff",
				repr:    "sha256:b2559329fd9c07f47a6869b6f9095aa97ddec68a1b2d4d64345430b0cb610dee",
			},
		},
		{
			name:    "AIGatewayConsumerGroup",
			entity:  &aiconfigurationv1alpha1.AIGatewayConsumerGroup{},
			payload: &sdkkonnectcomp.UpdateAIGatewayConsumerGroupRequest{},
			repr:    &sdkkonnectcomp.AIGatewayConsumerGroup{},
			golden: generatedHashes{
				payload: "sha256:c023694ef557f50e2ce3152eab1c6286b4d78b86c1e3542375073e84473cbafd",
				repr:    "sha256:9db31d7e3dda9d559c3909860c12d46d7c21ff1db4ba61c54763147a0bb3062a",
			},
		},
		{
			name:    "AIGatewayCustomPolicy",
			entity:  &aiconfigurationv1alpha1.AIGatewayCustomPolicy{},
			payload: &sdkkonnectcomp.UpdateAIGatewayCustomPolicyRequest{},
			repr:    &sdkkonnectcomp.AIGatewayCustomPolicy{},
			golden: generatedHashes{
				payload: "sha256:89c0ddfc3af239dbd5b6c2237bff94431599cc6aa4d01431870a4d9b7bf15626",
				repr:    "sha256:1e1b34b293b1ea289cd71e64c01a4a246f6f8415814c09da1c9cc4b3ff858bc1",
			},
		},
		{
			name:    "AIGatewayDatastore",
			entity:  &aiconfigurationv1alpha1.AIGatewayDatastore{},
			payload: &sdkkonnectcomp.UpdateAIGatewayDatastoreRequest{},
			repr:    &sdkkonnectcomp.AIGatewayDatastore{},
			golden: generatedHashes{
				payload:      "sha256:38c840e777912e07ed73920e0d7b08730a6ccb75763a9532d1e8ddb2805a7722",
				repr:         "sha256:d074a5ccbbe48932df88c6e076a3c54977203f97f6a78f0bf73f89b694490e8e",
				keyedPayload: "hmac-sha256:94badd5dbad9d1bfcaa465ab7b369a6ff1d79ac04e56fc9f8dd98267fccb2c21",
				keyedRepr:    "hmac-sha256:082f8692da23f9c7e164785873833aae905d5ab9c095cde52bf0387db83ad584",
			},
		},
		{
			name:    "AIGatewayMCPServer",
			entity:  &aiconfigurationv1alpha1.AIGatewayMCPServer{},
			payload: &sdkkonnectcomp.UpdateAIGatewayMCPServerRequest{},
			repr:    &sdkkonnectcomp.AIGatewayMCPServer{},
			golden: generatedHashes{
				payload:      "sha256:c20196da3e467f1bbb8fc063ff97c9440f925e3d94348c54171c382965f5b4e5",
				repr:         "sha256:74762f714363f29a4caee6a286c592abe663d39d9d0ba61baa9777d384647f3e",
				keyedPayload: "hmac-sha256:7c3765813e063cfe66f90953d8f92d03a7f0cdd1bed049af3198b68100f8dad9",
				keyedRepr:    "hmac-sha256:0f4205ae6cf3bdec2c3b50478f44c64505c376960fa37b9626fdca5f57cc4542",
			},
		},
		{
			name:    "AIGatewayModel",
			entity:  &aiconfigurationv1alpha1.AIGatewayModel{},
			payload: &sdkkonnectcomp.UpdateAIGatewayModelRequest{},
			repr:    &sdkkonnectcomp.AIGatewayModel{},
			golden: generatedHashes{
				payload:      "sha256:c87cc0016a2d75b77fd52823515e4b8837c4fc4c28559d223f95a79087343069",
				repr:         "sha256:9301ec589741b63e71ec7e0164b4ed11f4ac960dee5e346581cbf64f09c92a08",
				keyedPayload: "hmac-sha256:e5275afc09646a267dca2c42084773f34d74603fe54277b5302ba17a0107d5e5",
				keyedRepr:    "hmac-sha256:dfd635b0b560dfff6416ae6a92533b0300f9d7956c52cb3e00eba3b37b9e7f9d",
			},
		},
		{
			name:    "AIGatewayModelProvider",
			entity:  &aiconfigurationv1alpha1.AIGatewayModelProvider{},
			payload: &sdkkonnectcomp.UpdateAIGatewayModelProviderRequest{},
			repr:    &sdkkonnectcomp.AIGatewayModelProvider{},
			golden: generatedHashes{
				payload:      "sha256:aecab61b5ac58bdcbf64813a15f6fde008bbe66def6b859bccb02f40e378b564",
				repr:         "sha256:70126e5aa0c69abf39d2c9e78a25141f14fced0541f728dc76787c1022595443",
				keyedPayload: "hmac-sha256:6e3fd1ea7ce37110d3d3c4c1894bff3fd56b3fa7fd038c6a7d04a5e6f9d717c5",
				keyedRepr:    "hmac-sha256:80cf2408604af3686b1b64896ed89bf8b2fba02da87f15a527a6d42813ab7be1",
			},
		},
		{
			name:    "AIGatewayPolicy",
			entity:  &aiconfigurationv1alpha1.AIGatewayPolicy{},
			payload: &sdkkonnectcomp.UpdateAIGatewayPolicyRequest{},
			repr:    &sdkkonnectcomp.AIGatewayPolicy{},
			golden: generatedHashes{
				payload:      "sha256:f705920293d3107a7c177f868126ca743b0bdf0a36066bdb965dfc9acbcba8fe",
				repr:         "sha256:cc9ebd6c225fe0bad49e077e86d55498985d111cbbc98ed33d80a173e0f69e4c",
				keyedPayload: "hmac-sha256:1dee3892e533ebb6cfe37ad74a2a2994631f0209a101db655c2962306c1670c8",
				keyedRepr:    "hmac-sha256:fcdee1e49f646a009de6f34ea65ab6f32c511efb0a6104db742e4fcd800e301b",
			},
		},
		{
			name:    "AIGatewaySNI",
			entity:  &aiconfigurationv1alpha1.AIGatewaySNI{},
			payload: &sdkkonnectcomp.UpdateAIGatewaySNIRequest{},
			repr:    &sdkkonnectcomp.AIGatewaySNI{},
			golden: generatedHashes{
				payload: "sha256:2cc8b700c18460b9c64aa3995148d9865748ddaa02e5ce1f66835cf855ff8c5e",
				repr:    "sha256:b12dc673f10d577d482fa3f0bcd3203b95d5c6665188d29678c08a180fe06eff",
			},
		},
		{
			name:    "AIGatewayVault",
			entity:  &aiconfigurationv1alpha1.AIGatewayVault{},
			payload: &sdkkonnectcomp.UpdateAIGatewayVaultRequest{},
			repr:    &sdkkonnectcomp.AIGatewayVault{},
			golden: generatedHashes{
				payload:      "sha256:7827427c34f6e284e25ec167c378347fa8876423c99896c28a086e04b494d1ea",
				repr:         "sha256:9cde914ba0168de13f7a3b53709f8d9362a2de8d67cc4ff6f8f0081b09e6dbdc",
				keyedPayload: "hmac-sha256:9842790a42540d071fa3b1bbe770c2ad004ce83865582953aa33311d67251afe",
				keyedRepr:    "hmac-sha256:56d23f90187e39f00bd692314a747a4f656452f783ad4a785c3133babe4177f1",
			},
		},
		{
			name:    "EventGatewayBackendCluster",
			entity:  &configurationv1alpha1.EventGatewayBackendCluster{},
			payload: &sdkkonnectcomp.UpdateBackendClusterRequest{},
			repr:    &sdkkonnectcomp.BackendCluster{},
			golden: generatedHashes{
				payload:      "sha256:5fb78443b42e8a506fd9db4d9554d692c48e7d897eb5290e9b5bb1215d35b401",
				repr:         "sha256:1dff78969e47633f1b8c293e714bcc9bc287fa3ae4e95b861fa2c976e128c693",
				keyedPayload: "hmac-sha256:e43aa0ba31fac1336b6d12e4e08dbb3e0a47857398894e6fc87e08ca6809954b",
				keyedRepr:    "hmac-sha256:71c1f2d5bb25e9c92b4049125923adbf23a399575a15d32c7fe109b9c4caf028",
			},
		},
		{
			name:    "EventGatewayListener",
			entity:  &configurationv1alpha1.EventGatewayListener{},
			payload: &sdkkonnectcomp.UpdateEventGatewayListenerRequest{},
			repr:    &sdkkonnectcomp.EventGatewayListener{},
			golden: generatedHashes{
				payload: "sha256:c0042d8286f72df19d8bb9fecdd8a0b06c9e5455abdf0e943f02463045962854",
				repr:    "sha256:9d7ccf05c9a1c3eccc6e662c78565dddca2a36ce4e5f4f3143dfbf88633dd60a",
			},
		},
		{
			name:    "EventGatewaySchemaRegistry",
			entity:  &configurationv1alpha1.EventGatewaySchemaRegistry{},
			payload: &sdkkonnectops.UpdateEventGatewaySchemaRegistryRequest{},
			repr:    &sdkkonnectcomp.SchemaRegistry{},
			golden: generatedHashes{
				payload:      "sha256:93393022045988bfc347443c1fe015c2005f17f8b82f29ffcc4f16edbca903d6",
				repr:         "sha256:0bad7693b484a926588f36bb9655439a881207217dffe6ee85690a734ac96ea0",
				keyedPayload: "hmac-sha256:ed076afc47da99f3f32ea16cc5c43e41e1dc10fe41253fa7fa196172db38954b",
				keyedRepr:    "hmac-sha256:6fa2f162842c4baf6baecd6f3b2f3fc64a19773a01b47866f5c584e7a7a0dd18",
			},
		},
		{
			name:    "EventGatewayTLSTrustBundle",
			entity:  &configurationv1alpha1.EventGatewayTLSTrustBundle{},
			payload: &sdkkonnectops.UpdateEventGatewayTLSTrustBundleRequest{},
			repr:    &sdkkonnectcomp.TLSTrustBundle{},
			golden: generatedHashes{
				payload:      "sha256:43a350f9c04f091df0aa3054add159852db28c9c399a59a210fc35583a51830e",
				repr:         "sha256:f4bfb9862ddcf66a5be728ad20cfad3d82c3803017d9d4618113e7422a56875f",
				keyedPayload: "hmac-sha256:b30e34b8c09f54ef44816dbc4d849e3282b8533ec53d3e8e387948f9be11d42d",
				keyedRepr:    "hmac-sha256:fb0787ce44aa85e03bdba3fbad3ed7ae6788f1f311b16dda3d28ecb0f742cf46",
			},
		},
		{
			name:    "EventGatewayVirtualCluster",
			entity:  &configurationv1alpha1.EventGatewayVirtualCluster{},
			payload: &sdkkonnectcomp.UpdateVirtualClusterRequest{},
			repr:    &sdkkonnectcomp.VirtualCluster{},
			golden: generatedHashes{
				payload: "sha256:6d10db93e3c797f6be24ca59bcd4ea7b7a59043c9d49c5edc9b61d69c191bd51",
				repr:    "sha256:b1100885ed71c73e73eb7a16c04bc4edac30bf7a77b99a4b843cbe327ad5032c",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			payload := sampleSDKValue(reflect.TypeOf(tc.payload), "marker", 0).Interface()
			if tc.wrapPayload != nil {
				payload = tc.wrapPayload(payload)
			}
			repr := sampleSDKValue(reflect.TypeOf(tc.repr), "marker", 0)

			hasher := syncHasher{}
			payloadHash, err := entityPayloadHash(hasher, scope, id, payload)
			require.NoError(t, err)
			reprHash, err := representationHash(hasher, repr.Interface())
			require.NoError(t, err)

			got := generatedHashes{
				payload: payloadHash.String(),
				repr:    reprHash.String(),
			}
			if isSecretBearingSyncEntity(tc.entity) {
				keyed := syncHasher{key: new(testSyncHashKey(t))}
				keyedPayload, err := entityPayloadHash(keyed, scope, id, payload)
				require.NoError(t, err)
				keyedRepr, err := representationHash(keyed, repr.Interface())
				require.NoError(t, err)
				got.keyedPayload = keyedPayload.format(true)
				got.keyedRepr = keyedRepr.format(true)
			}

			require.NotEmpty(t, tc.golden.payload, "missing golden payload hash")
			require.NotEmpty(t, tc.golden.repr, "missing golden representation hash")
			assert.Equal(t, tc.golden, got, "golden sync hashes changed for %s", tc.name)
		})
	}

	// The generated secret-bearing classification comes from dataSources in
	// crd-from-oas/config.yaml, so these two must agree.
	assert.True(t, isSecretBearingSyncEntity(&aiconfigurationv1alpha1.AIGatewayAuthStrategy{}))
	assert.False(t, isSecretBearingSyncEntity(&aiconfigurationv1alpha1.AIGatewayConsumer{}))
}

type generatedHashes struct {
	payload      string
	repr         string
	keyedPayload string
	keyedRepr    string
}

// sampleSDKValue returns a deterministic non-zero sample of t, so that every
// serialized field of the SDK type participates in the golden hash.
func sampleSDKValue(t reflect.Type, marker string, depth int) reflect.Value {
	if t == nil || depth > 16 {
		return reflect.Value{}
	}
	switch t.Kind() {
	case reflect.Pointer:
		v := reflect.New(t.Elem())
		s := sampleSDKValue(t.Elem(), marker, depth+1)
		if s.IsValid() {
			v.Elem().Set(s)
		}
		return v
	case reflect.Interface:
		return reflect.Zero(t)
	case reflect.Struct:
		v := reflect.New(t).Elem()
		for i := range t.NumField() {
			f := t.Field(i)
			if f.PkgPath != "" {
				continue
			}
			if f.Tag.Get("json") == "-" {
				continue
			}
			s := sampleSDKValue(f.Type, marker, depth+1)
			if s.IsValid() {
				v.Field(i).Set(s)
			}
		}
		return v
	case reflect.Slice:
		v := reflect.MakeSlice(t, 1, 1)
		s := sampleSDKValue(t.Elem(), marker, depth+1)
		if s.IsValid() {
			v.Index(0).Set(s)
		}
		return v
	case reflect.Map:
		v := reflect.MakeMap(t)
		s := sampleSDKValue(t.Elem(), marker, depth+1)
		if s.IsValid() {
			v.SetMapIndex(reflect.ValueOf("key").Convert(t.Key()), s)
		}
		return v
	case reflect.String:
		return reflect.ValueOf(marker).Convert(t)
	case reflect.Bool:
		return reflect.ValueOf(true).Convert(t)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return reflect.ValueOf(int64(42)).Convert(t)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return reflect.ValueOf(uint64(42)).Convert(t)
	case reflect.Float32, reflect.Float64:
		return reflect.ValueOf(1.5).Convert(t)
	default:
		return reflect.Zero(t)
	}
}
