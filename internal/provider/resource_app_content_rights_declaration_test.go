package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const appContentRightsAddress = "appstoreconnect_app_content_rights_declaration.test"

func appContentRightsConfig(appID, declaration string) string {
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_content_rights_declaration" "test" {
  app_id                     = %q
  content_rights_declaration = %q
}
`, appID, declaration)
}

func expectAppContentRights(fake *fakeAppStoreConnect, appID, want string) func(*terraform.State) error {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if got := fake.appContent.declarations[appID]; got != want {
			return fmt.Errorf("expected app %s to declare %q, got %q", appID, want, got)
		}
		return nil
	}
}

func TestAccAppContentRightsDeclaration_Lifecycle(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// Destroy forgets the declaration and leaves it in App Store Connect.
		CheckDestroy: expectAppContentRights(fake, appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT"),
		Steps: []resource.TestStep{
			{
				Config: appContentRightsConfig(appID, "USES_THIRD_PARTY_CONTENT"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appContentRightsAddress, "id", appID),
					resource.TestCheckResourceAttr(appContentRightsAddress, "app_id", appID),
					resource.TestCheckResourceAttr(appContentRightsAddress, "content_rights_declaration", "USES_THIRD_PARTY_CONTENT"),
					expectAppContentRights(fake, appID, "USES_THIRD_PARTY_CONTENT"),
				),
			},
			{
				Config:   appContentRightsConfig(appID, "USES_THIRD_PARTY_CONTENT"),
				PlanOnly: true,
			},
			{
				Config: appContentRightsConfig(appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(appContentRightsAddress, plancheck.ResourceActionUpdate),
					},
				},
				Check: expectAppContentRights(fake, appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT"),
			},
			{
				ResourceName:      appContentRightsAddress,
				ImportState:       true,
				ImportStateId:     appID,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccAppContentRightsDeclaration_ImportAndDrift(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	fake.setAppContentRights(appID, "USES_THIRD_PARTY_CONTENT")
	config := appContentRightsConfig(appID, "USES_THIRD_PARTY_CONTENT")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       appContentRightsAddress,
				ImportState:        true,
				ImportStateId:      appID,
				ImportStatePersist: true,
			},
			{
				Config:   config,
				PlanOnly: true,
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					if fake.appContent.updates != 0 {
						t.Errorf("expected import to send nothing, got %d updates", fake.appContent.updates)
					}
				},
			},
			{
				PreConfig:          func() { fake.setAppContentRights(appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  expectAppContentRights(fake, appID, "USES_THIRD_PARTY_CONTENT"),
			},
		},
	})
}

func TestAccAppContentRightsDeclaration_UndeclaredAppImportsAsNull(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})
	config := appContentRightsConfig(appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       appContentRightsAddress,
				ImportState:        true,
				ImportStateId:      appID,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["content_rights_declaration"] != "" {
						return fmt.Errorf("expected no declaration, got %+v", states)
					}
					return nil
				},
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  expectAppContentRights(fake, appID, "DOES_NOT_USE_THIRD_PARTY_CONTENT"),
			},
		},
	})
}

func TestAccAppContentRightsDeclaration_Errors(t *testing.T) {
	fake := setupFake(t)
	appID := fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appContentRightsConfig(appID, "MAYBE"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`USES_THIRD_PARTY_CONTENT`),
			},
			{
				Config:      appContentRightsConfig("APP-MISSING", "USES_THIRD_PARTY_CONTENT"),
				ExpectError: regexp.MustCompile(`no\s+app\s+with\s+the\s+ID`),
			},
			{
				Config:        appContentRightsConfig("APP-MISSING", "USES_THIRD_PARTY_CONTENT"),
				ResourceName:  appContentRightsAddress,
				ImportState:   true,
				ImportStateId: "APP-MISSING",
				ExpectError:   regexp.MustCompile(`no\s+app\s+with\s+the\s+ID`),
			},
		},
	})
}
