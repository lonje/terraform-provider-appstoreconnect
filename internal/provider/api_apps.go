package provider

import (
	"context"
	"net/url"
)

type appAttributes struct {
	Name          string           `json:"name"`
	BundleID      bundleIdentifier `json:"bundleId"`
	SKU           string           `json:"sku"`
	PrimaryLocale string           `json:"primaryLocale"`
}

type appResource struct {
	ID         string        `json:"id"`
	Attributes appAttributes `json:"attributes"`
}

func (c *apiClient) findAppsByBundleID(ctx context.Context, bundleID bundleIdentifier) ([]appResource, error) {
	candidates, err := listAll[appResource](ctx, c, "/v1/apps", url.Values{
		"filter[bundleId]": {string(bundleID)},
		"fields[apps]":     {"name,bundleId,sku,primaryLocale"},
		"limit":            {"200"},
	})
	if err != nil {
		return nil, err
	}
	matches := []appResource{}
	for _, app := range candidates {
		if app.Attributes.BundleID == bundleID {
			matches = append(matches, app)
		}
	}
	return matches, nil
}

// contentRightsDeclarations are the values of the app attribute
// contentRightsDeclaration in the specification.
var contentRightsDeclarations = []string{"DOES_NOT_USE_THIRD_PARTY_CONTENT", "USES_THIRD_PARTY_CONTENT"}

type appContentRightsAttributes struct {
	ContentRightsDeclaration *string `json:"contentRightsDeclaration"`
}

type appContentRightsResource struct {
	Type       resourceType               `json:"type"`
	ID         string                     `json:"id"`
	Attributes appContentRightsAttributes `json:"attributes"`
}

type appContentRightsUpdate struct {
	Type       resourceType               `json:"type"`
	ID         string                     `json:"id"`
	Attributes appContentRightsAttributes `json:"attributes"`
}

// getAppContentRights reads the content rights declaration of the app.
func (c *apiClient) getAppContentRights(ctx context.Context, appID string) (*appContentRightsResource, error) {
	out := &document[appContentRightsResource]{}
	if err := c.get(ctx, "/v1/apps/"+url.PathEscape(appID), url.Values{"fields[apps]": {"contentRightsDeclaration"}}, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// updateAppContentRights sets the content rights declaration of the app,
// leaving its other attributes as they are.
func (c *apiClient) updateAppContentRights(ctx context.Context, appID, declaration string) (*appContentRightsResource, error) {
	in := document[appContentRightsUpdate]{Data: appContentRightsUpdate{
		Type:       resourceTypeApps,
		ID:         appID,
		Attributes: appContentRightsAttributes{ContentRightsDeclaration: &declaration},
	}}
	out := &document[appContentRightsResource]{}
	if err := c.patch(ctx, "/v1/apps/"+url.PathEscape(appID), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}
