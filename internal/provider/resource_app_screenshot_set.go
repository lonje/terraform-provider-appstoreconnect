package provider

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                = &appScreenshotSetResourceImpl{}
	_ resource.ResourceWithImportState = &appScreenshotSetResourceImpl{}
	_ resource.ResourceWithModifyPlan  = &appScreenshotSetResourceImpl{}
)

func newAppScreenshotSet() resource.Resource {
	return &appScreenshotSetResourceImpl{}
}

type appScreenshotSetResourceImpl struct {
	client *apiClient
}

type appScreenshotSetResourceModel struct {
	Id                            types.String `tfsdk:"id"`
	AppStoreVersionLocalizationId types.String `tfsdk:"app_store_version_localization_id"`
	ScreenshotDisplayType         types.String `tfsdk:"screenshot_display_type"`
	Screenshots                   types.List   `tfsdk:"screenshots"`
}

type appScreenshotModel struct {
	Id       types.String `tfsdk:"id"`
	File     types.String `tfsdk:"file"`
	Checksum types.String `tfsdk:"checksum"`
}

var appScreenshotAttributeTypes = map[string]attr.Type{
	"id":       types.StringType,
	"file":     types.StringType,
	"checksum": types.StringType,
}

var appScreenshotObjectType = types.ObjectType{AttrTypes: appScreenshotAttributeTypes}

var md5Checksum = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (r *appScreenshotSetResourceImpl) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_screenshot_set"
}

func (r *appScreenshotSetResourceImpl) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages the screenshots of one display type in one App Store version localization: which images App Store Connect shows for that device size and locale, and in which order.

The App Store Connect API marks screenshot sets and screenshots as deprecated in favor of the App Asset Library and its placements; this resource uses the screenshot set and screenshot endpoints, which App Store Connect still serves.

Changing ` + "`app_store_version_localization_id`" + ` or ` + "`screenshot_display_type`" + ` replaces the set. The screenshots are changed in place. App Store Connect only accepts screenshot changes on an editable version. ` + editableAppStoreVersionRule + `

Each screenshot is a local ` + "`file`" + ` with its MD5 ` + "`checksum`" + `, which the configuration passes as ` + "`filemd5(file)`" + `. App Store Connect keeps the checksum it was given with each uploaded screenshot (its ` + "`sourceFileChecksum`" + `), and the provider compares screenshots by it alone: a screenshot whose image changed in App Store Connect shows as a change, a file that only moved does not. ` + "`file`" + ` is read only when its screenshot has to be uploaded, and the upload fails when the file's checksum no longer matches the configured one. A screenshot App Store Connect failed to process is reported with an empty checksum, so the next apply uploads it again.

Applying uploads only the screenshots App Store Connect does not have. The provider deletes the screenshots whose checksum is not configured (and extra copies of a configured one), then for each missing screenshot reserves it in the set with its file name and size, sends the file's parts to the upload URLs App Store Connect gives (without the API's token; each part is retried on server and network errors), commits it with its checksum, and waits up to 10 minutes for App Store Connect to process it. A screenshot that fails processing fails the apply. Last, when the screenshots are not in the configured order, the provider sets the order of the set. Reordering alone sends nothing but that one request. Reserving a screenshot that fails with a server or network error, a rate limit or a passing 401 is retried like other creates, after looking the screenshot up in the set by its file name and size.

App Store Connect copies the screenshot sets of the previous version into a new version, so a set usually exists before Terraform creates it. Creating the resource adopts the localization's set of the display type when there is one and brings its screenshots in line; otherwise it creates the set.

Destroying the resource deletes the set and its screenshots from App Store Connect. When App Store Connect refuses because the version is no longer editable (for example it was released), the set stays in App Store Connect, the resource is only removed from the state and a warning is shown.`,
		Attributes: map[string]schema.Attribute{
			"id": rsId(),
			"app_store_version_localization_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "The App Store Connect ID of the App Store version localization (`appstoreconnect_app_store_version_localization.id`).",
			},
			"screenshot_display_type": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.OneOf(screenshotDisplayTypes...)},
				MarkdownDescription: "The display type the screenshots are for, one of: `" + strings.Join(screenshotDisplayTypes, "`, `") + "`.",
			},
			"screenshots": schema.ListNestedAttribute{
				Required:            true,
				Validators:          []validator.List{listvalidator.SizeAtMost(maxScreenshotsPerSet)},
				MarkdownDescription: fmt.Sprintf("The screenshots in the order App Store Connect shows them, at most %d. An empty list removes every screenshot of the set.", maxScreenshotsPerSet),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"file": schema.StringAttribute{
							Required:            true,
							Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
							MarkdownDescription: "The path of the image file. Its base name is the screenshot's file name in App Store Connect. Read only when the screenshot is uploaded; after an import it is empty until the next apply.",
						},
						"checksum": schema.StringAttribute{
							Required: true,
							Validators: []validator.String{stringvalidator.RegexMatches(md5Checksum,
								"must be the lowercase hexadecimal MD5 checksum of the file, as filemd5() returns it")},
							MarkdownDescription: "The MD5 checksum of the file as lowercase hexadecimal, `filemd5(file)`. Screenshots are matched to App Store Connect's by it.",
						},
						"id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The App Store Connect ID of the screenshot.",
						},
					},
				},
			},
		},
	}
}

func (r *appScreenshotSetResourceImpl) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ModifyPlan keeps the ID of each planned screenshot that App Store Connect
// already has, matched by checksum, so that only the screenshots to upload
// show unknown IDs.
func (r *appScreenshotSetResourceImpl) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	var planned, prior types.List
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("screenshots"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("screenshots"), &prior)...)
	if resp.Diagnostics.HasError() || planned.IsNull() || planned.IsUnknown() || prior.IsNull() || prior.IsUnknown() {
		return
	}
	var plannedItems, priorItems []appScreenshotModel
	resp.Diagnostics.Append(planned.ElementsAs(ctx, &plannedItems, false)...)
	resp.Diagnostics.Append(prior.ElementsAs(ctx, &priorItems, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	used := make([]bool, len(priorItems))
	for i := range plannedItems {
		plannedItems[i].Id = types.StringUnknown()
		checksum := plannedItems[i].Checksum
		if checksum.IsUnknown() || checksum.IsNull() {
			continue
		}
		for j, have := range priorItems {
			if !used[j] && have.Checksum.Equal(checksum) && !have.Id.IsNull() && !have.Id.IsUnknown() {
				used[j] = true
				plannedItems[i].Id = have.Id
				break
			}
		}
	}
	list, diags := types.ListValueFrom(ctx, appScreenshotObjectType, plannedItems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("screenshots"), list)...)
}

func (r *appScreenshotSetResourceImpl) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan appScreenshotSetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wanted := screenshotItems(ctx, plan.Screenshots, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	localizationID, displayType := plan.AppStoreVersionLocalizationId.ValueString(), plan.ScreenshotDisplayType.ValueString()
	set, err := r.client.findAppScreenshotSet(ctx, localizationID, displayType)
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_store_version_localization_id"), "App Store Version Localization Not Found",
				fmt.Sprintf("App Store Connect has no App Store version localization %q: %s", localizationID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the screenshot sets of App Store version localization %s: %s", localizationID, err))
		return
	}
	if set == nil {
		// A failed create may have stored the set, so it is looked up before
		// each new attempt and adopted when it is there.
		set, err = createWithRetry(ctx,
			func() (*appScreenshotSetResource, error) {
				return r.client.createAppScreenshotSet(ctx, localizationID, displayType)
			},
			func() (*appScreenshotSetResource, error) {
				return r.client.findAppScreenshotSet(ctx, localizationID, displayType)
			})
		if err != nil {
			resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to create the %s screenshot set of App Store version localization %s: %s", displayType, localizationID, err))
			return
		}
	}

	// Record the set before changing its screenshots, so that a failed upload
	// leaves it in the state rather than unknown to Terraform.
	plan.Id = types.StringValue(set.ID)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.Id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, wanted, &resp.State, &resp.Diagnostics)
}

func (r *appScreenshotSetResourceImpl) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan appScreenshotSetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wanted := screenshotItems(ctx, plan.Screenshots, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, wanted, &resp.State, &resp.Diagnostics)
}

// stateSetter is the part of a response's state that apply writes.
type stateSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}

// apply brings the set's screenshots in line with the plan and records the
// result. When that fails, it records what App Store Connect has instead, so
// that the next plan shows what is left to do.
func (r *appScreenshotSetResourceImpl) apply(ctx context.Context, plan *appScreenshotSetResourceModel, wanted []appScreenshotModel, state stateSetter, diags *diag.Diagnostics) {
	ids, err := r.reconcile(ctx, plan.Id.ValueString(), wanted)
	if err != nil {
		diags.AddError("Unable to update the screenshots", fmt.Sprintf("Screenshot set %s (%s): %s", plan.Id.ValueString(), plan.ScreenshotDisplayType.ValueString(), err))
		if set, getErr := r.client.getAppScreenshotSet(ctx, plan.Id.ValueString()); getErr == nil {
			plan.Screenshots = screenshotsFromSet(ctx, set, wanted, diags)
			diags.Append(state.Set(ctx, plan)...)
		}
		return
	}
	for i := range wanted {
		wanted[i].Id = types.StringValue(ids[i])
	}
	list, d := types.ListValueFrom(ctx, appScreenshotObjectType, wanted)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	plan.Screenshots = list
	diags.Append(state.Set(ctx, plan)...)
}

func screenshotItems(ctx context.Context, list types.List, diags *diag.Diagnostics) []appScreenshotModel {
	items := []appScreenshotModel{}
	if list.IsNull() || list.IsUnknown() {
		return items
	}
	diags.Append(list.ElementsAs(ctx, &items, false)...)
	return items
}

// screenshotsFromSet lists the set's screenshots for the state, in the set's
// order, with the file of the known screenshot that has the same checksum. A
// screenshot App Store Connect failed to process gets an empty checksum.
func screenshotsFromSet(ctx context.Context, set *appScreenshotSet, known []appScreenshotModel, diags *diag.Diagnostics) types.List {
	used := make([]bool, len(known))
	items := make([]appScreenshotModel, 0, len(set.Screenshots))
	for _, screenshot := range set.Screenshots {
		checksum := screenshot.Attributes.SourceFileChecksum
		if screenshot.Attributes.deliveryState() == assetStateFailed {
			checksum = ""
		}
		item := appScreenshotModel{Id: types.StringValue(screenshot.ID), File: types.StringNull(), Checksum: types.StringValue(checksum)}
		for j, have := range known {
			if checksum != "" && !used[j] && have.Checksum.ValueString() == checksum {
				used[j] = true
				item.File = have.File
				break
			}
		}
		items = append(items, item)
	}
	list, d := types.ListValueFrom(ctx, appScreenshotObjectType, items)
	diags.Append(d...)
	return list
}

// reconcile changes the set's screenshots to the wanted ones, in order, and
// returns their IDs. It keeps every screenshot App Store Connect already has
// with a wanted checksum, deletes the others, uploads the missing ones, and
// then orders the set when needed.
func (r *appScreenshotSetResourceImpl) reconcile(ctx context.Context, setID string, wanted []appScreenshotModel) ([]string, error) {
	set, err := r.client.getAppScreenshotSet(ctx, setID)
	if err != nil {
		return nil, fmt.Errorf("reading the set: %w", err)
	}

	ids := make([]string, len(wanted))
	kept := map[string]bool{}
	for i, w := range wanted {
		for _, have := range set.Screenshots {
			if kept[have.ID] || have.Attributes.SourceFileChecksum == "" ||
				have.Attributes.SourceFileChecksum != w.Checksum.ValueString() ||
				have.Attributes.deliveryState() == assetStateFailed {
				continue
			}
			kept[have.ID] = true
			ids[i] = have.ID
			break
		}
	}

	// Every file to upload is read and checked before anything is deleted.
	files := make([][]byte, len(wanted))
	for i, w := range wanted {
		if ids[i] != "" {
			continue
		}
		data, err := os.ReadFile(w.File.ValueString())
		if err != nil {
			return nil, fmt.Errorf("reading screenshot %d: %w", i+1, err)
		}
		sum := md5.Sum(data)
		if got := hex.EncodeToString(sum[:]); got != w.Checksum.ValueString() {
			return nil, fmt.Errorf("the file of screenshot %d, %s, has the MD5 checksum %s, not the configured %s; it changed after the plan, so plan again", i+1, w.File.ValueString(), got, w.Checksum.ValueString())
		}
		files[i] = data
	}

	var order []string
	for _, have := range set.Screenshots {
		if kept[have.ID] {
			order = append(order, have.ID)
			continue
		}
		if err := r.client.deleteAppScreenshot(ctx, have.ID); err != nil && !isNotFound(err) {
			return nil, fmt.Errorf("deleting screenshot %s (%s): %w", have.ID, have.Attributes.FileName, err)
		}
	}

	for i, w := range wanted {
		if ids[i] != "" {
			continue
		}
		known := append(slices.Clone(order), ids...)
		id, err := r.upload(ctx, setID, w, files[i], known)
		if err != nil {
			return nil, fmt.Errorf("uploading screenshot %d, %s: %w", i+1, w.File.ValueString(), err)
		}
		ids[i] = id
		order = append(order, id)
	}

	if !slices.Equal(order, ids) {
		if err := r.client.replaceAppScreenshotSetOrder(ctx, setID, ids); err != nil {
			return nil, fmt.Errorf("ordering the screenshots: %w", err)
		}
	}
	return ids, nil
}

// upload adds one screenshot to the set and waits until App Store Connect has
// processed it. known are the IDs of the set's screenshots that are not this
// one, so that a reservation a failed request stored can be told apart.
func (r *appScreenshotSetResourceImpl) upload(ctx context.Context, setID string, w appScreenshotModel, data []byte, known []string) (string, error) {
	attributes := appScreenshotCreateAttributes{FileName: filepath.Base(w.File.ValueString()), FileSize: int64(len(data))}
	screenshot, err := createWithRetry(ctx,
		func() (*appScreenshotResource, error) {
			return r.client.createAppScreenshot(ctx, setID, attributes)
		},
		func() (*appScreenshotResource, error) {
			set, err := r.client.getAppScreenshotSet(ctx, setID)
			if err != nil {
				return nil, err
			}
			for _, have := range set.Screenshots {
				a := have.Attributes
				if !slices.Contains(known, have.ID) && a.FileName == attributes.FileName && a.FileSize == attributes.FileSize &&
					a.deliveryState() == assetStateAwaitingUpload {
					return r.client.getAppScreenshot(ctx, have.ID)
				}
			}
			return nil, nil
		})
	if err != nil {
		return "", fmt.Errorf("reserving the screenshot: %w", err)
	}

	if err := uploadAsset(ctx, assetUploadClient, screenshot.Attributes.UploadOperations, data); err != nil {
		r.discard(ctx, screenshot.ID)
		return "", err
	}
	committed, err := r.client.commitAppScreenshot(ctx, screenshot.ID, w.Checksum.ValueString())
	if err != nil {
		return "", fmt.Errorf("committing the screenshot %s: %w", screenshot.ID, err)
	}
	delivered, err := r.client.waitForScreenshotDelivery(ctx, committed)
	if err != nil {
		if delivered.Attributes.deliveryState() == assetStateFailed {
			r.discard(ctx, screenshot.ID)
		}
		return "", err
	}
	return delivered.ID, nil
}

// discard deletes a screenshot whose upload failed, so that it does not stay in
// the set; when that fails too, the next apply deletes it.
func (r *appScreenshotSetResourceImpl) discard(ctx context.Context, id string) {
	_ = r.client.deleteAppScreenshot(ctx, id)
}

func (r *appScreenshotSetResourceImpl) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appScreenshotSetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	set, err := r.client.getAppScreenshotSet(ctx, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read screenshot set: %s", err))
		return
	}

	known := screenshotItems(ctx, state.Screenshots, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Id = types.StringValue(set.ID)
	if set.AppStoreVersionLocalizationID != "" {
		state.AppStoreVersionLocalizationId = types.StringValue(set.AppStoreVersionLocalizationID)
	}
	state.ScreenshotDisplayType = types.StringValue(set.ScreenshotDisplayType)
	state.Screenshots = screenshotsFromSet(ctx, set, known, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appScreenshotSetResourceImpl) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state appScreenshotSetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.deleteAppScreenshotSet(ctx, state.Id.ValueString())
	if err == nil || isNotFound(err) {
		return
	}
	if reason := r.deleteRefusal(ctx, state, err); reason != "" {
		resp.Diagnostics.AddWarning("Screenshot Set Not Deleted",
			fmt.Sprintf("App Store Connect refused to delete the %s screenshot set %s of App Store version localization %s (%s), so it was only removed from the Terraform state and stays in App Store Connect: %s",
				state.ScreenshotDisplayType.ValueString(), state.Id.ValueString(), state.AppStoreVersionLocalizationId.ValueString(), reason, err))
		return
	}
	resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to delete screenshot set: %s", err))
}

// deleteRefusal tells whether a failed delete is App Store Connect refusing to
// delete the set because its version is no longer editable, and says why; it
// returns "" for any other failure. The specification does not describe how a
// refusal is reported, so it is recognized by the version's state, or by a
// STATE_ERROR.
func (r *appScreenshotSetResourceImpl) deleteRefusal(ctx context.Context, state appScreenshotSetResourceModel, err error) string {
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 ||
		apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusTooManyRequests {
		return ""
	}
	if localizationID := state.AppStoreVersionLocalizationId.ValueString(); localizationID != "" {
		if localization, getErr := r.client.getAppStoreVersionLocalization(ctx, localizationID); getErr == nil && localization.Relationships.AppStoreVersion.Data != nil {
			if version, getErr := r.client.getAppStoreVersion(ctx, localization.Relationships.AppStoreVersion.Data.ID); getErr == nil && !version.Attributes.editable() {
				return fmt.Sprintf("the version %s is in the state %s, which is not editable", version.Attributes.VersionString, version.Attributes.state())
			}
		}
	}
	for _, d := range apiErr.Errors {
		if d.hasCode("STATE_ERROR") {
			return "the set cannot be deleted in the version's state"
		}
	}
	return ""
}

type appScreenshotSetImportID struct {
	id             string
	localizationID string
	displayType    string
}

func parseAppScreenshotSetImportID(raw string) (appScreenshotSetImportID, error) {
	localizationID, displayType, byType := strings.Cut(raw, "/")
	switch {
	case !byType && raw != "":
		return appScreenshotSetImportID{id: raw}, nil
	case byType && localizationID != "" && displayType != "" && !strings.Contains(displayType, "/"):
		return appScreenshotSetImportID{localizationID: localizationID, displayType: displayType}, nil
	default:
		return appScreenshotSetImportID{}, fmt.Errorf("expected a screenshot set ID or <app_store_version_localization_id>/<screenshot_display_type>, got %q", raw)
	}
}

func (i appScreenshotSetImportID) String() string {
	if i.id != "" {
		return i.id
	}
	return i.localizationID + "/" + i.displayType
}

func (r *appScreenshotSetResourceImpl) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importID, err := parseAppScreenshotSetImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID", err.Error())
		return
	}
	id := importID.id
	if id == "" {
		set, err := r.client.findAppScreenshotSet(ctx, importID.localizationID, importID.displayType)
		if err != nil {
			resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to look up the %s screenshot set of App Store version localization %s: %s", importID.displayType, importID.localizationID, err))
			return
		}
		if set == nil {
			resp.Diagnostics.AddError("Screenshot Set Not Found", fmt.Sprintf("App Store version localization %s has no screenshot set for the display type %q.", importID.localizationID, importID.displayType))
			return
		}
		id = set.ID
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}
