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
	"sync"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &appScreenshotPlacementsResource{}
	_ resource.ResourceWithImportState = &appScreenshotPlacementsResource{}
	_ resource.ResourceWithModifyPlan  = &appScreenshotPlacementsResource{}
)

func newAppScreenshotPlacements() resource.Resource {
	return &appScreenshotPlacementsResource{}
}

type appScreenshotPlacementsResource struct {
	client *apiClient
}

type appScreenshotPlacementsModel struct {
	Id                            types.String `tfsdk:"id"`
	AppStoreVersionLocalizationId types.String `tfsdk:"app_store_version_localization_id"`
	PlacementType                 types.String `tfsdk:"placement_type"`
	PlacementGroup                types.String `tfsdk:"placement_group"`
	Images                        types.List   `tfsdk:"images"`
}

type screenshotImageModel struct {
	File     types.String `tfsdk:"file"`
	Checksum types.String `tfsdk:"checksum"`
	ImageId  types.String `tfsdk:"image_id"`
}

var screenshotImageObjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"file":     types.StringType,
	"checksum": types.StringType,
	"image_id": types.StringType,
}}

var (
	md5Checksum           = regexp.MustCompile(`^[0-9a-f]{32}$`)
	placementGroupPattern = regexp.MustCompile(`^[A-Z0-9_]+$`)
	localizationIDPattern = regexp.MustCompile(`^[^/]+$`)
)

func (r *appScreenshotPlacementsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_screenshot_placements"
}

func (r *appScreenshotPlacementsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manages the screenshots of one App Store version localization for one device: the app asset library placements of one placement type and placement group, which images they show, and in which order.

App Store Connect keeps an app's images once, in the app's asset library, and shows them on an App Store version localization through placements; a placement group holds the screenshots of one device, such as ` + "`IPHONE_DYNAMIC_ISLAND_MEDIUM_PROFILE`" + ` or ` + "`IPAD_13_PROFILE`" + `. This replaces the deprecated screenshot sets: App Store Connect lists the screenshots uploaded through screenshot sets as library images and placements too. One image can be placed on any number of versions and localizations of the app.

Changing ` + "`app_store_version_localization_id`" + `, ` + "`placement_type`" + ` or ` + "`placement_group`" + ` replaces the resource. The images are changed in place. App Store Connect only accepts placement changes on an editable version. ` + editableAppStoreVersionRule + `

Each image is a local ` + "`file`" + ` with its MD5 ` + "`checksum`" + `, which the configuration passes as ` + "`filemd5(file)`" + `. App Store Connect keeps no checksum of a library image, so the provider names each image it uploads ` + "`md5:<checksum>`" + ` (the image's ` + "`referenceName`" + `), and reads the checksum of a placed image from that name; App Store Connect adds ` + "` (n)`" + ` to a name that is taken, which the provider reads as the same checksum. An image whose name carries no checksum, such as one uploaded through screenshot sets or in App Store Connect (its name is then its file name), an image that failed processing and a failed placement are read with an empty checksum, so the next apply places the configured image instead. ` + "`file`" + ` is read only when its image has to be uploaded, and the upload fails when the file's checksum no longer matches the configured one.

Applying changes only what differs. The provider keeps every placement whose image has a configured checksum, in the configured order. For each missing image it looks for an image named with its checksum in the app's asset library and places that one, so an image is uploaded once and shared by every version and localization that shows it. Otherwise it reserves the image in the library with its file name, size and name, sends the file's parts to the upload URLs App Store Connect gives (without the API's token; each part is retried on server and network errors), commits it, and waits up to 10 minutes until App Store Connect has processed it (its state is past ` + "`UPLOAD_COMPLETE`" + `; the specification does not describe the states, and the image's review follows the version's). An image that fails processing fails the apply and is deleted from the library. The provider then deletes the placements that are not configured, places the missing images, and, when the placements are not in the configured order, sends one placement ordering request. Reordering alone sends nothing but that request. Creates that fail with a server or network error, a rate limit or a passing 401 are retried like other creates, after looking for what the failed request may have stored.

App Store Connect copies the placements of the previous version into a new version, so a placement group usually has placements before Terraform creates the resource. Creating the resource brings them in line with the configuration.

Destroying the resource deletes its placements; the library images stay, since other placements may show them, and App Store Connect has no way to tell which images no placement uses any more. When App Store Connect refuses because the version is no longer editable (for example it was released), the placements stay in App Store Connect, the resource is only removed from the state and a warning is shown.`,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "`<app_store_version_localization_id>/<placement_type>/<placement_group>`.",
			},
			"app_store_version_localization_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.RegexMatches(localizationIDPattern, "must be an App Store version localization ID, without a slash")},
				MarkdownDescription: "The App Store Connect ID of the App Store version localization (`appstoreconnect_app_store_version_localization.id`).",
			},
			"placement_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(screenshotPlacementTypes[0]),
				PlanModifiers:       replace,
				Validators:          []validator.String{stringvalidator.OneOf(screenshotPlacementTypes...)},
				MarkdownDescription: "The placement type, `APP_SCREENSHOT` (the default) or `IMESSAGE_APP_SCREENSHOT`.",
			},
			"placement_group": schema.StringAttribute{
				Required:      true,
				PlanModifiers: replace,
				Validators: []validator.String{stringvalidator.RegexMatches(placementGroupPattern,
					"must be a placement group ID of capital letters, digits and underscores")},
				MarkdownDescription: "The placement group, which names the device the screenshots are for. The asset library's reference data (`GET /v1/appAssetLibraryRefData`) lists the groups; for `APP_SCREENSHOT` they include `IPHONE_DYNAMIC_ISLAND_LARGE_PROFILE` and `IPHONE_DYNAMIC_ISLAND_MEDIUM_PROFILE` (iPhones with the Dynamic Island, large and medium displays), `IPAD_13_PROFILE`, `MAC_PROFILE`, `TV_PROFILE`, `VISION_PRO_PROFILE` and `WATCH_SERIES_10_PROFILE`; the `IMESSAGE_APP_SCREENSHOT` groups start with `IMESSAGE_`.",
			},
			"images": schema.ListNestedAttribute{
				Required:            true,
				Validators:          []validator.List{listvalidator.SizeAtMost(maxScreenshotPlacements)},
				MarkdownDescription: fmt.Sprintf("The images in the order App Store Connect shows them, at most %d. An empty list removes every placement of the group.", maxScreenshotPlacements),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"file": schema.StringAttribute{
							Required:            true,
							Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
							MarkdownDescription: "The path of the image file. Its base name is the image's file name in App Store Connect. Read only when the image is uploaded; after an import it is empty until the next apply.",
						},
						"checksum": schema.StringAttribute{
							Required: true,
							Validators: []validator.String{stringvalidator.RegexMatches(md5Checksum,
								"must be the lowercase hexadecimal MD5 checksum of the file, as filemd5() returns it")},
							MarkdownDescription: "The MD5 checksum of the file as lowercase hexadecimal, `filemd5(file)`. Images are matched to App Store Connect's by it.",
						},
						"image_id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The App Store Connect ID of the app asset library image the placement shows.",
						},
					},
				},
			},
		},
	}
}

func (r *appScreenshotPlacementsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func screenshotPlacementsID(localizationID, placementType, placementGroup string) string {
	return localizationID + "/" + placementType + "/" + placementGroup
}

// ModifyPlan keeps the image ID of each planned image whose checksum the state
// already has, so that only the images to place show unknown IDs.
func (r *appScreenshotPlacementsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}
	var planned, prior types.List
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("images"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("images"), &prior)...)
	if resp.Diagnostics.HasError() || planned.IsNull() || planned.IsUnknown() || prior.IsNull() || prior.IsUnknown() {
		return
	}
	var plannedItems, priorItems []screenshotImageModel
	resp.Diagnostics.Append(planned.ElementsAs(ctx, &plannedItems, false)...)
	resp.Diagnostics.Append(prior.ElementsAs(ctx, &priorItems, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	used := make([]bool, len(priorItems))
	for i := range plannedItems {
		plannedItems[i].ImageId = types.StringUnknown()
		checksum := plannedItems[i].Checksum
		if checksum.IsUnknown() || checksum.IsNull() {
			continue
		}
		for j, have := range priorItems {
			if !used[j] && have.Checksum.Equal(checksum) && !have.ImageId.IsNull() && !have.ImageId.IsUnknown() {
				used[j] = true
				plannedItems[i].ImageId = have.ImageId
				break
			}
		}
	}
	list, diags := types.ListValueFrom(ctx, screenshotImageObjectType, plannedItems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("images"), list)...)
}

func (r *appScreenshotPlacementsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan appScreenshotPlacementsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wanted := screenshotImageItems(ctx, plan.Images, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	localizationID := plan.AppStoreVersionLocalizationId.ValueString()
	if _, err := r.client.getAppStoreVersionLocalization(ctx, localizationID); err != nil {
		if isNotFound(err) {
			resp.Diagnostics.AddAttributeError(path.Root("app_store_version_localization_id"), "App Store Version Localization Not Found",
				fmt.Sprintf("App Store Connect has no App Store version localization %q: %s", localizationID, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version localization %s: %s", localizationID, err))
		return
	}
	plan.Id = types.StringValue(screenshotPlacementsID(localizationID, plan.PlacementType.ValueString(), plan.PlacementGroup.ValueString()))
	r.apply(ctx, &plan, wanted, &resp.State, &resp.Diagnostics)
}

func (r *appScreenshotPlacementsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan appScreenshotPlacementsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wanted := screenshotImageItems(ctx, plan.Images, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, &plan, wanted, &resp.State, &resp.Diagnostics)
}

// stateSetter is the part of a response's state that apply writes.
type stateSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}

// apply brings the placements in line with the plan and records the result.
// When that fails, it records what App Store Connect has instead, so that the
// next plan shows what is left to do.
func (r *appScreenshotPlacementsResource) apply(ctx context.Context, plan *appScreenshotPlacementsModel, wanted []screenshotImageModel, state stateSetter, diags *diag.Diagnostics) {
	imageIDs, err := r.reconcile(ctx, plan, wanted)
	if err != nil {
		diags.AddError("Unable to update the screenshots", fmt.Sprintf("Placement group %s of App Store version localization %s: %s",
			plan.PlacementGroup.ValueString(), plan.AppStoreVersionLocalizationId.ValueString(), err))
		if placements, listErr := r.list(ctx, plan); listErr == nil {
			plan.Images = imagesFromPlacements(ctx, placements, wanted, diags)
			diags.Append(state.Set(ctx, plan)...)
		}
		return
	}
	for i := range wanted {
		wanted[i].ImageId = types.StringValue(imageIDs[i])
	}
	list, d := types.ListValueFrom(ctx, screenshotImageObjectType, wanted)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	plan.Images = list
	diags.Append(state.Set(ctx, plan)...)
}

func (r *appScreenshotPlacementsResource) list(ctx context.Context, m *appScreenshotPlacementsModel) ([]screenshotPlacement, error) {
	return r.client.listScreenshotPlacements(ctx, m.AppStoreVersionLocalizationId.ValueString(), m.PlacementType.ValueString(), m.PlacementGroup.ValueString())
}

func screenshotImageItems(ctx context.Context, list types.List, diags *diag.Diagnostics) []screenshotImageModel {
	items := []screenshotImageModel{}
	if list.IsNull() || list.IsUnknown() {
		return items
	}
	diags.Append(list.ElementsAs(ctx, &items, false)...)
	return items
}

// imagesFromPlacements lists the placed images for the state, in the
// placements' order, with the file of the known image that has the same
// checksum.
func imagesFromPlacements(ctx context.Context, placements []screenshotPlacement, known []screenshotImageModel, diags *diag.Diagnostics) types.List {
	used := make([]bool, len(known))
	items := make([]screenshotImageModel, 0, len(placements))
	for _, placement := range placements {
		checksum := placement.checksum()
		item := screenshotImageModel{File: types.StringNull(), Checksum: types.StringValue(checksum), ImageId: types.StringValue(placement.Image.ID)}
		for j, have := range known {
			if checksum != "" && !used[j] && have.Checksum.ValueString() == checksum {
				used[j] = true
				item.File = have.File
				break
			}
		}
		items = append(items, item)
	}
	list, d := types.ListValueFrom(ctx, screenshotImageObjectType, items)
	diags.Append(d...)
	return list
}

// reconcile changes the placements to the wanted images, in order, and returns
// the IDs of the images. It keeps every placement whose image has a wanted
// checksum, finds or uploads the missing images, deletes the other
// placements, places the missing images and then orders the placements when
// needed.
func (r *appScreenshotPlacementsResource) reconcile(ctx context.Context, m *appScreenshotPlacementsModel, wanted []screenshotImageModel) ([]string, error) {
	localizationID, placementType, placementGroup := m.AppStoreVersionLocalizationId.ValueString(), m.PlacementType.ValueString(), m.PlacementGroup.ValueString()
	current, err := r.list(ctx, m)
	if err != nil {
		return nil, fmt.Errorf("reading the placements: %w", err)
	}

	placementIDs := make([]string, len(wanted))
	imageIDs := make([]string, len(wanted))
	kept := map[string]bool{}
	for i, w := range wanted {
		for _, have := range current {
			if kept[have.ID] || have.checksum() == "" || have.checksum() != w.Checksum.ValueString() {
				continue
			}
			kept[have.ID] = true
			placementIDs[i], imageIDs[i] = have.ID, have.Image.ID
			break
		}
	}

	// Every file to upload is read and checked, and every missing image is
	// in the library, before any placement changes.
	files := make([][]byte, len(wanted))
	missing := false
	for i, w := range wanted {
		if placementIDs[i] != "" {
			continue
		}
		missing = true
		data, err := os.ReadFile(w.File.ValueString())
		if err != nil {
			return nil, fmt.Errorf("reading image %d: %w", i+1, err)
		}
		sum := md5.Sum(data)
		if got := hex.EncodeToString(sum[:]); got != w.Checksum.ValueString() {
			return nil, fmt.Errorf("the file of image %d, %s, has the MD5 checksum %s, not the configured %s; it changed after the plan, so plan again", i+1, w.File.ValueString(), got, w.Checksum.ValueString())
		}
		files[i] = data
	}
	if missing {
		libraryID, err := r.libraryOf(ctx, localizationID)
		if err != nil {
			return nil, fmt.Errorf("finding the app's asset library: %w", err)
		}
		for i, w := range wanted {
			if placementIDs[i] != "" {
				continue
			}
			if imageIDs[i], err = r.libraryImage(ctx, libraryID, w, files[i]); err != nil {
				return nil, fmt.Errorf("image %d, %s: %w", i+1, w.File.ValueString(), err)
			}
		}
	}

	var order []string
	for _, have := range current {
		if kept[have.ID] {
			order = append(order, have.ID)
			continue
		}
		if err := r.client.deleteAppAssetLibraryPlacement(ctx, have.ID); err != nil && !isNotFound(err) {
			return nil, fmt.Errorf("deleting placement %s (%s): %w", have.ID, have.Image.Attributes.FileName, err)
		}
	}

	for i := range wanted {
		if placementIDs[i] != "" {
			continue
		}
		known := append(slices.Clone(order), placementIDs...)
		placement, err := createWithRetry(ctx,
			func() (*appAssetLibraryPlacementResource, error) {
				return r.client.createScreenshotPlacement(ctx, localizationID, placementType, placementGroup, imageIDs[i])
			},
			func() (*appAssetLibraryPlacementResource, error) {
				placements, err := r.list(ctx, m)
				if err != nil {
					return nil, err
				}
				for _, have := range placements {
					if have.Image.ID == imageIDs[i] && !slices.Contains(known, have.ID) {
						return &appAssetLibraryPlacementResource{Type: resourceTypeAppAssetLibraryPlacements, ID: have.ID}, nil
					}
				}
				return nil, nil
			})
		if err != nil {
			return nil, fmt.Errorf("placing image %d, %s: %w", i+1, wanted[i].File.ValueString(), err)
		}
		placementIDs[i] = placement.ID
		order = append(order, placement.ID)
	}

	if !slices.Equal(order, placementIDs) {
		_, err := createWithRetry(ctx,
			func() (*struct{}, error) {
				return &struct{}{}, r.client.orderScreenshotPlacements(ctx, localizationID, placementGroup, placementIDs)
			},
			func() (*struct{}, error) {
				placements, err := r.list(ctx, m)
				if err != nil {
					return nil, err
				}
				got := make([]string, 0, len(placements))
				for _, have := range placements {
					got = append(got, have.ID)
				}
				if slices.Equal(got, placementIDs) {
					return &struct{}{}, nil
				}
				return nil, nil
			})
		if err != nil {
			return nil, fmt.Errorf("ordering the placements: %w", err)
		}
	}
	return imageIDs, nil
}

// libraryOf finds the asset library of the app a localization belongs to.
func (r *appScreenshotPlacementsResource) libraryOf(ctx context.Context, localizationID string) (string, error) {
	localization, err := r.client.getAppStoreVersionLocalization(ctx, localizationID)
	if err != nil {
		return "", err
	}
	if localization.Relationships.AppStoreVersion.Data == nil {
		return "", fmt.Errorf("the response did not name the version of localization %s", localizationID)
	}
	appID, err := r.client.getAppStoreVersionAppID(ctx, localization.Relationships.AppStoreVersion.Data.ID)
	if err != nil {
		return "", err
	}
	return r.client.getAppAssetLibraryID(ctx, appID)
}

// libraryImageLocks serializes, within one provider process, the lookup and
// upload of the image of one checksum in one library, so that resources that
// apply in parallel and show the same file (the same screenshot in many
// localizations) upload it once and then share it.
var libraryImageLocks sync.Map

func lockLibraryImage(key string) func() {
	v, _ := libraryImageLocks.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// libraryImage returns the ID of the library's image of the file: an image
// named with its checksum that App Store Connect can show, or else the file
// uploaded as a new image.
func (r *appScreenshotPlacementsResource) libraryImage(ctx context.Context, libraryID string, w screenshotImageModel, data []byte) (string, error) {
	name := imageReferenceName(w.Checksum.ValueString())
	defer lockLibraryImage(libraryID + "/" + name)()

	found, err := r.client.findAppAssetLibraryImages(ctx, libraryID, name)
	if err != nil {
		return "", fmt.Errorf("looking for the image %s in the asset library: %w", name, err)
	}
	for i := range found {
		if found[i].Attributes.usable() {
			image, err := r.client.waitForImageProcessing(ctx, &found[i])
			if err != nil {
				return "", err
			}
			return image.ID, nil
		}
	}

	attributes := appAssetLibraryImageCreateAttributes{
		Category:      appAssetLibraryCategoryAppScreenshotsAndPreviews,
		FileName:      filepath.Base(w.File.ValueString()),
		FileSize:      int64(len(data)),
		ReferenceName: name,
	}
	image, err := createWithRetry(ctx,
		func() (*appAssetLibraryImageResource, error) {
			return r.client.createAppAssetLibraryImage(ctx, libraryID, attributes)
		},
		func() (*appAssetLibraryImageResource, error) {
			images, err := r.client.findAppAssetLibraryImages(ctx, libraryID, name)
			if err != nil {
				return nil, err
			}
			for _, have := range images {
				if have.Attributes.State == imageStateAwaitingUpload && !slices.ContainsFunc(found, func(f appAssetLibraryImageResource) bool { return f.ID == have.ID }) {
					return r.client.getAppAssetLibraryImage(ctx, have.ID)
				}
			}
			return nil, nil
		})
	if err != nil {
		return "", fmt.Errorf("reserving the image in the asset library: %w", err)
	}

	if err := uploadAsset(ctx, assetUploadClient, image.Attributes.UploadOperations, data); err != nil {
		r.discard(ctx, image.ID)
		return "", err
	}
	committed, err := r.client.commitAppAssetLibraryImage(ctx, image.ID)
	if err != nil {
		return "", fmt.Errorf("committing the image %s: %w", image.ID, err)
	}
	processed, err := r.client.waitForImageProcessing(ctx, committed)
	if err != nil {
		if processed.Attributes.State == imageStateFailed {
			r.discard(ctx, image.ID)
		}
		return "", err
	}
	return processed.ID, nil
}

// discard deletes an image whose upload failed, so that it does not stay in
// the library; no placement shows it yet.
func (r *appScreenshotPlacementsResource) discard(ctx context.Context, id string) {
	_ = r.client.deleteAppAssetLibraryImage(ctx, id)
}

func (r *appScreenshotPlacementsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appScreenshotPlacementsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	placements, err := r.list(ctx, &state)
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the placements of App Store version localization %s: %s", state.AppStoreVersionLocalizationId.ValueString(), err))
		return
	}
	known := screenshotImageItems(ctx, state.Images, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Id = types.StringValue(screenshotPlacementsID(state.AppStoreVersionLocalizationId.ValueString(), state.PlacementType.ValueString(), state.PlacementGroup.ValueString()))
	state.Images = imagesFromPlacements(ctx, placements, known, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *appScreenshotPlacementsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state appScreenshotPlacementsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	placements, err := r.list(ctx, &state)
	if isNotFound(err) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read the placements to delete: %s", err))
		return
	}
	for _, placement := range placements {
		err := r.client.deleteAppAssetLibraryPlacement(ctx, placement.ID)
		if err == nil || isNotFound(err) {
			continue
		}
		if reason := r.deleteRefusal(ctx, state, err); reason != "" {
			resp.Diagnostics.AddWarning("Screenshot Placements Not Deleted",
				fmt.Sprintf("App Store Connect refused to delete the %s placements of App Store version localization %s (%s), so they were only removed from the Terraform state and stay in App Store Connect: %s",
					state.PlacementGroup.ValueString(), state.AppStoreVersionLocalizationId.ValueString(), reason, err))
			return
		}
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to delete placement %s: %s", placement.ID, err))
		return
	}
}

// deleteRefusal tells whether a failed delete is App Store Connect refusing to
// delete a placement because its version is no longer editable, and says why;
// it returns "" for any other failure. The specification does not describe how
// a refusal is reported, so it is recognized by the version's state, or by a
// STATE_ERROR.
func (r *appScreenshotPlacementsResource) deleteRefusal(ctx context.Context, state appScreenshotPlacementsModel, err error) string {
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 ||
		apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusTooManyRequests {
		return ""
	}
	if localization, getErr := r.client.getAppStoreVersionLocalization(ctx, state.AppStoreVersionLocalizationId.ValueString()); getErr == nil && localization.Relationships.AppStoreVersion.Data != nil {
		if version, getErr := r.client.getAppStoreVersion(ctx, localization.Relationships.AppStoreVersion.Data.ID); getErr == nil && !version.Attributes.editable() {
			return fmt.Sprintf("the version %s is in the state %s, which is not editable", version.Attributes.VersionString, version.Attributes.state())
		}
	}
	for _, d := range apiErr.Errors {
		if d.hasCode("STATE_ERROR") {
			return "the placements cannot be deleted in the version's state"
		}
	}
	return ""
}

type screenshotPlacementsImportID struct {
	localizationID string
	placementType  string
	placementGroup string
}

// parseScreenshotPlacementsImportID takes
// <app_store_version_localization_id>/<placement_type>/<placement_group>, or
// <app_store_version_localization_id>/<placement_group> for APP_SCREENSHOT.
func parseScreenshotPlacementsImportID(raw string) (screenshotPlacementsImportID, error) {
	parts := strings.Split(raw, "/")
	var id screenshotPlacementsImportID
	switch len(parts) {
	case 2:
		id = screenshotPlacementsImportID{localizationID: parts[0], placementType: screenshotPlacementTypes[0], placementGroup: parts[1]}
	case 3:
		id = screenshotPlacementsImportID{localizationID: parts[0], placementType: parts[1], placementGroup: parts[2]}
	}
	if id.localizationID == "" || !slices.Contains(screenshotPlacementTypes, id.placementType) || !placementGroupPattern.MatchString(id.placementGroup) {
		return screenshotPlacementsImportID{}, fmt.Errorf("expected <app_store_version_localization_id>/<placement_group> or <app_store_version_localization_id>/<placement_type>/<placement_group> with a placement type of %s, got %q",
			strings.Join(screenshotPlacementTypes, " or "), raw)
	}
	return id, nil
}

func (r *appScreenshotPlacementsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := parseScreenshotPlacementsImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID", err.Error())
		return
	}
	if _, err := r.client.getAppStoreVersionLocalization(ctx, id.localizationID); err != nil {
		resp.Diagnostics.AddError("API Error", fmt.Sprintf("Unable to read App Store version localization %s: %s", id.localizationID, err))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), screenshotPlacementsID(id.localizationID, id.placementType, id.placementGroup))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("app_store_version_localization_id"), id.localizationID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("placement_type"), id.placementType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("placement_group"), id.placementGroup)...)
}
