package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &appStoreVersionLocalizationResourceImpl{}
	_ resource.ResourceWithImportState = &appStoreVersionLocalizationResourceImpl{}
)

func newAppStoreVersionLocalization() resource.Resource {
	return &appStoreVersionLocalizationResourceImpl{}
}

type appStoreVersionLocalizationResourceImpl struct {
	client *apiClient
}

type appStoreVersionLocalizationResourceModel struct {
	Id                types.String `tfsdk:"id"`
	AppStoreVersionId types.String `tfsdk:"app_store_version_id"`
	Locale            types.String `tfsdk:"locale"`
	Description       types.String `tfsdk:"description"`
	Keywords          types.String `tfsdk:"keywords"`
	PromotionalText   types.String `tfsdk:"promotional_text"`
	MarketingUrl      types.String `tfsdk:"marketing_url"`
	SupportUrl        types.String `tfsdk:"support_url"`
	WhatsNew          types.String `tfsdk:"whats_new"`
}

// appStoreVersionLocalizationText is one of the optional texts of a
// localization: its Terraform attribute, its API attribute, and how to reach it
// in the model and in the API's attributes.
type appStoreVersionLocalizationText struct {
	attribute string
	api       string
	model     func(*appStoreVersionLocalizationResourceModel) *types.String
	value     func(*appStoreVersionLocalizationAttributes) *string
}

var appStoreVersionLocalizationTexts = []appStoreVersionLocalizationText{
	{"description", "description",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.Description },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.Description }},
	{"keywords", "keywords",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.Keywords },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.Keywords }},
	{"promotional_text", "promotionalText",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.PromotionalText },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.PromotionalText }},
	{"marketing_url", "marketingUrl",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.MarketingUrl },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.MarketingURL }},
	{"support_url", "supportUrl",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.SupportUrl },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.SupportURL }},
	{"whats_new", "whatsNew",
		func(m *appStoreVersionLocalizationResourceModel) *types.String { return &m.WhatsNew },
		func(a *appStoreVersionLocalizationAttributes) *string { return &a.WhatsNew }},
}

func (r *appStoreVersionLocalizationResourceImpl) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_store_version_localization"
}

// appStoreVersionText is an optional, computed text attribute: left out of the
// configuration, it is not managed and keeps the value App Store Connect has.
func appStoreVersionText(description string, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		Validators:          validators,
		MarkdownDescription: description,
	}
}

func (r *appStoreVersionLocalizationResourceImpl) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	notManaged := " Not managed when left out of the configuration."
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages the texts of an App Store version in one locale: the description, keywords, promotional text, marketing and support URLs, and what's new in the version, as App Store Connect shows them on the version's page.

Use ` + "`appstoreconnect_app_store_version`" + ` to find the version that can be edited. ` + editableAppStoreVersionRule + ` App Store Connect accepts a new promotional text on any version, the live one included, while the description, keywords and the other texts can only be changed on an editable version; App Store Connect rejects the change otherwise.

Changing ` + "`app_store_version_id`" + ` or ` + "`locale`" + ` replaces the localization, because App Store Connect only accepts them when the localization is created. The texts are updated in place.

Each text is managed only when it is set in the configuration. A text left out keeps whatever App Store Connect has and is never sent, and its value in the state is the one App Store Connect reports. Removing a text from the configuration stops managing it and leaves its value in place. An empty string clears the text.

App Store Connect copies every localization of the previous version into a new version, so a localization usually exists before Terraform creates it. Creating the resource adopts the version's localization for the locale when there is one and updates the configured texts on it; otherwise it creates the localization. App Store Connect can fail a create after it has already stored the localization, so when a create fails with a server or network error, a rate limit or a passing 401 (App Store Connect sends a few of those under parallel requests), the provider looks the localization up and adopts it when it is there, and otherwise tries the create again, up to four attempts in all, waiting about 1, 2 and 4 seconds (or as long as App Store Connect asks) in between. A create is never repeated while the localization may exist. Reads, updates and deletes are retried by the provider's client on server errors and rate limits.

Destroying the resource deletes the localization from App Store Connect. When App Store Connect refuses, because the version is no longer editable (for example it was released) or the locale is the app's primary locale, the localization stays in App Store Connect, the resource is only removed from the state and a warning is shown. This is what happens when a new version replaces the version ID and with it every localization resource of the old version.`,
		Attributes: map[string]schema.Attribute{
			"id": rsId(),
			"app_store_version_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          nonEmpty,
				MarkdownDescription: "The App Store Connect ID of the App Store version.",
			},
			"locale": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          nonEmpty,
				MarkdownDescription: "The locale of the localization, such as `en-US`, matched exactly. App Store Connect rejects a locale it does not support.",
			},
			"description": appStoreVersionText("The description of the app in this locale, at most 4000 characters. Can only be changed on an editable version."+notManaged,
				stringvalidator.UTF8LengthAtMost(4000)),
			"keywords": appStoreVersionText("The search keywords of the app in this locale, separated by commas, at most 100 bytes (App Store Connect counts bytes, so fewer characters fit in a script that takes more than one byte per character). Can only be changed on an editable version."+notManaged,
				stringvalidator.LengthAtMost(100)),
			"promotional_text": appStoreVersionText("The promotional text shown above the description, at most 170 characters. Can be changed on any version, the live one included."+notManaged,
				stringvalidator.UTF8LengthAtMost(170)),
			"marketing_url": appStoreVersionText("The URL of the app's marketing website." + notManaged),
			"support_url":   appStoreVersionText("The URL of the app's support website, which must lead to contact information. App Store Connect requires it before the version is submitted." + notManaged),
			"whats_new": appStoreVersionText("What's new in this version, at most 4000 characters. App Store Connect does not take it for an app's first version."+notManaged,
				stringvalidator.UTF8LengthAtMost(4000)),
		},
	}
}

func (r *appStoreVersionLocalizationResourceImpl) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*apiClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *apiClient, got: %T", req.ProviderData))
		return
	}
	r.client = client
}

// configuredTexts are the texts set in the configuration, by API attribute.
// An empty string is recorded as nil, which clears the text.
func configuredTexts(config appStoreVersionLocalizationResourceModel) map[string]*string {
	texts := map[string]*string{}
	for _, text := range appStoreVersionLocalizationTexts {
		v := *text.model(&config)
		if v.IsNull() || v.IsUnknown() {
			continue
		}
		if s := v.ValueString(); s != "" {
			texts[text.api] = &s
		} else {
			texts[text.api] = nil
		}
	}
	return texts
}

// textChanges keeps the configured texts that differ from what App Store
// Connect has.
func textChanges(configured map[string]*string, current *appStoreVersionLocalizationAttributes) appStoreVersionLocalizationUpdateAttributes {
	changes := appStoreVersionLocalizationUpdateAttributes{}
	for _, text := range appStoreVersionLocalizationTexts {
		want, ok := configured[text.api]
		if !ok {
			continue
		}
		if have := *text.value(current); (want == nil && have != "") || (want != nil && *want != have) {
			changes[text.api] = want
		}
	}
	return changes
}

func (r *appStoreVersionLocalizationResourceImpl) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config appStoreVersionLocalizationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	versionID, locale := plan.AppStoreVersionId.ValueString(), plan.Locale.ValueString()
	configured := configuredTexts(config)

	existing, err := r.client.findAppStoreVersionLocalizationByLocale(ctx, versionID, locale)
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_store_version_id"), "App Store Version Not Found", fmt.Sprintf("App Store Connect has no App Store version %q: %s", versionID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the localizations of App Store version %s: %s", versionID, err))
		return
	}

	var localization *appStoreVersionLocalizationResource
	if existing == nil {
		attributes := appStoreVersionLocalizationCreateAttributes{Locale: locale}
		for api, value := range configured {
			if value == nil {
				continue
			}
			switch api {
			case "description":
				attributes.Description = value
			case "keywords":
				attributes.Keywords = value
			case "marketingUrl":
				attributes.MarketingURL = value
			case "promotionalText":
				attributes.PromotionalText = value
			case "supportUrl":
				attributes.SupportURL = value
			case "whatsNew":
				attributes.WhatsNew = value
			}
		}
		// A failed create may have stored the localization, so it is looked up
		// before each new attempt and adopted when it is there.
		adopted := false
		localization, err = createWithRetry(ctx,
			func() (*appStoreVersionLocalizationResource, error) {
				return r.client.createAppStoreVersionLocalization(ctx, versionID, attributes)
			},
			func() (*appStoreVersionLocalizationResource, error) {
				found, err := r.client.findAppStoreVersionLocalizationByLocale(ctx, versionID, locale)
				adopted = found != nil
				return found, err
			})
		if err != nil {
			appendAppStoreVersionLocalizationError(&resp.Diagnostics, "Unable to create App Store version localization", err)
			return
		}
		if adopted {
			// The texts the failed create sent may not all have been stored, so
			// the adopted localization is brought in line like any other.
			existing = localization
		}
	}

	if existing != nil {
		localization = existing
		// Record the adopted localization before changing it, so that a failed
		// update leaves it in the state rather than unknown to Terraform.
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), existing.ID)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if changes := textChanges(configured, &existing.Attributes); len(changes) > 0 {
			updated, err := r.client.updateAppStoreVersionLocalization(ctx, existing.ID, changes)
			if err != nil {
				appendAppStoreVersionLocalizationError(&resp.Diagnostics, "Unable to update the existing App Store version localization", err)
				return
			}
			localization = updated
		}
	}

	plan.Id = types.StringValue(localization.ID)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.Id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	fillUnknownTexts(&plan, &localization.Attributes)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *appStoreVersionLocalizationResourceImpl) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appStoreVersionLocalizationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	localization, err := r.client.getAppStoreVersionLocalization(ctx, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version localization: %s", err))
		return
	}

	state.Id = types.StringValue(localization.ID)
	if version := localization.Relationships.AppStoreVersion.Data; version != nil {
		state.AppStoreVersionId = types.StringValue(version.ID)
	}
	state.Locale = types.StringValue(localization.Attributes.Locale)
	for _, text := range appStoreVersionLocalizationTexts {
		*text.model(&state) = types.StringValue(*text.value(&localization.Attributes))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appStoreVersionLocalizationResourceImpl) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config appStoreVersionLocalizationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only texts set in the configuration are sent, and only when they differ
	// from the state, which a refresh has brought in line with App Store
	// Connect.
	changes := textChanges(configuredTexts(config), stateTexts(state))
	if len(changes) > 0 {
		localization, err := r.client.updateAppStoreVersionLocalization(ctx, plan.Id.ValueString(), changes)
		if err != nil {
			appendAppStoreVersionLocalizationError(&resp.Diagnostics, "Unable to update App Store version localization", err)
			return
		}
		fillUnknownTexts(&plan, &localization.Attributes)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// stateTexts are the texts as the state records them, with null as empty.
func stateTexts(state appStoreVersionLocalizationResourceModel) *appStoreVersionLocalizationAttributes {
	out := &appStoreVersionLocalizationAttributes{Locale: state.Locale.ValueString()}
	for _, text := range appStoreVersionLocalizationTexts {
		*text.value(out) = plannedString(*text.model(&state))
	}
	return out
}

// fillUnknownTexts sets the texts the plan leaves unknown, the ones not in the
// configuration of a new resource, from App Store Connect's values. Known
// planned values are kept, since Terraform requires the result to match them.
func fillUnknownTexts(model *appStoreVersionLocalizationResourceModel, attributes *appStoreVersionLocalizationAttributes) {
	for _, text := range appStoreVersionLocalizationTexts {
		if v := text.model(model); v.IsUnknown() {
			*v = types.StringValue(*text.value(attributes))
		}
	}
}

func (r *appStoreVersionLocalizationResourceImpl) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state appStoreVersionLocalizationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.deleteAppStoreVersionLocalization(ctx, state.Id.ValueString())
	if err == nil || isNotFound(err) {
		return
	}
	if reason := r.deleteRefusal(ctx, state, err); reason != "" {
		resp.Diagnostics.AddWarning("App Store Version Localization Not Deleted",
			fmt.Sprintf("App Store Connect refused to delete the %s localization %s of App Store version %s (%s), so it was only removed from the Terraform state and stays in App Store Connect: %s",
				state.Locale.ValueString(), state.Id.ValueString(), state.AppStoreVersionId.ValueString(), reason, err))
		return
	}
	resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to delete App Store version localization: %s", err))
}

// deleteRefusal tells whether a failed delete is App Store Connect refusing to
// delete this localization at all, and says why; it returns "" for any other
// failure. The specification does not describe how a refusal is reported, so
// it is recognized by a conflict or a STATE_ERROR, or by the version no longer
// being in an editable state.
func (r *appStoreVersionLocalizationResourceImpl) deleteRefusal(ctx context.Context, state appStoreVersionLocalizationResourceModel, err error) string {
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 ||
		apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusTooManyRequests {
		return ""
	}
	if versionID := state.AppStoreVersionId.ValueString(); versionID != "" {
		if version, getErr := r.client.getAppStoreVersion(ctx, versionID); getErr == nil && !version.Attributes.editable() {
			return fmt.Sprintf("the version %s is in the state %s, which is not editable", version.Attributes.VersionString, version.Attributes.state())
		}
	}
	if apiErr.StatusCode == http.StatusConflict {
		return "the localization cannot be deleted, for example because it is the app's primary locale"
	}
	for _, d := range apiErr.Errors {
		if d.hasCode("STATE_ERROR") {
			return "the localization cannot be deleted in the version's state"
		}
	}
	return ""
}

type appStoreVersionLocalizationImportID struct {
	id        string
	versionID string
	locale    string
}

func parseAppStoreVersionLocalizationImportID(raw string) (appStoreVersionLocalizationImportID, error) {
	versionID, locale, byLocale := strings.Cut(raw, "/")
	switch {
	case !byLocale && raw != "":
		return appStoreVersionLocalizationImportID{id: raw}, nil
	case byLocale && versionID != "" && locale != "" && !strings.Contains(locale, "/"):
		return appStoreVersionLocalizationImportID{versionID: versionID, locale: locale}, nil
	default:
		return appStoreVersionLocalizationImportID{}, fmt.Errorf("expected an App Store version localization ID or <app_store_version_id>/<locale>, got %q", raw)
	}
}

func (i appStoreVersionLocalizationImportID) String() string {
	if i.id != "" {
		return i.id
	}
	return i.versionID + "/" + i.locale
}

func (r *appStoreVersionLocalizationResourceImpl) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID, err := parseAppStoreVersionLocalizationImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID", err.Error())
		return
	}
	if importID.id != "" {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), importID.id)...)
		return
	}

	localization, err := r.client.findAppStoreVersionLocalizationByLocale(ctx, importID.versionID, importID.locale)
	if err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to look up App Store version localization %q of version %s: %s", importID.locale, importID.versionID, err))
		return
	}
	if localization == nil {
		resp.Diagnostics.AddError("App Store Version Localization Not Found", fmt.Sprintf("App Store version %s has no localization for the locale %q.", importID.versionID, importID.locale))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), localization.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("app_store_version_id"), importID.versionID)...)
}

var appStoreVersionLocalizationAttributePointers = func() map[string]string {
	pointers := map[string]string{"/data/attributes/locale": "locale"}
	for _, text := range appStoreVersionLocalizationTexts {
		pointers["/data/attributes/"+text.api] = text.attribute
	}
	return pointers
}()

func appendAppStoreVersionLocalizationError(diags *diag.Diagnostics, summary string, err error) {
	rejected := entityErrors(err)
	if len(rejected) == 0 {
		diags.AddError("API Error", fmt.Sprintf("%s: %s", summary, err))
		return
	}
	for _, d := range rejected {
		detail := fmt.Sprintf("%s: App Store Connect rejected the value (%s): %s", summary, d.Code, d.Detail)
		if d.Source != nil {
			if attribute, ok := appStoreVersionLocalizationAttributePointers[d.Source.Pointer]; ok {
				diags.AddAttributeError(path.Root(attribute), "App Store Version Localization Rejected", detail)
				continue
			}
		}
		diags.AddError("App Store Version Localization Rejected", detail)
	}
}
