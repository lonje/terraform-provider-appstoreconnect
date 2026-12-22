package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	_ resource.Resource                = &appStoreVersionResourceImpl{}
	_ resource.ResourceWithImportState = &appStoreVersionResourceImpl{}
)

func newAppStoreVersion() resource.Resource { return &appStoreVersionResourceImpl{} }

type appStoreVersionResourceImpl struct {
	client *apiClient
}

type appStoreVersionResourceModel struct {
	Id            types.String `tfsdk:"id"`
	AppId         types.String `tfsdk:"app_id"`
	Platform      types.String `tfsdk:"platform"`
	VersionString types.String `tfsdk:"version_string"`
	BuildId       types.String `tfsdk:"build_id"`
	Copyright     types.String `tfsdk:"copyright"`
	ReleaseType   types.String `tfsdk:"release_type"`
	State         types.String `tfsdk:"state"`
	Editable      types.Bool   `tfsdk:"editable"`
}

func (r *appStoreVersionResourceImpl) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_store_version"
}

func (r *appStoreVersionResourceImpl) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	notManaged := " Not managed when left out of the configuration."
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages an App Store version of an app on one platform: its number, the build attached to it, its copyright and how it is released after approval. It does not submit the version for review.

` + editableAppStoreVersionRule + ` App Store Connect rejects a change to a version in any other state, such as one waiting for review.

An app has at most one version in preparation per platform, so ` + "`version_string`" + ` is changed in place, which renames the version, as long as the version has not been released. Once it has been released its number is final, and a new ` + "`version_string`" + ` replaces the resource: the released version stays in App Store Connect and a new version is created.

Creating the resource adopts the app's version with the same ` + "`version_string`" + ` on the platform when there is one, and updates it to the configuration. It never renames a version with another number: import that version to do so, for example the version App Store Connect makes with a new app. App Store Connect can fail a create after it has already stored the version, so a failed create is looked up before it is tried again.

` + "`build_id`, `copyright` and `release_type`" + ` are managed only when they are set in the configuration. One left out keeps whatever App Store Connect has and is never sent.

Destroying the resource deletes the version, with its texts and screenshots, from App Store Connect. When App Store Connect refuses, because the version is no longer editable (for example it was released) or is the app's first version, the version stays in App Store Connect, the resource is only removed from the state and a warning is shown. Use the ` + "`prevent_destroy`" + ` lifecycle argument, or a ` + "`removed`" + ` block, to keep a version in preparation.`,
		Attributes: map[string]schema.Attribute{
			"id": rsId(),
			"app_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          nonEmpty,
				MarkdownDescription: "The App Store Connect ID of the app.",
			},
			"platform": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.OneOf(appStoreVersionPlatforms...)},
				MarkdownDescription: "The platform of the version: `" + strings.Join(appStoreVersionPlatforms, "`, `") + "`.",
			},
			"version_string": schema.StringAttribute{
				Required:   true,
				Validators: nonEmpty,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(replaceReleasedVersion,
					"Replaces a version that has been released.", "Replaces a version that has been released.")},
				MarkdownDescription: "The version number, such as `1.2.0`. It must equal the `CFBundleShortVersionString` of the attached build.",
			},
			"build_id": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				PlanModifiers:       keep,
				Validators:          nonEmpty,
				MarkdownDescription: "The App Store Connect ID of the build attached to the version, as `appstoreconnect_build` finds it. The build must be processed (`VALID`)." + notManaged + " Removing it from the configuration does not detach the build.",
			},
			"copyright": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				PlanModifiers:       keep,
				MarkdownDescription: "The owner of the rights to the app and the year they were obtained, such as `2026 Example Inc.`. An empty string clears it." + notManaged,
			},
			"release_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				PlanModifiers:       keep,
				Validators:          []validator.String{stringvalidator.OneOf("MANUAL", "AFTER_APPROVAL")},
				MarkdownDescription: "How the version is released once App Review approves it: `MANUAL` or `AFTER_APPROVAL`. `SCHEDULED`, which needs a release date, cannot be set with this resource." + notManaged,
			},
			"state": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The state of the version: its `appVersionState`, or its deprecated `appStoreState` when App Store Connect does not report the former. A change can move the version to another state, for example from `REJECTED` to `PREPARE_FOR_SUBMISSION`.",
			},
			"editable": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the version is in a state in which it can be changed.",
			},
		},
	}
}

// replaceReleasedVersion replaces the resource when the number of a version
// that has been released changes; any other version is renamed in place.
func replaceReleasedVersion(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	var state types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("state"), &state)...)
	resp.RequiresReplace = slices.Contains(releasedAppStoreVersionStates, state.ValueString())
}

func (r *appStoreVersionResourceImpl) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *appStoreVersionResourceImpl) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config appStoreVersionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	appID, platform, number := plan.AppId.ValueString(), plan.Platform.ValueString(), plan.VersionString.ValueString()
	find := func() (*appStoreVersionResource, error) {
		return r.client.findAppStoreVersion(ctx, appID, platform, number)
	}
	existing, err := find()
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_id"), "App Not Found", fmt.Sprintf("App Store Connect has no app %q: %s", appID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to list the App Store versions of app %s: %s", appID, err))
		return
	}

	id := ""
	if existing == nil {
		attributes := appStoreVersionCreateAttributes{Platform: platform, VersionString: number, ReleaseType: optionalString(config.ReleaseType)}
		if copyright := plannedString(config.Copyright); copyright != "" {
			attributes.Copyright = &copyright
		}
		created, err := createWithRetry(ctx,
			func() (*appStoreVersionResource, error) {
				return r.client.createAppStoreVersion(ctx, appID, plannedString(config.BuildId), attributes)
			},
			func() (*appStoreVersionResource, error) {
				found, err := find()
				existing = found
				return found, err
			})
		if err != nil {
			appendAppStoreVersionError(&resp.Diagnostics, "Unable to create App Store version", err)
			return
		}
		id = created.ID
	}
	if existing != nil {
		// An error here leaves the adopted version out of the state: Terraform
		// would mark it tainted there and delete it on the next apply.
		id = existing.ID
		current, err := r.client.getAppStoreVersion(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version %s: %s", id, err))
			return
		}
		var have appStoreVersionResourceModel
		applyAppStoreVersion(&have, current)
		if !r.change(ctx, id, config, have, &resp.Diagnostics) {
			return
		}
	}

	plan.Id = types.StringValue(id)
	version, err := r.client.getAppStoreVersion(ctx, id)
	if err != nil {
		// The version exists as configured; the next refresh reads the rest.
		resp.Diagnostics.AddWarning("App Store Version Not Read", fmt.Sprintf("App Store version %s was saved but could not be read back: %s", id, err))
		version = &appStoreVersionResource{ID: id}
	}
	fillAppStoreVersion(&plan, version)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// change sends the configured values that differ from what App Store Connect
// has, and reports whether it succeeded. The version is renamed before the
// build is attached, since a build only fits the version with its own number.
func (r *appStoreVersionResourceImpl) change(ctx context.Context, id string, config, have appStoreVersionResourceModel, diags *diag.Diagnostics) bool {
	changes := appStoreVersionUpdateAttributes{}
	for name, value := range map[string][2]types.String{
		"versionString": {config.VersionString, have.VersionString},
		"copyright":     {config.Copyright, have.Copyright},
		"releaseType":   {config.ReleaseType, have.ReleaseType},
	} {
		want, current := value[0], value[1]
		if want.IsNull() || want.IsUnknown() || want.ValueString() == current.ValueString() {
			continue
		}
		changes[name] = nil
		if s := want.ValueString(); s != "" {
			changes[name] = &s
		}
	}
	if len(changes) > 0 {
		if err := r.client.updateAppStoreVersion(ctx, id, changes); err != nil {
			appendAppStoreVersionError(diags, "Unable to update App Store version", err)
			return false
		}
	}
	if build := plannedString(config.BuildId); build != "" && build != have.BuildId.ValueString() {
		if err := r.client.attachAppStoreVersionBuild(ctx, id, build); err != nil {
			diags.AddAttributeError(path.Root("build_id"), "Build Not Attached", fmt.Sprintf("Unable to attach build %s to App Store version %s: %s", build, id, err))
			return false
		}
	}
	return true
}

func (r *appStoreVersionResourceImpl) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appStoreVersionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	version, err := r.client.getAppStoreVersion(ctx, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version: %s", err))
		return
	}
	applyAppStoreVersion(&state, version)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appStoreVersionResourceImpl) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config appStoreVersionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.Id.ValueString()
	if !r.change(ctx, id, config, state, &resp.Diagnostics) {
		return
	}
	version, err := r.client.getAppStoreVersion(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version %s after updating it: %s", id, err))
		return
	}
	fillAppStoreVersion(&plan, version)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *appStoreVersionResourceImpl) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state appStoreVersionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.Id.ValueString()
	version, err := r.client.getAppStoreVersion(ctx, id)
	if err == nil {
		if !version.Attributes.editable() {
			r.warnNotDeleted(&resp.Diagnostics, state, "it is in the state "+version.Attributes.state()+", which is not editable")
			return
		}
		err = r.client.deleteAppStoreVersion(ctx, id)
	}
	if err == nil || isNotFound(err) {
		return
	}
	// The specification does not describe how App Store Connect refuses to
	// delete a version; a conflict is taken as a refusal, as the app's first
	// version gives one.
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict {
		r.warnNotDeleted(&resp.Diagnostics, state, err.Error())
		return
	}
	resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to delete App Store version: %s", err))
}

func (r *appStoreVersionResourceImpl) warnNotDeleted(diags *diag.Diagnostics, state appStoreVersionResourceModel, reason string) {
	diags.AddWarning("App Store Version Not Deleted",
		fmt.Sprintf("App Store version %s (%s) cannot be deleted, so it was only removed from the Terraform state and stays in App Store Connect: %s",
			state.VersionString.ValueString(), state.Id.ValueString(), reason))
}

// ImportState takes the version's ID or <app_id>/<platform>/<version_string>.
func (r *appStoreVersionResourceImpl) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if slices.Contains(parts, "") || (len(parts) != 1 && len(parts) != 3) {
		resp.Diagnostics.AddError("Invalid Import ID", fmt.Sprintf("expected an App Store version ID or <app_id>/<platform>/<version_string>, got %q", req.ID))
		return
	}
	id := req.ID
	if len(parts) == 3 {
		version, err := r.client.findAppStoreVersion(ctx, parts[0], parts[1], parts[2])
		if err != nil {
			resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to look up App Store version %q: %s", req.ID, err))
			return
		}
		if version == nil {
			resp.Diagnostics.AddError("App Store Version Not Found", fmt.Sprintf("App %s has no version %s on %s.", parts[0], parts[2], parts[1]))
			return
		}
		id = version.ID
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// applyAppStoreVersion copies a response into the model.
func applyAppStoreVersion(model *appStoreVersionResourceModel, version *appStoreVersionResource) {
	a := version.Attributes
	model.Id = types.StringValue(version.ID)
	if app := version.Relationships.App.Data; app != nil {
		model.AppId = types.StringValue(app.ID)
	}
	model.Platform = types.StringValue(a.Platform)
	model.VersionString = types.StringValue(a.VersionString)
	model.BuildId = types.StringNull()
	if build := version.Relationships.Build.Data; build != nil {
		model.BuildId = types.StringValue(build.ID)
	}
	model.Copyright = types.StringValue(a.Copyright)
	model.ReleaseType = stringOrNull(a.ReleaseType)
	model.State = stringOrNull(a.state())
	model.Editable = types.BoolValue(a.editable())
}

// fillAppStoreVersion sets what the plan leaves unknown from a response. Known
// planned values are kept, since Terraform requires the result to match them.
func fillAppStoreVersion(plan *appStoreVersionResourceModel, version *appStoreVersionResource) {
	var got appStoreVersionResourceModel
	applyAppStoreVersion(&got, version)
	for _, v := range []struct{ to, from *types.String }{
		{&plan.BuildId, &got.BuildId},
		{&plan.Copyright, &got.Copyright},
		{&plan.ReleaseType, &got.ReleaseType},
	} {
		if v.to.IsUnknown() {
			*v.to = *v.from
		}
	}
	plan.State, plan.Editable = got.State, got.Editable
}

var appStoreVersionAttributePointers = map[string]string{
	"/data/attributes/platform":      "platform",
	"/data/attributes/versionString": "version_string",
	"/data/attributes/copyright":     "copyright",
	"/data/attributes/releaseType":   "release_type",
	"/data/relationships/app":        "app_id",
	"/data/relationships/build":      "build_id",
}

func appendAppStoreVersionError(diags *diag.Diagnostics, summary string, err error) {
	rejected := entityErrors(err)
	if len(rejected) == 0 {
		diags.AddError("API Error", fmt.Sprintf("%s: %s", summary, err))
		return
	}
	for _, d := range rejected {
		detail := fmt.Sprintf("%s: App Store Connect rejected the value (%s): %s", summary, d.Code, d.Detail)
		if d.Source != nil {
			if attribute, ok := appStoreVersionAttributePointers[d.Source.Pointer]; ok {
				diags.AddAttributeError(path.Root(attribute), "App Store Version Rejected", detail)
				continue
			}
		}
		diags.AddError("App Store Version Rejected", detail)
	}
}
