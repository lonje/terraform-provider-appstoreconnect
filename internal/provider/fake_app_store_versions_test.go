package provider

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// fakeAppStoreVersions is the in-memory state behind the appStoreVersions and
// appStoreVersionLocalizations endpoints. Its fields are guarded by the fake's
// mutex.
type fakeAppStoreVersions struct {
	versions      map[string]*fakeAppStoreVersion
	localizations map[string]*fakeAppStoreVersionLocalization

	localizationCreates int
	localizationUpdates []appStoreVersionLocalizationUpdateAttributes
	localizationDeletes int

	builds        map[string]*fakeBuild
	reviewDetails map[string]*fakeAppStoreReviewDetail

	versionCreates       int
	versionRequests      []string
	reviewDetailRequests []string
	omitReviewPassword   bool
}

type fakeBuild struct {
	appID         string
	platform      string
	versionString string
	attributes    buildAttributes
}

type fakeAppStoreReviewDetail struct {
	versionID  string
	attributes appStoreReviewDetailAttributes
}

type fakeAppStoreVersion struct {
	appID         string
	primaryLocale string
	buildID       string
	attributes    appStoreVersionAttributes
}

type fakeAppStoreVersionLocalization struct {
	versionID  string
	attributes appStoreVersionLocalizationAttributes
}

func (f *fakeAppStoreConnect) registerAppStoreVersionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{id}/appStoreVersions", f.listAppAppStoreVersions)
	mux.HandleFunc("GET /v1/appStoreVersions/{id}", f.getAppStoreVersion)
	mux.HandleFunc("POST /v1/appStoreVersions", f.createAppStoreVersion)
	mux.HandleFunc("PATCH /v1/appStoreVersions/{id}", f.updateAppStoreVersion)
	mux.HandleFunc("PATCH /v1/appStoreVersions/{id}/relationships/build", f.attachBuild)
	mux.HandleFunc("DELETE /v1/appStoreVersions/{id}", f.deleteAppStoreVersion)
	mux.HandleFunc("GET /v1/builds", f.listBuilds)
	mux.HandleFunc("GET /v1/appStoreVersions/{id}/appStoreReviewDetail", f.getVersionReviewDetail)
	mux.HandleFunc("POST /v1/appStoreReviewDetails", f.createAppStoreReviewDetail)
	mux.HandleFunc("GET /v1/appStoreReviewDetails/{id}", f.getAppStoreReviewDetail)
	mux.HandleFunc("PATCH /v1/appStoreReviewDetails/{id}", f.updateAppStoreReviewDetail)
	mux.HandleFunc("GET /v1/appStoreVersions/{id}/appStoreVersionLocalizations", f.listAppStoreVersionLocalizations)
	mux.HandleFunc("POST /v1/appStoreVersionLocalizations", f.createAppStoreVersionLocalization)
	mux.HandleFunc("GET /v1/appStoreVersionLocalizations/{id}", f.getAppStoreVersionLocalization)
	mux.HandleFunc("PATCH /v1/appStoreVersionLocalizations/{id}", f.updateAppStoreVersionLocalization)
	mux.HandleFunc("DELETE /v1/appStoreVersionLocalizations/{id}", f.deleteAppStoreVersionLocalization)
}

func (f *fakeAppStoreConnect) initAppStoreVersions() {
	if f.appStoreVersions.versions == nil {
		f.appStoreVersions.versions = map[string]*fakeAppStoreVersion{}
		f.appStoreVersions.localizations = map[string]*fakeAppStoreVersionLocalization{}
		f.appStoreVersions.builds = map[string]*fakeBuild{}
		f.appStoreVersions.reviewDetails = map[string]*fakeAppStoreReviewDetail{}
	}
}

// addAppStoreVersion seeds a version of an app. Its primary locale, which App
// Store Connect refuses to delete, is en-US.
func (f *fakeAppStoreConnect) addAppStoreVersion(appID string, attributes appStoreVersionAttributes) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := f.newID("ASV")
	f.appStoreVersions.versions[id] = &fakeAppStoreVersion{appID: appID, primaryLocale: "en-US", attributes: attributes}
	return id
}

func (f *fakeAppStoreConnect) setAppStoreVersionState(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appStoreVersions.versions[id].attributes.AppVersionState = state
}

func (f *fakeAppStoreConnect) addAppStoreVersionLocalization(versionID string, attributes appStoreVersionLocalizationAttributes) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := f.newID("ASVL")
	f.appStoreVersions.localizations[id] = &fakeAppStoreVersionLocalization{versionID: versionID, attributes: attributes}
	return id
}

func (f *fakeAppStoreConnect) appStoreVersionLocalization(id string) (appStoreVersionLocalizationAttributes, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	localization, ok := f.appStoreVersions.localizations[id]
	if !ok {
		return appStoreVersionLocalizationAttributes{}, false
	}
	return localization.attributes, true
}

// ---- appStoreVersions ----

func (f *fakeAppStoreConnect) listAppAppStoreVersions(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	platform := r.URL.Query().Get("filter[platform]")
	out := []appStoreVersionResource{}
	for _, id := range slices.Sorted(maps.Keys(f.appStoreVersions.versions)) {
		version := f.appStoreVersions.versions[id]
		if version.appID == appID && (platform == "" || version.attributes.Platform == platform) {
			out = append(out, appStoreVersionResource{Type: resourceTypeAppStoreVersions, ID: id, Attributes: version.attributes})
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) getAppStoreVersion(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	version, ok := f.appStoreVersions.versions[id]
	if !ok {
		writeNotFound(w, "appStoreVersions", id)
		return
	}
	out := appStoreVersionResource{Type: resourceTypeAppStoreVersions, ID: id, Attributes: version.attributes}
	include := strings.Split(r.URL.Query().Get("include"), ",")
	if slices.Contains(include, "app") {
		out.Relationships.App = toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeApps, ID: version.appID}}
	}
	if slices.Contains(include, "build") && version.buildID != "" {
		out.Relationships.Build = buildLink(version.buildID)
	}
	writeJSON(w, http.StatusOK, document[appStoreVersionResource]{Data: out})
}

// ---- appStoreVersionLocalizations ----

func (f *fakeAppStoreConnect) appStoreVersionLocalizationResource(id string, includeVersion bool) appStoreVersionLocalizationResource {
	localization := f.appStoreVersions.localizations[id]
	out := appStoreVersionLocalizationResource{Type: resourceTypeAppStoreVersionLocalizations, ID: id, Attributes: localization.attributes}
	if includeVersion {
		out.Relationships.AppStoreVersion = appStoreVersionLink(localization.versionID)
	}
	return out
}

func (f *fakeAppStoreConnect) listAppStoreVersionLocalizations(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	versionID := r.PathValue("id")
	if _, ok := f.appStoreVersions.versions[versionID]; !ok {
		writeNotFound(w, "appStoreVersions", versionID)
		return
	}
	out := []appStoreVersionLocalizationResource{}
	for _, id := range slices.Sorted(maps.Keys(f.appStoreVersions.localizations)) {
		if f.appStoreVersions.localizations[id].versionID == versionID {
			out = append(out, f.appStoreVersionLocalizationResource(id, false))
		}
	}
	writePage(w, r, out)
}

func writeStateError(w http.ResponseWriter, detail string) {
	writeError(w, http.StatusConflict, "STATE_ERROR", detail)
}

func (f *fakeAppStoreConnect) createAppStoreVersionLocalization(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreVersionLocalizationCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	if in.Data.Type != resourceTypeAppStoreVersionLocalizations || in.Data.Relationships.AppStoreVersion.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appStoreVersionLocalizations and an appStoreVersion relationship are required")
		return
	}
	versionID := in.Data.Relationships.AppStoreVersion.Data.ID
	version, ok := f.appStoreVersions.versions[versionID]
	if !ok {
		writeNotFound(w, "appStoreVersions", versionID)
		return
	}
	if !version.attributes.editable() {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	a := in.Data.Attributes
	for _, localization := range f.appStoreVersions.localizations {
		if localization.versionID == versionID && localization.attributes.Locale == a.Locale {
			writeAttributeConflict(w, "locale", "A localization for this locale already exists for the App Store version.")
			return
		}
	}
	attributes := appStoreVersionLocalizationAttributes{Locale: a.Locale}
	setIfPresent(&attributes.Description, a.Description)
	setIfPresent(&attributes.Keywords, a.Keywords)
	setIfPresent(&attributes.MarketingURL, a.MarketingURL)
	setIfPresent(&attributes.PromotionalText, a.PromotionalText)
	setIfPresent(&attributes.SupportURL, a.SupportURL)
	setIfPresent(&attributes.WhatsNew, a.WhatsNew)

	f.appStoreVersions.localizationCreates++
	failure := f.createFailure
	f.createFailure = createSucceeds
	unexpected := func() {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"errors": []apiErrorDetail{{
			Status: "500",
			Code:   "UNEXPECTED_ERROR",
			Title:  "An unexpected error occurred.",
		}}})
	}
	if failure == createFailsBeforePersisting {
		unexpected()
		return
	}
	id := f.newID("ASVL")
	f.appStoreVersions.localizations[id] = &fakeAppStoreVersionLocalization{versionID: versionID, attributes: attributes}
	if failure == createFailsAfterPersisting {
		unexpected()
		return
	}
	writeJSON(w, http.StatusCreated, document[appStoreVersionLocalizationResource]{Data: f.appStoreVersionLocalizationResource(id, false)})
}

func (f *fakeAppStoreConnect) getAppStoreVersionLocalization(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	if _, ok := f.appStoreVersions.localizations[id]; !ok {
		writeNotFound(w, "appStoreVersionLocalizations", id)
		return
	}
	writeJSON(w, http.StatusOK, document[appStoreVersionLocalizationResource]{Data: f.appStoreVersionLocalizationResource(id, includesRelationship(r, "appStoreVersion"))})
}

func (f *fakeAppStoreConnect) updateAppStoreVersionLocalization(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreVersionLocalizationUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	localization, ok := f.appStoreVersions.localizations[id]
	if !ok {
		writeNotFound(w, "appStoreVersionLocalizations", id)
		return
	}
	if in.Data.ID != id || in.Data.Type != resourceTypeAppStoreVersionLocalizations {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "the body does not identify this App Store version localization")
		return
	}
	editable := f.appStoreVersions.versions[localization.versionID].attributes.editable()
	targets := map[string]*string{
		"description":     &localization.attributes.Description,
		"keywords":        &localization.attributes.Keywords,
		"marketingUrl":    &localization.attributes.MarketingURL,
		"promotionalText": &localization.attributes.PromotionalText,
		"supportUrl":      &localization.attributes.SupportURL,
		"whatsNew":        &localization.attributes.WhatsNew,
	}
	for name := range in.Data.Attributes {
		if _, ok := targets[name]; !ok {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", fmt.Sprintf("%s cannot be updated", name))
			return
		}
		if !editable && name != "promotionalText" {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID.EDITABLE",
				fmt.Sprintf("The attribute '%s' can not be edited at this time", name))
			return
		}
	}
	f.appStoreVersions.localizationUpdates = append(f.appStoreVersions.localizationUpdates, in.Data.Attributes)
	for name, value := range in.Data.Attributes {
		if value == nil {
			*targets[name] = ""
		} else {
			*targets[name] = *value
		}
	}
	writeJSON(w, http.StatusOK, document[appStoreVersionLocalizationResource]{Data: f.appStoreVersionLocalizationResource(id, false)})
}

func (f *fakeAppStoreConnect) deleteAppStoreVersionLocalization(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	localization, ok := f.appStoreVersions.localizations[id]
	if !ok {
		writeNotFound(w, "appStoreVersionLocalizations", id)
		return
	}
	version := f.appStoreVersions.versions[localization.versionID]
	if !version.attributes.editable() {
		writeStateError(w, "the App Store version cannot be edited")
		return
	}
	if localization.attributes.Locale == version.primaryLocale {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "The localization of the app's primary locale cannot be deleted.")
		return
	}
	f.appStoreVersions.localizationDeletes++
	delete(f.appStoreVersions.localizations, id)
	if f.deleteReportsNotFound {
		writeNotFound(w, "appStoreVersionLocalizations", id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
