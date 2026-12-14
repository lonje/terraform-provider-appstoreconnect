package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &appContentRightsDeclarationResourceImpl{}
	_ resource.ResourceWithImportState = &appContentRightsDeclarationResourceImpl{}
)

func newAppContentRightsDeclaration() resource.Resource {
	return &appContentRightsDeclarationResourceImpl{}
}

type appContentRightsDeclarationResourceImpl struct {
	client *apiClient
}

type appContentRightsDeclarationResourceModel struct {
	Id                       types.String `tfsdk:"id"`
	AppId                    types.String `tfsdk:"app_id"`
	ContentRightsDeclaration types.String `tfsdk:"content_rights_declaration"`
}

func (r *appContentRightsDeclarationResourceImpl) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_content_rights_declaration"
}

func (r *appContentRightsDeclarationResourceImpl) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages an app's content rights declaration: whether the app contains, shows or accesses third-party content, the answer App Store Connect asks for before an app can be submitted for review. It is the ` + "`contentRightsDeclaration`" + ` attribute of the app, updated with the apps API.

The app itself is not managed: App Store Connect creates apps only in its web interface. Creating the resource sets the declaration of an existing app, whatever it was; a declaration changed outside Terraform shows up as a diff.

Destroying the resource only removes it from Terraform state: the app keeps its declaration, which App Review needs.`,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "The ID of the app, the same as `app_id`.",
			},
			"app_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "The App Store Connect ID of the app. Changing it replaces the resource, which leaves the old app's declaration untouched.",
			},
			"content_rights_declaration": schema.StringAttribute{
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(contentRightsDeclarations...)},
				MarkdownDescription: "`USES_THIRD_PARTY_CONTENT` when the app contains, shows or accesses third-party content (and has the rights to it), otherwise `DOES_NOT_USE_THIRD_PARTY_CONTENT`.",
			},
		},
	}
}

func (r *appContentRightsDeclarationResourceImpl) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// applyAppContentRights copies what App Store Connect returned into the model.
// An app that has never been given a declaration reads as null.
func applyAppContentRights(model *appContentRightsDeclarationResourceModel, app *appContentRightsResource) {
	model.Id = types.StringValue(app.ID)
	model.AppId = types.StringValue(app.ID)
	model.ContentRightsDeclaration = types.StringPointerValue(app.Attributes.ContentRightsDeclaration)
}

// set sends the planned declaration and reads back what App Store Connect
// stored. A PATCH that sets an attribute to the value it has is harmless, so
// nothing is read first.
func (r *appContentRightsDeclarationResourceImpl) set(ctx context.Context, plan *appContentRightsDeclarationResourceModel) error {
	want := plan.ContentRightsDeclaration.ValueString()
	app, err := r.client.updateAppContentRights(ctx, plan.AppId.ValueString(), want)
	if err != nil {
		return err
	}
	applyAppContentRights(plan, app)
	if plan.ContentRightsDeclaration.ValueString() != want {
		return fmt.Errorf("the declaration was not stored as sent: App Store Connect returned %s instead of %s", plan.ContentRightsDeclaration.ValueString(), want)
	}
	return nil
}

func (r *appContentRightsDeclarationResourceImpl) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan appContentRightsDeclarationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.set(ctx, &plan); err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_id"), "App Not Found",
				fmt.Sprintf("App Store Connect has no app with the ID %q: %s", plan.AppId.ValueString(), err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to set the content rights declaration of app %s: %s", plan.AppId.ValueString(), err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *appContentRightsDeclarationResourceImpl) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appContentRightsDeclarationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	app, err := r.client.getAppContentRights(ctx, state.AppId.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the content rights declaration of app %s: %s", state.AppId.ValueString(), err))
		return
	}
	applyAppContentRights(&state, app)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appContentRightsDeclarationResourceImpl) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan appContentRightsDeclarationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.set(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to set the content rights declaration of app %s: %s", plan.AppId.ValueString(), err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete only forgets the declaration, which App Review needs: the app keeps
// it.
func (r *appContentRightsDeclarationResourceImpl) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// ImportState takes the ID of the app.
func (r *appContentRightsDeclarationResourceImpl) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Invalid Import ID", "expected the ID of the app")
		return
	}
	app, err := r.client.getAppContentRights(ctx, req.ID)
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddError("App Not Found", fmt.Sprintf("App Store Connect has no app with the ID %q: %s", req.ID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read app %s: %s", req.ID, err))
		return
	}
	var state appContentRightsDeclarationResourceModel
	applyAppContentRights(&state, app)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
