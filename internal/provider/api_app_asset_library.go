package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	resourceTypeAppAssetLibraries                    resourceType = "appAssetLibraries"
	resourceTypeAppAssetLibraryImages                resourceType = "appAssetLibraryImages"
	resourceTypeAppAssetLibraryPlacements            resourceType = "appAssetLibraryPlacements"
	resourceTypeAppAssetLibraryPlacementOrderingReqs resourceType = "appAssetLibraryPlacementOrderingRequests"
	appAssetLibraryCategoryAppScreenshotsAndPreviews              = "APP_SCREENSHOTS_AND_PREVIEWS"
)

// screenshotPlacementTypes are the values of the specification's
// AppAssetLibraryPlacementType enum that place an image as a screenshot of an
// App Store version localization.
var screenshotPlacementTypes = []string{"APP_SCREENSHOT", "IMESSAGE_APP_SCREENSHOT"}

// maxScreenshotPlacements is how many screenshots App Store Connect takes in
// one placement group: the maxCount the asset library's reference data gives
// for the APP_SCREENSHOT and IMESSAGE_APP_SCREENSHOT placement types.
const maxScreenshotPlacements = 10

// The values of the specification's AppAssetLibraryAssetState that the
// provider acts on. The specification does not describe the states; an image
// is taken to be processed once it has left AWAITING_UPLOAD and
// UPLOAD_COMPLETE, and to be unusable in FAILED and ARCHIVED.
const (
	imageStateAwaitingUpload = "AWAITING_UPLOAD"
	imageStateUploadComplete = "UPLOAD_COMPLETE"
	imageStateFailed         = "FAILED"
	imageStateArchived       = "ARCHIVED"
)

// The value of the specification's AppAssetLibraryPlacementState for a
// placement whose asset failed.
const placementStateFailed = "FAILED"

// imageReferenceNamePrefix starts the referenceName the provider gives the
// images it uploads: "md5:" and the MD5 checksum of the file. App Store
// Connect keeps no checksum of a library image, so the name is what lets the
// provider find an image again and compare it with a file. When the name is
// taken, App Store Connect adds " (n)" to it.
const imageReferenceNamePrefix = "md5:"

var imageReferenceNamePattern = regexp.MustCompile(`^md5:([0-9a-f]{32})(?: \([0-9]+\))?$`)

// imageReferenceName is the referenceName of the image of a file with this
// MD5 checksum.
func imageReferenceName(checksum string) string {
	return imageReferenceNamePrefix + checksum
}

// checksumOfImage is the MD5 checksum the referenceName of an image carries,
// or "" when the name is not one the provider gives.
func checksumOfImage(referenceName string) string {
	if m := imageReferenceNamePattern.FindStringSubmatch(referenceName); m != nil {
		return m[1]
	}
	return ""
}

type stateDetail struct {
	Code        string `json:"code"`
	Description string `json:"description"`
}

func stateDetailsText(details []stateDetail) string {
	if len(details) == 0 {
		return "App Store Connect gave no reason"
	}
	messages := make([]string, 0, len(details))
	for _, d := range details {
		messages = append(messages, strings.Trim(strings.TrimSpace(d.Code+": "+d.Description), ":"))
	}
	return strings.Join(messages, "; ")
}

// ---- asset library ----

// getAppAssetLibraryID reads the ID of the app's asset library, which holds
// the images of every version and localization of the app.
func (c *apiClient) getAppAssetLibraryID(ctx context.Context, appID string) (string, error) {
	out := &document[resourceIdentifier]{}
	if err := c.get(ctx, "/v1/apps/"+url.PathEscape(appID)+"/assetLibrary", nil, out); err != nil {
		return "", err
	}
	return out.Data.ID, nil
}

// getAppStoreVersionAppID reads the ID of the app a version belongs to.
func (c *apiClient) getAppStoreVersionAppID(ctx context.Context, versionID string) (string, error) {
	var out struct {
		Data struct {
			Relationships struct {
				App toOneRelationship `json:"app"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v1/appStoreVersions/"+url.PathEscape(versionID), url.Values{"include": {"app"}}, &out); err != nil {
		return "", err
	}
	if out.Data.Relationships.App.Data == nil {
		return "", fmt.Errorf("the response did not name the app of App Store version %s", versionID)
	}
	return out.Data.Relationships.App.Data.ID, nil
}

// ---- appAssetLibraryImages ----

type appAssetLibraryImageAttributes struct {
	Category         string            `json:"category,omitempty"`
	FileName         string            `json:"fileName,omitempty"`
	FileSize         int64             `json:"fileSize,omitempty"`
	ReferenceName    string            `json:"referenceName,omitempty"`
	SpecID           string            `json:"specId,omitempty"`
	State            string            `json:"state,omitempty"`
	StateDetails     []stateDetail     `json:"stateDetails,omitempty"`
	UploadOperations []uploadOperation `json:"uploadOperations,omitempty"`
}

// usable tells whether a placement may show the image: it is not a failed or
// unfinished upload and was not archived.
func (a appAssetLibraryImageAttributes) usable() bool {
	switch a.State {
	case imageStateAwaitingUpload, imageStateFailed, imageStateArchived:
		return false
	}
	return true
}

type appAssetLibraryImageResource struct {
	Type       resourceType                   `json:"type"`
	ID         string                         `json:"id"`
	Attributes appAssetLibraryImageAttributes `json:"attributes"`
}

type appAssetLibraryImageCreateAttributes struct {
	Category      string `json:"category"`
	FileName      string `json:"fileName"`
	FileSize      int64  `json:"fileSize"`
	ReferenceName string `json:"referenceName"`
}

type appAssetLibraryImageCreateRelationships struct {
	AssetLibrary toOneRelationship `json:"assetLibrary"`
}

type appAssetLibraryImageCreate struct {
	Type          resourceType                            `json:"type"`
	Attributes    appAssetLibraryImageCreateAttributes    `json:"attributes"`
	Relationships appAssetLibraryImageCreateRelationships `json:"relationships"`
}

type appAssetLibraryImageUpdateAttributes struct {
	Uploaded *bool `json:"uploaded,omitempty"`
}

type appAssetLibraryImageUpdate struct {
	Type       resourceType                         `json:"type"`
	ID         string                               `json:"id"`
	Attributes appAssetLibraryImageUpdateAttributes `json:"attributes"`
}

// findAppAssetLibraryImages lists the library's images whose referenceName is
// exactly name.
func (c *apiClient) findAppAssetLibraryImages(ctx context.Context, libraryID, name string) ([]appAssetLibraryImageResource, error) {
	items, err := listAll[appAssetLibraryImageResource](ctx, c, "/v1/appAssetLibraries/"+url.PathEscape(libraryID)+"/images", url.Values{
		"filter[referenceName]": {name},
		"limit":                 {"200"},
	})
	if err != nil {
		return nil, err
	}
	matching := items[:0]
	for _, item := range items {
		if item.Attributes.ReferenceName == name {
			matching = append(matching, item)
		}
	}
	return matching, nil
}

// createAppAssetLibraryImage reserves an image in the library; App Store
// Connect answers with the upload operations that carry the file.
func (c *apiClient) createAppAssetLibraryImage(ctx context.Context, libraryID string, attributes appAssetLibraryImageCreateAttributes) (*appAssetLibraryImageResource, error) {
	out := &document[appAssetLibraryImageResource]{}
	in := document[appAssetLibraryImageCreate]{Data: appAssetLibraryImageCreate{
		Type:       resourceTypeAppAssetLibraryImages,
		Attributes: attributes,
		Relationships: appAssetLibraryImageCreateRelationships{
			AssetLibrary: toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppAssetLibraries, ID: libraryID}},
		},
	}}
	if err := c.post(ctx, "/v1/appAssetLibraryImages", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) getAppAssetLibraryImage(ctx context.Context, id string) (*appAssetLibraryImageResource, error) {
	out := &document[appAssetLibraryImageResource]{}
	if err := c.get(ctx, "/v1/appAssetLibraryImages/"+url.PathEscape(id), nil, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// commitAppAssetLibraryImage tells App Store Connect that every upload
// operation of the image is done.
func (c *apiClient) commitAppAssetLibraryImage(ctx context.Context, id string) (*appAssetLibraryImageResource, error) {
	uploaded := true
	out := &document[appAssetLibraryImageResource]{}
	in := document[appAssetLibraryImageUpdate]{Data: appAssetLibraryImageUpdate{
		Type:       resourceTypeAppAssetLibraryImages,
		ID:         id,
		Attributes: appAssetLibraryImageUpdateAttributes{Uploaded: &uploaded},
	}}
	if err := c.patch(ctx, "/v1/appAssetLibraryImages/"+url.PathEscape(id), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) deleteAppAssetLibraryImage(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/appAssetLibraryImages/"+url.PathEscape(id), nil)
}

// imageProcessingPoll is how often the state of an uploaded image is read
// while App Store Connect processes it, and imageProcessingTimeout how long
// that may take.
var (
	imageProcessingPoll    = 2 * time.Second
	imageProcessingTimeout = 10 * time.Minute
)

// waitForImageProcessing reads the image until App Store Connect has processed
// it, and fails when processing failed or did not finish in time.
func (c *apiClient) waitForImageProcessing(ctx context.Context, image *appAssetLibraryImageResource) (*appAssetLibraryImageResource, error) {
	deadline := time.Now().Add(imageProcessingTimeout)
	for {
		switch image.Attributes.State {
		case imageStateFailed:
			return image, fmt.Errorf("processing the image %s (%s) failed in App Store Connect: %s", image.ID, image.Attributes.FileName, stateDetailsText(image.Attributes.StateDetails))
		case imageStateAwaitingUpload, imageStateUploadComplete:
		default:
			return image, nil
		}
		if time.Now().After(deadline) {
			return image, fmt.Errorf("the image %s (%s) was still being processed after %s, in the state %s", image.ID, image.Attributes.FileName, imageProcessingTimeout, image.Attributes.State)
		}
		timer := time.NewTimer(imageProcessingPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return image, ctx.Err()
		case <-timer.C:
		}
		current, err := c.getAppAssetLibraryImage(ctx, image.ID)
		if err != nil {
			return image, err
		}
		image = current
	}
}

// ---- appAssetLibraryPlacements ----

type appAssetLibraryPlacementAttributes struct {
	MediaType      string        `json:"mediaType,omitempty"`
	PlacementType  string        `json:"placementType,omitempty"`
	PlacementGroup string        `json:"placementGroup,omitempty"`
	State          string        `json:"state,omitempty"`
	StateDetails   []stateDetail `json:"stateDetails,omitempty"`
}

type appAssetLibraryPlacementRelationships struct {
	Image                       *toOneRelationship `json:"image,omitempty"`
	AppStoreVersionLocalization *toOneRelationship `json:"appStoreVersionLocalization,omitempty"`
}

type appAssetLibraryPlacementResource struct {
	Type          resourceType                          `json:"type"`
	ID            string                                `json:"id"`
	Attributes    appAssetLibraryPlacementAttributes    `json:"attributes"`
	Relationships appAssetLibraryPlacementRelationships `json:"relationships"`
}

func (p appAssetLibraryPlacementResource) imageID() string {
	if p.Relationships.Image == nil || p.Relationships.Image.Data == nil {
		return ""
	}
	return p.Relationships.Image.Data.ID
}

type appAssetLibraryPlacementCreateAttributes struct {
	PlacementType  string `json:"placementType"`
	PlacementGroup string `json:"placementGroup"`
}

type appAssetLibraryPlacementCreate struct {
	Type          resourceType                             `json:"type"`
	Attributes    appAssetLibraryPlacementCreateAttributes `json:"attributes"`
	Relationships appAssetLibraryPlacementRelationships    `json:"relationships"`
}

// screenshotPlacement is a placement of a localization with the image it
// shows.
type screenshotPlacement struct {
	ID    string
	State string
	Image appAssetLibraryImageResource
}

// checksum is the MD5 checksum of the file the placement's image was uploaded
// from, as its referenceName carries it, or "" when the name carries none, or
// the image or the placement failed.
func (p screenshotPlacement) checksum() string {
	if p.State == placementStateFailed || p.Image.Attributes.State == imageStateFailed {
		return ""
	}
	return checksumOfImage(p.Image.Attributes.ReferenceName)
}

type placementPage struct {
	Data     []appAssetLibraryPlacementResource `json:"data"`
	Included []includedResource                 `json:"included,omitempty"`
	Links    pagedLinks                         `json:"links"`
}

// includedResource is one object of a response's included array, whose
// attributes are decoded once its type is known.
type includedResource struct {
	Type       resourceType    `json:"type"`
	ID         string          `json:"id"`
	Attributes json.RawMessage `json:"attributes"`
}

// listScreenshotPlacements lists the placements of one placement type and
// group of a localization, in the order App Store Connect shows them, with
// their images. Without a sort, App Store Connect lists them in no
// particular order.
func (c *apiClient) listScreenshotPlacements(ctx context.Context, localizationID, placementType, placementGroup string) ([]screenshotPlacement, error) {
	path := "/v1/appStoreVersionLocalizations/" + url.PathEscape(localizationID) + "/placements"
	endpoint := c.endpoint(path, url.Values{
		"filter[placementType]":  {placementType},
		"filter[placementGroup]": {placementGroup},
		"include":                {"image"},
		"sort":                   {"placementGroupPosition"},
		"limit":                  {"200"},
	})
	var placements []appAssetLibraryPlacementResource
	images := map[string]appAssetLibraryImageAttributes{}
	for pages := 0; endpoint != ""; pages++ {
		if pages == maxListPages {
			return nil, fmt.Errorf("listing %s stopped after %d pages without reaching the last page", path, maxListPages)
		}
		var current placementPage
		if err := c.send(ctx, http.MethodGet, endpoint, nil, &current); err != nil {
			return nil, err
		}
		placements = append(placements, current.Data...)
		for _, included := range current.Included {
			if included.Type != resourceTypeAppAssetLibraryImages {
				continue
			}
			var attributes appAssetLibraryImageAttributes
			if err := json.Unmarshal(included.Attributes, &attributes); err != nil {
				return nil, fmt.Errorf("decoding app asset library image %s: %w", included.ID, err)
			}
			images[included.ID] = attributes
		}
		next, err := c.nextPage(current.Links.Next)
		if err != nil {
			return nil, err
		}
		endpoint = next
	}

	out := make([]screenshotPlacement, 0, len(placements))
	for _, p := range placements {
		// The filters are matched here too, so a placement of another type or
		// group is never taken for one of this slot.
		if p.Attributes.PlacementType != placementType || p.Attributes.PlacementGroup != placementGroup {
			continue
		}
		imageID := p.imageID()
		if imageID == "" {
			return nil, fmt.Errorf("the response did not name the image of placement %s", p.ID)
		}
		attributes, ok := images[imageID]
		if !ok {
			return nil, fmt.Errorf("placement %s shows app asset library image %s, which the response does not include", p.ID, imageID)
		}
		out = append(out, screenshotPlacement{
			ID:    p.ID,
			State: p.Attributes.State,
			Image: appAssetLibraryImageResource{Type: resourceTypeAppAssetLibraryImages, ID: imageID, Attributes: attributes},
		})
	}
	return out, nil
}

func (c *apiClient) createScreenshotPlacement(ctx context.Context, localizationID, placementType, placementGroup, imageID string) (*appAssetLibraryPlacementResource, error) {
	out := &document[appAssetLibraryPlacementResource]{}
	in := document[appAssetLibraryPlacementCreate]{Data: appAssetLibraryPlacementCreate{
		Type:       resourceTypeAppAssetLibraryPlacements,
		Attributes: appAssetLibraryPlacementCreateAttributes{PlacementType: placementType, PlacementGroup: placementGroup},
		Relationships: appAssetLibraryPlacementRelationships{
			Image:                       &toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppAssetLibraryImages, ID: imageID}},
			AppStoreVersionLocalization: &toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppStoreVersionLocalizations, ID: localizationID}},
		},
	}}
	if err := c.post(ctx, "/v1/appAssetLibraryPlacements", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) deleteAppAssetLibraryPlacement(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/appAssetLibraryPlacements/"+url.PathEscape(id), nil)
}

// ---- appAssetLibraryPlacementOrderingRequests ----

type placementOrderingRequestAttributes struct {
	PlacementGroup string `json:"placementGroup"`
}

type placementOrderingRequestRelationships struct {
	OrderedPlacements           toManyRelationship `json:"orderedPlacements"`
	AppStoreVersionLocalization toOneRelationship  `json:"appStoreVersionLocalization"`
}

type placementOrderingRequestCreate struct {
	Type          resourceType                          `json:"type"`
	Attributes    placementOrderingRequestAttributes    `json:"attributes"`
	Relationships placementOrderingRequestRelationships `json:"relationships"`
}

type toManyRelationship struct {
	Data []resourceIdentifier `json:"data"`
}

// orderScreenshotPlacements sets the order in which the localization shows the
// placements of a placement group.
func (c *apiClient) orderScreenshotPlacements(ctx context.Context, localizationID, placementGroup string, placementIDs []string) error {
	ordered := toManyRelationship{Data: make([]resourceIdentifier, 0, len(placementIDs))}
	for _, id := range placementIDs {
		ordered.Data = append(ordered.Data, resourceIdentifier{Type: resourceTypeAppAssetLibraryPlacements, ID: id})
	}
	in := document[placementOrderingRequestCreate]{Data: placementOrderingRequestCreate{
		Type:       resourceTypeAppAssetLibraryPlacementOrderingReqs,
		Attributes: placementOrderingRequestAttributes{PlacementGroup: placementGroup},
		Relationships: placementOrderingRequestRelationships{
			OrderedPlacements:           ordered,
			AppStoreVersionLocalization: toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppStoreVersionLocalizations, ID: localizationID}},
		},
	}}
	return c.post(ctx, "/v1/appAssetLibraryPlacementOrderingRequests", in, nil)
}
