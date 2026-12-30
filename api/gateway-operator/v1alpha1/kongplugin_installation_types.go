/*
Copyright 2022 Kong Inc.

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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// KongPluginInstallation allows using a custom Kong Plugin distributed as a container image available in a registry.
// Such a plugin can be associated with GatewayConfiguration or DataPlane to be available for particular Kong Gateway
// and configured with KongPlugin CRD.
//
// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=kpi,categories=kong
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Delivery",description="How the plugin is delivered to the DataPlane",type=string,JSONPath=`.spec.delivery`
// +kubebuilder:printcolumn:name="Accepted",description="The Resource is accepted",type=string,JSONPath=`.status.conditions[?(@.type=='Accepted')].status`
// +kong:channels=kong-operator
type KongPluginInstallation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   KongPluginInstallationSpec   `json:"spec,omitempty"`
	Status KongPluginInstallationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// KongPluginInstallationList contains a list of KongPluginInstallation.
type KongPluginInstallationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []KongPluginInstallation `json:"items"`
}

// KongPluginInstallationDelivery specifies how the plugin image is delivered to the DataPlane.
//
// +kubebuilder:validation:Enum=ConfigMap;ImageVolume
type KongPluginInstallationDelivery string

// KongPluginInstallationPullPolicy determines when the plugin image is pulled.
//
// +kubebuilder:validation:Enum=Always
type KongPluginInstallationPullPolicy string

const (
	// KongPluginInstallationPullPolicyAlways means the plugin image is pulled every time it is
	// needed: with Delivery set to ImageVolume, the kubelet pulls it every time a DataPlane pod
	// starts, so the latest version of the image is used. With Delivery set to ConfigMap, Kong
	// Operator pulls the image itself, so this value has no effect yet.
	KongPluginInstallationPullPolicyAlways KongPluginInstallationPullPolicy = "Always"
)

const (
	// KongPluginInstallationDeliveryConfigMap means Kong Operator pulls the
	// image, checks that it contains handler.lua and schema.lua, stores them in
	// a ConfigMap, and mounts that ConfigMap at /opt/kong/plugins/<name>.
	KongPluginInstallationDeliveryConfigMap KongPluginInstallationDelivery = "ConfigMap"

	// KongPluginInstallationDeliveryImageVolume means the DataPlane mounts the
	// image directly as a read-only Kubernetes image volume at the same path.
	// The kubelet pulls the image with the DataPlane pod's credentials, so Kong
	// Operator never fetches or stores the plugin, and the image may contain any
	// files and exceed the 1 MiB ConfigMap limit.
	KongPluginInstallationDeliveryImageVolume KongPluginInstallationDelivery = "ImageVolume"
)

// KongPluginInstallationSpec provides the information necessary to retrieve and install a Kong custom plugin.
//
// +kubebuilder:validation:XValidation:rule="!has(self.delivery) || self.delivery != 'ImageVolume' || !has(self.imagePullSecretRef)",fieldPath=".imagePullSecretRef",message="imagePullSecretRef must not be set when delivery is ImageVolume: the kubelet pulls the image with the DataPlane pod's credentials (podTemplateSpec.spec.imagePullSecrets, its ServiceAccount, or the node's credentials)"
type KongPluginInstallationSpec struct {
	// The image is an OCI image URL for a packaged custom Kong plugin.
	//
	// +required
	Image string `json:"image"`

	// ImagePullSecretRef is a reference to a Kubernetes Secret containing credentials necessary to pull the OCI image
	// in Image. It must follow the format in https://kubernetes.io/docs/tasks/configure-pod-container/pull-image-private-registry.
	// It is optional. If the image is public, omit this field.
	//
	// With Delivery set to ConfigMap, Kong Operator reads the Secret itself. If namespace is not set, it defaults
	// to the KongPluginInstallation's namespace; a Secret in another namespace requires a ReferenceGrant.
	//
	// It must not be set with Delivery set to ImageVolume. The kubelet then pulls the image with the credentials
	// of the DataPlane's pod: its imagePullSecrets (set through the DataPlane's podTemplateSpec), its
	// ServiceAccount, or the node's credentials.
	//
	// +optional
	ImagePullSecretRef *gatewayv1.SecretObjectReference `json:"imagePullSecretRef,omitempty"`

	// PullPolicy determines when the plugin image is pulled.
	//
	// Only Always is supported for now: with Delivery set to ImageVolume, the kubelet pulls
	// the image every time a DataPlane pod starts, so a new version of the image is picked
	// up on the next pod restart. With Delivery set to ConfigMap, Kong Operator pulls the
	// image itself, so the field has no effect yet. More values may be added later.
	//
	// +optional
	// +kubebuilder:default=Always
	PullPolicy KongPluginInstallationPullPolicy `json:"pullPolicy,omitempty"`

	// Delivery specifies how the plugin image is delivered to the DataPlane.
	//
	// ConfigMap: Kong Operator pulls the image, validates that it contains only
	// handler.lua and schema.lua, stores them in a ConfigMap, and mounts it.
	// ImageVolume: the kubelet mounts the image as a read-only image volume at
	// /opt/kong/plugins/<name>; any file layout and size are allowed. It needs
	// image volume support in the cluster, on by default from Kubernetes 1.35,
	// and in the container runtime.
	//
	// KongPluginInstallation objects require the operator to run the
	// KongPluginInstallation controller (--enable-controller-kongplugininstallation,
	// disabled by default): it is the only writer of the Accepted condition, which
	// DataPlanes wait for before installing a plugin.
	//
	// Changing the delivery on an existing KongPluginInstallation is supported
	// in both directions and rolls the DataPlane pods. When the operator runs
	// with --enforce-config=false, delivery changes and image updates are
	// picked up only on the next change to the DataPlane's spec.
	//
	// +optional
	// +kubebuilder:default=ConfigMap
	Delivery KongPluginInstallationDelivery `json:"delivery,omitempty"`
}

// KongPluginInstallationStatus defines the observed state of KongPluginInstallation.
type KongPluginInstallationStatus struct {
	// Conditions describe the current conditions of this KongPluginInstallation.
	//
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// UnderlyingConfigMapName is the name of the ConfigMap that contains the plugin's content.
	// It is set when the plugin is successfully fetched and unpacked, which only happens with
	// Delivery set to ConfigMap. It is not set with Delivery set to ImageVolume.
	//
	// +optional
	UnderlyingConfigMapName string `json:"underlyingConfigMapName,omitempty"`
}

// The following are KongPluginInstallation specific types for
// https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.30/#condition-v1-meta fields

// KongPluginInstallationConditionType is the type for Conditions in a KongPluginInstallation's
// Status.Conditions array.
type KongPluginInstallationConditionType string

// KongPluginInstallationConditionReason is a reason for the KongPluginInstallation condition's last transition.
type KongPluginInstallationConditionReason string

const (
	// KongPluginInstallationConditionStatusAccepted indicates whether the KongPluginInstallation can be
	// used by DataPlanes, i.e. whether its plugin is available to them.
	//
	// With Delivery set to ConfigMap, Kong Operator fetches and unpacks the image itself and stores the
	// plugin in a ConfigMap. With Delivery set to ImageVolume, Kong Operator does not fetch the image: it
	// checks that the API server keeps image volumes, and the kubelet pulls the image when the DataPlane's
	// pods start.
	//
	// It is a positive-polarity summary condition, and so should always be
	// present on the resource with ObservedGeneration set. Only the
	// KongPluginInstallation controller writes this condition: on deployments
	// where that controller is not enabled, the condition is absent and
	// DataPlanes referencing the KongPluginInstallation stay not ready.
	//
	// It should be set to Unknown if the controller performs updates to the
	// status before it has all the information it needs to be able to determine
	// if the condition is true (e.g. with Delivery set to ConfigMap, the image
	// download hasn't started yet).
	//
	// Possible reasons for this condition to be "True" are:
	//
	// * "Ready"
	//
	// Possible reasons for this condition to be "False" are:
	//
	// * "Pending" (only with Delivery set to ConfigMap)
	// * "Failed"
	//
	// Possible reasons for this condition to be "Unknown" are:
	//
	// * "Pending" (only with Delivery set to ConfigMap).
	//
	KongPluginInstallationConditionStatusAccepted KongPluginInstallationConditionType = "Accepted"

	// KongPluginInstallationReasonReady indicates that the plugin is available for use by DataPlanes or
	// Gateways. With Delivery set to ConfigMap this means the image has been downloaded and unpacked.
	// With Delivery set to ImageVolume the API server keeps image volumes, and the image is left to the
	// kubelet, which pulls it when the DataPlane's pods start.
	KongPluginInstallationReasonReady KongPluginInstallationConditionReason = "Ready"

	// KongPluginInstallationReasonFailed is used with the "Accepted" condition type when the
	// KongPluginInstallation can't be used, e.g. with Delivery set to ConfigMap the image can't be
	// fetched due to lack of permissions or the image doesn't exist. With Delivery set to ImageVolume
	// it means that the API server drops image volumes (they need Kubernetes 1.35 or later, or the
	// ImageVolume feature gate), or that checking for them failed. It isn't final: the installation
	// becomes Ready on its own once the cause is fixed. More details can be obtained from the
	// condition's message.
	KongPluginInstallationReasonFailed KongPluginInstallationConditionReason = "Failed"

	// KongPluginInstallationReasonPending is used with the "Accepted" condition type when the requested
	// controller has started processing the KongPluginInstallation, but it hasn't finished yet, e.g.
	// fetching and unpacking the image is in progress. It is only used with Delivery set to ConfigMap:
	// with Delivery set to ImageVolume there is nothing to fetch.
	KongPluginInstallationReasonPending KongPluginInstallationConditionReason = "Pending"
)
