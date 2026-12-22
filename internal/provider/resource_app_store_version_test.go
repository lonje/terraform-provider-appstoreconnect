package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const managedVersionAddress = "appstoreconnect_app_store_version.test"

func managedVersionConfig(appID, version, body string) string {
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_store_version" "test" {
  app_id         = %q
  platform       = "IOS"
  version_string = %q
%s}
`, appID, version, body)
}

func expectAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(managedVersionAddress, action)}}
}

// expectRequests compares the recorded requests with want and forgets them.
func expectRequests(fake *fakeAppStoreConnect, log *[]string, want ...string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if !slices.Equal(*log, want) {
			return fmt.Errorf("expected the requests %q, got %q", want, *log)
		}
		*log = nil
		return nil
	}
}

func seedVersion(fake *fakeAppStoreConnect, appID, version, state string) string {
	return fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: version, AppVersionState: state, Copyright: "2025 Example", ReleaseType: "MANUAL", CreatedDate: "2026-02-01T00:00:00Z"})
}

func TestAccAppStoreVersion_CreateAndNextRelease(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	first := fake.addBuild(appID, "IOS", "1.1", "11")
	second := fake.addBuild(appID, "IOS", "1.2", "12")
	seedVersion(fake, appID, "1.0", "READY_FOR_DISTRIBUTION")
	body := func(build string) string {
		return fmt.Sprintf("  build_id = %q\n  copyright = \"2026 Example\"\n", build)
	}
	release := func() {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, version := range fake.appStoreVersions.versions {
			version.attributes.AppVersionState = "READY_FOR_DISTRIBUTION"
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if n := len(fake.appStoreVersions.versions); n != 2 {
				return fmt.Errorf("expected the two released versions to remain, %d remain", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: managedVersionConfig(appID, "1.1", body(first)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedVersionAddress, "build_id", first),
					resource.TestCheckResourceAttr(managedVersionAddress, "copyright", "2026 Example"),
					resource.TestCheckResourceAttr(managedVersionAddress, "release_type", "AFTER_APPROVAL"),
					resource.TestCheckResourceAttr(managedVersionAddress, "state", "PREPARE_FOR_SUBMISSION"),
					resource.TestCheckResourceAttr(managedVersionAddress, "editable", "true"),
					expectRequests(fake, &fake.appStoreVersions.versionRequests),
				),
			},
			{ResourceName: managedVersionAddress, ImportState: true, ImportStateVerify: true},
			{ResourceName: managedVersionAddress, ImportState: true, ImportStateVerify: true, ImportStateId: appID + "/IOS/1.1"},
			{
				// Once released, the next number is a new version, not a rename.
				PreConfig:        release,
				Config:           managedVersionConfig(appID, "1.2", body(second)),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionReplace),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedVersionAddress, "version_string", "1.2"),
					resource.TestCheckResourceAttr(managedVersionAddress, "build_id", second),
					expectRequests(fake, &fake.appStoreVersions.versionRequests),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if n := len(fake.appStoreVersions.versions); n != 3 {
							return fmt.Errorf("expected the released versions to stay beside the new one, got %d versions", n)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccAppStoreVersion_RenamesRejectedVersion(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	versionID := seedVersion(fake, appID, "1.0", "REJECTED")
	build := fake.addBuild(appID, "IOS", "1.1", "11")
	adopt := managedVersionConfig(appID, "1.0", "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// App Store Connect refuses to delete the app's first version.
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.appStoreVersions.versions[versionID] == nil {
				return fmt.Errorf("expected the first version to stay")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: adopt,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedVersionAddress, "id", versionID),
					resource.TestCheckResourceAttr(managedVersionAddress, "copyright", "2025 Example"),
					resource.TestCheckResourceAttr(managedVersionAddress, "release_type", "MANUAL"),
					resource.TestCheckNoResourceAttr(managedVersionAddress, "build_id"),
					expectRequests(fake, &fake.appStoreVersions.versionRequests),
				),
			},
			{
				// The build only fits the new number, so the order matters.
				Config:           managedVersionConfig(appID, "1.1", fmt.Sprintf("  build_id = %q\n  copyright = \"\"\n", build)),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedVersionAddress, "id", versionID),
					resource.TestCheckResourceAttr(managedVersionAddress, "build_id", build),
					resource.TestCheckResourceAttr(managedVersionAddress, "state", "PREPARE_FOR_SUBMISSION"),
					expectRequests(fake, &fake.appStoreVersions.versionRequests,
						`attributes {"copyright":null,"versionString":"1.1"}`, fmt.Sprintf("build %q", build)),
				),
			},
			{
				// What is no longer configured is left as it is.
				Config:   managedVersionConfig(appID, "1.1", ""),
				PlanOnly: true,
			},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.appStoreVersions.versions[versionID].attributes.VersionString = "9.9"
				},
				Config:             managedVersionConfig(appID, "1.1", ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccAppStoreVersion_DoesNotTakeOverAnotherNumber(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	versionID := seedVersion(fake, appID, "1.0", "PREPARE_FOR_SUBMISSION")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      managedVersionConfig(appID, "1.1", ""),
			ExpectError: regexp.MustCompile(`cannot\s+create\s+a\s+new\s+version`),
		}},
	})
	if got := fake.appStoreVersions.versions[versionID].attributes.VersionString; got != "1.0" {
		t.Fatalf("expected the version in preparation to keep its number, got %s", got)
	}
}

// An adopted version must not enter the state when bringing it in line fails:
// Terraform would mark it tainted and delete it on the next apply.
func TestAccAppStoreVersion_FailedAdoptionKeepsVersion(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	seedVersion(fake, appID, "1.0", "READY_FOR_DISTRIBUTION")
	versionID := seedVersion(fake, appID, "1.1", "PREPARE_FOR_SUBMISSION")
	config := managedVersionConfig(appID, "1.1", "  copyright = \"2026 Example\"\n")
	fake.failRequest(http.MethodPatch, "/v1/appStoreVersions/", 0, http.StatusBadRequest)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile(`Unable to update App Store version`)},
			{
				Config:           config,
				ConfigPlanChecks: expectAction(plancheck.ResourceActionCreate),
				Check:            resource.TestCheckResourceAttr(managedVersionAddress, "id", versionID),
			},
		},
	})
}

func TestAccAppStoreVersion_CreateFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		failure fakeCreateFailure
		creates int
	}{
		"stored": {createFailsAfterPersisting, 1},
		"lost":   {createFailsBeforePersisting, 2},
	} {
		t.Run(name, func(t *testing.T) {
			fake := setupFake(t)
			appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
			fake.createFailure = tc.failure
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: managedVersionConfig(appID, "1.0", "  release_type = \"MANUAL\"\n"),
					Check: func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if fake.appStoreVersions.versionCreates != tc.creates || len(fake.appStoreVersions.versions) != 1 {
							return fmt.Errorf("expected %d creates and one version, got %d and %d", tc.creates, fake.appStoreVersions.versionCreates, len(fake.appStoreVersions.versions))
						}
						return nil
					},
				}},
			})
		})
	}
}

func TestAccAppStoreVersion_Errors(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	seedVersion(fake, appID, "1.0", "PREPARE_FOR_SUBMISSION")
	wrong := fake.addBuild(appID, "IOS", "2.0", "20")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: managedVersionConfig("0000000000", "1.0", ""), ExpectError: regexp.MustCompile(`App Not Found`)},
			{Config: managedVersionConfig(appID, "1.0", "  release_type = \"SCHEDULED\"\n"), ExpectError: regexp.MustCompile(`value must be one of`)},
			{Config: managedVersionConfig(appID, "1.0", fmt.Sprintf("  build_id = %q\n", wrong)), ExpectError: regexp.MustCompile(`Build Not Attached`)},
			{Config: managedVersionConfig(appID, "1.0", "")},
			{Config: managedVersionConfig(appID, "1.0", ""), ResourceName: managedVersionAddress, ImportState: true, ImportStateId: appID + "/IOS", ExpectError: regexp.MustCompile(`Invalid Import ID`)},
			{Config: managedVersionConfig(appID, "1.0", ""), ResourceName: managedVersionAddress, ImportState: true, ImportStateId: appID + "/IOS/7.0", ExpectError: regexp.MustCompile(`App Store Version Not Found`)},
		},
	})
}

func TestAccBuildDataSource(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	fake.addBuild(appID, "MAC_OS", "1.1", "11")
	build := fake.addBuild(appID, "IOS", "1.1", "11")
	config := func(number string) string {
		return testProviderConfig + fmt.Sprintf(`
data "appstoreconnect_build" "test" {
  app_id         = %q
  platform       = "IOS"
  version_string = "1.1"
  build_number   = %q
}
`, appID, number)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("11"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.appstoreconnect_build.test", "id", build),
					resource.TestCheckResourceAttr("data.appstoreconnect_build.test", "processing_state", "VALID"),
					resource.TestCheckResourceAttr("data.appstoreconnect_build.test", "expired", "false"),
				),
			},
			{Config: config("12"), ExpectError: regexp.MustCompile(`Build Not Found`)},
		},
	})
}
