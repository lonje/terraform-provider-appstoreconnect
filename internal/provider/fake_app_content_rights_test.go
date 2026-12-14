package provider

import (
	"net/http"
	"slices"
)

// fakeAppContentRights is the contentRightsDeclaration attribute of the
// fake's apps, read and set through GET and PATCH /v1/apps/{id}. Its fields
// are guarded by the fake's mutex.
type fakeAppContentRights struct {
	declarations map[string]string // by app ID; an app missing here has null
	updates      int
}

func (f *fakeAppStoreConnect) registerAppContentRightsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{id}", f.getAppContentRights)
	mux.HandleFunc("PATCH /v1/apps/{id}", f.updateAppContentRights)
}

func (f *fakeAppStoreConnect) setAppContentRights(appID, declaration string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.appContent.declarations == nil {
		f.appContent.declarations = map[string]string{}
	}
	f.appContent.declarations[appID] = declaration
}

func (f *fakeAppStoreConnect) appContentRightsDocument(appID string) document[appContentRightsResource] {
	out := document[appContentRightsResource]{Data: appContentRightsResource{Type: resourceTypeApps, ID: appID}}
	if declaration, ok := f.appContent.declarations[appID]; ok {
		out.Data.Attributes.ContentRightsDeclaration = &declaration
	}
	return out
}

func (f *fakeAppStoreConnect) getAppContentRights(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	writeJSON(w, http.StatusOK, f.appContentRightsDocument(appID))
}

func (f *fakeAppStoreConnect) updateAppContentRights(w http.ResponseWriter, r *http.Request) {
	var in document[appContentRightsUpdate]
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	if in.Data.Type != resourceTypeApps || in.Data.ID != appID {
		writeError(w, http.StatusConflict, "ENTITY_ERROR.INCLUDED.INVALID_ID", "the type must be apps and the ID that of the path")
		return
	}
	declaration := in.Data.Attributes.ContentRightsDeclaration
	if declaration == nil || !slices.Contains(contentRightsDeclarations, *declaration) {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.ATTRIBUTE.INVALID", "contentRightsDeclaration is not a valid value")
		return
	}
	if f.appContent.declarations == nil {
		f.appContent.declarations = map[string]string{}
	}
	f.appContent.declarations[appID] = *declaration
	f.appContent.updates++
	writeJSON(w, http.StatusOK, f.appContentRightsDocument(appID))
}
