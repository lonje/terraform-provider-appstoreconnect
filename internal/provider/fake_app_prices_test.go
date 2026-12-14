package provider

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// fakeAppPrices is the in-memory state behind the appPriceSchedules and
// appPricePoints endpoints. Its fields are guarded by the fake's mutex. A price
// schedule shares the ID of its app, as it does in App Store Connect.
type fakeAppPrices struct {
	schedules map[string]*fakeAppPriceSchedule // by app ID

	// missingAsNull makes the appPriceSchedule relationship of an app that
	// has none answer with null data rather than not found.
	missingAsNull bool

	scheduleCreates int
}

type fakeAppPriceSchedule struct {
	baseTerritory string
	manualPrices  []fakeManualPrice
}

func fakeAppPricePointID(appID, territory string, tier int) string {
	return fmt.Sprintf("AP-%s-%s-%d", appID, territory, tier)
}

// fakeAppPricePoint returns the app, territory and customer price of a price
// point ID made by fakeAppPricePointID.
func fakeAppPricePoint(id string) (appID, territory, price string, ok bool) {
	parts := strings.Split(id, "-")
	if len(parts) != 4 || parts[0] != "AP" {
		return "", "", "", false
	}
	tier, err := strconv.Atoi(parts[3])
	if err != nil || tier < 0 || tier >= len(fakePriceTiers) {
		return "", "", "", false
	}
	return parts[1], parts[2], fakePriceTiers[tier], true
}

func (f *fakeAppStoreConnect) initAppPrices() {
	f.initAppMetadata()
	if f.appPrices.schedules == nil {
		f.appPrices.schedules = map[string]*fakeAppPriceSchedule{}
	}
}

func (f *fakeAppStoreConnect) registerAppPriceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{id}/appPricePoints", f.listAppPricePoints)
	mux.HandleFunc("GET /v1/apps/{id}/appPriceSchedule", f.getAppAppPriceSchedule)
	mux.HandleFunc("POST /v1/appPriceSchedules", f.createAppPriceSchedule)
	mux.HandleFunc("GET /v1/appPriceSchedules/{id}", f.getAppPriceSchedule)
	mux.HandleFunc("GET /v1/appPriceSchedules/{id}/manualPrices", f.listAppManualPrices)
}

// setAppPrice gives the app a schedule with one manual price in the territory.
func (f *fakeAppStoreConnect) setAppPrice(appID, territory string, tier int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	f.appPrices.schedules[appID] = &fakeAppPriceSchedule{
		baseTerritory: territory,
		manualPrices:  []fakeManualPrice{{territory: territory, pricePointID: fakeAppPricePointID(appID, territory, tier)}},
	}
}

func (f *fakeAppStoreConnect) listAppPricePoints(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	territory := r.URL.Query().Get("filter[territory]")
	out := []appPricePointResource{}
	for _, t := range f.appMetadata.territories {
		if territory != "" && t != territory {
			continue
		}
		for tier, price := range fakePriceTiers {
			out = append(out, appPricePointResource{
				Type:       resourceTypeAppPricePoints,
				ID:         fakeAppPricePointID(appID, t, tier),
				Attributes: appPricePointAttributes{CustomerPrice: price, Proceeds: price},
			})
		}
	}
	writePage(w, r, out)
}

func (f *fakeAppStoreConnect) appPriceScheduleDocument(appID string) map[string]any {
	schedule := f.appPrices.schedules[appID]
	return map[string]any{"data": map[string]any{
		"type": resourceTypeAppPriceSchedules,
		"id":   appID,
		"relationships": map[string]any{
			"baseTerritory": map[string]any{"data": resourceIdentifier{Type: resourceTypeTerritories, ID: schedule.baseTerritory}},
		},
	}}
}

func (f *fakeAppStoreConnect) getAppAppPriceSchedule(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	appID := r.PathValue("id")
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	if _, ok := f.appPrices.schedules[appID]; !ok {
		if f.appPrices.missingAsNull {
			writeJSON(w, http.StatusOK, map[string]any{"data": nil})
			return
		}
		writeNotFound(w, "appPriceSchedules", appID)
		return
	}
	writeJSON(w, http.StatusOK, f.appPriceScheduleDocument(appID))
}

func (f *fakeAppStoreConnect) getAppPriceSchedule(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	id := r.PathValue("id")
	if _, ok := f.appPrices.schedules[id]; !ok {
		writeNotFound(w, "appPriceSchedules", id)
		return
	}
	writeJSON(w, http.StatusOK, f.appPriceScheduleDocument(id))
}

func (f *fakeAppStoreConnect) createAppPriceSchedule(w http.ResponseWriter, r *http.Request) {
	var in appPriceScheduleCreateDocument
	if !readBody(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	rel := in.Data.Relationships
	if in.Data.Type != resourceTypeAppPriceSchedules || rel.App.Data == nil || rel.App.Data.Type != resourceTypeApps || rel.BaseTerritory.Data == nil {
		writeError(w, http.StatusUnprocessableEntity, "ENTITY_ERROR.RELATIONSHIP.REQUIRED", "type appPriceSchedules, an app and a baseTerritory are required")
		return
	}
	appID := rel.App.Data.ID
	if _, ok := f.apps[appID]; !ok {
		writeNotFound(w, "apps", appID)
		return
	}
	included := map[string]appPriceInlineCreate{}
	for _, item := range in.Included {
		if item.Type == resourceTypeAppPrices {
			included[item.ID] = item
		}
	}
	schedule := &fakeAppPriceSchedule{baseTerritory: rel.BaseTerritory.Data.ID}
	for _, linked := range rel.ManualPrices.Data {
		item, ok := included[linked.ID]
		if !ok || item.Relationships.AppPricePoint.Data == nil {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", fmt.Sprintf("manual price %s is not included", linked.ID))
			return
		}
		pointID := item.Relationships.AppPricePoint.Data.ID
		pointApp, territory, _, ok := fakeAppPricePoint(pointID)
		if !ok || pointApp != appID {
			writeError(w, http.StatusConflict, "ENTITY_ERROR.RELATIONSHIP.INVALID", fmt.Sprintf("unknown price point %s", pointID))
			return
		}
		schedule.manualPrices = append(schedule.manualPrices, fakeManualPrice{territory: territory, pricePointID: pointID, startDate: deref(item.Attributes.StartDate)})
	}
	f.appPrices.schedules[appID] = schedule
	f.appPrices.scheduleCreates++
	writeJSON(w, http.StatusCreated, f.appPriceScheduleDocument(appID))
}

func (f *fakeAppStoreConnect) listAppManualPrices(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.initAppPrices()
	id := r.PathValue("id")
	schedule, ok := f.appPrices.schedules[id]
	if !ok {
		writeNotFound(w, "appPriceSchedules", id)
		return
	}
	data := []map[string]any{}
	included := []map[string]any{}
	for i, p := range schedule.manualPrices {
		attributes := map[string]any{"startDate": nil, "endDate": nil, "manual": true}
		if p.startDate != "" {
			attributes["startDate"] = p.startDate
		}
		if p.endDate != "" {
			attributes["endDate"] = p.endDate
		}
		data = append(data, map[string]any{
			"type":       resourceTypeAppPrices,
			"id":         fmt.Sprintf("PRICE-%s-%d", id, i),
			"attributes": attributes,
			"relationships": map[string]any{
				"appPricePoint": map[string]any{"data": resourceIdentifier{Type: resourceTypeAppPricePoints, ID: p.pricePointID}},
				"territory":     map[string]any{"data": resourceIdentifier{Type: resourceTypeTerritories, ID: p.territory}},
			},
		})
		if includesRelationship(r, "appPricePoint") {
			_, _, price, _ := fakeAppPricePoint(p.pricePointID)
			included = append(included, map[string]any{
				"type":       resourceTypeAppPricePoints,
				"id":         p.pricePointID,
				"attributes": map[string]any{"customerPrice": price, "proceeds": price},
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "included": included, "links": map[string]string{}})
}
