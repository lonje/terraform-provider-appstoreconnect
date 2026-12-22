package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &buildDataSource{}

func newBuildDataSource() datasource.DataSource { return &buildDataSource{} }

type buildDataSource struct {
	client *apiClient
}

type buildDataSourceModel struct {
	Id              types.String `tfsdk:"id"`
	AppId           types.String `tfsdk:"app_id"`
	Platform        types.String `tfsdk:"platform"`
	VersionString   types.String `tfsdk:"version_string"`
	BuildNumber     types.String `tfsdk:"build_number"`
	ProcessingState types.String `tfsdk:"processing_state"`
	Expired         types.Bool   `tfsdk:"expired"`
}

func (d *buildDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_build"
}

func (d *buildDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	resp.Schema = schema.Schema{
		MarkdownDescription: `Looks up an uploaded build of an app by its platform, version and build number, for example to attach it to an ` + "`appstoreconnect_app_store_version`" + `.

The lookup fails when App Store Connect has no such build. A build appears a while after its upload, and can only be attached once its ` + "`processing_state`" + ` is ` + "`VALID`" + `.`,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The App Store Connect ID of the build.",
			},
			"app_id": schema.StringAttribute{
				Required:            true,
				Validators:          nonEmpty,
				MarkdownDescription: "The App Store Connect ID of the app.",
			},
			"platform": schema.StringAttribute{
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(appStoreVersionPlatforms...)},
				MarkdownDescription: "The platform of the build: `" + strings.Join(appStoreVersionPlatforms, "`, `") + "`. The same build number can exist once per platform.",
			},
			"version_string": schema.StringAttribute{
				Required:            true,
				Validators:          nonEmpty,
				MarkdownDescription: "The version the build was made for, its `CFBundleShortVersionString`, such as `1.2.0`.",
			},
			"build_number": schema.StringAttribute{
				Required:            true,
				Validators:          nonEmpty,
				MarkdownDescription: "The build number, its `CFBundleVersion`. The API calls it the build's `version`.",
			},
			"processing_state": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The processing state of the build: `PROCESSING`, `FAILED`, `INVALID` or `VALID`.",
			},
			"expired": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the build has expired.",
			},
		},
	}
}

func (d *buildDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *buildDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config buildDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	appID, platform := config.AppId.ValueString(), config.Platform.ValueString()
	version, number := config.VersionString.ValueString(), config.BuildNumber.ValueString()
	builds, err := d.client.listBuilds(ctx, appID, platform, version, number)
	if err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to list the builds of app %s: %s", appID, err))
		return
	}
	if len(builds) != 1 {
		resp.Diagnostics.AddError("Build Not Found", fmt.Sprintf("Expected one build %s (%s) of app %s on %s, App Store Connect has %d. A new upload takes a while to appear.", version, number, appID, platform, len(builds)))
		return
	}

	config.Id = types.StringValue(builds[0].ID)
	config.ProcessingState = stringOrNull(builds[0].Attributes.ProcessingState)
	config.Expired = types.BoolValue(builds[0].Attributes.Expired)
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
