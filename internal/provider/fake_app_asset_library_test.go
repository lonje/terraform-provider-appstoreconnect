package provider

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// fakeAssetLibrary is the in-memory state behind the app asset library
// endpoints and the asset server their uploads go to. Its fields are guarded
// by the fake's mutex.
type fakeAssetLibrary struct {
	images     map[string]*fakeLibraryImage
	placements map[string]*fakePlacement
	assetURL   string

	// failProcessing names the files whose processing fails.
	failProcessing map[string]bool
	// assetFailures is how many asset requests fail with a 503 before the
	// next one is let through.
	assetFailures int
	// imageCreateFailure and placementCreateFailure make the next create of
	// their kind fail.
	imageCreateFailure     fakeCreateFailure
	placementCreateFailure fakeCreateFailure

	imageCreates     int
	imageCommits     int
	imageDeletes     int
	placementCreates int
	placementDeletes int
	orderings        [][]string
	assetPuts        int
	assetWithToken   int
}

type fakeLibraryImage struct {
	libraryID  string
	attributes appAssetLibraryImageAttributes
	data       []byte
	received   int64
}

type fakePlacement struct {
	localizationID string
	placementType  string
	placementGroup string
	imageID        string
	state          string
	position       int
}

func (f *fakeAppStoreConnect) registerAssetLibraryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{id}/assetLibrary", f.getAppAssetLibrary)
	mux.HandleFunc("GET /v1/appAssetLibraries/{id}/images", f.listLibraryImages)
	mux.HandleFunc("POST /v1/appAssetLibraryImages", f.createLibraryImage)
	mux.HandleFunc("GET /v1/appAssetLibraryImages/{id}", f.getLibraryImage)
	mux.HandleFunc("PATCH /v1/appAssetLibraryImages/{id}", f.commitLibraryImage)
	mux.HandleFunc("DELETE /v1/appAssetLibraryImages/{id}", f.deleteLibraryImage)
	mux.HandleFunc("GET /v1/appStoreVersionLocalizations/{id}/placements", f.listLocalizationPlacements)
	mux.HandleFunc("POST /v1/appAssetLibraryPlacements", f.createPlacement)
	mux.HandleFunc("DELETE /v1/appAssetLibraryPlacements/{id}", f.deletePlacement)
	mux.HandleFunc("POST /v1/appAssetLibraryPlacementOrderingRequests", f.orderPlacements)
}

func (f *fakeAppStoreConnect) initAssetLibrary() {
	if f.assetLibrary.images == nil {
		f.assetLibrary.images = map[string]*fakeLibraryImage{}
		f.assetLibrary.placements = map[string]*fakePlacement{}
		f.assetLibrary.failProcessing = map[string]bool{}
	}
}

// fakeLibraryID is the ID of an app's asset library.
func fakeLibraryID(appID string) string {
	return "LIB" + appID
}

// setupAssetLibraryFake is setupFake with an asset server for the uploads,
// processing polls cut to a millisecond and asset retries that do not wait.
func setupAssetLibraryFake(t *testing.T) *fakeAppStoreConnect {
	t.Helper()
	fake := setupFake(t)
	assets := httptest.NewServer(http.HandlerFunc(fake.serveAsset))
	t.Cleanup(assets.Close)
	fake.mu.Lock()
	fake.initAssetLibrary()
	fake.assetLibrary.assetURL = assets.URL
	fake.mu.Unlock()

	savedPoll, savedClient := imageProcessingPoll, assetUploadClient
	imageProcessingPoll = time.Millisecond
	assetUploadClient = newAssetUploadClient()
	retrying := assetUploadClient.Transport.(*retryablehttp.RoundTripper).Client
	retrying.RetryWaitMin, retrying.RetryWaitMax = time.Millisecond, time.Millisecond
	t.Cleanup(func() { imageProcessingPoll, assetUploadClient = savedPoll, savedClient })
	return fake
}

// addLibraryImage seeds a processed image in an app's asset library.
func (f *fakeAppStoreConnect) addLibraryImage(appID, referenceName, fileName string, data []byte, state string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	id := f.newID("IMG")
	f.assetLibrary.images[id] = &fakeLibraryImage{
		libraryID: fakeLibraryID(appID),
		attributes: appAssetLibraryImageAttributes{
			Category: appAssetLibraryCategoryAppScreenshotsAndPreviews, FileName: fileName, FileSize: int64(len(data)),
			ReferenceName: referenceName, State: state,
		},
		data:     data,
		received: int64(len(data)),
	}
	return id
}

// addPlacement seeds a placement at the end of its group.
func (f *fakeAppStoreConnect) addPlacement(localizationID, placementType, placementGroup, imageID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	return f.storePlacement(localizationID, placementType, placementGroup, imageID)
}

func (f *fakeAppStoreConnect) storePlacement(localizationID, placementType, placementGroup, imageID string) string {
	id := f.newID("PLC")
	position := 0
	for _, p := range f.assetLibrary.placements {
		if p.localizationID == localizationID && p.placementGroup == placementGroup {
			position = max(position, p.position+1)
		}
	}
	f.assetLibrary.placements[id] = &fakePlacement{
		localizationID: localizationID, placementType: placementType, placementGroup: placementGroup,
		imageID: imageID, state: "ACTIVE", position: position,
	}
	return id
}

// localizationEditable tells whether the version of a localization is
// editable.
func (f *fakeAppStoreConnect) localizationEditable(localizationID string) bool {
	localization, ok := f.appStoreVersions.localizations[localizationID]
	if !ok {
		return false
	}
	return f.appStoreVersions.versions[localization.versionID].attributes.editable()
}

// libraryOfLocalization is the asset library of the app of a localization.
func (f *fakeAppStoreConnect) libraryOfLocalization(localizationID string) string {
	localization := f.appStoreVersions.localizations[localizationID]
	return fakeLibraryID(f.appStoreVersions.versions[localization.versionID].appID)
}

// placementsOf lists the placements of a localization's group in their order.
func (f *fakeAppStoreConnect) placementsOf(localizationID, placementGroup string) []string {
	var ids []string
	for _, id := range slices.Sorted(maps.Keys(f.assetLibrary.placements)) {
		p := f.assetLibrary.placements[id]
		if p.localizationID == localizationID && p.placementGroup == placementGroup {
			ids = append(ids, id)
		}
	}
	slices.SortStableFunc(ids, func(a, b string) int {
		return cmp.Compare(f.assetLibrary.placements[a].position, f.assetLibrary.placements[b].position)
	})
	return ids
}

// ---- asset library ----

func (f *fakeAppStoreConnect) getAppAssetLibrary(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	writeJSON(w, http.StatusOK, document[resourceIdentifier]{Data: resourceIdentifier{Type: resourceTypeAppAssetLibraries, ID: fakeLibraryID(appID)}})
}

// ---- appAssetLibraryImages ----

func (f *fakeAppStoreConnect) libraryImageResource(id string) appAssetLibraryImageResource {
	return appAssetLibraryImageResource{Type: resourceTypeAppAssetLibraryImages, ID: id, Attributes: f.assetLibrary.images[id].attributes}
}

// listLibraryImages matches filter[referenceName] exactly, as App Store
// Connect does.
func (f *fakeAppStoreConnect) listLibraryImages(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	libraryID := r.PathValue("id")
	names := r.URL.Query().Get("filter[referenceName]")
	out := []appAssetLibraryImageResource{}
	for _, id := range slices.Sorted(maps.Keys(f.assetLibrary.images)) {
		image := f.assetLibrary.images[id]
		if image.libraryID == libraryID && (names == "" || slices.Contains(strings.Split(names, ","), image.attributes.ReferenceName)) {
			out = append(out, f.libraryImageResource(id))
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) createLibraryImage(w http.ResponseWriter, r *http.Request) {
	var in document[appAssetLibraryImageCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	if in.Data.Type != resourceTypeAppAssetLibraryImages || in.Data.Relationships.AssetLibrary.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appAssetLibraryImages and an assetLibrary relationship are required")
		return
	}
	a := in.Data.Attributes
	if a.FileName == "" || a.FileSize <= 0 || a.Category == "" {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.REQUIRED", "fileName, fileSize and category are required")
		return
	}
	libraryID := in.Data.Relationships.AssetLibrary.Data.ID
	// A taken referenceName gets " (n)" added, as App Store Connect does.
	name := a.ReferenceName
	for n := 1; f.referenceNameTaken(libraryID, name); n++ {
		name = fmt.Sprintf("%s (%d)", a.ReferenceName, n)
	}
	f.assetLibrary.imageCreates++
	failure := f.assetLibrary.imageCreateFailure
	f.assetLibrary.imageCreateFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	id := f.newID("IMG")
	var operations []uploadOperation
	for offset := int64(0); offset < a.FileSize; offset += fakeAssetPartSize {
		operations = append(operations, uploadOperation{
			Method:         http.MethodPut,
			URL:            fmt.Sprintf("%s/assets/%s/%d", f.assetLibrary.assetURL, id, offset),
			Offset:         offset,
			Length:         min(fakeAssetPartSize, a.FileSize-offset),
			RequestHeaders: []httpHeader{{Name: "Content-Type", Value: "image/png"}},
		})
	}
	f.assetLibrary.images[id] = &fakeLibraryImage{
		libraryID: libraryID,
		attributes: appAssetLibraryImageAttributes{
			Category: a.Category, FileName: a.FileName, FileSize: a.FileSize, ReferenceName: name,
			State: imageStateAwaitingUpload, UploadOperations: operations,
		},
		data: make([]byte, a.FileSize),
	}
	if failure == createFailsAfterPersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	writeJSON(w, http.StatusCreated, document[appAssetLibraryImageResource]{Data: f.libraryImageResource(id)})
}

func (f *fakeAppStoreConnect) referenceNameTaken(libraryID, name string) bool {
	for _, image := range f.assetLibrary.images {
		if image.libraryID == libraryID && image.attributes.ReferenceName == name {
			return true
		}
	}
	return false
}

// getLibraryImage reports a committed image as processed on the first read
// after the commit: PREPARE_FOR_SUBMISSION when its bytes arrived, FAILED when
// they did not or its file is listed in failProcessing.
func (f *fakeAppStoreConnect) getLibraryImage(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	id := r.PathValue("id")
	image, ok := f.assetLibrary.images[id]
	if !ok {
		writeNotFound(w, "appAssetLibraryImages", id)
		return
	}
	if image.attributes.State == imageStateUploadComplete {
		switch {
		case f.assetLibrary.failProcessing[image.attributes.FileName]:
			image.attributes.State = imageStateFailed
			image.attributes.StateDetails = []stateDetail{{Code: "IMAGE_INCORRECT_DIMENSIONS", Description: "The dimensions of the image are wrong."}}
		case image.received != image.attributes.FileSize:
			image.attributes.State = imageStateFailed
			image.attributes.StateDetails = []stateDetail{{Code: "ASSET_INCOMPLETE", Description: "The file did not arrive."}}
		default:
			image.attributes.State = "PREPARE_FOR_SUBMISSION"
		}
	}
	writeJSON(w, http.StatusOK, document[appAssetLibraryImageResource]{Data: f.libraryImageResource(id)})
}

func (f *fakeAppStoreConnect) commitLibraryImage(w http.ResponseWriter, r *http.Request) {
	var in document[appAssetLibraryImageUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	id := r.PathValue("id")
	image, ok := f.assetLibrary.images[id]
	if !ok {
		writeNotFound(w, "appAssetLibraryImages", id)
		return
	}
	if in.Data.ID != id || in.Data.Type != resourceTypeAppAssetLibraryImages || in.Data.Attributes.Uploaded == nil || !*in.Data.Attributes.Uploaded {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "uploaded=true is expected")
		return
	}
	if image.attributes.State != imageStateAwaitingUpload {
		writeStateError(w, "the image is not awaiting an upload")
		return
	}
	f.assetLibrary.imageCommits++
	image.attributes.UploadOperations = nil
	image.attributes.State = imageStateUploadComplete
	writeJSON(w, http.StatusOK, document[appAssetLibraryImageResource]{Data: f.libraryImageResource(id)})
}

func (f *fakeAppStoreConnect) deleteLibraryImage(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAssetLibrary()
	id := r.PathValue("id")
	if _, ok := f.assetLibrary.images[id]; !ok {
		writeNotFound(w, "appAssetLibraryImages", id)
		return
	}
	for _, p := range f.assetLibrary.placements {
		if p.imageID == id {
			writeStateError(w, "the image is placed")
			return
		}
	}
	f.assetLibrary.imageDeletes++
	delete(f.assetLibrary.images, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---- appAssetLibraryPlacements ----

// listLocalizationPlacements lists a localization's placements with the
// filters and the image include the provider sends. Without
// sort=placementGroupPosition it lists them newest first, so that a client
// that leaves out the sort sees them out of order.
func (f *fakeAppStoreConnect) listLocalizationPlacements(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAssetLibrary()
	localizationID := r.PathValue("id")
	if _, ok := f.appStoreVersions.localizations[localizationID]; !ok {
		writeNotFound(w, "appStoreVersionLocalizations", localizationID)
		return
	}
	query := r.URL.Query()
	var ids []string
	for _, id := range slices.Sorted(maps.Keys(f.assetLibrary.placements)) {
		p := f.assetLibrary.placements[id]
		if p.localizationID == localizationID &&
			(query.Get("filter[placementType]") == "" || query.Get("filter[placementType]") == p.placementType) &&
			(query.Get("filter[placementGroup]") == "" || query.Get("filter[placementGroup]") == p.placementGroup) {
			ids = append(ids, id)
		}
	}
	if query.Get("sort") == "placementGroupPosition" {
		slices.SortStableFunc(ids, func(a, b string) int {
			pa, pb := f.assetLibrary.placements[a], f.assetLibrary.placements[b]
			return cmp.Or(cmp.Compare(pa.placementGroup, pb.placementGroup), cmp.Compare(pa.position, pb.position))
		})
	} else {
		slices.Reverse(ids)
	}

	offset, _ := strconv.Atoi(query.Get("cursor"))
	end := min(offset+fakePageSize, len(ids))
	links := map[string]string{"self": "http://" + r.Host + r.URL.RequestURI()}
	if end < len(ids) {
		next := url.Values{}
		maps.Copy(next, query)
		next.Set("cursor", strconv.Itoa(end))
		links["next"] = (&url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path, RawQuery: next.Encode()}).String()
	}
	data := []map[string]any{}
	included := []map[string]any{}
	for _, id := range ids[min(offset, len(ids)):end] {
		p := f.assetLibrary.placements[id]
		item := map[string]any{"type": resourceTypeAppAssetLibraryPlacements, "id": id, "attributes": appAssetLibraryPlacementAttributes{
			MediaType: "IMAGE", PlacementType: p.placementType, PlacementGroup: p.placementGroup, State: p.state,
		}}
		// Like App Store Connect, the image relationship is only in the
		// response when the image is included.
		if includesRelationship(r, "image") {
			item["relationships"] = map[string]any{"image": toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppAssetLibraryImages, ID: p.imageID}}}
			included = append(included, map[string]any{"type": resourceTypeAppAssetLibraryImages, "id": p.imageID, "attributes": f.assetLibrary.images[p.imageID].attributes})
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "included": included, "links": links})
}

func (f *fakeAppStoreConnect) createPlacement(w http.ResponseWriter, r *http.Request) {
	var in document[appAssetLibraryPlacementCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAssetLibrary()
	rel := in.Data.Relationships
	if in.Data.Type != resourceTypeAppAssetLibraryPlacements || rel.Image == nil || rel.Image.Data == nil ||
		rel.AppStoreVersionLocalization == nil || rel.AppStoreVersionLocalization.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appAssetLibraryPlacements, an image and an appStoreVersionLocalization are required")
		return
	}
	localizationID, imageID := rel.AppStoreVersionLocalization.Data.ID, rel.Image.Data.ID
	if _, ok := f.appStoreVersions.localizations[localizationID]; !ok {
		writeNotFound(w, "appStoreVersionLocalizations", localizationID)
		return
	}
	image, ok := f.assetLibrary.images[imageID]
	if !ok || image.libraryID != f.libraryOfLocalization(localizationID) {
		writeNotFound(w, "appAssetLibraryImages", imageID)
		return
	}
	if !image.attributes.usable() {
		writeStateError(w, "the image cannot be placed in the state "+image.attributes.State)
		return
	}
	if !f.localizationEditable(localizationID) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	a := in.Data.Attributes
	if !slices.Contains(screenshotPlacementTypes, a.PlacementType) || a.PlacementGroup == "" {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "an image placement type and a placement group are required")
		return
	}
	if len(f.placementsOf(localizationID, a.PlacementGroup)) >= maxScreenshotPlacements {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "the placement group is full")
		return
	}
	f.assetLibrary.placementCreates++
	failure := f.assetLibrary.placementCreateFailure
	f.assetLibrary.placementCreateFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	id := f.storePlacement(localizationID, a.PlacementType, a.PlacementGroup, imageID)
	if failure == createFailsAfterPersisting {
		writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
		return
	}
	writeJSON(w, http.StatusCreated, document[appAssetLibraryPlacementResource]{Data: appAssetLibraryPlacementResource{
		Type: resourceTypeAppAssetLibraryPlacements, ID: id,
		Attributes: appAssetLibraryPlacementAttributes{MediaType: "IMAGE", PlacementType: a.PlacementType, PlacementGroup: a.PlacementGroup, State: "ACTIVE"},
	}})
}

func (f *fakeAppStoreConnect) deletePlacement(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAssetLibrary()
	id := r.PathValue("id")
	p, ok := f.assetLibrary.placements[id]
	if !ok {
		writeNotFound(w, "appAssetLibraryPlacements", id)
		return
	}
	if !f.localizationEditable(p.localizationID) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	f.assetLibrary.placementDeletes++
	delete(f.assetLibrary.placements, id)
	w.WriteHeader(http.StatusNoContent)
}

// orderPlacements takes an ordering request, which must list every placement
// of the localization's group once.
func (f *fakeAppStoreConnect) orderPlacements(w http.ResponseWriter, r *http.Request) {
	var in document[placementOrderingRequestCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	f.initAssetLibrary()
	if in.Data.Type != resourceTypeAppAssetLibraryPlacementOrderingReqs || in.Data.Relationships.AppStoreVersionLocalization.Data == nil || in.Data.Attributes.PlacementGroup == "" {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "a placement group and an appStoreVersionLocalization are required")
		return
	}
	localizationID, group := in.Data.Relationships.AppStoreVersionLocalization.Data.ID, in.Data.Attributes.PlacementGroup
	if !f.localizationEditable(localizationID) {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	order := make([]string, 0, len(in.Data.Relationships.OrderedPlacements.Data))
	for _, ref := range in.Data.Relationships.OrderedPlacements.Data {
		if ref.Type != resourceTypeAppAssetLibraryPlacements {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "only appAssetLibraryPlacements can be listed")
			return
		}
		order = append(order, ref.ID)
	}
	if !slices.Equal(slices.Sorted(slices.Values(order)), slices.Sorted(slices.Values(f.placementsOf(localizationID, group)))) {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "the order must list every placement of the group once")
		return
	}
	f.assetLibrary.orderings = append(f.assetLibrary.orderings, order)
	for i, id := range order {
		f.assetLibrary.placements[id].position = i
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": map[string]any{"type": resourceTypeAppAssetLibraryPlacementOrderingReqs, "id": f.newID("ORD")}})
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
	imageID := rest[:slash]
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
	f.initAssetLibrary()
	if r.Header.Get("Authorization") != "" {
		f.assetLibrary.assetWithToken++
		http.Error(w, "the asset storage takes no API token", http.StatusForbidden)
		return
	}
	if f.assetLibrary.assetFailures > 0 {
		f.assetLibrary.assetFailures--
		http.Error(w, "try again", http.StatusServiceUnavailable)
		return
	}
	image, found := f.assetLibrary.images[imageID]
	if !found || image.attributes.State != imageStateAwaitingUpload {
		http.Error(w, "no upload is expected", http.StatusNotFound)
		return
	}
	if r.Header.Get("Content-Type") != "image/png" {
		http.Error(w, "the operation's headers were not sent", http.StatusBadRequest)
		return
	}
	if offset+int64(len(body)) > int64(len(image.data)) || int64(len(body)) != min(fakeAssetPartSize, image.attributes.FileSize-offset) {
		http.Error(w, "the part does not match its operation", http.StatusBadRequest)
		return
	}
	f.assetLibrary.assetPuts++
	copy(image.data[offset:], body)
	image.received += int64(len(body))
	w.WriteHeader(http.StatusOK)
}
