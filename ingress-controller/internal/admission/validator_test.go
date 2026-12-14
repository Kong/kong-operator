package admission

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"github.com/kong/go-kong/kong"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	testk8sclient "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	incubatorv1alpha1 "github.com/kong/kong-operator/v2/api/incubator/v1alpha1"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/annotations"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/translator"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util/builder"
	managerscheme "github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/scheme"
)

type fakePluginSvc struct {
	kong.AbstractPluginService

	err   error
	msg   string
	valid bool
	// If non-nil, GetFullSchema returns this error (e.g. 404 = plugin not on gateway).
	getFullSchemaErr error
	// validated is the last plugin passed to Validate.
	validated *kong.Plugin
}

func (f *fakePluginSvc) Validate(_ context.Context, plugin *kong.Plugin) (bool, string, error) {
	f.validated = plugin
	return f.valid, f.msg, f.err
}

func (f *fakePluginSvc) GetFullSchema(context.Context, *string) (kong.Schema, error) {
	if f.getFullSchemaErr != nil {
		return nil, f.getFullSchemaErr
	}
	return kong.Schema{}, nil
}

type fakeConsumersSvc struct {
	kong.AbstractConsumerService

	consumer *kong.Consumer
}

func (f fakeConsumersSvc) Get(context.Context, *string) (*kong.Consumer, error) {
	if f.consumer != nil {
		return f.consumer, nil
	}
	return nil, kong.NewAPIError(http.StatusNotFound, "no consumer found")
}

type fakeServicesProvider struct {
	pluginSvc        kong.AbstractPluginService
	consumerSvc      kong.AbstractConsumerService
	consumerGroupSvc kong.AbstractConsumerGroupService
	infoSvc          kong.AbstractInfoService
	routeSvc         kong.AbstractRouteService
	vaultSvc         kong.AbstractVaultService
	schemaSvc        kong.AbstractSchemaService
}

func (f fakeServicesProvider) GetConsumersService() (kong.AbstractConsumerService, bool) {
	if f.consumerSvc != nil {
		return f.consumerSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetInfoService() (kong.AbstractInfoService, bool) {
	if f.infoSvc != nil {
		return f.infoSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetConsumerGroupsService() (kong.AbstractConsumerGroupService, bool) {
	if f.consumerGroupSvc != nil {
		return f.consumerGroupSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetPluginsService() (kong.AbstractPluginService, bool) {
	if f.pluginSvc != nil {
		return f.pluginSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetRoutesService() (kong.AbstractRouteService, bool) {
	if f.routeSvc != nil {
		return f.routeSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetVaultsService() (kong.AbstractVaultService, bool) {
	if f.vaultSvc != nil {
		return f.vaultSvc, true
	}
	return nil, false
}

func (f fakeServicesProvider) GetSchemasService() (kong.AbstractSchemaService, bool) {
	if f.schemaSvc != nil {
		return f.schemaSvc, true
	}
	return nil, false
}

func TestKongHTTPValidator_ValidatePlugin(t *testing.T) {
	store, _ := store.NewFakeStore(store.FakeObjects{
		Secrets: []*corev1.Secret{
			{
				Namespace: "",
				Name:      "conf-secret",
				Data: map[string][]byte{
					"valid-conf":   []byte(`{"foo":"bar"}`),
					"invalid-conf": []byte(`{"foo":"baz}`),
				},
			},
		},
	})
	type args struct {
		plugin          configurationv1.KongPlugin
		overrideSecrets []*corev1.Secret
	}
	tests := []struct {
		name        string
		PluginSvc   kong.AbstractPluginService
		args        args
		wantOK      bool
		wantMessage string
		wantErr     bool
	}{
		{
			name:      "plugin is valid",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongPlugin{PluginName: "foo"},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:      "plugin is not valid",
			PluginSvc: &fakePluginSvc{valid: false, msg: "now where could my pipe be"},
			args: args{
				plugin: configurationv1.KongPlugin{PluginName: "foo"},
			},
			wantOK:      false,
			wantMessage: fmt.Sprintf(ErrTextPluginConfigViolatesSchema, "now where could my pipe be"),
			wantErr:     false,
		},
		{
			name:      "plugin has invalid configuration",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{{}`),
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigInvalid,
			wantErr:     false,
		},
		{
			name:      "plugin has valid configPatches",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{"k1":"v1"}`),
					},
					ConfigPatches: []configurationv1.ConfigPatch{
						{
							Path: "/foo",
							ValueFrom: configurationv1.ConfigSource{
								SecretValue: configurationv1.SecretValueFromSource{
									Secret: "conf-secret",
									Key:    "valid-conf",
								},
							},
						},
					},
				},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:      "plugin has invalid configPatches",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{"k1":"v1"}`),
					},
					ConfigPatches: []configurationv1.ConfigPatch{
						{
							Path: "/foo",
							ValueFrom: configurationv1.ConfigSource{
								SecretValue: configurationv1.SecretValueFromSource{
									Secret: "conf-secret",
									Key:    "invalid-conf",
								},
							},
						},
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigInvalid,
			wantErr:     false,
		},
		{
			name:      "plugin ConfigFrom references non-existent Secret",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongPlugin{
					PluginName: "key-auth",
					ConfigFrom: &configurationv1.ConfigSource{
						SecretValue: configurationv1.SecretValueFromSource{
							Key:    "key-auth-config",
							Secret: "conf-secret",
						},
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginSecretConfigUnretrievable,
			wantErr:     false,
		},
		{
			name:      "failed to retrieve validation info",
			PluginSvc: &fakePluginSvc{valid: false, err: fmt.Errorf("everything broke")},
			args: args{
				plugin: configurationv1.KongPlugin{PluginName: "foo"},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigValidationFailed,
			wantErr:     true,
		},
		{
			name:      "validate from override secret which generates valid configuration",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongPlugin{
					PluginName: "key-auth",
					ConfigFrom: &configurationv1.ConfigSource{
						SecretValue: configurationv1.SecretValueFromSource{
							Key:    "valid-conf",
							Secret: "another-conf-secret",
						},
					},
				},
				overrideSecrets: []*corev1.Secret{
					{
						Namespace: "",
						Name:      "another-conf-secret",
						Data: map[string][]byte{
							"valid-conf":   []byte(`{"foo":"bar"}`),
							"invalid-conf": []byte(`{"foo":"baz}`),
						},
					},
				},
			},
			wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := KongHTTPValidator{
				SecretGetter: store,
				AdminAPIServicesProvider: fakeServicesProvider{
					pluginSvc: tt.PluginSvc,
				},
				ingressClassMatcher: fakeClassMatcher,
			}
			gotOK, gotMessage, err := validator.ValidatePlugin(t.Context(), tt.args.plugin, tt.args.overrideSecrets)
			assert.Equalf(t, tt.wantOK, gotOK,
				"KongHTTPValidator.ValidatePlugin() want OK: %v, got OK: %v",
				tt.wantOK, gotOK,
			)
			if tt.wantMessage != "" {
				assert.Containsf(t, gotMessage, tt.wantMessage,
					"KongHTTPValidator.ValidatePlugin() want message: %v, got message: %v",
					tt.wantMessage, gotMessage,
				)
			}
			assert.Equalf(t, tt.wantErr, err != nil,
				"KongHTTPValidator.ValidatePlugin() wantErr %v, got error %v",
				tt.wantErr, err,
			)
		})
	}
}

func TestKongHTTPValidator_ValidatePluginSendsCondition(t *testing.T) {
	const condition = `http.path.startsWith("/api")`
	store, _ := store.NewFakeStore(store.FakeObjects{})
	pluginSvc := &fakePluginSvc{valid: true}
	validator := KongHTTPValidator{
		SecretGetter: store,
		AdminAPIServicesProvider: fakeServicesProvider{
			pluginSvc: pluginSvc,
		},
		ingressClassMatcher: fakeClassMatcher,
	}

	t.Run("KongPlugin", func(t *testing.T) {
		ok, _, err := validator.ValidatePlugin(t.Context(), configurationv1.KongPlugin{
			PluginName: "key-auth",
			Condition:  condition,
		}, nil)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, new(condition), pluginSvc.validated.Condition)
	})

	t.Run("KongClusterPlugin", func(t *testing.T) {
		ok, _, err := validator.ValidateClusterPlugin(t.Context(), configurationv1.KongClusterPlugin{
			PluginName: "key-auth",
			Condition:  condition,
		}, nil)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, new(condition), pluginSvc.validated.Condition)
	})
}

func TestKongHTTPValidator_ValidateClusterPlugin(t *testing.T) {
	store, _ := store.NewFakeStore(store.FakeObjects{
		Secrets: []*corev1.Secret{
			{
				Namespace: "default",
				Name:      "conf-secret",
				Data: map[string][]byte{
					"valid-conf":   []byte(`{"foo":"bar"}`),
					"invalid-conf": []byte(`{"foo":"baz}`),
				},
			},
		},
	})
	type args struct {
		plugin          configurationv1.KongClusterPlugin
		overrideSecrets []*corev1.Secret
	}
	tests := []struct {
		name        string
		PluginSvc   kong.AbstractPluginService
		args        args
		wantOK      bool
		wantMessage string
		wantErr     bool
	}{
		{
			name:      "plugin is valid",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongClusterPlugin{PluginName: "foo"},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:      "plugin is not valid",
			PluginSvc: &fakePluginSvc{valid: false, msg: "now where could my pipe be"},
			args: args{
				plugin: configurationv1.KongClusterPlugin{PluginName: "foo"},
			},
			wantOK:      false,
			wantMessage: fmt.Sprintf(ErrTextPluginConfigViolatesSchema, "now where could my pipe be"),
			wantErr:     false,
		},
		{
			name:      "plugin has invalid configuration",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongClusterPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{{}`),
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigInvalid,
			wantErr:     false,
		},
		{
			name:      "plugin has valid configPatches",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongClusterPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{"k1":"v1"}`),
					},
					ConfigPatches: []configurationv1.NamespacedConfigPatch{
						{
							Path: "/foo",
							ValueFrom: configurationv1.NamespacedConfigSource{
								SecretValue: configurationv1.NamespacedSecretValueFromSource{
									Namespace: "default",
									Secret:    "conf-secret",
									Key:       "valid-conf",
								},
							},
						},
					},
				},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:      "plugin has invalid configPatches",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongClusterPlugin{
					PluginName: "key-auth",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{"k1":"v1"}`),
					},
					ConfigPatches: []configurationv1.NamespacedConfigPatch{
						{
							Path: "/foo",
							ValueFrom: configurationv1.NamespacedConfigSource{
								SecretValue: configurationv1.NamespacedSecretValueFromSource{
									Namespace: "default",
									Secret:    "conf-secret",
									Key:       "invalid-conf",
								},
							},
						},
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigInvalid,
			wantErr:     false,
		},
		{
			name:      "plugin ConfigFrom references non-existent Secret",
			PluginSvc: &fakePluginSvc{},
			args: args{
				plugin: configurationv1.KongClusterPlugin{
					PluginName: "key-auth",
					ConfigFrom: &configurationv1.NamespacedConfigSource{
						SecretValue: configurationv1.NamespacedSecretValueFromSource{
							Key:       "key-auth-config",
							Secret:    "conf-secret",
							Namespace: "default",
						},
					},
				},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginSecretConfigUnretrievable,
			wantErr:     false,
		},
		{
			name:      "failed to retrieve validation info",
			PluginSvc: &fakePluginSvc{valid: false, err: fmt.Errorf("everything broke")},
			args: args{
				plugin: configurationv1.KongClusterPlugin{PluginName: "foo"},
			},
			wantOK:      false,
			wantMessage: ErrTextPluginConfigValidationFailed,
			wantErr:     true,
		},
		{
			name:      "validate from override secret which generates valid configuration",
			PluginSvc: &fakePluginSvc{valid: true},
			args: args{
				plugin: configurationv1.KongClusterPlugin{
					PluginName: "key-auth",
					ConfigFrom: &configurationv1.NamespacedConfigSource{
						SecretValue: configurationv1.NamespacedSecretValueFromSource{
							Namespace: "default",
							Key:       "valid-conf",
							Secret:    "another-conf-secret",
						},
					},
				},
				overrideSecrets: []*corev1.Secret{
					{
						Namespace: "default",
						Name:      "another-conf-secret",
						Data: map[string][]byte{
							"valid-conf":   []byte(`{"foo":"bar"}`),
							"invalid-conf": []byte(`{"foo":"baz}`),
						},
					},
				},
			},
			wantOK: true,
		},
		{
			name:      "no gateway was available at the time of validation",
			PluginSvc: nil, // no plugin service is available as there's no gateways
			args: args{
				plugin: configurationv1.KongClusterPlugin{PluginName: "foo"},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := KongHTTPValidator{
				SecretGetter: store,
				AdminAPIServicesProvider: fakeServicesProvider{
					pluginSvc: tt.PluginSvc,
				},
				ingressClassMatcher: fakeClassMatcher,
			}

			gotOK, gotMessage, err := validator.ValidateClusterPlugin(t.Context(), tt.args.plugin, tt.args.overrideSecrets)
			assert.Equalf(t, tt.wantOK, gotOK,
				"KongHTTPValidator.ValidateClusterPlugin() want OK: %v, got OK: %v",
				tt.wantOK, gotOK,
			)
			if tt.wantMessage != "" {
				assert.Containsf(t, gotMessage, tt.wantMessage,
					"KongHTTPValidator.ValidateClusterPlugin() want message: %v, got message: %v",
					tt.wantMessage, gotMessage,
				)
			}
			assert.Equalf(t, tt.wantErr, err != nil,
				"KongHTTPValidator.ValidateClusterPlugin() wantErr %v, got error %v",
				tt.wantErr, err,
			)
		})
	}
}

func TestKongHTTPValidator_ValidateConsumer(t *testing.T) {
	t.Run("passes with and without consumers service available", func(t *testing.T) {
		s, _ := store.NewFakeStore(store.FakeObjects{})
		validator := KongHTTPValidator{
			SecretGetter: s,
			AdminAPIServicesProvider: fakeServicesProvider{
				consumerSvc: fakeConsumersSvc{consumer: nil},
			},
			ingressClassMatcher: fakeClassMatcher,
		}

		valid, errText, err := validator.ValidateConsumer(t.Context(), configurationv1.KongConsumer{
			Username: "username",
		})
		require.NoError(t, err)
		require.True(t, valid)
		require.Empty(t, errText)

		// make services unavailable
		validator.AdminAPIServicesProvider = fakeServicesProvider{}

		valid, errText, err = validator.ValidateConsumer(t.Context(), configurationv1.KongConsumer{
			Username: "username",
		})
		require.NoError(t, err)
		require.True(t, valid)
		require.Empty(t, errText)
	})

	t.Run("fails when services available and consumer exists", func(t *testing.T) {
		s, _ := store.NewFakeStore(store.FakeObjects{})
		validator := KongHTTPValidator{
			SecretGetter: s,
			AdminAPIServicesProvider: fakeServicesProvider{
				consumerSvc: fakeConsumersSvc{consumer: &kong.Consumer{Username: new("username")}},
			},
			ingressClassMatcher: fakeClassMatcher,
		}

		valid, errText, err := validator.ValidateConsumer(t.Context(), configurationv1.KongConsumer{
			Username: "username",
		})
		require.NoError(t, err)
		require.False(t, valid)
		require.Equal(t, ErrTextConsumerExists, errText)
	})

	t.Run("passes when many plugins of the same type are attached", func(t *testing.T) {
		s, err := store.NewFakeStore(store.FakeObjects{})
		require.NoError(t, err)
		const cfgNamespace = "default"
		scheme := runtime.NewScheme()
		require.NoError(t, configurationv1.AddToScheme(scheme))
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			&configurationv1.KongPlugin{
				Name:       "plugin1",
				Namespace:  cfgNamespace,
				PluginName: "foo",
			},
			&configurationv1.KongPlugin{
				Name:       "plugin2",
				Namespace:  cfgNamespace,
				PluginName: "bar",
			},
			&configurationv1.KongPlugin{
				Name:       "plugin3",
				Namespace:  cfgNamespace,
				PluginName: "foo",
			},
		).Build()
		validator := KongHTTPValidator{
			SecretGetter:  s,
			ManagerClient: fakeClient,
			AdminAPIServicesProvider: fakeServicesProvider{
				consumerSvc: fakeConsumersSvc{},
			},
			ingressClassMatcher: fakeClassMatcher,
		}

		valid, _, err := validator.ValidateConsumer(t.Context(), configurationv1.KongConsumer{
			Annotations: map[string]string{
				annotations.AnnotationPrefix + annotations.PluginsKey: "plugin1,plugin2,plugin3",
			},
			Namespace: cfgNamespace,
			Username:  "username",
		})
		require.NoError(t, err)
		require.True(t, valid)
	})

	t.Run("pass when different valid plugins and one no existing are attached", func(t *testing.T) {
		s, err := store.NewFakeStore(store.FakeObjects{})
		require.NoError(t, err)
		const cfgNamespace = "default"
		scheme := runtime.NewScheme()
		require.NoError(t, configurationv1.AddToScheme(scheme))
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			&configurationv1.KongPlugin{
				Name:       "plugin1",
				Namespace:  cfgNamespace,
				PluginName: "foo",
			},
			&configurationv1.KongPlugin{
				Name:       "plugin2",
				Namespace:  cfgNamespace,
				PluginName: "bar",
			},
		).Build()
		validator := KongHTTPValidator{
			SecretGetter:  s,
			ManagerClient: fakeClient,
			AdminAPIServicesProvider: fakeServicesProvider{
				consumerSvc: fakeConsumersSvc{},
			},
			ingressClassMatcher: fakeClassMatcher,
		}

		valid, errText, err := validator.ValidateConsumer(t.Context(), configurationv1.KongConsumer{
			Annotations: map[string]string{
				annotations.AnnotationPrefix + annotations.PluginsKey: "plugin1,plugin2,plugin3",
			},
			Namespace: cfgNamespace,
			Username:  "username",
		})
		require.NoError(t, err)
		require.True(t, valid)
		require.Empty(t, errText)
	})
}

type fakeConsumerGroupSvc struct {
	kong.AbstractConsumerGroupService

	err error
}

func (f fakeConsumerGroupSvc) List(context.Context, *kong.ListOpt) ([]*kong.ConsumerGroup, *kong.ListOpt, error) {
	if f.err != nil {
		return []*kong.ConsumerGroup{}, &kong.ListOpt{}, f.err
	}
	return []*kong.ConsumerGroup{}, &kong.ListOpt{}, nil
}

type fakeInfoSvc struct {
	kong.AbstractInfoService

	version string
}

func (f fakeInfoSvc) Get(context.Context) (*kong.Info, error) {
	if f.version != "" {
		return &kong.Info{Version: f.version}, nil
	}
	return nil, kong.NewAPIError(http.StatusInternalServerError, "bogus fake info")
}

func TestKongHTTPValidator_ValidateConsumerGroup(t *testing.T) {
	store, err := store.NewFakeStore(store.FakeObjects{})
	require.NoError(t, err)
	type args struct {
		cg configurationv1beta1.KongConsumerGroup
	}
	tests := []struct {
		name                 string
		ConsumerGroupSvc     kong.AbstractConsumerGroupService
		InfoSvc              kong.AbstractInfoService
		ManagerClientObjects []client.Object
		args                 args
		wantOK               bool
		wantMessage          string
		wantErr              bool
	}{
		{
			name:             "Enterprise version",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: nil},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:             "Enterprise Kong Gateway and KongConsumerGroup with multiple plugins of the same type attached passes",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: nil},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			ManagerClientObjects: []client.Object{
				&configurationv1.KongPlugin{
					Name:       "plugin1",
					Namespace:  "default",
					PluginName: "foo",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin2",
					Namespace:  "default",
					PluginName: "bar",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin3",
					Namespace:  "default",
					PluginName: "foo",
				},
			},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: map[string]string{
							annotations.AnnotationPrefix + annotations.PluginsKey: "plugin1,plugin2,plugin3",
						},
					},
				},
			},
			wantOK: true,
		},
		{
			name:             "Enterprise Kong Gateway and KongConsumerGroup with plugins of the different types and non-existing one attached",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: nil},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			ManagerClientObjects: []client.Object{
				&configurationv1.KongPlugin{
					Name:       "plugin1",
					Namespace:  "default",
					PluginName: "foo",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin2",
					Namespace:  "default",
					PluginName: "bar",
				},
			},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: map[string]string{
							annotations.AnnotationPrefix + annotations.PluginsKey: "plugin1,plugin2,plugin3",
						},
					},
				},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:             "OSS version",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: nil},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      false,
			wantMessage: ErrTextConsumerGroupUnsupported,
			wantErr:     false,
		},
		{
			name:             "Enterprise version, unlicensed",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: kong.NewAPIError(http.StatusForbidden, "no license")},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      false,
			wantMessage: ErrTextConsumerGroupUnlicensed,
			wantErr:     false,
		},
		{
			name:             "Enterprise version, API somehow missing",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: kong.NewAPIError(http.StatusNotFound, "well, this is awkward")},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      false,
			wantMessage: ErrTextConsumerGroupUnsupported,
			wantErr:     false,
		},
		{
			name:             "invalid semver with consumer groups support",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: nil},
			InfoSvc:          &fakeInfoSvc{version: "a.4.0.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      true,
			wantMessage: "",
			wantErr:     false,
		},
		{
			name:             "invalid semver with no consumer groups support",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: kong.NewAPIError(http.StatusNotFound, "ConsumerGroups API not found")},
			InfoSvc:          &fakeInfoSvc{version: "a.4.0.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      false,
			wantMessage: ErrTextConsumerGroupUnsupported,
			wantErr:     false,
		},
		{
			name:             "Enterprise version, API returning unexpected error",
			ConsumerGroupSvc: &fakeConsumerGroupSvc{err: kong.NewAPIError(http.StatusTeapot, "I'm a teapot")},
			InfoSvc:          &fakeInfoSvc{version: "3.4.1.0"},
			args: args{
				cg: configurationv1beta1.KongConsumerGroup{},
			},
			wantOK:      false,
			wantMessage: fmt.Sprintf("%s: %s", ErrTextConsumerGroupUnexpected, `HTTP status 418 (message: "I'm a teapot")`),
			wantErr:     false,
		},
	}

	scheme := runtime.NewScheme()
	require.NoError(t, configurationv1.AddToScheme(scheme))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := KongHTTPValidator{
				ManagerClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.ManagerClientObjects...).Build(),
				SecretGetter:  store,
				AdminAPIServicesProvider: fakeServicesProvider{
					infoSvc:          tt.InfoSvc,
					consumerGroupSvc: tt.ConsumerGroupSvc,
				},
				ingressClassMatcher: fakeClassMatcher,
				Logger:              zapr.NewLogger(zap.NewNop()),
			}
			got, gotMsg, err := validator.ValidateConsumerGroup(t.Context(), tt.args.cg)
			if (err != nil) != tt.wantErr {
				t.Errorf("KongHTTPValidator.ValidateConsumerGroups() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.wantOK {
				t.Errorf("KongHTTPValidator.ValidateConsumerGroups() got = %v, want %v", got, tt.wantOK)
			}
			if gotMsg != tt.wantMessage {
				t.Errorf("KongHTTPValidator.ValidateConsumerGroups() gotMsg = %v, want %v", gotMsg, tt.wantMessage)
			}
		})
	}
}

func fakeClassMatcher(*metav1.ObjectMeta, string, annotations.ClassMatching) bool { return true }

func TestKongHTTPValidator_ValidateCredential(t *testing.T) {
	testCases := []struct {
		name            string
		consumers       []configurationv1.KongConsumer
		secret          corev1.Secret
		wantOK          bool
		wantMessage     string
		wantErrContains string
	}{
		{
			name: "labeled valid key-auth credential with no consumers gets accepted",
			secret: corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"konghq.com/credential": "key-auth",
					},
				},
				Data: map[string][]byte{
					"key": []byte("my-key"),
				},
			},
			wantOK: true,
		},
		{
			name: "labeled invalid key-auth credential with no consumers gets rejected",
			secret: corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"konghq.com/credential": "key-auth",
					},
				},
				Data: map[string][]byte{
					// missing key
				},
			},
			wantOK:      false,
			wantMessage: fmt.Sprintf("%s: %s", ErrTextConsumerCredentialValidationFailed, "missing required field(s): key"),
		},
		{
			name: "valid key-auth credential with no consumers gets accepted",
			secret: corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "credential-0",
					Labels: map[string]string{
						"konghq.com/credential": "key-auth",
					},
				},
				Data: map[string][]byte{
					"key": []byte("my-key"),
				},
			},
			wantOK: true,
		},
		{
			name: "valid key-auth credential using only konghq.com/credential with a consumer gets accepted",
			consumers: []configurationv1.KongConsumer{
				{
					Username: "username",
					Credentials: []string{
						"username-key-auth-1",
					},
				},
			},
			secret: corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name: "username-key-auth-1",
					Labels: map[string]string{
						"konghq.com/credential": "key-auth",
					},
				},
				Data: map[string][]byte{
					"key": []byte("my-key"),
				},
			},
			wantOK: true,
		},
		{
			name: "invalid key-auth credential with no consumers gets rejected",
			secret: corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "default",
					Name:      "credential-0",
					Labels: map[string]string{
						"konghq.com/credential": "key-auth",
					},
				},
				Data: map[string][]byte{
					// missing key
				},
			},
			wantOK:      false,
			wantMessage: fmt.Sprintf("%s: %s", ErrTextConsumerCredentialValidationFailed, "missing required field(s): key"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, testk8sclient.AddToScheme(scheme))
			require.NoError(t, configurationv1.AddToScheme(scheme))
			b := fake.NewClientBuilder().WithScheme(scheme)

			validator := KongHTTPValidator{
				ManagerClient: b.Build(),
				ConsumerGetter: fakeConsumerGetter{
					consumers: tc.consumers,
				},
				AdminAPIServicesProvider: fakeServicesProvider{},
				ingressClassMatcher:      fakeClassMatcher,
				Logger:                   logr.Discard(),
			}

			ok, msg := validator.ValidateCredential(t.Context(), tc.secret)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantMessage, msg)
		})
	}
}

type fakeConsumerGetter struct {
	consumers []configurationv1.KongConsumer
}

func (f fakeConsumerGetter) ListAllConsumers(context.Context) ([]configurationv1.KongConsumer, error) {
	return f.consumers, nil
}

func TestValidator_ValidateIngress(t *testing.T) {
	const testSvcFacadeName = "svc-facade"

	testCases := []struct {
		name                          string
		storerObjects                 store.FakeObjects
		clientObjects                 []client.Object
		kongRouteValidationShouldFail bool
		translatorFeatures            translator.FeatureFlags
		ingress                       *netv1.Ingress
		wantOK                        bool
		wantMessage                   string
	}{
		{
			name: "valid with Service backend",
			ingress: builder.NewIngress("ingress", "not-kong").
				WithNamespace("default").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Service: &netv1.IngressServiceBackend{
							Name: "svc",
							Port: netv1.ServiceBackendPort{
								Number: 8080,
							},
						},
					}),
				).
				Build(),
			wantOK: true,
		},
		{
			name: "valid Ingress passes when many plugins of the same type are attached",
			ingress: builder.NewIngress("ingress", "kong").
				WithNamespace("default").
				WithKongPlugins("plugin1", "plugin2", "plugin3").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Service: &netv1.IngressServiceBackend{
							Name: "svc",
							Port: netv1.ServiceBackendPort{
								Number: 8080,
							},
						},
					}),
				).
				Build(),
			clientObjects: []client.Object{
				&configurationv1.KongPlugin{
					Name:       "plugin1",
					Namespace:  "default",
					PluginName: "foo",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin2",
					Namespace:  "default",
					PluginName: "default",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin3",
					Namespace:  "default",
					PluginName: "foo",
				},
			},
			wantOK: true,
		},
		{
			name: "valid Ingress with different valid plugins and one no existing are attached passes",
			ingress: builder.NewIngress("ingress", "kong").
				WithNamespace("default").
				WithKongPlugins("plugin1", "plugin2", "plugin3").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Service: &netv1.IngressServiceBackend{
							Name: "svc",
							Port: netv1.ServiceBackendPort{
								Number: 8080,
							},
						},
					}),
				).
				Build(),
			clientObjects: []client.Object{
				&configurationv1.KongPlugin{
					Name:       "plugin1",
					Namespace:  "default",
					PluginName: "foo",
				},
				&configurationv1.KongPlugin{
					Name:       "plugin2",
					Namespace:  "default",
					PluginName: "bar",
				},
			},
			wantOK: true,
		},
		{
			name: "invalid with Service backend",
			ingress: builder.NewIngress("ingress", "kong").
				WithNamespace("default").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Service: &netv1.IngressServiceBackend{
							Name: "svc",
							Port: netv1.ServiceBackendPort{
								Number: 8080,
							},
						},
					}),
				).
				Build(),
			kongRouteValidationShouldFail: true,
			wantOK:                        false,
			wantMessage:                   "Ingress failed schema validation: something is wrong with the route",
		},
		{
			name: "valid with KongServiceFacade backend",
			ingress: builder.NewIngress("ingress", "not-kong").
				WithNamespace("default").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Resource: &corev1.TypedLocalObjectReference{
							APIGroup: new(incubatorv1alpha1.SchemeGroupVersion.Group),
							Kind:     incubatorv1alpha1.KongServiceFacadeKind,
							Name:     testSvcFacadeName,
						},
					}),
				).
				Build(),
			translatorFeatures: translator.FeatureFlags{
				KongServiceFacade: true,
			},
			storerObjects: store.FakeObjects{
				KongServiceFacades: []*incubatorv1alpha1.KongServiceFacade{
					{
						Name:      testSvcFacadeName,
						Namespace: "default",
						Spec: incubatorv1alpha1.KongServiceFacadeSpec{
							Backend: incubatorv1alpha1.KongServiceFacadeBackend{
								Name: "svc",
								Port: 8080,
							},
						},
					},
				},
			},
			wantOK: true,
		},
		{
			name: "invalid with KongServiceFacade backend",
			translatorFeatures: translator.FeatureFlags{
				KongServiceFacade: true,
			},
			ingress: builder.NewIngress("ingress", "kong").
				WithNamespace("default").
				WithRules(
					newHTTPIngressRule(netv1.IngressBackend{
						Resource: &corev1.TypedLocalObjectReference{
							APIGroup: new(incubatorv1alpha1.SchemeGroupVersion.Group),
							Kind:     incubatorv1alpha1.KongServiceFacadeKind,
							Name:     testSvcFacadeName,
						},
					}),
				).
				Build(),
			storerObjects: store.FakeObjects{}, // No KongServiceFacade will be found resulting in an error.
			wantOK:        false,
			wantMessage:   `Ingress failed schema validation: failed to get backend for ingress path "/": failed to get KongServiceFacade "svc-facade": KongServiceFacade default/svc-facade not found`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			storer := lo.Must(store.NewFakeStore(tc.storerObjects))
			validator := KongHTTPValidator{
				ManagerClient: fake.NewClientBuilder().WithScheme(managerscheme.Get()).WithObjects(tc.clientObjects...).Build(),
				Storer:        storer,
				AdminAPIServicesProvider: fakeServicesProvider{
					routeSvc: &fakeRouteSvc{
						shouldFail: tc.kongRouteValidationShouldFail,
					},
				},
				TranslatorFeatures: tc.translatorFeatures,
				ingressClassMatcher: func(*metav1.ObjectMeta, string, annotations.ClassMatching) bool {
					return false // Always return false, we'll use Spec.IngressClassName matcher.
				},
				ingressV1ClassMatcher: func(ingress *netv1.Ingress, _ annotations.ClassMatching) bool {
					return *ingress.Spec.IngressClassName == annotations.DefaultIngressClass
				},
				Logger: logr.Discard(),
			}
			ok, msg, err := validator.ValidateIngress(t.Context(), *tc.ingress)
			require.NoError(t, err)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantMessage, msg)
		})
	}
}

func newHTTPIngressRule(backend netv1.IngressBackend) netv1.IngressRule {
	return netv1.IngressRule{
		HTTP: &netv1.HTTPIngressRuleValue{
			Paths: []netv1.HTTPIngressPath{
				{
					Path:     "/",
					PathType: new(netv1.PathTypeImplementationSpecific),
					Backend:  backend,
				},
			},
		},
	}
}

type fakeRouteSvc struct {
	kong.AbstractRouteService

	shouldFail bool
}

func (f *fakeRouteSvc) Validate(context.Context, *kong.Route) (bool, string, error) {
	if f.shouldFail {
		return false, "something is wrong with the route", nil
	}
	return true, "", nil
}

func TestValidator_ValidateVault(t *testing.T) {
	testCases := []struct {
		name            string
		kongVault       configurationv1alpha1.KongVault
		storerObjects   store.FakeObjects
		validateSvcFail bool
		expectedOK      bool
		expectedMessage string
		expectedError   string
	}{
		{
			name: "valid vault",
			kongVault: configurationv1alpha1.KongVault{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vault-1",
				},
				Spec: configurationv1alpha1.KongVaultSpec{
					Backend: "env",
					Prefix:  "env-1",
				},
			},
			expectedOK: true,
		},
		{
			name: "vault with invalid(malformed) configuration",
			kongVault: configurationv1alpha1.KongVault{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vault-1",
				},
				Spec: configurationv1alpha1.KongVaultSpec{
					Backend: "env",
					Prefix:  "env-1",
					Config: apiextensionsv1.JSON{
						Raw: []byte(`{{}`),
					},
				},
			},
			expectedOK:      false,
			expectedMessage: "failed to unmarshal vault configuration",
		},
		{
			name: "vault with duplicate prefix",
			kongVault: configurationv1alpha1.KongVault{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vault-1",
				},
				Spec: configurationv1alpha1.KongVaultSpec{
					Backend: "env",
					Prefix:  "env-dupe",
				},
			},
			storerObjects: store.FakeObjects{
				KongVaults: []*configurationv1alpha1.KongVault{
					{
						Name: "vault-0",
						Annotations: map[string]string{
							annotations.IngressClassKey: annotations.DefaultIngressClass,
						},
						Spec: configurationv1alpha1.KongVaultSpec{
							Backend: "env",
							Prefix:  "env-dupe",
						},
					},
				},
			},
			validateSvcFail: false,
			expectedOK:      false,
			expectedMessage: "spec.prefix \"env-dupe\" is duplicate with existing KongVault",
		},
		{
			name: "vault with failure in validating service",
			kongVault: configurationv1alpha1.KongVault{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vault-1",
				},
				Spec: configurationv1alpha1.KongVaultSpec{
					Backend: "env",
					Prefix:  "env-1",
				},
			},
			validateSvcFail: true,
			expectedOK:      false,
			expectedMessage: "something is wrong with the vault",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			storer := lo.Must(store.NewFakeStore(tc.storerObjects))
			validator := KongHTTPValidator{
				AdminAPIServicesProvider: fakeServicesProvider{
					vaultSvc: &fakeVaultSvc{
						shouldFail: tc.validateSvcFail,
					},
				},
				Storer:              storer,
				ingressClassMatcher: fakeClassMatcher,
				Logger:              logr.Discard(),
			}
			ok, msg, err := validator.ValidateVault(t.Context(), tc.kongVault)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedOK, ok)
			assert.Contains(t, msg, tc.expectedMessage)
		})
	}
}

type fakeVaultSvc struct {
	kong.AbstractVaultService

	shouldFail bool
}

func (s fakeVaultSvc) Validate(_ context.Context, _ *kong.Vault) (bool, string, error) {
	if s.shouldFail {
		return false, "something is wrong with the vault", nil
	}
	return true, "", nil
}

func TestPluginServicesForAvailablePlugin(t *testing.T) {
	ctx := t.Context()

	t.Run("404 skipped others kept", func(t *testing.T) {
		svcs := []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: kong.NewAPIError(http.StatusNotFound, "unknown plugin")},
			&fakePluginSvc{},
		}
		got, err := pluginServicesForAvailablePlugin(ctx, svcs, "my-plugin")
		require.NoError(t, err)
		require.Len(t, got, 1)
	})

	t.Run("first non-404 second schema ok is order-independent", func(t *testing.T) {
		e503 := kong.NewAPIError(http.StatusServiceUnavailable, "upstream")
		ok := &fakePluginSvc{}
		got, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: e503},
			ok,
		}, "my-plugin")
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Same(t, ok, got[0])
	})

	t.Run("single gateway non-404 only returns that error", func(t *testing.T) {
		e := kong.NewAPIError(http.StatusServiceUnavailable, "upstream")
		_, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: e},
		}, "my-plugin")
		require.ErrorIs(t, err, e)
	})

	t.Run("404 then non-404 when no gateway exposes schema returns non-404", func(t *testing.T) {
		e := kong.NewAPIError(http.StatusBadGateway, "bad")
		_, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: kong.NewAPIError(http.StatusNotFound, "nope")},
			&fakePluginSvc{getFullSchemaErr: e},
		}, "my-plugin")
		require.ErrorIs(t, err, e)
	})

	t.Run("non-404 then 404 when no gateway exposes schema returns first error", func(t *testing.T) {
		e := kong.NewAPIError(http.StatusServiceUnavailable, "first")
		_, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: e},
			&fakePluginSvc{getFullSchemaErr: kong.NewAPIError(http.StatusNotFound, "nope")},
		}, "my-plugin")
		require.ErrorIs(t, err, e)
	})

	t.Run("multiple non-404 no success returns first probe error", func(t *testing.T) {
		first := kong.NewAPIError(http.StatusBadGateway, "first")
		second := kong.NewAPIError(http.StatusGatewayTimeout, "second")
		_, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: first},
			&fakePluginSvc{getFullSchemaErr: second},
		}, "my-plugin")
		require.ErrorIs(t, err, first)
	})

	t.Run("all 404 yields empty", func(t *testing.T) {
		got, err := pluginServicesForAvailablePlugin(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{getFullSchemaErr: kong.NewAPIError(http.StatusNotFound, "a")},
			&fakePluginSvc{getFullSchemaErr: kong.NewAPIError(http.StatusNotFound, "b")},
		}, "my-plugin")
		require.NoError(t, err)
		require.Empty(t, got)
	})
}

func TestValidatePluginAcrossPluginServices(t *testing.T) {
	ctx := t.Context()
	plugin := kong.Plugin{Name: new("test")}

	t.Run("first invalid second valid", func(t *testing.T) {
		msg, err := validatePluginAcrossPluginServices(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{valid: false, msg: "unknown plugin"},
			&fakePluginSvc{valid: true},
		}, plugin)
		require.NoError(t, err)
		assert.Empty(t, msg)
	})

	t.Run("first error second valid", func(t *testing.T) {
		msg, err := validatePluginAcrossPluginServices(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{err: errors.New("connection refused")},
			&fakePluginSvc{valid: true},
		}, plugin)
		require.NoError(t, err)
		assert.Empty(t, msg)
	})

	t.Run("all invalid uses last message", func(t *testing.T) {
		msg, err := validatePluginAcrossPluginServices(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{valid: false, msg: "bad"},
			&fakePluginSvc{valid: false, msg: "worse"},
		}, plugin)
		require.NoError(t, err)
		assert.Contains(t, msg, "worse")
	})

	t.Run("all errors", func(t *testing.T) {
		e := errors.New("upstream failure")
		msg, err := validatePluginAcrossPluginServices(ctx, []kong.AbstractPluginService{
			&fakePluginSvc{err: e},
			&fakePluginSvc{err: e},
		}, plugin)
		require.ErrorIs(t, err, e)
		assert.Equal(t, ErrTextPluginConfigValidationFailed, msg)
	})
}

func TestValidator_ValidateCustomEntity(t *testing.T) {
	testCases := []struct {
		name            string
		entity          configurationv1alpha1.KongCustomEntity
		fields          map[string]kongstate.EntityField
		entityTypeExist bool
		validateSvcFail bool
		expectedOK      bool
		expectedMessage string
	}{
		{
			name: "entity with non-exist type should fail the validation",
			entity: configurationv1alpha1.KongCustomEntity{
				ObjectMeta: metav1.ObjectMeta{
					Name: "entity_non_exist",
				},
				Spec: configurationv1alpha1.KongCustomEntitySpec{
					EntityType: "non_exist",
					Fields:     apiextensionsv1.JSON{Raw: []byte("{}")},
				},
			},
			entityTypeExist: false,
			expectedOK:      false,
			expectedMessage: "entity type does not exist",
		},
		{
			name: "valid entity",
			entity: configurationv1alpha1.KongCustomEntity{
				ObjectMeta: metav1.ObjectMeta{
					Name: "valid_entity",
				},
				Spec: configurationv1alpha1.KongCustomEntitySpec{
					EntityType: "entity_type_ok",
					Fields:     apiextensionsv1.JSON{Raw: []byte(`{"foo":"bar"}`)},
				},
			},
			fields: map[string]kongstate.EntityField{
				"foo": {
					Name: "foo",
					Type: kongstate.EntityFieldTypeString,
				},
			},
			entityTypeExist: true,
			expectedOK:      true,
		},
		{
			name: "valid entity with foreign key",
			entity: configurationv1alpha1.KongCustomEntity{
				ObjectMeta: metav1.ObjectMeta{
					Name: "entity_with_foreign",
				},
				Spec: configurationv1alpha1.KongCustomEntitySpec{
					EntityType: "entity_type_with_foreign",
					Fields:     apiextensionsv1.JSON{Raw: []byte(`{"foo":"bar"}`)},
				},
			},
			fields: map[string]kongstate.EntityField{
				"foo": {
					Name: "foo",
					Type: kongstate.EntityFieldTypeString,
				},
				"baz": {
					Name:      "baz",
					Type:      kongstate.EntityFieldTypeForeign,
					Required:  true,
					Reference: "service",
				},
			},
			entityTypeExist: true,
			expectedOK:      true,
		},
		{
			name: "validate service fail",
			entity: configurationv1alpha1.KongCustomEntity{
				ObjectMeta: metav1.ObjectMeta{
					Name: "validate_service_fail",
				},
				Spec: configurationv1alpha1.KongCustomEntitySpec{
					EntityType: "entity_type_ok",
					Fields:     apiextensionsv1.JSON{Raw: []byte(`{"foo":"bar"}`)},
				},
			},
			fields: map[string]kongstate.EntityField{
				"foo": {
					Name: "foo",
					Type: kongstate.EntityFieldTypeString,
				},
			},
			entityTypeExist: true,
			validateSvcFail: true,
			expectedOK:      false,
			expectedMessage: "something is wrong in the entity",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fieldList := make([]any, 0, len(tc.fields))
			for _, field := range tc.fields {
				fieldList = append(fieldList, map[string]any{
					field.Name: map[string]any{
						"type":      string(field.Type),
						"required":  field.Required,
						"reference": field.Reference,
					},
				})
			}

			validator := KongHTTPValidator{
				AdminAPIServicesProvider: fakeServicesProvider{
					schemaSvc: fakeSchemaSvc{
						entityTypeExist: tc.entityTypeExist,
						schema: map[string]any{
							"fields": fieldList,
						},
						shouldFail: tc.validateSvcFail,
					},
				},
				ingressClassMatcher: fakeClassMatcher,
			}
			ok, msg, err := validator.ValidateCustomEntity(t.Context(), tc.entity)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedOK, ok)
			assert.Contains(t, msg, tc.expectedMessage)
		})
	}
}

type fakeSchemaSvc struct {
	schema          map[string]any
	entityTypeExist bool
	shouldFail      bool
}

var _ kong.AbstractSchemaService = fakeSchemaSvc{}

func (s fakeSchemaSvc) Get(_ context.Context, _ string) (kong.Schema, error) {
	if !s.entityTypeExist {
		return nil, errors.New("entity type does not exist")
	}
	return s.schema, nil
}

func (s fakeSchemaSvc) Validate(_ context.Context, _ kong.EntityType, _ any) (bool, string, error) {
	if s.shouldFail {
		return false, "something is wrong in the entity", nil
	}
	return true, "", nil
}

func TestKongHTTPValidator_CanValidate(t *testing.T) {
	require.False(t, KongHTTPValidator{}.CanValidate(), "no Admin API services provider")
	require.False(t, KongHTTPValidator{AdminAPIServicesProvider: fakeServicesProvider{}}.CanValidate(), "no Kong Gateway discovered")
	require.True(t, KongHTTPValidator{AdminAPIServicesProvider: fakeServicesProvider{pluginSvc: &fakePluginSvc{}}}.CanValidate())
}
