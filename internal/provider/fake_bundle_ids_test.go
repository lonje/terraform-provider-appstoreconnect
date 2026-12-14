package provider

import (
	"maps"
	"net/http"
	"slices"
	"strings"
)

const fakeSeedID = "ABCDE12345"

type fakeBundleID struct {
	attributes bundleIDAttributes
}

type fakeCapability struct {
	bundleIDID string
	attributes bundleIDCapabilityAttributes
}

type fakeBundleIDs struct {
	bundleIDs    map[string]*fakeBundleID
	capabilities map[string]*fakeCapability

	deleteReportsNotFound           bool
	capabilityDeleteReportsNotFound bool
	bundleIDReads                   int
	lastBundleIDUpdate              bundleIDUpdateAttributes
	lastCapabilityCreate            bundleIDCapabilityCreateAttributes
	capabilityUpdates               int
	lastCapabilityUpdate            bundleIDCapabilityUpdateAttributes
	bundleIDCreateFailure           fakeCreateFailure
	capabilityCreateFailure         fakeCreateFailure
}

// bundleIDs returns the bundle ID state. The caller must hold f.mu.
func (f *fakeAppStoreConnect) bundleIDs() *fakeBundleIDs {
	if f.bundleIDState == nil {
		f.bundleIDState = &fakeBundleIDs{
			bundleIDs:    map[string]*fakeBundleID{},
			capabilities: map[string]*fakeCapability{},
		}
	}
	return f.bundleIDState
}

func (f *fakeAppStoreConnect) addBundleID(attributes bundleIDAttributes) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attributes.SeedID == "" {
		attributes.SeedID = fakeSeedID
	}
	id := f.newID("BID")
	f.bundleIDs().bundleIDs[id] = &fakeBundleID{attributes: attributes}
	return id
}

func (f *fakeAppStoreConnect) addCapability(bundleIDID, capabilityType string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.newID("CAP")
	f.bundleIDs().capabilities[id] = &fakeCapability{bundleIDID: bundleIDID, attributes: bundleIDCapabilityAttributes{CapabilityType: capabilityType}}
	return id
}

func (f *fakeAppStoreConnect) registerBundleIDRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/bundleIds", f.listBundleIDs)
	mux.HandleFunc("POST /v1/bundleIds", f.createBundleID)
	mux.HandleFunc("GET /v1/bundleIds/{id}", f.getBundleID)
	mux.HandleFunc("PATCH /v1/bundleIds/{id}", f.updateBundleID)
	mux.HandleFunc("DELETE /v1/bundleIds/{id}", f.deleteBundleID)

	mux.HandleFunc("GET /v1/bundleIds/{id}/bundleIdCapabilities", f.listBundleIDCapabilities)
	mux.HandleFunc("POST /v1/bundleIdCapabilities", f.createBundleIDCapability)
	mux.HandleFunc("PATCH /v1/bundleIdCapabilities/{id}", f.updateBundleIDCapability)
	mux.HandleFunc("DELETE /v1/bundleIdCapabilities/{id}", f.deleteBundleIDCapability)
}

func writeServerError(w http.ResponseWriter) {
	writeJSON(w, http.StatusInternalServerError, map[string]any{"errors": []apiErrorDetail{{
		Status: "500",
		Code:   "UNEXPECTED_ERROR",
		Title:  "An unexpected error occurred.",
	}}})
}

func writeInvalidAttribute(w http.ResponseWriter, attribute, detail string) {
	writeJSON(w, http.StatusConflict, map[string]any{"errors": []apiErrorDetail{{
		Status: "409",
		Code:   "ENTITY_ERROR.ATTRIBUTE.INVALID",
		Title:  "An attribute value is invalid.",
		Detail: detail,
		Source: &apiErrorSource{Pointer: "/data/attributes/" + attribute},
	}}})
}

func (f *fakeAppStoreConnect) bundleIDResource(id string) bundleIDResource {
	return bundleIDResource{Type: resourceTypeBundleIDs, ID: id, Attributes: f.bundleIDs().bundleIDs[id].attributes}
}

func (f *fakeAppStoreConnect) bundleIDIdentifierTaken(identifier string) bool {
	for _, b := range f.bundleIDs().bundleIDs {
		if b.attributes.Identifier == identifier {
			return true
		}
	}
	return false
}

func (f *fakeAppStoreConnect) listBundleIDs(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	// Like the real API, filter[identifier] is not an exact match.
	filter := r.URL.Query().Get("filter[identifier]")
	out := []bundleIDResource{}
	for _, id := range slices.Sorted(maps.Keys(state.bundleIDs)) {
		if filter == "" || strings.HasPrefix(state.bundleIDs[id].attributes.Identifier, filter) {
			out = append(out, f.bundleIDResource(id))
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) createBundleID(w http.ResponseWriter, r *http.Request) {
	var in document[bundleIDCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	a := in.Data.Attributes
	if in.Data.Type != resourceTypeBundleIDs {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.TYPE.INVALID", "type bundleIds is required")
		return
	}
	if !slices.Contains(bundleIDPlatforms, a.Platform) {
		writeInvalidAttribute(w, "platform", "The platform is not valid.")
		return
	}
	if f.bundleIDIdentifierTaken(a.Identifier) {
		writeAttributeConflict(w, "identifier", "A bundle ID with this identifier already exists.")
		return
	}
	failure := state.bundleIDCreateFailure
	state.bundleIDCreateFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeServerError(w)
		return
	}
	attributes := bundleIDAttributes{Name: a.Name, Platform: a.Platform, Identifier: a.Identifier, SeedID: fakeSeedID}
	if a.SeedID != nil {
		attributes.SeedID = *a.SeedID
	}
	id := f.newID("BID")
	state.bundleIDs[id] = &fakeBundleID{attributes: attributes}
	if failure == createFailsAfterPersisting {
		writeServerError(w)
		return
	}
	writeJSON(w, http.StatusCreated, document[bundleIDResource]{Data: f.bundleIDResource(id)})
}

func (f *fakeAppStoreConnect) getBundleID(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	state.bundleIDReads++
	id := r.PathValue("id")
	if _, ok := state.bundleIDs[id]; !ok {
		writeNotFound(w, "bundleIds", id)
		return
	}
	writeJSON(w, http.StatusOK, document[bundleIDResource]{Data: f.bundleIDResource(id)})
}

func (f *fakeAppStoreConnect) updateBundleID(w http.ResponseWriter, r *http.Request) {
	var in document[bundleIDUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	id := r.PathValue("id")
	bundleID, ok := state.bundleIDs[id]
	if !ok {
		writeNotFound(w, "bundleIds", id)
		return
	}
	if in.Data.ID != id || in.Data.Type != resourceTypeBundleIDs {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "the body does not identify this bundle ID")
		return
	}
	state.lastBundleIDUpdate = in.Data.Attributes
	setIfPresent(&bundleID.attributes.Name, in.Data.Attributes.Name)
	writeJSON(w, http.StatusOK, document[bundleIDResource]{Data: f.bundleIDResource(id)})
}

func (f *fakeAppStoreConnect) deleteBundleID(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	id := r.PathValue("id")
	if _, ok := state.bundleIDs[id]; !ok {
		writeNotFound(w, "bundleIds", id)
		return
	}
	delete(state.bundleIDs, id)
	for capabilityID, capability := range state.capabilities {
		if capability.bundleIDID == id {
			delete(state.capabilities, capabilityID)
		}
	}
	if state.deleteReportsNotFound {
		writeNotFound(w, "bundleIds", id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeAppStoreConnect) capabilityResource(id string) bundleIDCapabilityResource {
	return bundleIDCapabilityResource{Type: resourceTypeBundleIDCapabilities, ID: id, Attributes: f.bundleIDs().capabilities[id].attributes}
}

// reportedSettings mimics the API reporting every option of a setting, not
// only the ones a request named: ICLOUD_VERSION always lists both versions.
func reportedSettings(requested []capabilitySetting) []capabilitySetting {
	yes, no := true, false
	out := []capabilitySetting{}
	for _, setting := range requested {
		reported := capabilitySetting{Key: setting.Key, Name: "Setting " + setting.Key, Description: "A setting.", EnabledByDefault: &no, Visible: &yes, AllowedInstances: "ENTRY"}
		if setting.Key == "ICLOUD_VERSION" {
			enabled := map[string]bool{}
			for _, option := range setting.Options {
				enabled[option.Key] = option.Enabled != nil && *option.Enabled
			}
			for _, key := range []string{"XCODE_5", "XCODE_6"} {
				on := enabled[key]
				reported.Options = append(reported.Options, capabilityOption{Key: key, Name: key, Description: "An option.", EnabledByDefault: &no, Enabled: &on, SupportsWildcard: &no})
			}
		} else {
			for _, option := range setting.Options {
				reported.Options = append(reported.Options, capabilityOption{Key: option.Key, Name: option.Key, Enabled: option.Enabled, EnabledByDefault: &no, SupportsWildcard: &no})
			}
		}
		out = append(out, reported)
	}
	return out
}

func (f *fakeAppStoreConnect) createBundleIDCapability(w http.ResponseWriter, r *http.Request) {
	var in document[bundleIDCapabilityCreate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	if in.Data.Type != resourceTypeBundleIDCapabilities || in.Data.Relationships.BundleID.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type bundleIdCapabilities and a bundleId relationship are required")
		return
	}
	bundleIDID := in.Data.Relationships.BundleID.Data.ID
	if _, ok := state.bundleIDs[bundleIDID]; !ok {
		writeNotFound(w, "bundleIds", bundleIDID)
		return
	}
	a := in.Data.Attributes
	if !slices.Contains(capabilityTypes, a.CapabilityType) {
		writeInvalidAttribute(w, "capabilityType", "The capability type is not valid.")
		return
	}
	for _, existing := range state.capabilities {
		if existing.bundleIDID == bundleIDID && existing.attributes.CapabilityType == a.CapabilityType {
			writeAttributeConflict(w, "capabilityType", "The capability is already enabled on the bundle ID.")
			return
		}
	}
	state.lastCapabilityCreate = a
	failure := state.capabilityCreateFailure
	state.capabilityCreateFailure = createSucceeds
	if failure == createFailsBeforePersisting {
		writeServerError(w)
		return
	}
	id := f.newID("CAP")
	state.capabilities[id] = &fakeCapability{bundleIDID: bundleIDID, attributes: bundleIDCapabilityAttributes{CapabilityType: a.CapabilityType, Settings: reportedSettings(a.Settings)}}
	if failure == createFailsAfterPersisting {
		writeServerError(w)
		return
	}
	writeJSON(w, http.StatusCreated, document[bundleIDCapabilityResource]{Data: f.capabilityResource(id)})
}

func (f *fakeAppStoreConnect) listBundleIDCapabilities(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	bundleIDID := r.PathValue("id")
	if _, ok := state.bundleIDs[bundleIDID]; !ok {
		writeNotFound(w, "bundleIds", bundleIDID)
		return
	}
	// Like App Store Connect, which rejects paging parameters on this
	// relationship and always returns every capability in one response.
	if r.URL.Query().Has("limit") {
		writeError(w, http.StatusBadRequest, "PARAMETER_ERROR.ILLEGAL", "The parameter 'limit' can not be used with this request : This relationship does not support this parameter.")
		return
	}
	out := []bundleIDCapabilityResource{}
	for _, id := range slices.Sorted(maps.Keys(state.capabilities)) {
		if state.capabilities[id].bundleIDID == bundleIDID {
			out = append(out, f.capabilityResource(id))
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) updateBundleIDCapability(w http.ResponseWriter, r *http.Request) {
	var in document[bundleIDCapabilityUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	id := r.PathValue("id")
	capability, ok := state.capabilities[id]
	if !ok {
		writeNotFound(w, "bundleIdCapabilities", id)
		return
	}
	if in.Data.ID != id || in.Data.Type != resourceTypeBundleIDCapabilities {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.ATTRIBUTE.INVALID", "the body does not identify this capability")
		return
	}
	state.capabilityUpdates++
	state.lastCapabilityUpdate = in.Data.Attributes
	capability.attributes.Settings = reportedSettings(in.Data.Attributes.Settings)
	writeJSON(w, http.StatusOK, document[bundleIDCapabilityResource]{Data: f.capabilityResource(id)})
}

func (f *fakeAppStoreConnect) deleteBundleIDCapability(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := f.bundleIDs()
	id := r.PathValue("id")
	if _, ok := state.capabilities[id]; !ok {
		writeNotFound(w, "bundleIdCapabilities", id)
		return
	}
	delete(state.capabilities, id)
	if state.capabilityDeleteReportsNotFound {
		writeNotFound(w, "bundleIdCapabilities", id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addBundleIDWithID recreates a bundle ID under a known ID, to simulate it
// coming back after an out of band deletion.
func (f *fakeAppStoreConnect) addBundleIDWithID(id string, attributes bundleIDAttributes) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attributes.SeedID == "" {
		attributes.SeedID = fakeSeedID
	}
	f.bundleIDs().bundleIDs[id] = &fakeBundleID{attributes: attributes}
}
