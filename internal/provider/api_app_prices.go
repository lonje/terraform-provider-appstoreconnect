package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

const (
	resourceTypeAppPriceSchedules resourceType = "appPriceSchedules"
	resourceTypeAppPrices         resourceType = "appPrices"
	resourceTypeAppPricePoints    resourceType = "appPricePoints"
)

// ---- appPriceSchedules ----

type appPriceScheduleRelationships struct {
	BaseTerritory toOneRelationship `json:"baseTerritory"`
}

type appPriceScheduleResource struct {
	Type          resourceType                  `json:"type"`
	ID            string                        `json:"id"`
	Relationships appPriceScheduleRelationships `json:"relationships"`
}

type appPriceAttributes struct {
	StartDate *string `json:"startDate"`
	EndDate   *string `json:"endDate"`
	Manual    bool    `json:"manual"`
}

type appPriceRelationships struct {
	AppPricePoint toOneRelationship `json:"appPricePoint"`
	Territory     toOneRelationship `json:"territory"`
}

type appPriceResource struct {
	Type          resourceType          `json:"type"`
	ID            string                `json:"id"`
	Attributes    appPriceAttributes    `json:"attributes"`
	Relationships appPriceRelationships `json:"relationships"`
}

type appPricePointAttributes struct {
	CustomerPrice string `json:"customerPrice"`
	Proceeds      string `json:"proceeds"`
}

type appPricePointResource struct {
	Type       resourceType            `json:"type"`
	ID         string                  `json:"id"`
	Attributes appPricePointAttributes `json:"attributes"`
}

type appPriceScheduleCreateRelationships struct {
	App           toOneRelationship `json:"app"`
	BaseTerritory toOneRelationship `json:"baseTerritory"`
	ManualPrices  struct {
		Data []resourceIdentifier `json:"data"`
	} `json:"manualPrices"`
}

type appPriceScheduleCreate struct {
	Type          resourceType                        `json:"type"`
	Relationships appPriceScheduleCreateRelationships `json:"relationships"`
}

type appPriceInlineCreateAttributes struct {
	StartDate *string `json:"startDate"`
}

type appPriceInlineCreateRelationships struct {
	AppPricePoint toOneRelationship `json:"appPricePoint"`
}

type appPriceInlineCreate struct {
	Type          resourceType                      `json:"type"`
	ID            string                            `json:"id"`
	Attributes    appPriceInlineCreateAttributes    `json:"attributes"`
	Relationships appPriceInlineCreateRelationships `json:"relationships"`
}

type appPriceScheduleCreateDocument struct {
	Data     appPriceScheduleCreate `json:"data"`
	Included []appPriceInlineCreate `json:"included"`
}

// getAppPriceScheduleFor returns the price schedule of the app, or nil when it
// has none yet, which App Store Connect reports as not found or as null data.
func (c *apiClient) getAppPriceScheduleFor(ctx context.Context, appID string) (*appPriceScheduleResource, error) {
	out := &document[*appPriceScheduleResource]{}
	if err := c.get(ctx, "/v1/apps/"+url.PathEscape(appID)+"/appPriceSchedule", url.Values{"include": {"baseTerritory"}}, out); err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return out.Data, nil
}

func (c *apiClient) getAppPriceSchedule(ctx context.Context, id string) (*appPriceScheduleResource, error) {
	out := &document[appPriceScheduleResource]{}
	if err := c.get(ctx, "/v1/appPriceSchedules/"+url.PathEscape(id), url.Values{"include": {"baseTerritory"}}, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// createAppPriceSchedule sends a price schedule with one manual price, the
// given price point, starting at once. App Store Connect replaces the
// schedule of the app with the one sent.
func (c *apiClient) createAppPriceSchedule(ctx context.Context, appID, baseTerritory, pricePointID string) (*appPriceScheduleResource, error) {
	const localID = "${price}"
	in := appPriceScheduleCreateDocument{Data: appPriceScheduleCreate{Type: resourceTypeAppPriceSchedules}}
	in.Data.Relationships.App = toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeApps, ID: appID}}
	in.Data.Relationships.BaseTerritory = toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeTerritories, ID: baseTerritory}}
	in.Data.Relationships.ManualPrices.Data = []resourceIdentifier{{Type: resourceTypeAppPrices, ID: localID}}
	in.Included = []appPriceInlineCreate{{
		Type: resourceTypeAppPrices,
		ID:   localID,
		Relationships: appPriceInlineCreateRelationships{
			AppPricePoint: toOneRelationship{Data: &resourceIdentifier{Type: resourceTypeAppPricePoints, ID: pricePointID}},
		},
	}}
	out := &document[appPriceScheduleResource]{}
	if err := c.post(ctx, "/v1/appPriceSchedules", in, out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

type appManualPricesPage struct {
	Data     []appPriceResource      `json:"data"`
	Included []appPricePointResource `json:"included"`
	Links    pagedLinks              `json:"links"`
}

// listAppManualPrices returns the manual prices of an app price schedule,
// each with the customer price of its price point.
func (c *apiClient) listAppManualPrices(ctx context.Context, scheduleID string) ([]manualPrice, error) {
	var prices []manualPrice
	endpoint := c.endpoint("/v1/appPriceSchedules/"+url.PathEscape(scheduleID)+"/manualPrices", url.Values{
		"include":                {"appPricePoint,territory"},
		"fields[appPricePoints]": {"customerPrice,proceeds"},
		"limit":                  {"200"},
	})
	for pages := 0; endpoint != ""; pages++ {
		if pages == maxListPages {
			return nil, fmt.Errorf("listing the manual prices of app price schedule %s stopped after %d pages without reaching the last page", scheduleID, maxListPages)
		}
		var current appManualPricesPage
		if err := c.send(ctx, http.MethodGet, endpoint, nil, &current); err != nil {
			return nil, err
		}
		points := map[string]string{}
		for _, item := range current.Included {
			if item.Type == resourceTypeAppPricePoints {
				points[item.ID] = item.Attributes.CustomerPrice
			}
		}
		for _, item := range current.Data {
			price := manualPrice{startDate: deref(item.Attributes.StartDate), endDate: deref(item.Attributes.EndDate)}
			if t := item.Relationships.Territory.Data; t != nil {
				price.territory = t.ID
			}
			if p := item.Relationships.AppPricePoint.Data; p != nil {
				price.pricePointID = p.ID
				price.customerPrice = points[p.ID]
			}
			prices = append(prices, price)
		}
		next, err := c.nextPage(current.Links.Next)
		if err != nil {
			return nil, err
		}
		endpoint = next
	}
	return prices, nil
}

// findAppPricePoint returns the price point of the app in the territory whose
// customer price equals price as a decimal number, or nil when there is none.
func (c *apiClient) findAppPricePoint(ctx context.Context, appID, territory, price string) (*appPricePointResource, error) {
	items, err := listAll[appPricePointResource](ctx, c, "/v1/apps/"+url.PathEscape(appID)+"/appPricePoints", url.Values{
		"filter[territory]":      {territory},
		"fields[appPricePoints]": {"customerPrice,proceeds"},
		"limit":                  {"200"},
	})
	if err != nil {
		return nil, err
	}
	for i := range items {
		if samePrice(items[i].Attributes.CustomerPrice, price) {
			item := items[i]
			return &item, nil
		}
	}
	return nil, nil
}
