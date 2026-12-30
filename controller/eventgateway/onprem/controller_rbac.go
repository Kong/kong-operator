/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package onprem

// -----------------------------------------------------------------------------
// OnPremEventGateway Reconciler - RBAC
// -----------------------------------------------------------------------------

// The finalizer of a gateway is added and removed with a patch.
// +kubebuilder:rbac:groups=eventgateway.konghq.com,resources=onpremeventgateways,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=eventgateway.konghq.com,resources=onpremeventgateways/status,verbs=update;patch
// +kubebuilder:rbac:groups=eventgateway.konghq.com,resources=onpremeventgateways/finalizers,verbs=update

// The GWAdmin of a gateway, the KongReferenceGrants allowing a gateway to use
// a GWAdmin in another namespace, the Secrets holding its TLS material, and
// the endpoints of its API Service.
// +kubebuilder:rbac:groups=gateway-operator.konghq.com,resources=gwadmins,verbs=get;list;watch
// +kubebuilder:rbac:groups=configuration.konghq.com,resources=kongreferencegrants,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch

// The last configuration gw-admin accepted of a gateway is stored in a Secret
// of the operator namespace, deleted with the gateway.
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=create;update;delete

// A gateway reports a failed push, and its deletion although gw-admin may
// still serve it, as events.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// The entities of a gateway report whether they are in its configuration.
// +kubebuilder:rbac:groups=configuration.konghq.com,resources=eventgatewaybackendclusters/status;eventgatewaydataplanecertificates/status;eventgatewaylistenerpolicies/status;eventgatewaylistenerpolicychains/status;eventgatewaylisteners/status;eventgatewayschemaregistries/status;eventgatewaystatickeys/status;eventgatewaytlstrustbundles/status;eventgatewayvirtualclusterconsumepolicies/status;eventgatewayvirtualclusterconsumepolicychains/status;eventgatewayvirtualclusterpolicies/status;eventgatewayvirtualclusterpolicychains/status;eventgatewayvirtualclusterproducepolicies/status;eventgatewayvirtualclusterproducepolicychains/status;eventgatewayvirtualclusters/status,verbs=patch

// Policy chains claim their parent with an optimistic-lock patch.
// +kubebuilder:rbac:groups=configuration.konghq.com,resources=eventgatewaylisteners;eventgatewayvirtualclusters,verbs=patch

// The entities of a gateway its policies use, parent policies included, are
// held with a finalizer, added and removed with a patch.
// +kubebuilder:rbac:groups=configuration.konghq.com,resources=eventgatewaybackendclusters;eventgatewayschemaregistries;eventgatewaystatickeys;eventgatewaytlstrustbundles;eventgatewayvirtualclusters;eventgatewayvirtualclusterproducepolicies;eventgatewayvirtualclusterconsumepolicies,verbs=patch
// +kubebuilder:rbac:groups=configuration.konghq.com,resources=eventgatewaybackendclusters/finalizers;eventgatewayschemaregistries/finalizers;eventgatewaystatickeys/finalizers;eventgatewaytlstrustbundles/finalizers;eventgatewayvirtualclusters/finalizers;eventgatewayvirtualclusterproducepolicies/finalizers;eventgatewayvirtualclusterconsumepolicies/finalizers,verbs=update

// The RBAC to read the entities that can belong to an OnPremEventGateway is in
// zz_generated_entities.go.
