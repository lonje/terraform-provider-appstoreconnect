package provider

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const appScreenshotSetAddress = "appstoreconnect_app_screenshot_set.test"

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

func appScreenshotSetConfig(localizationID, displayType string, files ...string) string {
	var screenshots strings.Builder
	for _, file := range files {
		fmt.Fprintf(&screenshots, "    { file = %q, checksum = filemd5(%q) },\n", file, file)
	}
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_set" "test" {
  app_store_version_localization_id = %q
  screenshot_display_type           = %q
  screenshots = [
%s  ]
}
`, localizationID, displayType, screenshots.String())
}

// seedScreenshotLocalization seeds an editable version with an en-US
// localization.
func seedScreenshotLocalization(fake *fakeAppStoreConnect) (versionID, localizationID string) {
	_, versionID = seedEditableVersion(fake)
	localizationID = fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "en-US", Description: "English"})
	return versionID, localizationID
}

type screenshotCounts struct {
	setCreates, setDeletes, creates, commits, deletes, reorders, assetPuts int
}

// expectScreenshotCounts checks how many changing requests reached App Store
// Connect and its asset storage since the test began, and that none of the
// asset requests carried the API's token.
func expectScreenshotCounts(fake *fakeAppStoreConnect, want screenshotCounts) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		s := fake.appScreenshots
		got := screenshotCounts{s.setCreates, s.setDeletes, s.screenshotCreates, s.screenshotCommits, s.screenshotDeletes, len(s.reorders), s.assetPuts}
		if got != want {
			return fmt.Errorf("expected requests %+v, got %+v", want, got)
		}
		if s.assetWithToken != 0 {
			return fmt.Errorf("%d asset requests carried the API token", s.assetWithToken)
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

// expectSetScreenshots checks the files of the set in App Store Connect, in
// order, and that each was processed and matches the state.
func expectSetScreenshots(fake *fakeAppStoreConnect, names ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		state := s.RootModule().Resources[appScreenshotSetAddress].Primary
		set, ok := fake.appScreenshots.sets[state.ID]
		if !ok {
			return fmt.Errorf("screenshot set %s is not in App Store Connect", state.ID)
		}
		var got []string
		for i, id := range set.screenshots {
			screenshot := fake.appScreenshots.screenshots[id]
			got = append(got, screenshot.attributes.FileName)
			if screenshot.attributes.deliveryState() != assetStateComplete {
				return fmt.Errorf("screenshot %s is %s, not COMPLETE", id, screenshot.attributes.deliveryState())
			}
			if stateID := state.Attributes[fmt.Sprintf("screenshots.%d.id", i)]; stateID != id {
				return fmt.Errorf("screenshot %d: the state has ID %q, App Store Connect %q", i, stateID, id)
			}
		}
		if !slices.Equal(got, names) {
			return fmt.Errorf("expected the screenshots %v in that order, got %v", names, got)
		}
		return nil
	}
}

// screenshotID returns the ID App Store Connect has for the named file in the
// set of the state.
func screenshotID(fake *fakeAppStoreConnect, s *terraform.State, name string) string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	set := fake.appScreenshots.sets[s.RootModule().Resources[appScreenshotSetAddress].Primary.ID]
	for _, id := range set.screenshots {
		if fake.appScreenshots.screenshots[id].attributes.FileName == name {
			return id
		}
	}
	return ""
}

func TestAccAppScreenshotSet_CreateNew(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")

	config := appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["b.png"])
	created := screenshotCounts{setCreates: 1, creates: 2, commits: 2, assetPuts: partsOf("a.png", "b.png")}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if n := len(fake.appScreenshots.sets) + len(fake.appScreenshots.screenshots); n != 0 {
				return fmt.Errorf("expected the set and its screenshots to be deleted, %d objects remain", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(appScreenshotSetAddress, "id"),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "app_store_version_localization_id", localizationID),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshot_display_type", "APP_IPHONE_67"),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.#", "2"),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.0.file", files["a.png"]),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.0.checksum", screenshotChecksum("a.png")),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.1.checksum", screenshotChecksum("b.png")),
					expectSetScreenshots(fake, "a.png", "b.png"),
					// Uploaded in order, so the set needs no reorder.
					expectScreenshotCounts(fake, created),
				),
			},
			{
				// Applying again sends nothing.
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: expectScreenshotCounts(fake, created),
			},
			{
				ResourceName:            appScreenshotSetAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"screenshots.0.file", "screenshots.1.file"},
			},
		},
	})
}

func TestAccAppScreenshotSet_CreateAdoptsExisting(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	// App Store Connect copied the set of the previous version: a.png is
	// still wanted, old.png is not.
	setID := fake.addAppScreenshotSet(localizationID, "APP_IPAD_PRO_3GEN_129")
	fake.addAppScreenshot(setID, "old.png", screenshotBytes("old.png"))
	kept := fake.addAppScreenshot(setID, "a.png", screenshotBytes("a.png"))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPAD_PRO_3GEN_129", files["a.png"], files["b.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "id", setID),
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.0.id", kept),
					expectSetScreenshots(fake, "a.png", "b.png"),
					expectScreenshotCounts(fake, screenshotCounts{creates: 1, commits: 1, deletes: 1, assetPuts: partsOf("b.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_ReplaceOneUploadsOnlyIt(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png", "c.png", "d.png")
	var aID, cID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["b.png"], files["c.png"]),
				Check: func(s *terraform.State) error {
					aID, cID = screenshotID(fake, s, "a.png"), screenshotID(fake, s, "c.png")
					return nil
				},
			},
			{
				Config:           appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["d.png"], files["c.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotSetAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "a.png", "d.png", "c.png"),
					func(s *terraform.State) error {
						if a, c := screenshotID(fake, s, "a.png"), screenshotID(fake, s, "c.png"); a != aID || c != cID {
							return fmt.Errorf("expected the unchanged screenshots to stay, got %s and %s instead of %s and %s", a, c, aID, cID)
						}
						return nil
					},
					// b.png is deleted and d.png uploaded at the end, then put in
					// its place.
					expectScreenshotCounts(fake, screenshotCounts{
						setCreates: 1, creates: 4, commits: 4, deletes: 1, reorders: 1,
						assetPuts: partsOf("a.png", "b.png", "c.png", "d.png"),
					}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_ReorderOnlyPatchesTheOrder(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png", "c.png")
	moved := screenshotFiles(t, "a.png")
	uploaded := screenshotCounts{setCreates: 1, creates: 3, commits: 3, assetPuts: partsOf("a.png", "b.png", "c.png")}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["b.png"], files["c.png"]),
			},
			{
				Config:           appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["c.png"], files["a.png"], files["b.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotSetAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "c.png", "a.png", "b.png"),
					expectScreenshotCounts(fake, screenshotCounts{
						setCreates: uploaded.setCreates, creates: uploaded.creates, commits: uploaded.commits,
						assetPuts: uploaded.assetPuts, reorders: 1,
					}),
				),
			},
			{
				// A file that only moved, with the same content, sends nothing.
				Config:           appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["c.png"], moved["a.png"], files["b.png"]),
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotSetAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.1.file", moved["a.png"]),
					expectSetScreenshots(fake, "c.png", "a.png", "b.png"),
					expectScreenshotCounts(fake, screenshotCounts{
						setCreates: uploaded.setCreates, creates: uploaded.creates, commits: uploaded.commits,
						assetPuts: uploaded.assetPuts, reorders: 1,
					}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_DriftIsUploadedAgain(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	config := appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["b.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Someone replaced b.png in App Store Connect.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					for _, screenshot := range fake.appScreenshots.screenshots {
						if screenshot.attributes.FileName == "b.png" {
							screenshot.attributes.SourceFileChecksum = screenshotChecksum("other.png")
						}
					}
				},
				Config:           config,
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotSetAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "a.png", "b.png"),
					expectScreenshotCounts(fake, screenshotCounts{setCreates: 1, creates: 3, commits: 3, deletes: 1, assetPuts: partsOf("a.png", "b.png", "b.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_FailedDeliveryIsAnError(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "wrong-size.png")
	fake.mu.Lock()
	fake.appScreenshots.failDelivery["wrong-size.png"] = true
	fake.mu.Unlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"], files["wrong-size.png"]),
				ExpectError: regexp.MustCompile(`(?s)processing\s+the\s+screenshot.*failed.*IMAGE_INCORRECT_DIMENSIONS`),
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.appScreenshots.screenshotDeletes != 1 {
				return fmt.Errorf("expected the failed screenshot to be deleted, got %d deletes", fake.appScreenshots.screenshotDeletes)
			}
			return nil
		},
	})
}

func TestAccAppScreenshotSet_UploadRetriesAssetErrors(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.mu.Lock()
	fake.appScreenshots.assetFailures = 2
	fake.mu.Unlock()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "a.png"),
					expectScreenshotCounts(fake, screenshotCounts{setCreates: 1, creates: 1, commits: 1, assetPuts: partsOf("a.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_CreateAdoptsSetAfterServerError(t *testing.T) {
	fastCreateRetries(t)
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.createFailure = createFailsAfterPersisting

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "a.png"),
					expectScreenshotCounts(fake, screenshotCounts{setCreates: 1, creates: 1, commits: 1, assetPuts: partsOf("a.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_ScreenshotCreateAdoptsReservationAfterServerError(t *testing.T) {
	fastCreateRetries(t)
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	fake.appScreenshots.createFailure = createFailsAfterPersisting

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"]),
				Check: resource.ComposeAggregateTestCheckFunc(
					expectSetScreenshots(fake, "a.png"),
					expectScreenshotCounts(fake, screenshotCounts{setCreates: 1, creates: 1, commits: 1, assetPuts: partsOf("a.png")}),
				),
			},
		},
	})
}

func TestAccAppScreenshotSet_DeleteRefusedOnReleasedVersionIsForgotten(t *testing.T) {
	fake := setupScreenshotFake(t)
	versionID, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"]),
				Check: func(_ *terraform.State) error {
					fake.setAppStoreVersionState(versionID, "READY_FOR_DISTRIBUTION")
					return nil
				},
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.appScreenshots.sets) != 1 || len(fake.appScreenshots.screenshots) != 1 || fake.appScreenshots.setDeletes != 0 {
				return fmt.Errorf("expected the set of the released version to stay in App Store Connect")
			}
			return nil
		},
	})
}

func TestAccAppScreenshotSet_DeletedOutOfBand(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png")
	config := appScreenshotSetConfig(localizationID, "APP_IPHONE_67", files["a.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					clear(fake.appScreenshots.sets)
					clear(fake.appScreenshots.screenshots)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  expectSetScreenshots(fake, "a.png"),
			},
		},
	})
}

func TestAccAppScreenshotSet_ImportByLocalizationAndDisplayType(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	files := screenshotFiles(t, "a.png", "b.png")
	fake.addAppScreenshotSet(localizationID, "APP_IPHONE_67")
	setID := fake.addAppScreenshotSet(localizationID, "APP_DESKTOP")
	fake.addAppScreenshot(setID, "a.png", screenshotBytes("a.png"))
	fake.addAppScreenshot(setID, "b.png", screenshotBytes("b.png"))
	config := appScreenshotSetConfig(localizationID, "APP_DESKTOP", files["a.png"], files["b.png"])

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       appScreenshotSetAddress,
				ImportState:        true,
				ImportStateId:      localizationID + "/APP_DESKTOP",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].ID != setID || states[0].Attributes["screenshots.1.checksum"] != screenshotChecksum("b.png") ||
						states[0].Attributes["app_store_version_localization_id"] != localizationID {
						return fmt.Errorf("expected set %s with its screenshots to be imported, got %+v", setID, states)
					}
					return nil
				},
			},
			{
				// Only the files are filled in; nothing is uploaded.
				Config:           config,
				ConfigPlanChecks: expectUpdateInPlace(appScreenshotSetAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appScreenshotSetAddress, "screenshots.0.file", files["a.png"]),
					expectSetScreenshots(fake, "a.png", "b.png"),
					expectScreenshotCounts(fake, screenshotCounts{}),
				),
			},
			{
				ResourceName:  appScreenshotSetAddress,
				ImportState:   true,
				ImportStateId: localizationID + "/APP_APPLE_TV",
				ExpectError:   regexp.MustCompile(`has\s+no\s+screenshot\s+set\s+for\s+the\s+display\s+type\s+"APP_APPLE_TV"`),
			},
			{
				ResourceName:  appScreenshotSetAddress,
				ImportState:   true,
				ImportStateId: localizationID + "/",
				ExpectError:   regexp.MustCompile(`expected\s+a\s+screenshot\s+set\s+ID\s+or`),
			},
		},
	})
}

func TestAccAppScreenshotSet_UnknownLocalization(t *testing.T) {
	setupScreenshotFake(t)
	files := screenshotFiles(t, "a.png")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appScreenshotSetConfig("ASVL-MISSING", "APP_IPHONE_67", files["a.png"]),
				ExpectError: regexp.MustCompile(`App\s+Store\s+Version\s+Localization\s+Not\s+Found`),
			},
		},
	})
}

func TestAccAppScreenshotSet_ConfigValidation(t *testing.T) {
	fake := setupScreenshotFake(t)
	_, localizationID := seedScreenshotLocalization(fake)
	names := make([]string, maxScreenshotsPerSet+1)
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
				Config:             appScreenshotSetConfig(localizationID, "APP_IPHONE_67", paths[:maxScreenshotsPerSet]...),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config:      appScreenshotSetConfig(localizationID, "APP_IPHONE_67", paths...),
				ExpectError: regexp.MustCompile(`(?s)Attribute\s+screenshots\s+list\s+must\s+contain\s+at\s+most\s+10`),
			},
			{
				Config:      appScreenshotSetConfig(localizationID, "APP_IPHONE_99", paths[0]),
				ExpectError: regexp.MustCompile(`(?s)screenshot_display_type.*value\s+must\s+be\s+one\s+of`),
			},
			{
				Config: testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_screenshot_set" "test" {
  app_store_version_localization_id = %q
  screenshot_display_type           = "APP_IPHONE_67"
  screenshots = [{ file = %q, checksum = "ABC" }]
}
`, localizationID, paths[0]),
				ExpectError: regexp.MustCompile(`(?s)checksum.*lowercase\s+hexadecimal\s+MD5`),
			},
		},
	})
}

func TestParseAppScreenshotSetImportID(t *testing.T) {
	for raw, want := range map[string]appScreenshotSetImportID{
		"ASS1":                                 {id: "ASS1"},
		"0b0c8e0a-1f9d-4b4e-9f4e-1a2b3c4d5e6f": {id: "0b0c8e0a-1f9d-4b4e-9f4e-1a2b3c4d5e6f"},
		"ASVL1/APP_IPHONE_67":                  {localizationID: "ASVL1", displayType: "APP_IPHONE_67"},
	} {
		got, err := parseAppScreenshotSetImportID(raw)
		if err != nil || got != want || got.String() != raw {
			t.Fatalf("parsing %q: expected %+v, got %+v (%v)", raw, want, got, err)
		}
	}
	for _, raw := range []string{"", "/APP_IPHONE_67", "ASVL1/", "ASVL1/APP_IPHONE_67/x"} {
		if _, err := parseAppScreenshotSetImportID(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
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
