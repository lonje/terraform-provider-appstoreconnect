package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &appStoreVersionDataSource{}

func newAppStoreVersionDataSource() datasource.DataSource { return &appStoreVersionDataSource{} }

type appStoreVersionDataSource struct {
	client *apiClient
}

type appStoreVersionDataSourceModel struct {
	Id            types.String `tfsdk:"id"`
	AppId         types.String `tfsdk:"app_id"`
	Platform      types.String `tfsdk:"platform"`
	EditableOnly  types.Bool   `tfsdk:"editable_only"`
	VersionString types.String `tfsdk:"version_string"`
	State         types.String `tfsdk:"state"`
	Editable      types.Bool   `tfsdk:"editable"`
}

// editableAppStoreVersionRule describes, for the documentation, how the
// provider tells whether a version can be edited.
var editableAppStoreVersionRule = "App Store Connect has no field that marks a version as editable; the provider judges by its state and treats a version whose state is `" +
	strings.Join(editableAppStoreVersionStates, "`, `") +
	"` as editable: in these states App Store Connect accepts changes to every text of the version, description and keywords included."

func (d *appStoreVersionDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_store_version"
}

func (d *appStoreVersionDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `Looks up the App Store version of an app on one platform whose texts can be edited, such as the version being prepared for the next release.

` + editableAppStoreVersionRule + `

When the app has an editable version on the platform, the newest of them by creation date is returned. Otherwise the newest version is returned, usually the live one, whose ` + "`editable`" + ` is false; set ` + "`editable_only`" + ` to fail instead. The lookup fails when the app has no version on the platform.

A new version gets a new ID, so a resource that depends on ` + "`id`" + `, such as ` + "`appstoreconnect_app_store_version_localization`" + `, is replaced when a new version is created in App Store Connect.`,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The App Store Connect ID of the version.",
			},
			"app_id": schema.StringAttribute{
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "The App Store Connect ID of the app.",
			},
			"platform": schema.StringAttribute{
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(appStoreVersionPlatforms...)},
				MarkdownDescription: "The platform of the version: `" + strings.Join(appStoreVersionPlatforms, "`, `") + "`.",
			},
			"editable_only": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Fail when the app has no editable version on the platform, instead of returning the newest one. Defaults to `false`.",
			},
			"version_string": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The version number, such as `1.2.0`.",
			},
			"state": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The state of the version: its `appVersionState`, or its deprecated `appStoreState` when App Store Connect does not report the former.",
			},
			"editable": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the version is in a state in which its description and keywords can be changed.",
			},
		},
	}
}

func (d *appStoreVersionDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*apiClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *apiClient, got: %T", req.ProviderData))
		return
	}
	d.client = client
}

func (d *appStoreVersionDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config appStoreVersionDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	appID, platform := config.AppId.ValueString(), config.Platform.ValueString()
	versions, err := d.client.listAppStoreVersions(ctx, appID, platform)
	if err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_id"), "App Not Found", fmt.Sprintf("App Store Connect has no app %q: %s", appID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to list the App Store versions of app %s: %s", appID, err))
		return
	}

	version, err := selectAppStoreVersion(versions, config.EditableOnly.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("App Store Version Not Found", fmt.Sprintf("App %s on %s: %s", appID, platform, err))
		return
	}

	config.Id = types.StringValue(version.ID)
	config.VersionString = types.StringValue(version.Attributes.VersionString)
	config.State = stringOrNull(version.Attributes.state())
	config.Editable = types.BoolValue(version.Attributes.editable())
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

// selectAppStoreVersion picks from versions sorted newest first: the newest
// editable one, else (unless editableOnly) the newest one.
func selectAppStoreVersion(versions []appStoreVersionResource, editableOnly bool) (*appStoreVersionResource, error) {
	if len(versions) == 0 {
		return nil, fmt.Errorf("the app has no App Store version on this platform")
	}
	for i := range versions {
		if versions[i].Attributes.editable() {
			return &versions[i], nil
		}
	}
	if editableOnly {
		states := make([]string, 0, len(versions))
		for _, v := range versions {
			states = append(states, fmt.Sprintf("%s %s", v.Attributes.VersionString, v.Attributes.state()))
		}
		return nil, fmt.Errorf("no version is in an editable state (%s); the versions are [%s]. Create a new version in App Store Connect to get an editable one",
			strings.Join(editableAppStoreVersionStates, ", "), strings.Join(states, ", "))
	}
	return &versions[0], nil
}
