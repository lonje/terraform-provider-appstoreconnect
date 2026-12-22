package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const appStoreReviewDetailAddress = "appstoreconnect_app_store_review_detail.test"

func appStoreReviewDetailConfig(versionID, body string) string {
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_store_review_detail" "test" {
  app_store_version_id = %q
%s}
`, versionID, body)
}

func TestAppStoreReviewDetailPasswordIsSensitive(t *testing.T) {
	var resp fwresource.SchemaResponse
	newAppStoreReviewDetail().Schema(context.Background(), fwresource.SchemaRequest{}, &resp)
	if !resp.Schema.Attributes["demo_account_password"].IsSensitive() {
		t.Fatal("expected demo_account_password to be sensitive")
	}
}

func TestAccAppStoreReviewDetail_AdoptsAndSendsOnlyConfigured(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	detailID := fake.addAppStoreReviewDetail(versionID, appStoreReviewDetailAttributes{ContactFirstName: "Ada", ContactEmail: "review@example.com", Notes: "Old notes"})
	log := &fake.appStoreVersions.reviewDetailRequests
	notes := appStoreReviewDetailConfig(versionID, "  notes = \"New notes\"\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if detail := fake.appStoreVersions.reviewDetails[detailID]; detail == nil || detail.attributes.ContactFirstName != "Ada" {
				return fmt.Errorf("expected destroy to leave the detail in place, got %+v", detail)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: notes,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreReviewDetailAddress, "id", detailID),
					resource.TestCheckResourceAttr(appStoreReviewDetailAddress, "contact_first_name", "Ada"),
					resource.TestCheckResourceAttr(appStoreReviewDetailAddress, "demo_account_required", "false"),
					expectRequests(fake, log, `update {"notes":"New notes"}`),
				),
			},
			{ResourceName: appStoreReviewDetailAddress, ImportState: true, ImportStateId: versionID, ImportStateVerify: true},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.appStoreVersions.reviewDetails[detailID].attributes.Notes = "Changed elsewhere"
				},
				Config: notes,
				Check:  expectRequests(fake, log, `update {"notes":"New notes"}`),
			},
			{
				Config: appStoreReviewDetailConfig(versionID, "  notes = \"\"\n  demo_account_required = true\n"),
				Check:  expectRequests(fake, log, `update {"demoAccountRequired":true,"notes":null}`),
			},
			{Config: appStoreReviewDetailConfig(versionID, ""), PlanOnly: true},
		},
	})
}

func TestAccAppStoreReviewDetail_Create(t *testing.T) {
	for name, tc := range map[string]struct {
		failure fakeCreateFailure
		want    []string
	}{
		"succeeds": {createSucceeds, []string{`create {"demoAccountPassword":"s3cret","notes":"Notes"}`}},
		"stored":   {createFailsAfterPersisting, []string{`create {"demoAccountPassword":"s3cret","notes":"Notes"}`, `update {"demoAccountPassword":"s3cret"}`}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := setupFake(t)
			_, versionID := seedEditableVersion(fake)
			// The API may leave the password out; it must not show as a diff.
			fake.appStoreVersions.omitReviewPassword = true
			fake.createFailure = tc.failure
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: appStoreReviewDetailConfig(versionID, "  notes = \"Notes\"\n  demo_account_password = \"s3cret\"\n"),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(appStoreReviewDetailAddress, "demo_account_password", "s3cret"),
						resource.TestCheckResourceAttr(appStoreReviewDetailAddress, "contact_email", ""),
						expectRequests(fake, &fake.appStoreVersions.reviewDetailRequests, tc.want...),
					),
				}},
			})
		})
	}
}

func TestAccAppStoreReviewDetail_Errors(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: appStoreReviewDetailConfig("missing", ""), ExpectError: regexp.MustCompile(`App Store Version Not Found`)},
			{
				Config: appStoreReviewDetailConfig(versionID, ""), ResourceName: appStoreReviewDetailAddress,
				ImportState: true, ImportStateId: versionID, ExpectError: regexp.MustCompile(`has no review detail yet`),
			},
		},
	})
}
