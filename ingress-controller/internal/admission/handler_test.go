package admission

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/annotations"
	ctrlref "github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/reference"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/labels"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/logging"
)

var (
	secretTypeMeta = metav1.TypeMeta{
		APIVersion: "v1",
		Kind:       "Secret",
	}
	kongPluginTypeMeta = metav1.TypeMeta{
		APIVersion: configurationv1.GroupVersion.String(),
		Kind:       "KongPlugin",
	}
	kongClusterPluginTypeMeta = metav1.TypeMeta{
		APIVersion: configurationv1.GroupVersion.String(),
		Kind:       "KongClusterPlugin",
	}
)

func TestHandleService(t *testing.T) {
	tests := []struct {
		name         string
		resource     corev1.Service
		validator    KongHTTPValidator
		wantWarnings []string
		wantMessage  string
		isAllowed    bool
	}{
		{
			name: "has kongingress annotation",
			resource: corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
					Annotations: map[string]string{
						annotations.AnnotationPrefix + annotations.ConfigurationKey: "test",
					},
				},
			},

			wantWarnings: []string{
				fmt.Sprintf(serviceWarning, annotations.AnnotationPrefix+annotations.ConfigurationKey,
					configurationv1beta1.KongUpstreamPolicyAnnotationKey),
			},
			isAllowed: true,
		},
		{
			name: "has upstream policy annotation",
			resource: corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
					Annotations: map[string]string{
						annotations.AnnotationPrefix + configurationv1beta1.KongUpstreamPolicyAnnotationKey: "test",
					},
				},
			},
			isAllowed: true,
		},
		{
			name: "passes when many plugins of the same type are attached",
			resource: corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
					Annotations: map[string]string{
						annotations.AnnotationPrefix + annotations.PluginsKey: "plugin1, plugin2, plugin3",
					},
				},
			},
			validator: KongHTTPValidator{
				ManagerClient: func() client.Client {
					scheme := runtime.NewScheme()
					require.NoError(t, configurationv1.AddToScheme(scheme))
					fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
						&configurationv1.KongPlugin{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "plugin1",
								Namespace: "default",
							},
							PluginName: "foo",
						},
						&configurationv1.KongPlugin{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "plugin2",
								Namespace: "default",
							},
							PluginName: "bar",
						},
						&configurationv1.KongPlugin{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "plugin3",
								Namespace: "default",
							},
							PluginName: "foo",
						},
					).Build()
					return fakeClient
				}(),
			},
			isAllowed: true,
		},
		{
			name: "pass when many valid plugins are attached",
			resource: corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
					Annotations: map[string]string{
						annotations.AnnotationPrefix + annotations.PluginsKey:       "plugin1, plugin2, plugin3",
						annotations.AnnotationPrefix + annotations.ConfigurationKey: "test",
					},
				},
			},
			validator: KongHTTPValidator{
				ManagerClient: func() client.Client {
					scheme := runtime.NewScheme()
					require.NoError(t, configurationv1.AddToScheme(scheme))
					fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
						&configurationv1.KongPlugin{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "plugin1",
								Namespace: "default",
							},
							PluginName: "foo",
						},
						&configurationv1.KongPlugin{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "plugin2",
								Namespace: "default",
							},
							PluginName: "bar",
						},
					).Build()
					return fakeClient
				}(),
			},
			isAllowed: true,
			wantWarnings: []string{
				fmt.Sprintf(serviceWarning, annotations.AnnotationPrefix+annotations.ConfigurationKey,
					configurationv1beta1.KongUpstreamPolicyAnnotationKey),
			},
		},
	}
	for _, tt := range tests {
		resource := tt.resource
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.resource)
			require.NoError(t, err)
			request := admissionv1.AdmissionRequest{
				Object: runtime.RawExtension{
					Object: &resource,
					Raw:    raw,
				},
			}
			handler := RequestHandler{
				validators: map[string]KongValidator{"test": tt.validator},
				Logger:     logr.Discard(),
			}

			responseBuilder := NewResponseBuilder(k8stypes.UID(""))

			got, err := handler.handleService(request, responseBuilder)
			require.NoError(t, err)
			require.Equal(t, tt.isAllowed, got.Allowed)
			require.Equal(t, tt.wantWarnings, got.Warnings)
			require.Equal(t, tt.wantMessage, got.Result.Message)
		})
	}
}

func TestHandleSecret(t *testing.T) {
	testCases := []struct {
		name             string
		secret           *corev1.Secret
		referrers        []client.Object
		validatorOK      bool
		validatorMessage string
		validatorError   error
		expectAllowed    bool
		expectStatusCode int32
		expectMessage    string
		expectError      bool
	}{
		{
			name: "secret used as a credential and passes the validation of credential",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "credential-0",
					Labels: map[string]string{
						"konghq.com/credential": "basic-auth",
					},
				},
				Data: map[string][]byte{
					"username": []byte("user"),
					"password": []byte("password"),
				},
			},
			validatorOK:   true,
			expectAllowed: true,
		},
		{
			name: "secret used as credential and fails the validation of credential",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "credential-1",
					Labels: map[string]string{
						"konghq.com/credential": "basic-auth",
					},
				},
				Data: map[string][]byte{
					"username": []byte("user"),
					"password": []byte("password"),
				},
			},
			validatorOK:      false,
			validatorMessage: "invalid credential",
			expectAllowed:    false,
			expectStatusCode: http.StatusBadRequest,
			expectMessage:    "invalid credential",
		},
		{
			name: "secret with not supported type of credential is ignored",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "credential-0",
					Labels: map[string]string{
						"konghq.com/credential": "whatever-credential",
					},
				},
				Data: map[string][]byte{
					"username": []byte("user"),
					"password": []byte("password"),
				},
			},
			validatorOK:   true,
			expectAllowed: true,
		},
		{
			name: "secret used as KongPlugin config and KongClusterPlugin and passes validation of both CRDs",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "plugin-conf",
					Labels: map[string]string{
						labels.ValidateLabel: "plugin",
					},
				},
			},
			referrers: []client.Object{
				&configurationv1.KongPlugin{
					TypeMeta: kongPluginTypeMeta,
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "default",
						Name:      "plugin-0",
					},
					PluginName: "test-plugin",
				},
				&configurationv1.KongClusterPlugin{
					TypeMeta: kongClusterPluginTypeMeta,
					ObjectMeta: metav1.ObjectMeta{
						Name: "cluster-plugin-0",
						Labels: map[string]string{
							labels.ValidateLabel: "plugin",
						},
					},
					PluginName: "test-plugin",
				},
			},
			validatorOK:   true,
			expectAllowed: true,
		},
		{
			name: "secret used as KongPlugin config and fails validation of KongPlugin",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "plugin-conf",
					Labels: map[string]string{
						labels.ValidateLabel: "plugin",
					},
				},
			},
			referrers: []client.Object{
				&configurationv1.KongPlugin{
					TypeMeta: kongPluginTypeMeta,
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "default",
						Name:      "plugin-0",
					},
					PluginName: "test-plugin",
				},
			},
			validatorOK:      false,
			validatorMessage: "invalid KongPlugin",
			expectAllowed:    false,
			expectStatusCode: http.StatusBadRequest,
			expectMessage:    "Change on secret will generate invalid configuration for KongPlugin default/plugin-0: invalid KongPlugin",
		},
		{
			name: "secret used as KongClusterPlugin config and fails validation of KongClusterPlugin",
			secret: &corev1.Secret{
				TypeMeta: secretTypeMeta,
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "plugin-conf",
					Labels: map[string]string{
						labels.ValidateLabel: "plugin",
					},
				},
			},
			referrers: []client.Object{
				&configurationv1.KongClusterPlugin{
					TypeMeta: kongClusterPluginTypeMeta,
					ObjectMeta: metav1.ObjectMeta{
						Name: "cluster-plugin-0",
					},
					PluginName: "test-plugin",
				},
			},
			validatorOK:      false,
			validatorMessage: "invalid KongClusterPlugin",
			expectAllowed:    false,
			expectStatusCode: http.StatusBadRequest,
			expectMessage:    "Change on secret will generate invalid configuration for KongClusterPlugin cluster-plugin-0: invalid KongClusterPlugin",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logger := testr.NewWithOptions(t, testr.Options{Verbosity: logging.DebugLevel})
			validator := KongFakeValidator{
				ReferenceIndexers: ctrlref.NewCacheIndexers(logger),
				Result:            tc.validatorOK,
				Message:           tc.validatorMessage,
				Error:             tc.validatorError,
			}
			for _, obj := range tc.referrers {
				err := validator.ReferenceIndexers.SetObjectReference(obj, tc.secret)
				require.NoError(t, err)
			}

			raw, err := json.Marshal(tc.secret)
			require.NoError(t, err)
			request := admissionv1.AdmissionRequest{
				Object: runtime.RawExtension{
					Object: tc.secret,
					Raw:    raw,
				},
				Operation: admissionv1.Update,
			}

			handler := RequestHandler{
				validators: map[string]KongValidator{"test": validator},
				Logger:     logger,
			}

			responseBuilder := NewResponseBuilder(k8stypes.UID(""))
			got, err := handler.handleSecret(t.Context(), request, responseBuilder)
			if tc.expectError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expectAllowed, got.Allowed, "should return expected result of allowed")
			require.Equal(t, tc.expectStatusCode, got.Result.Code)
			if len(tc.expectMessage) > 0 {
				require.Contains(t, got.Result.Message, tc.expectMessage)
			}
		})
	}
}

func TestDispatchValidationPrefersReadyValidator(t *testing.T) {
	ready := KongFakeValidator{Message: "ready"}
	notReady := KongFakeValidator{Message: "not ready", NotReady: true}
	readyOtherClass := KongFakeValidator{Message: "ready, other ingress class", NoClassMatch: true}

	dispatchers := map[string]struct {
		dispatch     func(*RequestHandler) (KongValidator, bool)
		matchesClass bool
	}{
		"no matcher": {
			dispatch: func(h *RequestHandler) (KongValidator, bool) { return h.dispatchValidationNoMatcher() },
		},
		"ingress class": {
			dispatch: func(h *RequestHandler) (KongValidator, bool) {
				return h.dispatchValidationIngressClassMatcher(metav1.ObjectMeta{})
			},
			matchesClass: true,
		},
		"ingress": {
			dispatch: func(h *RequestHandler) (KongValidator, bool) {
				return h.dispatchValidationForIngress(netv1.Ingress{})
			},
			matchesClass: true,
		},
		"custom entity": {
			dispatch: func(h *RequestHandler) (KongValidator, bool) {
				return h.dispatchValidationForCustomEntity(configurationv1alpha1.KongCustomEntity{})
			},
			matchesClass: true,
		},
	}

	for name, d := range dispatchers {
		t.Run(name, func(t *testing.T) {
			h := &RequestHandler{validators: map[string]KongValidator{"a": notReady, "b": ready, "c": notReady}}
			// Map iteration order is random, so pick several times.
			for range 50 {
				v, ok := d.dispatch(h)
				require.True(t, ok)
				require.Equal(t, ready, v)
			}

			h = &RequestHandler{validators: map[string]KongValidator{"a": notReady}}
			v, ok := d.dispatch(h)
			require.True(t, ok)
			require.Equal(t, notReady, v, "falls back to a not ready validator when no other exists")

			_, ok = d.dispatch(&RequestHandler{})
			require.False(t, ok)

			if d.matchesClass {
				h = &RequestHandler{validators: map[string]KongValidator{"a": readyOtherClass, "b": notReady}}
				for range 50 {
					v, ok := d.dispatch(h)
					require.True(t, ok)
					require.Equal(t, notReady, v, "a ready validator for another ingress class is never picked")
				}
			}
		})
	}
}

func TestHandlePluginsWithMultipleValidators(t *testing.T) {
	var (
		accepts         = KongFakeValidator{Result: true}
		rejects         = KongFakeValidator{Message: "rejected by ready gateway"}
		fails           = KongFakeValidator{Error: errors.New("admin API unreachable")}
		acceptsNotReady = KongFakeValidator{Result: true, NotReady: true}
		rejectsNotReady = KongFakeValidator{Message: "rejected by not ready gateway", NotReady: true}
		// Without an Admin API client, a real validator accepts every plugin without checking it.
		noClient         = KongFakeValidator{Result: true, NoAdminAPIClient: true}
		noClientNotReady = KongFakeValidator{Result: true, NoAdminAPIClient: true, NotReady: true}
	)

	testCases := []struct {
		name          string
		validators    map[string]KongValidator
		expectAllowed bool
		expectMessage string
		expectError   bool
	}{
		{
			name:          "no validators",
			expectAllowed: true,
		},
		{
			name:          "one gateway rejects and another accepts",
			validators:    map[string]KongValidator{"a": rejects, "b": accepts, "c": rejects},
			expectAllowed: true,
		},
		{
			name:          "one gateway fails and another accepts",
			validators:    map[string]KongValidator{"a": fails, "b": accepts},
			expectAllowed: true,
		},
		{
			name:          "all gateways reject, message comes from a ready gateway",
			validators:    map[string]KongValidator{"a": rejectsNotReady, "b": rejects, "c": rejectsNotReady},
			expectAllowed: false,
			expectMessage: "rejected by ready gateway",
		},
		{
			name:          "a ready gateway rejects and a not ready one accepts",
			validators:    map[string]KongValidator{"a": rejects, "b": acceptsNotReady},
			expectAllowed: false,
			expectMessage: "rejected by ready gateway",
		},
		{
			name:          "a ready gateway rejects and gateways without an Admin API client accept",
			validators:    map[string]KongValidator{"a": rejects, "b": noClient, "c": noClientNotReady},
			expectAllowed: false,
			expectMessage: "rejected by ready gateway",
		},
		{
			name:          "only not ready gateways, one accepts",
			validators:    map[string]KongValidator{"a": rejectsNotReady, "b": acceptsNotReady, "c": noClient},
			expectAllowed: true,
		},
		{
			name:          "only not ready gateways, all reject",
			validators:    map[string]KongValidator{"a": rejectsNotReady, "b": noClient, "c": noClientNotReady},
			expectAllowed: false,
			expectMessage: "rejected by not ready gateway",
		},
		{
			name:          "no gateway has an Admin API client",
			validators:    map[string]KongValidator{"a": noClient, "b": noClientNotReady},
			expectAllowed: true,
		},
		{
			name:        "a ready gateway fails and a not ready one accepts",
			validators:  map[string]KongValidator{"a": fails, "b": acceptsNotReady},
			expectError: true,
		},
		{
			name:          "a gateway rejects and another fails",
			validators:    map[string]KongValidator{"a": fails, "b": rejects},
			expectAllowed: false,
			expectMessage: "rejected by ready gateway",
		},
		{
			name:        "all gateways fail",
			validators:  map[string]KongValidator{"a": fails, "b": fails},
			expectError: true,
		},
	}

	objects := map[string]struct {
		obj    runtime.Object
		handle func(*RequestHandler, admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error)
	}{
		"KongPlugin": {
			obj: &configurationv1.KongPlugin{TypeMeta: kongPluginTypeMeta, ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "p"}, PluginName: "custom"},
			handle: func(h *RequestHandler, r admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
				return h.handleKongPlugin(t.Context(), r, NewResponseBuilder(""))
			},
		},
		"KongClusterPlugin": {
			obj: &configurationv1.KongClusterPlugin{TypeMeta: kongClusterPluginTypeMeta, ObjectMeta: metav1.ObjectMeta{Name: "p"}, PluginName: "custom"},
			handle: func(h *RequestHandler, r admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
				return h.handleKongClusterPlugin(t.Context(), r, NewResponseBuilder(""))
			},
		},
	}

	for kind, o := range objects {
		raw, err := json.Marshal(o.obj)
		require.NoError(t, err)
		request := admissionv1.AdmissionRequest{
			Object:    runtime.RawExtension{Object: o.obj, Raw: raw},
			Operation: admissionv1.Create,
		}
		for _, tc := range testCases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				h := &RequestHandler{validators: tc.validators, Logger: logr.Discard()}
				// Map iteration order is random, so validate several times.
				for range 50 {
					got, err := o.handle(h, request)
					if tc.expectError {
						require.Error(t, err)
						continue
					}
					require.NoError(t, err)
					require.Equal(t, tc.expectAllowed, got.Allowed)
					if !tc.expectAllowed {
						require.Equal(t, tc.expectMessage, got.Result.Message)
					}
				}
			})
		}
	}
}

func TestHandleSecretReferredByPluginValidOnOneGateway(t *testing.T) {
	logger := testr.NewWithOptions(t, testr.Options{Verbosity: logging.DebugLevel})
	indexers := ctrlref.NewCacheIndexers(logger)
	secret := &corev1.Secret{
		TypeMeta: secretTypeMeta,
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default",
			Name:      "plugin-conf",
			Labels:    map[string]string{labels.ValidateLabel: "plugin"},
		},
	}
	plugin := &configurationv1.KongPlugin{
		TypeMeta: kongPluginTypeMeta,
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default",
			Name:      "plugin-0",
		},
		PluginName: "custom",
	}
	require.NoError(t, indexers.SetObjectReference(plugin, secret))

	raw, err := json.Marshal(secret)
	require.NoError(t, err)
	request := admissionv1.AdmissionRequest{
		Object:    runtime.RawExtension{Object: secret, Raw: raw},
		Operation: admissionv1.Update,
	}

	t.Run("valid on one ready gateway", func(t *testing.T) {
		h := &RequestHandler{
			validators: map[string]KongValidator{
				"a": KongFakeValidator{ReferenceIndexers: indexers, Message: "unknown plugin"},
				"b": KongFakeValidator{ReferenceIndexers: indexers, Result: true},
			},
			Logger: logger,
		}
		// Map iteration order is random, so validate several times.
		for range 50 {
			got, err := h.handleSecret(t.Context(), request, NewResponseBuilder(""))
			require.NoError(t, err)
			require.True(t, got.Allowed)
		}
	})

	t.Run("not ready gateway accepting does not override a ready one rejecting", func(t *testing.T) {
		h := &RequestHandler{
			validators: map[string]KongValidator{
				"a": KongFakeValidator{ReferenceIndexers: indexers, Message: "unknown plugin"},
				"b": KongFakeValidator{ReferenceIndexers: indexers, Result: true, NotReady: true},
				"c": KongFakeValidator{ReferenceIndexers: indexers, Result: true, NoAdminAPIClient: true},
			},
			Logger: logger,
		}
		// Map iteration order is random, so validate several times.
		for range 50 {
			got, err := h.handleSecret(t.Context(), request, NewResponseBuilder(""))
			require.NoError(t, err)
			require.False(t, got.Allowed)
			require.Contains(t, got.Result.Message, "unknown plugin")
		}
	})
}
