package provider

import (
	"context"
	"net/url"
)

const (
	resourceTypeBundleIDs            resourceType = "bundleIds"
	resourceTypeBundleIDCapabilities resourceType = "bundleIdCapabilities"
)

type bundleIDAttributes struct {
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Identifier string `json:"identifier"`
	SeedID     string `json:"seedId"`
}

type bundleIDResource struct {
	Type       resourceType       `json:"type"`
	ID         string             `json:"id"`
	Attributes bundleIDAttributes `json:"attributes"`
}

type bundleIDCreateAttributes struct {
	Name       string  `json:"name"`
	Platform   string  `json:"platform"`
	Identifier string  `json:"identifier"`
	SeedID     *string `json:"seedId,omitempty"`
}

type bundleIDCreate struct {
	Type       resourceType             `json:"type"`
	Attributes bundleIDCreateAttributes `json:"attributes"`
}

type bundleIDUpdateAttributes struct {
	Name *string `json:"name,omitempty"`
}

type bundleIDUpdate struct {
	Type       resourceType             `json:"type"`
	ID         string                   `json:"id"`
	Attributes bundleIDUpdateAttributes `json:"attributes"`
}

func (c *apiClient) createBundleID(ctx context.Context, attributes bundleIDCreateAttributes) (*bundleIDResource, error) {
	out := &document[bundleIDResource]{}
	in := document[bundleIDCreate]{Data: bundleIDCreate{Type: resourceTypeBundleIDs, Attributes: attributes}}
	if err := c.post(ctx, "/v1/bundleIds", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) getBundleID(ctx context.Context, id string) (*bundleIDResource, error) {
	out := &document[bundleIDResource]{}
	if err := c.get(ctx, "/v1/bundleIds/"+url.PathEscape(id), nil, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) updateBundleID(ctx context.Context, id string, attributes bundleIDUpdateAttributes) (*bundleIDResource, error) {
	out := &document[bundleIDResource]{}
	in := document[bundleIDUpdate]{Data: bundleIDUpdate{Type: resourceTypeBundleIDs, ID: id, Attributes: attributes}}
	if err := c.patch(ctx, "/v1/bundleIds/"+url.PathEscape(id), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) deleteBundleID(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/bundleIds/"+url.PathEscape(id), nil)
}

// findBundleIDsByIdentifier returns the bundle IDs whose identifier is exactly
// the given one. The filter[identifier] parameter is not documented as an
// exact match, so the candidates are compared here.
func (c *apiClient) findBundleIDsByIdentifier(ctx context.Context, identifier string) ([]bundleIDResource, error) {
	candidates, err := listAll[bundleIDResource](ctx, c, "/v1/bundleIds", url.Values{
		"filter[identifier]": {identifier},
		"fields[bundleIds]":  {"name,platform,identifier,seedId"},
		"limit":              {"200"},
	})
	if err != nil {
		return nil, err
	}
	matches := []bundleIDResource{}
	for _, candidate := range candidates {
		if candidate.Attributes.Identifier == identifier {
			matches = append(matches, candidate)
		}
	}
	return matches, nil
}

type capabilityOption struct {
	Key              string `json:"key,omitempty"`
	Name             string `json:"name,omitempty"`
	Description      string `json:"description,omitempty"`
	EnabledByDefault *bool  `json:"enabledByDefault,omitempty"`
	Enabled          *bool  `json:"enabled,omitempty"`
	SupportsWildcard *bool  `json:"supportsWildcard,omitempty"`
}

type capabilitySetting struct {
	Key              string             `json:"key,omitempty"`
	Name             string             `json:"name,omitempty"`
	Description      string             `json:"description,omitempty"`
	EnabledByDefault *bool              `json:"enabledByDefault,omitempty"`
	Visible          *bool              `json:"visible,omitempty"`
	AllowedInstances string             `json:"allowedInstances,omitempty"`
	MinInstances     *int64             `json:"minInstances,omitempty"`
	Options          []capabilityOption `json:"options,omitempty"`
}

type bundleIDCapabilityAttributes struct {
	CapabilityType string              `json:"capabilityType"`
	Settings       []capabilitySetting `json:"settings"`
}

type bundleIDCapabilityResource struct {
	Type       resourceType                 `json:"type"`
	ID         string                       `json:"id"`
	Attributes bundleIDCapabilityAttributes `json:"attributes"`
}

type bundleIDCapabilityCreateAttributes struct {
	CapabilityType string              `json:"capabilityType"`
	Settings       []capabilitySetting `json:"settings,omitempty"`
}

type bundleIDCapabilityRelationships struct {
	BundleID toOneRelationship `json:"bundleId"`
}

type bundleIDCapabilityCreate struct {
	Type          resourceType                       `json:"type"`
	Attributes    bundleIDCapabilityCreateAttributes `json:"attributes"`
	Relationships bundleIDCapabilityRelationships    `json:"relationships"`
}

type bundleIDCapabilityUpdateAttributes struct {
	Settings []capabilitySetting `json:"settings,omitempty"`
}

type bundleIDCapabilityUpdate struct {
	Type       resourceType                       `json:"type"`
	ID         string                             `json:"id"`
	Attributes bundleIDCapabilityUpdateAttributes `json:"attributes"`
}

func (c *apiClient) createBundleIDCapability(ctx context.Context, bundleIDID string, attributes bundleIDCapabilityCreateAttributes) (*bundleIDCapabilityResource, error) {
	out := &document[bundleIDCapabilityResource]{}
	in := document[bundleIDCapabilityCreate]{Data: bundleIDCapabilityCreate{
		Type:       resourceTypeBundleIDCapabilities,
		Attributes: attributes,
		Relationships: bundleIDCapabilityRelationships{
			BundleID: toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeBundleIDs, ID: bundleIDID}},
		},
	}}
	if err := c.post(ctx, "/v1/bundleIdCapabilities", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) updateBundleIDCapability(ctx context.Context, id string, attributes bundleIDCapabilityUpdateAttributes) (*bundleIDCapabilityResource, error) {
	out := &document[bundleIDCapabilityResource]{}
	in := document[bundleIDCapabilityUpdate]{Data: bundleIDCapabilityUpdate{Type: resourceTypeBundleIDCapabilities, ID: id, Attributes: attributes}}
	if err := c.patch(ctx, "/v1/bundleIdCapabilities/"+url.PathEscape(id), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) deleteBundleIDCapability(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/bundleIdCapabilities/"+url.PathEscape(id), nil)
}

// listBundleIDCapabilities lists the capabilities of a bundle ID. The API has
// no operation to read a single capability, so this is how one is read. The
// relationship takes no paging parameters (App Store Connect answers "limit"
// with PARAMETER_ERROR.ILLEGAL) and returns every capability at once.
func (c *apiClient) listBundleIDCapabilities(ctx context.Context, bundleIDID string) ([]bundleIDCapabilityResource, error) {
	return listAll[bundleIDCapabilityResource](ctx, c, "/v1/bundleIds/"+url.PathEscape(bundleIDID)+"/bundleIdCapabilities", nil)
}

func (c *apiClient) findBundleIDCapabilityByType(ctx context.Context, bundleIDID, capabilityType string) (*bundleIDCapabilityResource, error) {
	capabilities, err := c.listBundleIDCapabilities(ctx, bundleIDID)
	if err != nil {
		return nil, err
	}
	for i := range capabilities {
		if capabilities[i].Attributes.CapabilityType == capabilityType {
			return &capabilities[i], nil
		}
	}
	return nil, nil
}
