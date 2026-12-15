package provider

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const appScreenshotPlacementsAddress = "appstoreconnect_app_screenshot_placements.test"

const iphoneGroup = "IPHONE_DYNAMIC_ISLAND_MEDIUM_PROFILE"

// screenshotFiles writes one small image file per name into a temporary
// directory and returns their paths by name. Each file is a few upload parts
// long.
func screenshotFiles(t *testing.T, names ...string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, screenshotBytes(name), 0o600); err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}
	return paths
}

func screenshotBytes(name string) []byte {
	return []byte("\x89PNG\r\n\x1a\n" + strings.Repeat(name+";", 6))
}

func screenshotChecksum(name string) string {
	sum := md5.Sum(screenshotBytes(name))
	return hex.EncodeToString(sum[:])
}

func screenshotImageList(files []string) string {
	var images strings.Builder
	for _, file := range files {
		fmt.Fprintf(&images, "    { file = %q, checksum = filemd5(%q) },\n", file, file)
	}
	return images.String()
}

func appScreenshotPlacementsConfig(localizationID, placementGroup string, files ...string) string {
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_placements" "test" {
  app_store_version_localization_id = %q
  placement_group                   = %q
  images = [
%s  ]
}
`, localizationID, placementGroup, screenshotImageList(files))
}

// seedScreenshotLocalization seeds an app with an editable version and its
// en-US localization.
func seedScreenshotLocalization(fake *fakeAppStoreConnect) (appID, versionID, localizationID string) {
	appID, versionID = seedEditableVersion(fake)
	localizationID = fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "en-US", Description: "English"})
	return appID, versionID, localizationID
}

type placementCounts struct {
	imageCreates, imageCommits, imageDeletes, placementCreates, placementDeletes, orderings, assetPuts int
}

// expectPlacementCounts checks how many changing requests reached App Store
// Connect and its asset storage since the test began, and that none of the
// asset requests carried the API's token.
func expectPlacementCounts(fake *fakeAppStoreConnect, want placementCounts) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		l := fake.assetLibrary
		got := placementCounts{l.imageCreates, l.imageCommits, l.imageDeletes, l.placementCreates, l.placementDeletes, len(l.orderings), l.assetPuts}
		if got != want {
			return fmt.Errorf("expected requests %+v, got %+v", want, got)
		}
		if l.assetWithToken != 0 {
			return fmt.Errorf("%d asset requests carried the API token", l.assetWithToken)
		}
		return nil
	}
}

// partsOf is the number of upload parts of the named test files.
func partsOf(names ...string) int {
	n := 0
	for _, name := range names {
		n += (len(screenshotBytes(name)) + fakeAssetPartSize - 1) / fakeAssetPartSize
	}
	return n
}

// expectPlacedImages checks the images a localization's group shows in App
// Store Connect, in order: each has the named file's bytes and is the image
// the state of the resource at address lists at that position.
func expectPlacedImages(fake *fakeAppStoreConnect, address, localizationID, group string, names ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		state := s.RootModule().Resources[address].Primary
		placements := fake.placementsOf(localizationID, group)
		if len(placements) != len(names) {
			return fmt.Errorf("expected %d placements, got %d", len(names), len(placements))
		}
		for i, id := range placements {
			imageID := fake.assetLibrary.placements[id].imageID
			image := fake.assetLibrary.images[imageID]
			if !bytes.Equal(image.data, screenshotBytes(names[i])) {
				return fmt.Errorf("placement %d shows image %s (%s), not %s", i, imageID, image.attributes.FileName, names[i])
			}
			if stateID := state.Attributes[fmt.Sprintf("images.%d.image_id", i)]; stateID != imageID {
				return fmt.Errorf("image %d: the state has ID %q, App Store Connect %q", i, stateID, imageID)
			}
		}
		if n := state.Attributes["images.#"]; n != fmt.Sprint(len(names)) {
			return fmt.Errorf("expected %d images in the state, got %s", len(names), n)
		}
		return nil
	}
}

// libraryImageCount is the number of images in the fake's libraries.
func libraryImageCount(fake *fakeAppStoreConnect) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return len(fake.assetLibrary.images)
}

func TestAccAppScreenshotPlacements_CreateUploadsNewImages(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	appID, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")

	config := appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"])
	created := placementCounts{imageCreates: 2, imageCommits: 2, placementCreates: 2, assetPuts: partsOf("a.png", "b.png")}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if n := len(fake.assetLibrary.placements); n != 0 {
				return fmt.Errorf("expected the placements to be deleted, %d remain", n)
			}
			// The library keeps the images, which other placements may use.
			if n := len(fake.assetLibrary.images); n != 2 || fake.assetLibrary.imageDeletes != 0 {
				return fmt.Errorf("expected the 2 library images to stay, got %d and %d deletes", n, fake.assetLibrary.imageDeletes)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "id", localizationID+"/APP_SCREENSHOT/"+iphoneGroup),
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "placement_type", "APP_SCREENSHOT"),
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.0.file", files["a.png"]),
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.0.checksum", screenshotChecksum("a.png")),
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.1.checksum", screenshotChecksum("b.png")),
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png", "b.png"),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						for _, image := range fake.assetLibrary.images {
							a := image.attributes
							if image.libraryID != fakeLibraryID(appID) || a.ReferenceName != "md5:"+screenshotChecksum(a.FileName) ||
								a.Category != "APP_SCREENSHOTS_AND_PREVIEWS" || a.State != "PREPARE_FOR_SUBMISSION" {
								return fmt.Errorf("unexpected library image %+v in %s", a, image.libraryID)
							}
						}
						return nil
					},
					// Placed in order, so no ordering request is needed.
					expectPlacementCounts(fake, created),
				),
			},
			{
				// Applying again sends nothing.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: expectPlacementCounts(fake, created),
			},
			{
				ResourceName:            appScreenshotPlacementsAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"images.0.file", "images.1.file"},
			},
		},
	})
}

func TestAccAppScreenshotPlacements_ReusesLibraryImages(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	appID, versionID, localizationID := seedScreenshotLocalization(fake)
	german := fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "de-DE"})
	files := screenshotFiles(t, "a.png", "b.png")
	// a.png is in the library already, from an earlier version.
	existing := fake.addLibraryImage(appID, "md5:"+screenshotChecksum("a.png"), "a.png", screenshotBytes("a.png"), "APPROVED")

	config := appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"]) + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_placements" "de" {
  app_store_version_localization_id = %q
  placement_group                   = %q
  images = [
%s  ]
}
`, german, iphoneGroup, screenshotImageList([]string{files["b.png"], files["a.png"]}))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.0.image_id", existing),
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png", "b.png"),
					expectPlacedImages(fake, "appstoreconnect_app_screenshot_placements.de", german, iphoneGroup, "b.png", "a.png"),
					// Both localizations apply in parallel: b.png is uploaded
					// once and shared, a.png not at all.
					func(s *terraform.State) error {
						if n := libraryImageCount(fake); n != 2 {
							return fmt.Errorf("expected 2 library images, got %d", n)
						}
						fake.mu.Lock()
						defer fake.mu.Unlock()
						l := fake.assetLibrary
						if l.imageCreates != 1 || l.imageCommits != 1 || l.assetPuts != partsOf("b.png") || l.placementCreates != 4 || l.imageDeletes != 0 {
							return fmt.Errorf("expected one upload and four placements, got %+v", l)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_ReplaceOneUploadsOnlyIt(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png", "c.png", "d.png")
	var before map[string]string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"], files["c.png"]),
				Check: func(s *terraform.State) error {
					before = s.RootModule().Resources[appScreenshotPlacementsAddress].Primary.Attributes
					return nil
				},
			},
			{
				Config:           appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["d.png"], files["c.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotPlacementsAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png", "d.png", "c.png"),
					func(s *terraform.State) error {
						after := s.RootModule().Resources[appScreenshotPlacementsAddress].Primary.Attributes
						if after["images.0.image_id"] != before["images.0.image_id"] || after["images.2.image_id"] != before["images.2.image_id"] {
							return fmt.Errorf("expected the unchanged images to stay, got %s and %s instead of %s and %s",
								after["images.0.image_id"], after["images.2.image_id"], before["images.0.image_id"], before["images.2.image_id"])
						}
						return nil
					},
					// b.png's placement is deleted and d.png placed at the end,
					// then put in its place; b.png stays in the library.
					expectPlacementCounts(fake, placementCounts{
						imageCreates: 4, imageCommits: 4, placementCreates: 4, placementDeletes: 1, orderings: 1,
						assetPuts: partsOf("a.png", "b.png", "c.png", "d.png"),
					}),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_ReorderOnlySendsAnOrderingRequest(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png", "c.png")
	moved := screenshotFiles(t, "a.png")
	uploaded := placementCounts{imageCreates: 3, imageCommits: 3, placementCreates: 3, assetPuts: partsOf("a.png", "b.png", "c.png")}
	reordered := uploaded
	reordered.orderings = 1

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"], files["c.png"])},
			{
				Config:           appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["c.png"], files["a.png"], files["b.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotPlacementsAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "c.png", "a.png", "b.png"),
					expectPlacementCounts(fake, reordered),
				),
			},
			{
				// A file that only moved, with the same content, sends nothing.
				Config:           appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["c.png"], moved["a.png"], files["b.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotPlacementsAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.1.file", moved["a.png"]),
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "c.png", "a.png", "b.png"),
					expectPlacementCounts(fake, reordered),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_AdoptsCopiedPlacementsAndReplacesUnnamedImages(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	appID, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	// App Store Connect copied the previous version's placements: a.png, named
	// by its checksum, and b.png uploaded through screenshot sets, named by its
	// file name, and an iPad placement that is not this resource's.
	kept := fake.addLibraryImage(appID, "md5:"+screenshotChecksum("a.png")+" (1)", "a.png", screenshotBytes("a.png"), "APPROVED")
	legacy := fake.addLibraryImage(appID, "b.png", "b.png", screenshotBytes("b.png"), "APPROVED")
	fake.addPlacement(localizationID, "APP_SCREENSHOT", iphoneGroup, legacy)
	fake.addPlacement(localizationID, "APP_SCREENSHOT", iphoneGroup, kept)
	ipad := fake.addPlacement(localizationID, "APP_SCREENSHOT", "IPAD_13_PROFILE", legacy)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.0.image_id", kept),
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png", "b.png"),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if _, ok := fake.assetLibrary.placements[ipad]; !ok {
							return fmt.Errorf("the iPad placement was touched")
						}
						if _, ok := fake.assetLibrary.images[legacy]; !ok {
							return fmt.Errorf("the legacy image was deleted from the library")
						}
						return nil
					},
					expectPlacementCounts(fake, placementCounts{imageCreates: 1, imageCommits: 1, placementCreates: 1, placementDeletes: 1, assetPuts: partsOf("b.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_DriftIsPlacedAgain(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	appID, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	other := fake.addLibraryImage(appID, "other.png", "other.png", screenshotBytes("other.png"), "APPROVED")
	config := appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["b.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Someone placed another image in place of b.png in App Store
				// Connect.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					for _, p := range fake.assetLibrary.placements {
						if fake.assetLibrary.images[p.imageID].attributes.FileName == "b.png" {
							p.imageID = other
						}
					}
				},
				Config:           config,
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotPlacementsAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png", "b.png"),
					// b.png is still in the library and is placed again.
					expectPlacementCounts(fake, placementCounts{imageCreates: 2, imageCommits: 2, placementCreates: 3, placementDeletes: 1, assetPuts: partsOf("a.png", "b.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_FailedProcessingIsAnError(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "wrong-size.png")
	fake.mu.Lock()
	fake.assetLibrary.failProcessing["wrong-size.png"] = true
	fake.mu.Unlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"], files["wrong-size.png"]),
				ExpectError: regexp.MustCompile(`(?s)processing\s+the\s+image.*failed.*IMAGE_INCORRECT_DIMENSIONS`),
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			// Nothing was placed, and the failed image was deleted from the
			// library.
			if fake.assetLibrary.imageDeletes != 1 || fake.assetLibrary.placementCreates != 0 {
				return fmt.Errorf("expected the failed image to be deleted and nothing placed, got %d deletes and %d placements",
					fake.assetLibrary.imageDeletes, fake.assetLibrary.placementCreates)
			}
			return nil
		},
	})
}

func TestAccAppScreenshotPlacements_UploadRetriesAssetErrors(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.mu.Lock()
	fake.assetLibrary.assetFailures = 2
	fake.mu.Unlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png"),
					expectPlacementCounts(fake, placementCounts{imageCreates: 1, imageCommits: 1, placementCreates: 1, assetPuts: partsOf("a.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_UploadFailureDeletesTheImage(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.mu.Lock()
	fake.assetLibrary.assetFailures = 100
	fake.mu.Unlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"]),
				ExpectError: regexp.MustCompile(`(?s)upload\s+operation\s+1\s+of\s+\d+\s+failed\s+with\s+HTTP\s+503`),
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			if n := libraryImageCount(fake); n != 0 {
				return fmt.Errorf("expected the reserved image to be deleted, %d remain", n)
			}
			return nil
		},
	})
}

func TestAccAppScreenshotPlacements_CreatesAdoptWhatAFailedRequestStored(t *testing.T) {
	fastCreateRetries(t)
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.assetLibrary.imageCreateFailure = createFailsAfterPersisting
	fake.assetLibrary.placementCreateFailure = createFailsAfterPersisting

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, iphoneGroup, "a.png"),
					expectPlacementCounts(fake, placementCounts{imageCreates: 1, imageCommits: 1, placementCreates: 1, assetPuts: partsOf("a.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_DeleteRefusedOnReleasedVersionIsForgotten(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, versionID, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"]),
				Check: func(_ *terraform.State) error {
					fake.setAppStoreVersionState(versionID, "READY_FOR_DISTRIBUTION")
					return nil
				},
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.assetLibrary.placements) != 1 || fake.assetLibrary.placementDeletes != 0 {
				return fmt.Errorf("expected the placement of the released version to stay in App Store Connect")
			}
			return nil
		},
	})
}

func TestAccAppScreenshotPlacements_LocalizationDeletedOutOfBand(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	config := appScreenshotPlacementsConfig(localizationID, iphoneGroup, files["a.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					delete(fake.appStoreVersions.localizations, localizationID)
					clear(fake.assetLibrary.placements)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`App\s+Store\s+Version\s+Localization\s+Not\s+Found`),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_ImportByLocalizationAndGroup(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	appID, _, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	a := fake.addLibraryImage(appID, "md5:"+screenshotChecksum("a.png"), "a.png", screenshotBytes("a.png"), "APPROVED")
	b := fake.addLibraryImage(appID, "md5:"+screenshotChecksum("b.png"), "b.png", screenshotBytes("b.png"), "APPROVED")
	fake.addPlacement(localizationID, "APP_SCREENSHOT", "MAC_PROFILE", a)
	fake.addPlacement(localizationID, "APP_SCREENSHOT", "MAC_PROFILE", b)
	fake.addPlacement(localizationID, "APP_SCREENSHOT", iphoneGroup, b)
	config := appScreenshotPlacementsConfig(localizationID, "MAC_PROFILE", files["a.png"], files["b.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       appScreenshotPlacementsAddress,
				ImportState:        true,
				ImportStateId:      localizationID + "/MAC_PROFILE",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].ID != localizationID+"/APP_SCREENSHOT/MAC_PROFILE" ||
						states[0].Attributes["images.#"] != "2" || states[0].Attributes["images.1.checksum"] != screenshotChecksum("b.png") ||
						states[0].Attributes["images.0.image_id"] != a || states[0].Attributes["placement_type"] != "APP_SCREENSHOT" {
						return fmt.Errorf("expected the MAC_PROFILE placements to be imported, got %+v", states)
					}
					return nil
				},
			},
			{
				// Only the files are filled in; nothing is sent.
				Config:           config,
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotPlacementsAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotPlacementsAddress, "images.0.file", files["a.png"]),
					expectPlacedImages(fake, appScreenshotPlacementsAddress, localizationID, "MAC_PROFILE", "a.png", "b.png"),
					expectPlacementCounts(fake, placementCounts{}),
				),
			},
			{
				ResourceName:  appScreenshotPlacementsAddress,
				ImportState:   true,
				ImportStateId: localizationID + "/APP_PREVIEW/MAC_PROFILE",
				ExpectError:   regexp.MustCompile(`expected\s+<app_store_version_localization_id>/<placement_group>`),
			},
			{
				ResourceName:  appScreenshotPlacementsAddress,
				ImportState:   true,
				ImportStateId: "ASVL-MISSING/MAC_PROFILE",
				ExpectError:   regexp.MustCompile(`Unable\s+to\s+read\s+App\s+Store\s+version\s+localization\s+ASVL-MISSING`),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_UnknownLocalization(t *testing.T) {
	setupAssetLibraryFake(t)
	files := screenshotFiles(t, "a.png")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appScreenshotPlacementsConfig("ASVL-MISSING", iphoneGroup, files["a.png"]),
				ExpectError: regexp.MustCompile(`App\s+Store\s+Version\s+Localization\s+Not\s+Found`),
			},
		},
	})
}

func TestAccAppScreenshotPlacements_ConfigValidation(t *testing.T) {
	fake := setupAssetLibraryFake(t)
	_, _, localizationID := seedScreenshotLocalization(fake)
	names := make([]string, maxScreenshotPlacements+1)
	for i := range names {
		names[i] = fmt.Sprintf("s%02d.png", i)
	}
	files := screenshotFiles(t, names...)
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = files[name]
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             appScreenshotPlacementsConfig(localizationID, iphoneGroup, paths[:maxScreenshotPlacements]...),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config:      appScreenshotPlacementsConfig(localizationID, iphoneGroup, paths...),
				ExpectError: regexp.MustCompile(`(?s)Attribute\s+images\s+list\s+must\s+contain\s+at\s+most\s+10`),
			},
			{
				Config:      appScreenshotPlacementsConfig(localizationID, "iphone 6.3", paths[0]),
				ExpectError: regexp.MustCompile(`(?s)placement_group.*capital\s+letters`),
			},
			{
				Config:      appScreenshotPlacementsConfig(localizationID+"/x", iphoneGroup, paths[0]),
				ExpectError: regexp.MustCompile(`(?s)without\s+a\s+slash`),
			},
			{
				Config: testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_placements" "test" {
  app_store_version_localization_id = %q
  placement_type                    = "APP_PREVIEW"
  placement_group                   = %q
  images                            = []
}
`, localizationID, iphoneGroup),
				ExpectError: regexp.MustCompile(`(?s)placement_type.*value\s+must\s+be\s+one\s+of`),
			},
			{
				Config: testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_placements" "test" {
  app_store_version_localization_id = %q
  placement_group                   = %q
  images = [{ file = %q, checksum = "ABC" }]
}
`, localizationID, iphoneGroup, paths[0]),
				ExpectError: regexp.MustCompile(`(?s)checksum.*lowercase\s+hexadecimal\s+MD5`),
			},
		},
	})
}

func TestParseScreenshotPlacementsImportID(t *testing.T) {
	for raw, want := range map[string]screenshotPlacementsImportID{
		"ASVL1/IPAD_13_PROFILE":                                  {localizationID: "ASVL1", placementType: "APP_SCREENSHOT", placementGroup: "IPAD_13_PROFILE"},
		"ASVL1/APP_SCREENSHOT/MAC_PROFILE":                       {localizationID: "ASVL1", placementType: "APP_SCREENSHOT", placementGroup: "MAC_PROFILE"},
		"ASVL1/IMESSAGE_APP_SCREENSHOT/IMESSAGE_IPAD_13_PROFILE": {localizationID: "ASVL1", placementType: "IMESSAGE_APP_SCREENSHOT", placementGroup: "IMESSAGE_IPAD_13_PROFILE"},
	} {
		got, err := parseScreenshotPlacementsImportID(raw)
		if err != nil || got != want {
			t.Fatalf("parsing %q: expected %+v, got %+v (%v)", raw, want, got, err)
		}
	}
	for _, raw := range []string{"", "ASVL1", "/MAC_PROFILE", "ASVL1/", "ASVL1/APP_PREVIEW/MAC_PROFILE", "ASVL1/APP_SCREENSHOT/mac", "a/b/c/d"} {
		if _, err := parseScreenshotPlacementsImportID(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
}

func TestChecksumOfImage(t *testing.T) {
	sum := screenshotChecksum("a.png")
	for name, want := range map[string]string{
		"md5:" + sum:                  sum,
		"md5:" + sum + " (3)":         sum,
		"a.png":                       "",
		"md5:" + sum + "x":            "",
		"md5:" + strings.ToUpper(sum): "",
		"1-title.jpg (5)":             "",
	} {
		if got := checksumOfImage(name); got != want {
			t.Fatalf("checksumOfImage(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestUploadAssetRejectsOperationsOutsideTheFile(t *testing.T) {
	data := []byte("0123456789")
	for _, operations := range [][]uploadOperation{
		nil,
		{{Method: "PUT", URL: "https://example.com/a", Offset: 8, Length: 4}},
		{{Method: "PUT", URL: "https://example.com/a", Offset: -1, Length: 4}},
		{{Method: "PUT", URL: "file:///etc/passwd", Offset: 0, Length: 4}},
	} {
		if err := uploadAsset(t.Context(), assetUploadClient, operations, data); err == nil {
			t.Fatalf("expected %+v to be rejected", operations)
		}
	}
}
