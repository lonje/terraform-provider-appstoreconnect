package provider

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

// fakeAssetPartSize is the size of the parts the fake splits an upload into,
// small so that test files take several upload operations.
const fakeAssetPartSize = 16

// fakeAppScreenshots is the in-memory state behind the appScreenshotSets and
// appScreenshots endpoints and the asset server their uploads go to. Its
// fields are guarded by the fake's mutex.
type fakeAppScreenshots struct {
	sets        map[string]*fakeScreenshotSet
	screenshots map[string]*fakeScreenshot
	assetURL    string

	// failDelivery names the files whose processing fails.
	failDelivery map[string]bool
	// assetFailures is how many asset requests fail with a 503 before the
	// next one is let through.
	assetFailures int
	// createFailure makes the next screenshot create fail.
	createFailure fakeCreateFailure

	setCreates        int
	setDeletes        int
	screenshotCreates int
	screenshotCommits int
	screenshotDeletes int
	reorders          [][]string
	assetPuts         int
	assetWithToken    int
}

type fakeScreenshotSet struct {
	localizationID string
	displayType    string
	screenshots    []string
}

type fakeScreenshot struct {
	setID      string
	attributes appScreenshotAttributes
	data       []byte
	received   int64
}

func (f *fakeAppStoreConnect) registerAppScreenshotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/appStoreVersionLocalizations/{id}/appScreenshotSets", f.listAppScreenshotSets)
	mux.HandleFunc("POST /v1/appScreenshotSets", f.createAppScreenshotSet)
	mux.HandleFunc("GET /v1/appScreenshotSets/{id}", f.getAppScreenshotSet)
	mux.HandleFunc("DELETE /v1/appScreenshotSets/{id}", f.deleteAppScreenshotSet)
	mux.HandleFunc("PATCH /v1/appScreenshotSets/{id}/relationships/appScreenshots", f.reorderAppScreenshots)
	mux.HandleFunc("POST /v1/appScreenshots", f.createAppScreenshot)
	mux.HandleFunc("GET /v1/appScreenshots/{id}", f.getAppScreenshot)
	mux.HandleFunc("PATCH /v1/appScreenshots/{id}", f.commitAppScreenshot)
	mux.HandleFunc("DELETE /v1/appScreenshots/{id}", f.deleteAppScreenshot)
}

func (f *fakeAppStoreConnect) initAppScreenshots() {
	if f.appScreenshots.sets == nil {
		f.appScreenshots.sets = map[string]*fakeScreenshotSet{}
		f.appScreenshots.screenshots = map[string]*fakeScreenshot{}
		f.appScreenshots.failDelivery = map[string]bool{}
	}
}

// setupScreenshotFake is setupFake with an asset server for the uploads, the
// delivery polls cut to a millisecond and asset retries that do not wait.
func setupScreenshotFake(t *testing.T) *fakeAppStoreConnect {
	t.Helper()
	fake := setupFake(t)
	assets := httptest.NewServer(http.HandlerFunc(fake.serveAsset))
	t.Cleanup(assets.Close)
	fake.mu.Lock()
	fake.initAppScreenshots()
	fake.appScreenshots.assetURL = assets.URL
	fake.mu.Unlock()

	savedPoll, savedClient := screenshotDeliveryPoll, assetUploadClient
	screenshotDeliveryPoll = time.Millisecond
	assetUploadClient = newAssetUploadClient()
	retrying := assetUploadClient.Transport.(*retryablehttp.RoundTripper).Client
	retrying.RetryWaitMin, retrying.RetryWaitMax = time.Millisecond, time.Millisecond
	t.Cleanup(func() { screenshotDeliveryPoll, assetUploadClient = savedPoll, savedClient })
	return fake
}

// addAppScreenshotSet seeds a set of a localization.
func (f *fakeAppStoreConnect) addAppScreenshotSet(localizationID, displayType string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	id := f.newID("ASS")
	f.appScreenshots.sets[id] = &fakeScreenshotSet{localizationID: localizationID, displayType: displayType}
	return id
}

// addAppScreenshot seeds a processed screenshot at the end of a set.
func (f *fakeAppStoreConnect) addAppScreenshot(setID, fileName string, data []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	id := f.newID("ASC")
	sum := md5.Sum(data)
	f.appScreenshots.screenshots[id] = &fakeScreenshot{
		setID: setID,
		attributes: appScreenshotAttributes{
			FileName:           fileName,
			FileSize:           int64(len(data)),
			SourceFileChecksum: hex.EncodeToString(sum[:]),
			AssetDeliveryState: &appMediaAssetState{State: assetStateComplete},
		},
		data:     data,
		received: int64(len(data)),
	}
	set := f.appScreenshots.sets[setID]
	set.screenshots = append(set.screenshots, id)
	return id
}

// screenshotSetEditable tells whether the version of the set's localization
// is editable.
func (f *fakeAppStoreConnect) screenshotSetEditable(set *fakeScreenshotSet) bool {
	localization, ok := f.appStoreVersions.localizations[set.localizationID]
	if !ok {
		return false
	}
	return f.appStoreVersions.versions[localization.versionID].attributes.editable()
}

// ---- appScreenshotSets ----

func (f *fakeAppStoreConnect) appScreenshotSetResource(id string) appScreenshotSetResource {
	set := f.appScreenshots.sets[id]
	return appScreenshotSetResource{Type: resourceTypeAppScreenshotSets, ID: id, Attributes: appScreenshotSetAttributes{ScreenshotDisplayType: set.displayType}}
}

func (f *fakeAppStoreConnect) listAppScreenshotSets(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	localizationID := r.PathValue("id")
	if _, ok := f.appStoreVersions.localizations[localizationID]; !ok {
		writeNotFound(w, "appStoreVersionLocalizations", localizationID)
		return
	}
	out := []appScreenshotSetResource{}
	for _, id := range slices.Sorted(maps.Keys(f.appScreenshots.sets)) {
		if f.appScreenshots.sets[id].localizationID == localizationID {
			out = append(out, f.appScreenshotSetResource(id))
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) createAppScreenshotSet(w http.ResponseWriter, r *http.Request) {
	var in document[appScreenshotSetCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	if in.Data.Type != resourceTypeAppScreenshotSets || in.Data.Relationships.AppStoreVersionLocalization.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appScreenshotSets and an appStoreVersionLocalization relationship are required")
		return
	}
	displayType := in.Data.Attributes.ScreenshotDisplayType
	if !slices.Contains(screenshotDisplayTypes, displayType) {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", fmt.Sprintf("%q is not a screenshot display type", displayType))
		return
	}
	localizationID := in.Data.Relationships.AppStoreVersionLocalization.Data.ID
	if _, ok := f.appStoreVersions.localizations[localizationID]; !ok {
		writeNotFound(w, "appStoreVersionLocalizations", localizationID)
		return
	}
	set := &fakeScreenshotSet{localizationID: localizationID, displayType: displayType}
	if !f.screenshotSetEditable(set) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	for _, other := range f.appScreenshots.sets {
		if other.localizationID == localizationID && other.displayType == displayType {
			writeAttributeConflict(w, "screenshotDisplayType", "A screenshot set of this display type already exists for the localization.")
			return
		}
	}
	f.appScreenshots.setCreates++
	failure := f.createFailure
	f.createFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	id := f.newID("ASS")
	f.appScreenshots.sets[id] = set
	if failure == createFailsAfterPersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	writeJSON(w, http.StatusCreated, document[appScreenshotSetResource]{Data: f.appScreenshotSetResource(id)})
}

func (f *fakeAppStoreConnect) getAppScreenshotSet(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	id := r.PathValue("id")
	set, ok := f.appScreenshots.sets[id]
	if !ok {
		writeNotFound(w, "appScreenshotSets", id)
		return
	}
	out := appScreenshotSetDocument{Data: f.appScreenshotSetResource(id)}
	if includesRelationship(r, "appStoreVersionLocalization") {
		out.Data.Relationships.AppStoreVersionLocalization = appStoreVersionLocalizationLink(set.localizationID)
	}
	if includesRelationship(r, "appScreenshots") {
		limit, err := strconv.Atoi(r.URL.Query().Get("limit[appScreenshots]"))
		if err != nil || limit > 50 {
			writeError(w, http.StatusBadRequest, "PARAMETER_ERROR.INVALID", "limit[appScreenshots] must be at most 50")
			return
		}
		out.Data.Relationships.AppScreenshots = &toManyRelationship{Data: []resourceIdentifier{}}
		for _, screenshotID := range set.screenshots {
			out.Data.Relationships.AppScreenshots.Data = append(out.Data.Relationships.AppScreenshots.Data, resourceIdentifier{Type: resourceTypeAppScreenshots, ID: screenshotID})
			attributes, _ := json.Marshal(f.appScreenshots.screenshots[screenshotID].attributes)
			out.Included = append(out.Included, includedResource{Type: resourceTypeAppScreenshots, ID: screenshotID, Attributes: attributes})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (f *fakeAppStoreConnect) deleteAppScreenshotSet(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	id := r.PathValue("id")
	set, ok := f.appScreenshots.sets[id]
	if !ok {
		writeNotFound(w, "appScreenshotSets", id)
		return
	}
	if !f.screenshotSetEditable(set) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	f.appScreenshots.setDeletes++
	for _, screenshotID := range set.screenshots {
		delete(f.appScreenshots.screenshots, screenshotID)
	}
	delete(f.appScreenshots.sets, id)
	if f.deleteReportsNotFound {
		writeNotFound(w, "appScreenshotSets", id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeAppStoreConnect) reorderAppScreenshots(w http.ResponseWriter, r *http.Request) {
	var in toManyRelationship
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	id := r.PathValue("id")
	set, ok := f.appScreenshots.sets[id]
	if !ok {
		writeNotFound(w, "appScreenshotSets", id)
		return
	}
	if !f.screenshotSetEditable(set) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	order := make([]string, 0, len(in.Data))
	for _, ref := range in.Data {
		if ref.Type != resourceTypeAppScreenshots {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "only appScreenshots can be listed")
			return
		}
		order = append(order, ref.ID)
	}
	if !slices.Equal(slices.Sorted(slices.Values(order)), slices.Sorted(slices.Values(set.screenshots))) {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "the order must list every screenshot of the set once")
		return
	}
	f.appScreenshots.reorders = append(f.appScreenshots.reorders, order)
	set.screenshots = order
	w.WriteHeader(http.StatusNoContent)
}

// ---- appScreenshots ----

func (f *fakeAppStoreConnect) appScreenshotResource(id string) appScreenshotResource {
	return appScreenshotResource{Type: resourceTypeAppScreenshots, ID: id, Attributes: f.appScreenshots.screenshots[id].attributes}
}

func (f *fakeAppStoreConnect) createAppScreenshot(w http.ResponseWriter, r *http.Request) {
	var in document[appScreenshotCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	if in.Data.Type != resourceTypeAppScreenshots || in.Data.Relationships.AppScreenshotSet.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appScreenshots and an appScreenshotSet relationship are required")
		return
	}
	setID := in.Data.Relationships.AppScreenshotSet.Data.ID
	set, ok := f.appScreenshots.sets[setID]
	if !ok {
		writeNotFound(w, "appScreenshotSets", setID)
		return
	}
	if !f.screenshotSetEditable(set) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	if len(set.screenshots) >= maxScreenshotsPerSet {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "the screenshot set is full")
		return
	}
	a := in.Data.Attributes
	if a.FileName == "" || a.FileSize <= 0 {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.REQUIRED", "fileName and fileSize are required")
		return
	}
	f.appScreenshots.screenshotCreates++
	failure := f.appScreenshots.createFailure
	f.appScreenshots.createFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	id := f.newID("ASC")
	var operations []uploadOperation
	for offset := int64(0); offset < a.FileSize; offset += fakeAssetPartSize {
		operations = append(operations, uploadOperation{
			Method:         http.MethodPut,
			URL:            fmt.Sprintf("%s/assets/%s/%d", f.appScreenshots.assetURL, id, offset),
			Offset:         offset,
			Length:         min(fakeAssetPartSize, a.FileSize-offset),
			RequestHeaders: []httpHeader{{Name: "Content-Type", Value: "image/png"}},
		})
	}
	f.appScreenshots.screenshots[id] = &fakeScreenshot{
		setID: setID,
		attributes: appScreenshotAttributes{
			FileName:           a.FileName,
			FileSize:           a.FileSize,
			UploadOperations:   operations,
			AssetDeliveryState: &appMediaAssetState{State: assetStateAwaitingUpload},
		},
		data: make([]byte, a.FileSize),
	}
	set.screenshots = append(set.screenshots, id)
	if failure == createFailsAfterPersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	writeJSON(w, http.StatusCreated, document[appScreenshotResource]{Data: f.appScreenshotResource(id)})
}

// getAppScreenshot reports a committed screenshot as processed on the first
// read after the commit: COMPLETE when its bytes arrived and match its
// checksum, FAILED otherwise or when its file is listed in failDelivery.
func (f *fakeAppStoreConnect) getAppScreenshot(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	id := r.PathValue("id")
	screenshot, ok := f.appScreenshots.screenshots[id]
	if !ok {
		writeNotFound(w, "appScreenshots", id)
		return
	}
	if screenshot.attributes.deliveryState() == assetStateUploadComplete {
		sum := md5.Sum(screenshot.data)
		switch {
		case f.appScreenshots.failDelivery[screenshot.attributes.FileName]:
			screenshot.attributes.AssetDeliveryState = &appMediaAssetState{State: assetStateFailed, Errors: []appMediaStateError{{
				Code: "IMAGE_INCORRECT_DIMENSIONS", Description: "The dimensions of one or more screenshots are wrong.",
			}}}
		case screenshot.received != screenshot.attributes.FileSize || hex.EncodeToString(sum[:]) != screenshot.attributes.SourceFileChecksum:
			screenshot.attributes.AssetDeliveryState = &appMediaAssetState{State: assetStateFailed, Errors: []appMediaStateError{{
				Code: "ASSET_CHECKSUM_MISMATCH", Description: "The uploaded file does not match its checksum.",
			}}}
		default:
			screenshot.attributes.AssetDeliveryState = &appMediaAssetState{State: assetStateComplete}
		}
	}
	writeJSON(w, http.StatusOK, document[appScreenshotResource]{Data: f.appScreenshotResource(id)})
}

func (f *fakeAppStoreConnect) commitAppScreenshot(w http.ResponseWriter, r *http.Request) {
	var in document[appScreenshotUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	id := r.PathValue("id")
	screenshot, ok := f.appScreenshots.screenshots[id]
	if !ok {
		writeNotFound(w, "appScreenshots", id)
		return
	}
	a := in.Data.Attributes
	if in.Data.ID != id || in.Data.Type != resourceTypeAppScreenshots || a.Uploaded == nil || !*a.Uploaded || a.SourceFileChecksum == nil {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "uploaded=true and sourceFileChecksum are expected")
		return
	}
	if screenshot.attributes.deliveryState() != assetStateAwaitingUpload {
		writeStateError(w, "the screenshot is not awaiting an upload")
		return
	}
	f.appScreenshots.screenshotCommits++
	screenshot.attributes.SourceFileChecksum = *a.SourceFileChecksum
	screenshot.attributes.UploadOperations = nil
	screenshot.attributes.AssetDeliveryState = &appMediaAssetState{State: assetStateUploadComplete}
	writeJSON(w, http.StatusOK, document[appScreenshotResource]{Data: f.appScreenshotResource(id)})
}

func (f *fakeAppStoreConnect) deleteAppScreenshot(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAppScreenshots()
	id := r.PathValue("id")
	screenshot, ok := f.appScreenshots.screenshots[id]
	if !ok {
		writeNotFound(w, "appScreenshots", id)
		return
	}
	set := f.appScreenshots.sets[screenshot.setID]
	if !f.screenshotSetEditable(set) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	f.appScreenshots.screenshotDeletes++
	set.screenshots = slices.DeleteFunc(set.screenshots, func(s string) bool { return s == id })
	delete(f.appScreenshots.screenshots, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---- asset storage ----

// serveAsset takes one part of an upload, PUT /assets/{id}/{offset}. It
// refuses a request that carries an Authorization header, since the asset
// storage is not the API.
func (f *fakeAppStoreConnect) serveAsset(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/assets/")
	slash := strings.LastIndex(rest, "/")
	if !ok || slash < 0 || r.Method != http.MethodPut {
		http.Error(w, "unexpected asset request", http.StatusBadRequest)
		return
	}
	screenshotID := rest[:slash]
	offset, err := strconv.ParseInt(rest[slash+1:], 10, 64)
	if err != nil {
		http.Error(w, "unexpected asset path", http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppScreenshots()
	if r.Header.Get("Authorization") != "" {
		f.appScreenshots.assetWithToken++
		http.Error(w, "the asset storage takes no API token", http.StatusForbidden)
		return
	}
	if f.appScreenshots.assetFailures > 0 {
		f.appScreenshots.assetFailures--
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	screenshot, found := f.appScreenshots.screenshots[screenshotID]
	if !found || screenshot.attributes.deliveryState() != assetStateAwaitingUpload {
		http.Error(w, "no upload is expected", http.StatusNotFound)
		return
	}
	if r.Header.Get("Content-Type") != "image/png" {
		http.Error(w, "the operation's headers were not sent", http.StatusBadRequest)
		return
	}
	if offset+int64(len(body)) > int64(len(screenshot.data)) || int64(len(body)) != min(fakeAssetPartSize, screenshot.attributes.FileSize-offset) {
		http.Error(w, "the part does not match its operation", http.StatusBadRequest)
		return
	}
	f.appScreenshots.assetPuts++
	copy(screenshot.data[offset:], body)
	screenshot.received += int64(len(body))
	w.WriteHeader(http.StatusOK)
}
