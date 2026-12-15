package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	resourceTypeAppScreenshotSets resourceType = "appScreenshotSets"
	resourceTypeAppScreenshots    resourceType = "appScreenshots"
)

// screenshotDisplayTypes are the values of the specification's
// ScreenshotDisplayType enum.
var screenshotDisplayTypes = []string{
	"APP_IPHONE_67", "APP_IPHONE_65", "APP_IPHONE_61", "APP_IPHONE_58", "APP_IPHONE_55", "APP_IPHONE_47",
	"APP_IPHONE_40", "APP_IPHONE_35",
	"APP_IPAD_PRO_3GEN_129", "APP_IPAD_PRO_3GEN_11", "APP_IPAD_PRO_129", "APP_IPAD_105", "APP_IPAD_97",
	"APP_WATCH_ULTRA", "APP_WATCH_SERIES_10", "APP_WATCH_SERIES_7", "APP_WATCH_SERIES_4", "APP_WATCH_SERIES_3",
	"APP_DESKTOP", "APP_APPLE_TV",
	"IMESSAGE_APP_IPHONE_67", "IMESSAGE_APP_IPHONE_65", "IMESSAGE_APP_IPHONE_61", "IMESSAGE_APP_IPHONE_58",
	"IMESSAGE_APP_IPHONE_55", "IMESSAGE_APP_IPHONE_47", "IMESSAGE_APP_IPHONE_40",
	"IMESSAGE_APP_IPAD_PRO_3GEN_129", "IMESSAGE_APP_IPAD_PRO_3GEN_11", "IMESSAGE_APP_IPAD_PRO_129",
	"IMESSAGE_APP_IPAD_105", "IMESSAGE_APP_IPAD_97",
	"APP_APPLE_VISION_PRO",
}

// maxScreenshotsPerSet is how many screenshots App Store Connect takes in one
// screenshot set.
const maxScreenshotsPerSet = 10

// The values of the state of the specification's AppMediaAssetState.
const (
	assetStateAwaitingUpload = "AWAITING_UPLOAD"
	assetStateUploadComplete = "UPLOAD_COMPLETE"
	assetStateComplete       = "COMPLETE"
	assetStateFailed         = "FAILED"
)

type toManyRelationship struct {
	Data []resourceIdentifier `json:"data"`
}

// ---- appScreenshotSets ----

type appScreenshotSetAttributes struct {
	ScreenshotDisplayType string `json:"screenshotDisplayType"`
}

type appScreenshotSetRelationships struct {
	AppStoreVersionLocalization toOneRelationship   `json:"appStoreVersionLocalization"`
	AppScreenshots              *toManyRelationship `json:"appScreenshots,omitempty"`
}

type appScreenshotSetResource struct {
	Type          resourceType                  `json:"type"`
	ID            string                        `json:"id"`
	Attributes    appScreenshotSetAttributes    `json:"attributes"`
	Relationships appScreenshotSetRelationships `json:"relationships"`
}

type appScreenshotSetCreateRelationships struct {
	AppStoreVersionLocalization toOneRelationship `json:"appStoreVersionLocalization"`
}

type appScreenshotSetCreate struct {
	Type          resourceType                        `json:"type"`
	Attributes    appScreenshotSetAttributes          `json:"attributes"`
	Relationships appScreenshotSetCreateRelationships `json:"relationships"`
}

// includedResource is one object of a response's included array, whose
// attributes are decoded once its type is known.
type includedResource struct {
	Type       resourceType    `json:"type"`
	ID         string          `json:"id"`
	Attributes json.RawMessage `json:"attributes"`
}

type appScreenshotSetDocument struct {
	Data     appScreenshotSetResource `json:"data"`
	Included []includedResource       `json:"included,omitempty"`
}

// appScreenshotSet is a screenshot set with its screenshots in the set's
// order.
type appScreenshotSet struct {
	ID                            string
	AppStoreVersionLocalizationID string
	ScreenshotDisplayType         string
	Screenshots                   []appScreenshotResource
}

func appStoreVersionLocalizationLink(localizationID string) toOneRelationship {
	return toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppStoreVersionLocalizations, ID: localizationID}}
}

// findAppScreenshotSet lists the screenshot sets of an App Store version
// localization and matches the display type exactly. It returns nil when the
// localization has no set of that type.
func (c *apiClient) findAppScreenshotSet(ctx context.Context, localizationID, displayType string) (*appScreenshotSetResource, error) {
	items, err := listAll[appScreenshotSetResource](ctx, c, "/v1/appStoreVersionLocalizations/"+url.PathEscape(localizationID)+"/appScreenshotSets", url.Values{"limit": {"200"}})
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].Attributes.ScreenshotDisplayType == displayType {
			item := items[i]
			item.Relationships.AppStoreVersionLocalization = appStoreVersionLocalizationLink(localizationID)
			return &item, nil
		}
	}
	return nil, nil
}

func (c *apiClient) createAppScreenshotSet(ctx context.Context, localizationID, displayType string) (*appScreenshotSetResource, error) {
	out := &document[appScreenshotSetResource]{}
	in := document[appScreenshotSetCreate]{Data: appScreenshotSetCreate{
		Type:          resourceTypeAppScreenshotSets,
		Attributes:    appScreenshotSetAttributes{ScreenshotDisplayType: displayType},
		Relationships: appScreenshotSetCreateRelationships{AppStoreVersionLocalization: appStoreVersionLocalizationLink(localizationID)},
	}}
	if err := c.post(ctx, "/v1/appScreenshotSets", in, out); err != nil {
		return nil, err
	}
	out.Data.Relationships.AppStoreVersionLocalization = appStoreVersionLocalizationLink(localizationID)
	return &out.Data, nil
}

// getAppScreenshotSet reads a screenshot set with its localization and its
// screenshots, in the order of the set's appScreenshots relationship.
func (c *apiClient) getAppScreenshotSet(ctx context.Context, id string) (*appScreenshotSet, error) {
	out := &appScreenshotSetDocument{}
	query := url.Values{
		"include":               {"appStoreVersionLocalization,appScreenshots"},
		"limit[appScreenshots]": {"50"},
	}
	if err := c.get(ctx, "/v1/appScreenshotSets/"+url.PathEscape(id), query, out); err != nil {
		return nil, err
	}
	set := &appScreenshotSet{ID: out.Data.ID, ScreenshotDisplayType: out.Data.Attributes.ScreenshotDisplayType}
	if localization := out.Data.Relationships.AppStoreVersionLocalization.Data; localization != nil {
		set.AppStoreVersionLocalizationID = localization.ID
	}
	screenshots := map[string]appScreenshotAttributes{}
	for _, included := range out.Included {
		if included.Type != resourceTypeAppScreenshots {
			continue
		}
		var attributes appScreenshotAttributes
		if err := json.Unmarshal(included.Attributes, &attributes); err != nil {
			return nil, fmt.Errorf("decoding app screenshot %s: %w", included.ID, err)
		}
		screenshots[included.ID] = attributes
	}
	if related := out.Data.Relationships.AppScreenshots; related != nil {
		for _, ref := range related.Data {
			attributes, ok := screenshots[ref.ID]
			if !ok {
				return nil, fmt.Errorf("screenshot set %s lists app screenshot %s, which the response does not include", id, ref.ID)
			}
			set.Screenshots = append(set.Screenshots, appScreenshotResource{Type: resourceTypeAppScreenshots, ID: ref.ID, Attributes: attributes})
		}
	}
	return set, nil
}

func (c *apiClient) deleteAppScreenshotSet(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/appScreenshotSets/"+url.PathEscape(id), nil)
}

// replaceAppScreenshotSetOrder replaces the set's appScreenshots relationship,
// which orders its screenshots as listed.
func (c *apiClient) replaceAppScreenshotSetOrder(ctx context.Context, setID string, screenshotIDs []string) error {
	in := toManyRelationship{Data: make([]resourceIdentifier, 0, len(screenshotIDs))}
	for _, id := range screenshotIDs {
		in.Data = append(in.Data, resourceIdentifier{Type: resourceTypeAppScreenshots, ID: id})
	}
	return c.patch(ctx, "/v1/appScreenshotSets/"+url.PathEscape(setID)+"/relationships/appScreenshots", in, nil)
}

// ---- appScreenshots ----

type httpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type uploadOperation struct {
	Method         string       `json:"method"`
	URL            string       `json:"url"`
	Length         int64        `json:"length"`
	Offset         int64        `json:"offset"`
	RequestHeaders []httpHeader `json:"requestHeaders,omitempty"`
}

type appMediaStateError struct {
	Code        string `json:"code"`
	Description string `json:"description"`
}

type appMediaAssetState struct {
	Errors   []appMediaStateError `json:"errors,omitempty"`
	Warnings []appMediaStateError `json:"warnings,omitempty"`
	State    string               `json:"state"`
}

type appScreenshotAttributes struct {
	FileSize           int64               `json:"fileSize"`
	FileName           string              `json:"fileName"`
	SourceFileChecksum string              `json:"sourceFileChecksum,omitempty"`
	UploadOperations   []uploadOperation   `json:"uploadOperations,omitempty"`
	AssetDeliveryState *appMediaAssetState `json:"assetDeliveryState,omitempty"`
}

// deliveryState is the screenshot's assetDeliveryState state, or "" when App
// Store Connect does not report one.
func (a appScreenshotAttributes) deliveryState() string {
	if a.AssetDeliveryState == nil {
		return ""
	}
	return a.AssetDeliveryState.State
}

// deliveryErrors joins the codes and descriptions of the screenshot's delivery
// errors.
func (a appScreenshotAttributes) deliveryErrors() string {
	if a.AssetDeliveryState == nil || len(a.AssetDeliveryState.Errors) == 0 {
		return "App Store Connect gave no reason"
	}
	messages := make([]string, 0, len(a.AssetDeliveryState.Errors))
	for _, e := range a.AssetDeliveryState.Errors {
		messages = append(messages, strings.TrimSpace(e.Code+": "+e.Description))
	}
	return strings.Join(messages, "; ")
}

type appScreenshotResource struct {
	Type       resourceType            `json:"type"`
	ID         string                  `json:"id"`
	Attributes appScreenshotAttributes `json:"attributes"`
}

type appScreenshotCreateAttributes struct {
	FileSize int64  `json:"fileSize"`
	FileName string `json:"fileName"`
}

type appScreenshotCreateRelationships struct {
	AppScreenshotSet toOneRelationship `json:"appScreenshotSet"`
}

type appScreenshotCreate struct {
	Type          resourceType                     `json:"type"`
	Attributes    appScreenshotCreateAttributes    `json:"attributes"`
	Relationships appScreenshotCreateRelationships `json:"relationships"`
}

type appScreenshotUpdateAttributes struct {
	SourceFileChecksum *string `json:"sourceFileChecksum,omitempty"`
	Uploaded           *bool   `json:"uploaded,omitempty"`
}

type appScreenshotUpdate struct {
	Type       resourceType                  `json:"type"`
	ID         string                        `json:"id"`
	Attributes appScreenshotUpdateAttributes `json:"attributes"`
}

// createAppScreenshot reserves a screenshot in a set; App Store Connect answers
// with the upload operations that carry the file.
func (c *apiClient) createAppScreenshot(ctx context.Context, setID string, attributes appScreenshotCreateAttributes) (*appScreenshotResource, error) {
	out := &document[appScreenshotResource]{}
	in := document[appScreenshotCreate]{Data: appScreenshotCreate{
		Type:       resourceTypeAppScreenshots,
		Attributes: attributes,
		Relationships: appScreenshotCreateRelationships{
			AppScreenshotSet: toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppScreenshotSets, ID: setID}},
		},
	}}
	if err := c.post(ctx, "/v1/appScreenshots", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) getAppScreenshot(ctx context.Context, id string) (*appScreenshotResource, error) {
	out := &document[appScreenshotResource]{}
	if err := c.get(ctx, "/v1/appScreenshots/"+url.PathEscape(id), nil, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// commitAppScreenshot tells App Store Connect that every upload operation of
// the screenshot is done, with the MD5 checksum of the file, which App Store
// Connect keeps as the screenshot's sourceFileChecksum.
func (c *apiClient) commitAppScreenshot(ctx context.Context, id, checksum string) (*appScreenshotResource, error) {
	uploaded := true
	out := &document[appScreenshotResource]{}
	in := document[appScreenshotUpdate]{Data: appScreenshotUpdate{
		Type:       resourceTypeAppScreenshots,
		ID:         id,
		Attributes: appScreenshotUpdateAttributes{SourceFileChecksum: &checksum, Uploaded: &uploaded},
	}}
	if err := c.patch(ctx, "/v1/appScreenshots/"+url.PathEscape(id), in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

func (c *apiClient) deleteAppScreenshot(ctx context.Context, id string) error {
	return c.delete(ctx, "/v1/appScreenshots/"+url.PathEscape(id), nil)
}

// ---- asset uploads ----

// maxAssetErrorBytes caps how much of a failed upload's answer goes into the
// error.
const maxAssetErrorBytes = 512

// uploadAsset carries out the upload operations App Store Connect gave for an
// asset, each sending its part of data to the URL it names. The requests go to
// Apple's asset storage, not to the API, so they carry only the operation's
// own headers and never the API's bearer token.
func uploadAsset(ctx context.Context, client *http.Client, operations []uploadOperation, data []byte) error {
	if len(operations) == 0 {
		return errors.New("the screenshot came without upload operations")
	}
	for i, op := range operations {
		if op.Offset < 0 || op.Length < 0 || op.Offset+op.Length > int64(len(data)) {
			return fmt.Errorf("upload operation %d asks for bytes %d to %d of a %d-byte file", i+1, op.Offset, op.Offset+op.Length, len(data))
		}
		target, err := url.Parse(op.URL)
		if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" {
			return fmt.Errorf("upload operation %d has an invalid URL", i+1)
		}
		method := op.Method
		if method == "" {
			method = http.MethodPut
		}
		part := data[op.Offset : op.Offset+op.Length]
		req, err := http.NewRequestWithContext(ctx, method, op.URL, bytes.NewReader(part))
		if err != nil {
			return fmt.Errorf("upload operation %d: %w", i+1, err)
		}
		req.ContentLength = int64(len(part))
		for _, header := range op.RequestHeaders {
			req.Header.Set(header.Name, header.Value)
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("upload operation %d of %d failed: %w", i+1, len(operations), err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAssetErrorBytes))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("upload operation %d of %d failed with HTTP %d: %s", i+1, len(operations), resp.StatusCode, strings.TrimSpace(string(body)))
		}
	}
	return nil
}

// screenshotDeliveryPoll is how often the delivery state of an uploaded
// screenshot is read while App Store Connect processes it, and
// screenshotDeliveryTimeout how long that may take.
var (
	screenshotDeliveryPoll    = 2 * time.Second
	screenshotDeliveryTimeout = 10 * time.Minute
)

// waitForScreenshotDelivery reads the screenshot until App Store Connect has
// processed it, and fails when processing failed or did not finish in time.
func (c *apiClient) waitForScreenshotDelivery(ctx context.Context, screenshot *appScreenshotResource) (*appScreenshotResource, error) {
	deadline := time.Now().Add(screenshotDeliveryTimeout)
	for {
		switch screenshot.Attributes.deliveryState() {
		case assetStateComplete:
			return screenshot, nil
		case assetStateFailed:
			return screenshot, fmt.Errorf("processing the screenshot %s (%s) failed in App Store Connect: %s", screenshot.ID, screenshot.Attributes.FileName, screenshot.Attributes.deliveryErrors())
		}
		if time.Now().After(deadline) {
			return screenshot, fmt.Errorf("the screenshot %s (%s) was still being processed after %s, in the state %s", screenshot.ID, screenshot.Attributes.FileName, screenshotDeliveryTimeout, screenshot.Attributes.deliveryState())
		}
		timer := time.NewTimer(screenshotDeliveryPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return screenshot, ctx.Err()
		case <-timer.C:
		}
		current, err := c.getAppScreenshot(ctx, screenshot.ID)
		if err != nil {
			return screenshot, err
		}
		screenshot = current
	}
}
