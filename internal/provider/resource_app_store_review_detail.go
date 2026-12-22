package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &appStoreReviewDetailResourceImpl{}
	_ resource.ResourceWithImportState = &appStoreReviewDetailResourceImpl{}
)

func newAppStoreReviewDetail() resource.Resource { return &appStoreReviewDetailResourceImpl{} }

type appStoreReviewDetailResourceImpl struct {
	client *apiClient
}

type appStoreReviewDetailResourceModel struct {
	Id                  types.String `tfsdk:"id"`
	AppStoreVersionId   types.String `tfsdk:"app_store_version_id"`
	ContactFirstName    types.String `tfsdk:"contact_first_name"`
	ContactLastName     types.String `tfsdk:"contact_last_name"`
	ContactPhone        types.String `tfsdk:"contact_phone"`
	ContactEmail        types.String `tfsdk:"contact_email"`
	DemoAccountName     types.String `tfsdk:"demo_account_name"`
	DemoAccountPassword types.String `tfsdk:"demo_account_password"`
	DemoAccountRequired types.Bool   `tfsdk:"demo_account_required"`
	Notes               types.String `tfsdk:"notes"`
}

// appStoreReviewDetailText is one of the texts of a review detail: its
// Terraform attribute, its API attribute, and how to reach it in the model and
// in the API's attributes.
type appStoreReviewDetailText struct {
	attribute string
	api       string
	model     func(*appStoreReviewDetailResourceModel) *types.String
	value     func(*appStoreReviewDetailAttributes) string
}

var appStoreReviewDetailTexts = []appStoreReviewDetailText{
	{"contact_first_name", "contactFirstName",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.ContactFirstName },
		func(a *appStoreReviewDetailAttributes) string { return a.ContactFirstName }},
	{"contact_last_name", "contactLastName",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.ContactLastName },
		func(a *appStoreReviewDetailAttributes) string { return a.ContactLastName }},
	{"contact_phone", "contactPhone",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.ContactPhone },
		func(a *appStoreReviewDetailAttributes) string { return a.ContactPhone }},
	{"contact_email", "contactEmail",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.ContactEmail },
		func(a *appStoreReviewDetailAttributes) string { return a.ContactEmail }},
	{"demo_account_name", "demoAccountName",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.DemoAccountName },
		func(a *appStoreReviewDetailAttributes) string { return a.DemoAccountName }},
	{"demo_account_password", "demoAccountPassword",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.DemoAccountPassword },
		func(a *appStoreReviewDetailAttributes) string { return a.DemoAccountPassword }},
	{"notes", "notes",
		func(m *appStoreReviewDetailResourceModel) *types.String { return &m.Notes },
		func(a *appStoreReviewDetailAttributes) string { return a.Notes }},
}

func (r *appStoreReviewDetailResourceImpl) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_store_review_detail"
}

func (r *appStoreReviewDetailResourceImpl) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	text := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			Optional:            true,
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			MarkdownDescription: description + " Not managed when left out of the configuration.",
		}
	}
	password := text("The password of the demo account App Review signs in with.")
	password.Sensitive = true
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages the App Review information of an App Store version: who App Review contacts, the demo account it signs in with, and the notes for the reviewer. For TestFlight's Beta App Review, use ` + "`appstoreconnect_beta_app_review_detail`" + `.

A version has at most one such detail. Creating the resource adopts the one the version already has and updates the configured attributes on it, and creates it otherwise. App Store Connect has no operation to delete it, so destroying the resource only removes it from the Terraform state. Changing ` + "`app_store_version_id`" + ` leaves the detail of the old version as it is and configures the new version's.

Each attribute is managed only when it is set in the configuration. One left out keeps whatever App Store Connect has and is never sent; its value in the state is the one App Store Connect reports, the contact details included. An empty string clears a text.

` + "`demo_account_password`" + ` is sensitive and is stored in the Terraform state. When App Store Connect does not return a password, the provider keeps the value already in the state and cannot detect a change made elsewhere.`,
		Attributes: map[string]schema.Attribute{
			"id": rsId(),
			"app_store_version_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "The App Store Connect ID of the App Store version.",
			},
			"contact_first_name":    text("The first name of the person App Review contacts."),
			"contact_last_name":     text("The last name of the person App Review contacts."),
			"contact_phone":         text("The phone number of the person App Review contacts."),
			"contact_email":         text("The email address of the person App Review contacts."),
			"demo_account_name":     text("The user name of the demo account App Review signs in with."),
			"demo_account_password": password,
			"demo_account_required": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "Whether App Review needs the demo account to sign in. Not managed when left out of the configuration.",
			},
			"notes": text("Notes for App Review: what the app does, how to try it, what changed since a rejection."),
		},
	}
}

func (r *appStoreReviewDetailResourceImpl) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// reviewDetailChanges keeps the configured attributes that differ from have.
func reviewDetailChanges(config, have appStoreReviewDetailResourceModel) appStoreReviewDetailChanges {
	changes := appStoreReviewDetailChanges{}
	for _, text := range appStoreReviewDetailTexts {
		want := *text.model(&config)
		if want.IsNull() || want.IsUnknown() || want.ValueString() == text.model(&have).ValueString() {
			continue
		}
		changes[text.api] = nil
		if s := want.ValueString(); s != "" {
			changes[text.api] = s
		}
	}
	if want := config.DemoAccountRequired; !want.IsNull() && !want.IsUnknown() && want.ValueBool() != have.DemoAccountRequired.ValueBool() {
		changes["demoAccountRequired"] = want.ValueBool()
	}
	return changes
}

func (r *appStoreReviewDetailResourceImpl) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config appStoreReviewDetailResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	versionID := plan.AppStoreVersionId.ValueString()
	find := func() (*appStoreReviewDetailResource, error) {
		return r.client.findAppStoreReviewDetail(ctx, versionID)
	}
	existing, err := find()
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_store_version_id"), "App Store Version Not Found", fmt.Sprintf("App Store Connect has no App Store version %q: %s", versionID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the review detail of App Store version %s: %s", versionID, err))
		return
	}

	detail := existing
	if existing == nil {
		attributes := reviewDetailChanges(config, appStoreReviewDetailResourceModel{})
		detail, err = createWithRetry(ctx,
			func() (*appStoreReviewDetailResource, error) {
				return r.client.createAppStoreReviewDetail(ctx, versionID, attributes)
			},
			func() (*appStoreReviewDetailResource, error) {
				found, err := find()
				existing = found
				return found, err
			})
		if err != nil {
			appendAppStoreReviewDetailError(&resp.Diagnostics, "Unable to create App Store review detail", err)
			return
		}
	}
	if existing != nil {
		var have appStoreReviewDetailResourceModel
		applyAppStoreReviewDetail(&have, existing)
		if changes := reviewDetailChanges(config, have); len(changes) > 0 {
			detail, err = r.client.updateAppStoreReviewDetail(ctx, existing.ID, changes)
			if err != nil {
				appendAppStoreReviewDetailError(&resp.Diagnostics, "Unable to update the existing App Store review detail", err)
				return
			}
		}
	}

	plan.Id = types.StringValue(detail.ID)
	fillAppStoreReviewDetail(&plan, detail)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *appStoreReviewDetailResourceImpl) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appStoreReviewDetailResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	detail, err := r.client.getAppStoreReviewDetail(ctx, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store review detail: %s", err))
		return
	}
	applyAppStoreReviewDetail(&state, detail)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appStoreReviewDetailResourceImpl) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config appStoreReviewDetailResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if changes := reviewDetailChanges(config, state); len(changes) > 0 {
		detail, err := r.client.updateAppStoreReviewDetail(ctx, state.Id.ValueString(), changes)
		if err != nil {
			appendAppStoreReviewDetailError(&resp.Diagnostics, "Unable to update App Store review detail", err)
			return
		}
		fillAppStoreReviewDetail(&plan, detail)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete only forgets the detail: App Store Connect has no delete operation.
func (r *appStoreReviewDetailResourceImpl) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// ImportState takes the ID of the App Store version, which has at most one
// review detail.
func (r *appStoreReviewDetailResourceImpl) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Invalid Import ID", "expected the ID of the App Store version")
		return
	}
	detail, err := r.client.findAppStoreReviewDetail(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the review detail of App Store version %s: %s", req.ID, err))
		return
	}
	if detail == nil {
		resp.Diagnostics.AddError("App Store Review Detail Not Found", fmt.Sprintf("App Store version %s has no review detail yet.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), detail.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("app_store_version_id"), req.ID)...)
}

// applyAppStoreReviewDetail copies a response into the model. The password is
// only taken when the API returns one, otherwise the model keeps its value.
func applyAppStoreReviewDetail(model *appStoreReviewDetailResourceModel, detail *appStoreReviewDetailResource) {
	password := model.DemoAccountPassword
	model.Id = types.StringValue(detail.ID)
	if version := detail.Relationships.AppStoreVersion.Data; version != nil {
		model.AppStoreVersionId = types.StringValue(version.ID)
	}
	for _, text := range appStoreReviewDetailTexts {
		*text.model(model) = types.StringValue(text.value(&detail.Attributes))
	}
	if detail.Attributes.DemoAccountPassword == "" && password.ValueString() != "" {
		model.DemoAccountPassword = password
	}
	model.DemoAccountRequired = types.BoolValue(detail.Attributes.DemoAccountRequired)
}

// fillAppStoreReviewDetail sets what the plan leaves unknown from a response.
// Known planned values are kept, since Terraform requires the result to match.
func fillAppStoreReviewDetail(plan *appStoreReviewDetailResourceModel, detail *appStoreReviewDetailResource) {
	for _, text := range appStoreReviewDetailTexts {
		if v := text.model(plan); v.IsUnknown() {
			*v = types.StringValue(text.value(&detail.Attributes))
		}
	}
	if plan.DemoAccountRequired.IsUnknown() {
		plan.DemoAccountRequired = types.BoolValue(detail.Attributes.DemoAccountRequired)
	}
}

var appStoreReviewDetailAttributePointers = func() map[string]string {
	pointers := map[string]string{
		"/data/attributes/demoAccountRequired": "demo_account_required",
		"/data/relationships/appStoreVersion":  "app_store_version_id",
	}
	for _, text := range appStoreReviewDetailTexts {
		pointers["/data/attributes/"+text.api] = text.attribute
	}
	return pointers
}()

func appendAppStoreReviewDetailError(diags *diag.Diagnostics, summary string, err error) {
	rejected := entityErrors(err)
	if len(rejected) == 0 {
		diags.AddError("API Error", fmt.Sprintf("%s: %s", summary, err))
		return
	}
	for _, d := range rejected {
		detail := fmt.Sprintf("%s: App Store Connect rejected the value (%s): %s", summary, d.Code, d.Detail)
		if d.Source != nil {
			if attribute, ok := appStoreReviewDetailAttributePointers[d.Source.Pointer]; ok {
				diags.AddAttributeError(path.Root(attribute), "App Store Review Detail Rejected", detail)
				continue
			}
		}
		diags.AddError("App Store Review Detail Rejected", detail)
	}
}
