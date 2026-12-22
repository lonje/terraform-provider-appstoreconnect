package provider

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
)

// The fake's endpoints that change App Store versions, and the builds and
// review details that belong to them. Their state is in fakeAppStoreVersions.

func (f *fakeAppStoreConnect) addBuild(appID, platform, versionString, number string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := f.newID("BUILD")
	f.appStoreVersions.builds[id] = &fakeBuild{appID: appID, platform: platform, versionString: versionString, attributes: buildAttributes{Version: number, ProcessingState: "VALID"}}
	return id
}

func (f *fakeAppStoreConnect) addAppStoreReviewDetail(versionID string, attributes appStoreReviewDetailAttributes) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := f.newID("ASRD")
	f.appStoreVersions.reviewDetails[id] = &fakeAppStoreReviewDetail{versionID: versionID, attributes: attributes}
	return id
}

func record(log *[]string, kind string, body any) {
	encoded, _ := json.Marshal(body)
	*log = append(*log, kind+" "+string(encoded))
}

func (f *fakeAppStoreConnect) writeCreateFailure(w http.ResponseWriter) {
	writeError(w, http.StatusInternalServerError, "UNEXPECTED_ERROR", "An unexpected error occurred.")
}

func (f *fakeAppStoreConnect) buildFits(w http.ResponseWriter, buildID string, version *fakeAppStoreVersion) bool {
	build, ok := f.appStoreVersions.builds[buildID]
	if !ok {
		writeNotFound(w, "builds", buildID)
		return false
	}
	if build.appID != version.appID || build.platform != version.attributes.Platform || build.versionString != version.attributes.VersionString {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "The specified pre-release build could not be added.")
		return false
	}
	return true
}

func (f *fakeAppStoreConnect) createAppStoreVersion(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreVersionCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	app := in.Data.Relationships.App.Data
	if in.Data.Type != resourceTypeAppStoreVersions || app == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appStoreVersions and an app relationship are required")
		return
	}
	a := in.Data.Attributes
	for _, version := range f.appStoreVersions.versions {
		if version.appID == app.ID && version.attributes.Platform == a.Platform && !slices.Contains(releasedAppStoreVersionStates, version.attributes.state()) {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "You cannot create a new version of the App in the current state.")
			return
		}
	}
	version := &fakeAppStoreVersion{appID: app.ID, primaryLocale: "en-US", attributes: appStoreVersionAttributes{
		Platform: a.Platform, VersionString: a.VersionString, AppVersionState: "PREPARE_FOR_SUBMISSION", ReleaseType: "AFTER_APPROVAL", CreatedDate: "2026-06-01T00:00:00Z"}}
	setIfPresent(&version.attributes.Copyright, a.Copyright)
	setIfPresent(&version.attributes.ReleaseType, a.ReleaseType)
	if build := in.Data.Relationships.Build; build != nil {
		if !f.buildFits(w, build.Data.ID, version) {
			return
		}
		version.buildID = build.Data.ID
	}

	f.appStoreVersions.versionCreates++
	failure := f.createFailure
	f.createFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		f.writeCreateFailure(w)
		return
	}
	id := f.newID("ASV")
	f.appStoreVersions.versions[id] = version
	if failure == createFailsAfterPersisting {
		f.writeCreateFailure(w)
		return
	}
	writeJSON(w, http.StatusCreated, document[appStoreVersionResource]{Data: appStoreVersionResource{Type: resourceTypeAppStoreVersions, ID: id, Attributes: version.attributes}})
}

// editableVersion returns the version of the request's path when it exists and
// can be changed, and writes the error otherwise.
func (f *fakeAppStoreConnect) editableVersion(w http.ResponseWriter, id string) *fakeAppStoreVersion {
	version, ok := f.appStoreVersions.versions[id]
	if !ok {
		writeNotFound(w, "appStoreVersions", id)
		return nil
	}
	if !version.attributes.editable() {
		writeStateError(w, "the App Store version cannot be edited")
		return nil
	}
	return version
}

func (f *fakeAppStoreConnect) updateAppStoreVersion(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreVersionUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	version := f.editableVersion(w, id)
	if version == nil {
		return
	}
	if in.Data.ID != id || in.Data.Type != resourceTypeAppStoreVersions {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "the body does not identify this App Store version")
		return
	}
	record(&f.appStoreVersions.versionRequests, "attributes", in.Data.Attributes)
	targets := map[string]*string{"versionString": &version.attributes.VersionString, "copyright": &version.attributes.Copyright, "releaseType": &version.attributes.ReleaseType}
	for name, value := range in.Data.Attributes {
		*targets[name] = ""
		setIfPresent(targets[name], value)
	}
	// As App Store Connect does with a rejected version once it is edited.
	version.attributes.AppVersionState = "PREPARE_FOR_SUBMISSION"
	writeJSON(w, http.StatusOK, document[appStoreVersionResource]{Data: appStoreVersionResource{Type: resourceTypeAppStoreVersions, ID: id, Attributes: version.attributes}})
}

func (f *fakeAppStoreConnect) attachBuild(w http.ResponseWriter, r *http.Request) {
	var in toOneRelationship
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	version := f.editableVersion(w, r.PathValue("id"))
	if version == nil {
		return
	}
	if in.Data == nil || in.Data.Type != resourceTypeBuilds {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "a build is required")
		return
	}
	if !f.buildFits(w, in.Data.ID, version) {
		return
	}
	record(&f.appStoreVersions.versionRequests, "build", in.Data.ID)
	version.buildID = in.Data.ID
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeAppStoreConnect) deleteAppStoreVersion(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	version := f.editableVersion(w, id)
	if version == nil {
		return
	}
	others := 0
	for _, other := range f.appStoreVersions.versions {
		if other.appID == version.appID && other.attributes.Platform == version.attributes.Platform {
			others++
		}
	}
	if others == 1 {
		writeStateError(w, "the first version cannot be deleted")
		return
	}
	delete(f.appStoreVersions.versions, id)
	w.WriteHeader(http.StatusNoContent)
}

// ---- builds ----

func (f *fakeAppStoreConnect) listBuilds(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	query := r.URL.Query()
	out := []buildResource{}
	for _, id := range slices.Sorted(maps.Keys(f.appStoreVersions.builds)) {
		build := f.appStoreVersions.builds[id]
		if build.appID == query.Get("filter[app]") && build.attributes.Version == query.Get("filter[version]") &&
			build.versionString == query.Get("filter[preReleaseVersion.version]") && build.platform == query.Get("filter[preReleaseVersion.platform]") {
			out = append(out, buildResource{Type: resourceTypeBuilds, ID: id, Attributes: build.attributes})
		}
	}
	writePage(w, r, out)
}

// ---- appStoreReviewDetails ----

func (f *fakeAppStoreConnect) writeReviewDetail(w http.ResponseWriter, r *http.Request, status int, id string) {
	detail := f.appStoreVersions.reviewDetails[id]
	out := appStoreReviewDetailResource{Type: resourceTypeAppStoreReviewDetails, ID: id, Attributes: detail.attributes}
	if f.appStoreVersions.omitReviewPassword {
		out.Attributes.DemoAccountPassword = ""
	}
	if includesRelationship(r, "appStoreVersion") {
		out.Relationships.AppStoreVersion = appStoreVersionLink(detail.versionID)
	}
	writeJSON(w, status, document[appStoreReviewDetailResource]{Data: out})
}

func (f *fakeAppStoreConnect) reviewDetailOf(versionID string) string {
	for id, detail := range f.appStoreVersions.reviewDetails {
		if detail.versionID == versionID {
			return id
		}
	}
	return ""
}

func (f *fakeAppStoreConnect) getVersionReviewDetail(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	versionID := r.PathValue("id")
	if _, ok := f.appStoreVersions.versions[versionID]; !ok {
		writeNotFound(w, "appStoreVersions", versionID)
		return
	}
	if id := f.reviewDetailOf(versionID); id != "" {
		f.writeReviewDetail(w, r, http.StatusOK, id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": nil})
}

func (f *fakeAppStoreConnect) getAppStoreReviewDetail(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	if _, ok := f.appStoreVersions.reviewDetails[id]; !ok {
		writeNotFound(w, "appStoreReviewDetails", id)
		return
	}
	f.writeReviewDetail(w, r, http.StatusOK, id)
}

func applyFakeReviewDetail(attributes *appStoreReviewDetailAttributes, changes appStoreReviewDetailChanges) error {
	targets := map[string]*string{
		"contactFirstName": &attributes.ContactFirstName, "contactLastName": &attributes.ContactLastName,
		"contactPhone": &attributes.ContactPhone, "contactEmail": &attributes.ContactEmail,
		"demoAccountName": &attributes.DemoAccountName, "demoAccountPassword": &attributes.DemoAccountPassword,
		"notes": &attributes.Notes,
	}
	for name, value := range changes {
		if name == "demoAccountRequired" {
			attributes.DemoAccountRequired = value.(bool)
			continue
		}
		target, ok := targets[name]
		if !ok {
			return fmt.Errorf("%s cannot be set", name)
		}
		*target, _ = value.(string)
	}
	return nil
}

func (f *fakeAppStoreConnect) createAppStoreReviewDetail(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreReviewDetailCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	versionID := in.Data.Relationships.AppStoreVersion.Data.ID
	if f.reviewDetailOf(versionID) != "" {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", "The version already has a review detail.")
		return
	}
	detail := &fakeAppStoreReviewDetail{versionID: versionID}
	if err := applyFakeReviewDetail(&detail.attributes, in.Data.Attributes); err != nil {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", err.Error())
		return
	}
	record(&f.appStoreVersions.reviewDetailRequests, "create", in.Data.Attributes)
	failure := f.createFailure
	f.createFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		f.writeCreateFailure(w)
		return
	}
	id := f.newID("ASRD")
	f.appStoreVersions.reviewDetails[id] = detail
	if failure == createFailsAfterPersisting {
		f.writeCreateFailure(w)
		return
	}
	f.writeReviewDetail(w, r, http.StatusCreated, id)
}

func (f *fakeAppStoreConnect) updateAppStoreReviewDetail(w http.ResponseWriter, r *http.Request) {
	var in document[appStoreReviewDetailUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppStoreVersions()
	id := r.PathValue("id")
	detail, ok := f.appStoreVersions.reviewDetails[id]
	if !ok {
		writeNotFound(w, "appStoreReviewDetails", id)
		return
	}
	if err := applyFakeReviewDetail(&detail.attributes, in.Data.Attributes); err != nil {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", err.Error())
		return
	}
	record(&f.appStoreVersions.reviewDetailRequests, "update", in.Data.Attributes)
	f.writeReviewDetail(w, r, http.StatusOK, id)
}
