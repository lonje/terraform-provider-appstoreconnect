package provider

import (
	"context"
	"net/url"
)

const resourceTypeAppStoreReviewDetails resourceType = "appStoreReviewDetails"

type appStoreReviewDetailAttributes struct {
	ContactFirstName    string `json:"contactFirstName"`
	ContactLastName     string `json:"contactLastName"`
	ContactPhone        string `json:"contactPhone"`
	ContactEmail        string `json:"contactEmail"`
	DemoAccountName     string `json:"demoAccountName"`
	DemoAccountPassword string `json:"demoAccountPassword"`
	DemoAccountRequired bool   `json:"demoAccountRequired"`
	Notes               string `json:"notes"`
}

type appStoreReviewDetailRelationships struct {
	AppStoreVersion toOneRelationship `json:"appStoreVersion"`
}

type appStoreReviewDetailResource struct {
	Type          resourceType                      `json:"type"`
	ID            string                            `json:"id"`
	Attributes    appStoreReviewDetailAttributes    `json:"attributes"`
	Relationships appStoreReviewDetailRelationships `json:"relationships"`
}

// appStoreReviewDetailChanges maps an API attribute name to its value. A nil
// value is sent as JSON null, which clears the attribute.
type appStoreReviewDetailChanges map[string]any

type appStoreReviewDetailCreate struct {
	Type          resourceType                      `json:"type"`
	Attributes    appStoreReviewDetailChanges       `json:"attributes"`
	Relationships appStoreReviewDetailRelationships `json:"relationships"`
}

type appStoreReviewDetailUpdate struct {
	Type       resourceType                `json:"type"`
	ID         string                      `json:"id"`
	Attributes appStoreReviewDetailChanges `json:"attributes"`
}

func (c *apiClient) getAppStoreReviewDetail(ctx context.Context, id string) (*appStoreReviewDetailResource, error) {
	out := &document[appStoreReviewDetailResource]{}
	if err := c.get(ctx, "/v1/appStoreReviewDetails/"+url.PathEscape(id), url.Values{"include": {"appStoreVersion"}}, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// findAppStoreReviewDetail returns the version's review detail, or nil when it
// has none yet. The specification does not say how a missing one is reported,
// so an empty document and a 404 both count, after making sure that the 404 is
// not about the version itself.
func (c *apiClient) findAppStoreReviewDetail(ctx context.Context, versionID string) (*appStoreReviewDetailResource, error) {
	out := &document[*appStoreReviewDetailResource]{}
	err := c.get(ctx, "/v1/appStoreVersions/"+url.PathEscape(versionID)+"/appStoreReviewDetail", nil, out)
	if err != nil {
		if !isNotFound(err) {
			return nil, err
		}
		if _, err := c.getAppStoreVersion(ctx, versionID); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if out.Data == nil || out.Data.ID == "" {
		return nil, nil
	}
	return out.Data, nil
}

func (c *apiClient) createAppStoreReviewDetail(ctx context.Context, versionID string, attributes appStoreReviewDetailChanges) (*appStoreReviewDetailResource, error) {
	out := &document[appStoreReviewDetailResource]{}
	in := document[appStoreReviewDetailCreate]{Data: appStoreReviewDetailCreate{
		Type:          resourceTypeAppStoreReviewDetails,
		Attributes:    attributes,
		Relationships: appStoreReviewDetailRelationships{AppStoreVersion: appStoreVersionLink(versionID)},
	}}
	if err := c.post(ctx, "/v1/appStoreReviewDetails", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) updateAppStoreReviewDetail(ctx context.Context, id string, attributes appStoreReviewDetailChanges) (*appStoreReviewDetailResource, error) {
	out := &document[appStoreReviewDetailResource]{}
	in := document[appStoreReviewDetailUpdate]{Data: appStoreReviewDetailUpdate{Type: resourceTypeAppStoreReviewDetails, ID: id, Attributes: attributes}}
	if err := c.patch(ctx, "/v1/appStoreReviewDetails/"+url.PathEscape(id), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}
