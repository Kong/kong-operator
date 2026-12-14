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

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
	"sigs.k8s.io/controller-runtime/pkg/client"

	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/modules/manager/metadata"
)

// The configuration of a gateway is derived from the API server alone, and
// numbered: status.configRevision increases by one every time it changes, and
// status.configHash tells which configuration that revision stands for. A
// revision is recorded before any gw-admin pod is pushed its configuration,
// so that a revision always stands for one configuration, across restarts of
// the operator. The CRD refuses a revision that decreases, or a hash that
// changes without a new revision.

// gatewayConfig is the configuration of a gateway Kong Operator pushes to
// gw-admin. The data plane certificates of the gateway aren't part of it: they
// are registered one by one, not with the entities.
type gatewayConfig struct {
	// Gateway registers the gateway.
	Gateway gwadminapi.UpsertGatewayRequestOnPrem `json:"gateway"`
	// Entities are the entities of the gateway, each list sorted.
	Entities gwadminapi.GatewayEntitySet `json:"entities"`
	// Version is the version of the configuration the entities are sent
	// with: its revision, once recorded (see configVersion). It isn't part
	// of the configuration it versions.
	Version gwadminapi.GatewayConfigVersion `json:"-"`
}

// configVersion returns the version of a configuration, as gw-admin takes it
// with the entities: its revision, which every change of
// the configuration increments, and the version of the operator, as a
// semver without its leading v, 0.0.0 when it isn't one, e.g. in a build
// without a release. No feature flag changes the configuration.
func configVersion(revision int64) gwadminapi.GatewayConfigVersion {
	release := metadata.Metadata().Release
	if !semver.IsValid("v" + strings.TrimPrefix(release, "v")) {
		release = "0.0.0"
	}
	return gwadminapi.GatewayConfigVersion{
		DataVersion:     int(revision),
		OperatorVersion: strings.TrimPrefix(release, "v"),
		FeatureBitmap:   0,
	}
}

// deriveConfig returns the configuration of the gateway, from the gateway
// and the configuration built from its entities (see buildConfiguration).
func deriveConfig(gateway *eventgatewayv1alpha1.OnPremEventGateway, cfg configuration) gatewayConfig {
	return gatewayConfig{
		Gateway: gwadminapi.UpsertGatewayRequestOnPrem{
			Name:      gateway.Name,
			CreatedAt: createdAt(gateway),
		},
		Entities: cfg.entities,
	}
}

// certificatesHash returns the hash of the data plane certificates of the
// gateway, by id.
func certificatesHash(certificates []dataPlaneCertificate) (string, error) {
	byID := make(map[string]gwadminapi.UpsertEventGatewayDataPlaneCertificateRequestOnPrem, len(certificates))
	for _, cert := range certificates {
		byID[cert.id.String()] = cert.body
	}
	encoded, err := json.Marshal(byID)
	if err != nil {
		return "", fmt.Errorf("failed to encode the data plane certificates of the gateway: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// hash returns the hash of the configuration: of its JSON encoding, where a
// list missing and an empty one are the same, as for gw-admin.
func (c gatewayConfig) hash() (string, error) {
	c.Entities = withEmptyLists(c.Entities)
	encoded, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("failed to encode the configuration of the gateway: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// withEmptyLists returns the entities with an empty list for each one
// missing, the policies of a virtual cluster and of a listener included.
func withEmptyLists(e gwadminapi.GatewayEntitySet) gwadminapi.GatewayEntitySet {
	if e.BackendClusters == nil {
		e.BackendClusters = []gwadminapi.EventGatewayBackendClusterOnPrem{}
	}
	if e.Listeners == nil {
		e.Listeners = []gwadminapi.EventGatewayListenerOnPrem{}
	}
	if e.SchemaRegistries == nil {
		e.SchemaRegistries = []gwadminapi.EventGatewaySchemaRegistryOnPrem{}
	}
	if e.StaticKeys == nil {
		e.StaticKeys = []gwadminapi.EventGatewayStaticKeyOnPrem{}
	}
	if e.TlsTrustBundles == nil {
		e.TlsTrustBundles = []gwadminapi.EventGatewayTLSTrustBundleOnPrem{}
	}
	if e.VirtualClusters == nil {
		e.VirtualClusters = []gwadminapi.EventGatewayVirtualClusterOnPrem{}
	}
	e.VirtualClusters = slices.Clone(e.VirtualClusters)
	for i := range e.VirtualClusters {
		vc := &e.VirtualClusters[i]
		if vc.ClusterPolicies == nil {
			vc.ClusterPolicies = []gwadminapi.EventGatewayClusterPolicyOnPrem{}
		}
		if vc.ConsumePolicies == nil {
			vc.ConsumePolicies = []gwadminapi.EventGatewayConsumePolicyOnPrem{}
		}
		if vc.ProducePolicies == nil {
			vc.ProducePolicies = []gwadminapi.EventGatewayProducePolicyOnPrem{}
		}
	}
	e.Listeners = slices.Clone(e.Listeners)
	for i := range e.Listeners {
		if e.Listeners[i].Policies == nil {
			e.Listeners[i].Policies = []gwadminapi.EventGatewayListenerPolicyOnPrem{}
		}
	}
	return e
}

// recordRevision records a new revision of the configuration of the gateway
// when it changed since the last one. The revision is written with an
// optimistic lock: a gateway read from a stale cache, e.g. right after the
// previous revision, conflicts and is reconciled again, rather than reusing
// a revision.
func (r *Reconciler) recordRevision(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, config gatewayConfig) error {
	hash, err := config.hash()
	if err != nil {
		return err
	}
	if gateway.Status.ConfigHash == hash {
		return nil
	}
	revision := gateway.Status.ConfigRevision + 1
	if err := r.setRevision(ctx, gateway, revision, hash); err != nil {
		return fmt.Errorf("failed to record revision %d of the configuration: %w", revision, err)
	}
	return nil
}

// setRevision writes the revision of the configuration of the gateway, and
// its hash, with an optimistic lock (see recordRevision). The gateway is left
// as it was when it can't be written.
func (r *Reconciler) setRevision(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, revision int64, hash string) error {
	old := gateway.DeepCopy()
	gateway.Status.ConfigRevision, gateway.Status.ConfigHash = revision, hash
	if err := r.Status().Patch(ctx, gateway, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
		gateway.Status = old.Status
		return err
	}
	return nil
}
