package provider

import (
	"context"
	"net/url"
)

const resourceTypeBuilds resourceType = "builds"

type buildAttributes struct {
	Version         string `json:"version"`
	ProcessingState string `json:"processingState,omitempty"`
	Expired         bool   `json:"expired"`
}

type buildResource struct {
	Type       resourceType    `json:"type"`
	ID         string          `json:"id"`
	Attributes buildAttributes `json:"attributes"`
}

// listBuilds returns the app's builds with this build number for one platform
// and version. The build number is compared here too, so the result never
// depends on how the server matches filter[version].
func (c *apiClient) listBuilds(ctx context.Context, appID, platform, versionString, buildNumber string) ([]buildResource, error) {
	items, err := listAll[buildResource](ctx, c, "/v1/builds", url.Values{
		"filter[app]":                        {appID},
		"filter[version]":                    {buildNumber},
		"filter[preReleaseVersion.version]":  {versionString},
		"filter[preReleaseVersion.platform]": {platform},
		"limit":                              {"200"},
	})
	if err != nil {
		return nil, err
	}
	var builds []buildResource
	for _, item := range items {
		if item.Attributes.Version == buildNumber {
			builds = append(builds, item)
		}
	}
	return builds, nil
}
