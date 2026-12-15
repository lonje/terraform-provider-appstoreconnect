package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const appStoreVersionAddress = "data.appstoreconnect_app_store_version.test"

func appStoreVersionConfig(appID, platform, extra string) string {
	return testProviderConfig + fmt.Sprintf(`
data "appstoreconnect_app_store_version" "test" {
  app_id   = %q
  platform = %q
%s}
`, appID, platform, extra)
}

func TestAccAppStoreVersionDataSource_PrefersEditableVersion(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "1.0", AppVersionState: "REPLACED_WITH_NEW_VERSION", CreatedDate: "2026-01-01T00:00:00Z"})
	editable := fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "1.2", AppVersionState: "PREPARE_FOR_SUBMISSION", CreatedDate: "2026-03-01T00:00:00-08:00"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "1.1", AppVersionState: "READY_FOR_DISTRIBUTION", CreatedDate: "2026-02-01T00:00:00Z"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "MAC_OS", VersionString: "9.0", AppVersionState: "PREPARE_FOR_SUBMISSION", CreatedDate: "2026-04-01T00:00:00Z"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionConfig(appID, "IOS", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionAddress, "id", editable),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "version_string", "1.2"),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "state", "PREPARE_FOR_SUBMISSION"),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "editable", "true"),
				),
			},
			{
				Config: appStoreVersionConfig(appID, "IOS", "  editable_only = true\n"),
				Check:  resource.TestCheckResourceAttr(appStoreVersionAddress, "id", editable),
			},
		},
	})
}

func TestAccAppStoreVersionDataSource_OlderEditableVersionWins(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	editable := fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "2.0", AppVersionState: "METADATA_REJECTED", CreatedDate: "2026-01-01T00:00:00Z"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "1.9", AppVersionState: "IN_REVIEW", CreatedDate: "2026-02-01T00:00:00Z"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionConfig(appID, "IOS", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionAddress, "id", editable),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "editable", "true"),
				),
			},
		},
	})
}

func TestAccAppStoreVersionDataSource_FallsBackToNewestVersion(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "MAC_OS", VersionString: "1.0", AppStoreState: "REPLACED_WITH_NEW_VERSION", CreatedDate: "2026-01-01T00:00:00Z"})
	live := fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "MAC_OS", VersionString: "1.1", AppStoreState: "READY_FOR_SALE", CreatedDate: "2026-02-01T00:00:00Z"})
	fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "3.0", AppVersionState: "PREPARE_FOR_SUBMISSION", CreatedDate: "2026-03-01T00:00:00Z"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionConfig(appID, "MAC_OS", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionAddress, "id", live),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "version_string", "1.1"),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "state", "READY_FOR_SALE"),
					resource.TestCheckResourceAttr(appStoreVersionAddress, "editable", "false"),
				),
			},
			{
				Config:      appStoreVersionConfig(appID, "MAC_OS", "  editable_only = true\n"),
				ExpectError: regexp.MustCompile(`(?s)App Store Version Not Found.*no\s+version\s+is\s+in\s+an\s+editable\s+state.*1\.1\s+READY_FOR_SALE`),
			},
		},
	})
}

func TestAccAppStoreVersionDataSource_Errors(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appStoreVersionConfig(appID, "TV_OS", ""),
				ExpectError: regexp.MustCompile(`no\s+App\s+Store\s+version\s+on\s+this\s+platform`),
			},
			{
				Config:      appStoreVersionConfig("APP-MISSING", "IOS", ""),
				ExpectError: regexp.MustCompile(`App\s+Not\s+Found`),
			},
			{
				Config:      appStoreVersionConfig(appID, "ANDROID", ""),
				ExpectError: regexp.MustCompile(`(?s)platform.*value\s+must\s+be\s+one\s+of`),
			},
		},
	})
}

func TestAppStoreVersionState(t *testing.T) {
	for _, tc := range []struct {
		attributes appStoreVersionAttributes
		state      string
		editable   bool
	}{
		{appStoreVersionAttributes{AppVersionState: "PREPARE_FOR_SUBMISSION", AppStoreState: "PREPARE_FOR_SUBMISSION"}, "PREPARE_FOR_SUBMISSION", true},
		{appStoreVersionAttributes{AppVersionState: "READY_FOR_DISTRIBUTION", AppStoreState: "READY_FOR_SALE"}, "READY_FOR_DISTRIBUTION", false},
		{appStoreVersionAttributes{AppStoreState: "DEVELOPER_REJECTED"}, "DEVELOPER_REJECTED", true},
		{appStoreVersionAttributes{AppVersionState: "WAITING_FOR_REVIEW"}, "WAITING_FOR_REVIEW", false},
		{appStoreVersionAttributes{}, "", false},
	} {
		if got := tc.attributes.state(); got != tc.state {
			t.Errorf("%+v: expected state %q, got %q", tc.attributes, tc.state, got)
		}
		if got := tc.attributes.editable(); got != tc.editable {
			t.Errorf("%+v: expected editable %v, got %v", tc.attributes, tc.editable, got)
		}
	}
}
