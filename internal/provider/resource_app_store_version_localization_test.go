package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const appStoreVersionLocalizationAddress = "appstoreconnect_app_store_version_localization.test"

func appStoreVersionLocalizationConfig(versionID, locale, body string) string {
	return testProviderConfig + fmt.Sprintf(`
resource "appstoreconnect_app_store_version_localization" "test" {
  app_store_version_id = %q
  locale               = %q
%s}
`, versionID, locale, body)
}

// seedEditableVersion seeds an app with one editable iOS version.
func seedEditableVersion(fake *fakeAppStoreConnect) (appID, versionID string) {
	appID = fake.addApp(appAttributes{Name: "Example App", BundleID: "com.example.app", PrimaryLocale: "en-US"})
	versionID = fake.addAppStoreVersion(appID, appStoreVersionAttributes{Platform: "IOS", VersionString: "1.1", AppVersionState: "PREPARE_FOR_SUBMISSION", CreatedDate: "2026-02-01T00:00:00Z"})
	return appID, versionID
}

func expectLocalizationUpdates(fake *fakeAppStoreConnect, want ...map[string]string) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		got := fake.appStoreVersions.localizationUpdates
		if len(got) != len(want) {
			return fmt.Errorf("expected %d updates, got %d: %+v", len(want), len(got), got)
		}
		for i := range want {
			if len(got[i]) != len(want[i]) {
				return fmt.Errorf("update %d: expected exactly %v to be sent, got %v", i, want[i], got[i])
			}
			for name, value := range want[i] {
				sent, ok := got[i][name]
				switch {
				case !ok:
					return fmt.Errorf("update %d: expected %s to be sent, got %v", i, name, got[i])
				case value == "<null>" && sent != nil:
					return fmt.Errorf("update %d: expected %s to be sent as null, got %q", i, name, *sent)
				case value != "<null>" && (sent == nil || *sent != value):
					return fmt.Errorf("update %d: expected %s=%q, got %v", i, name, value, sent)
				}
			}
		}
		fake.appStoreVersions.localizationUpdates = nil
		return nil
	}
}

func TestAccAppStoreVersionLocalization_CreateNew(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "en-US", Description: "English"})

	full := `
  description      = "Beschreibung"
  keywords         = "beispiel,spiel"
  promotional_text = "Neu"
  support_url      = "https://example.com/de/support"
`
	changed := `
  description      = "Neue Beschreibung"
  keywords         = "beispiel,spiel"
  promotional_text = ""
  support_url      = "https://example.com/de/support"
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if n := len(fake.appStoreVersions.localizations); n != 1 {
				return fmt.Errorf("expected only the en-US localization to remain, %d remain", n)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", full),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(appStoreVersionLocalizationAddress, "id"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "app_store_version_id", versionID),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "locale", "de-DE"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Beschreibung"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "keywords", "beispiel,spiel"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "promotional_text", "Neu"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "support_url", "https://example.com/de/support"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "marketing_url", ""),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "whats_new", ""),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if fake.appStoreVersions.localizationCreates != 1 {
							return fmt.Errorf("expected one create, got %d", fake.appStoreVersions.localizationCreates)
						}
						return nil
					},
					expectLocalizationUpdates(fake),
				),
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(appStoreVersionLocalizationAddress, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Neue Beschreibung"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "promotional_text", ""),
					expectLocalizationUpdates(fake, map[string]string{"description": "Neue Beschreibung", "promotionalText": "<null>"}),
				),
			},
			{
				ResourceName:      appStoreVersionLocalizationAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      appStoreVersionLocalizationAddress,
				ImportState:       true,
				ImportStateId:     versionID + "/de-DE",
				ImportStateVerify: true,
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "fr-FR", changed),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(appStoreVersionLocalizationAddress, plancheck.ResourceActionReplace),
					},
				},
				Check: resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "locale", "fr-FR"),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_CreateAdoptsExisting(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	existing := fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{
		Locale:      "de-DE",
		Description: "Copied from 1.0",
		Keywords:    "alt,kopiert",
		SupportURL:  "https://example.com/support",
		WhatsNew:    "Fehler behoben",
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `
  description = "Neu in 1.1"
  support_url = "https://example.com/support"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "id", existing),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Neu in 1.1"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "keywords", "alt,kopiert"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "whats_new", "Fehler behoben"),
					func(_ *terraform.State) error {
						fake.mu.Lock()
						defer fake.mu.Unlock()
						if fake.appStoreVersions.localizationCreates != 0 {
							return fmt.Errorf("expected the existing localization to be adopted without a create, got %d creates", fake.appStoreVersions.localizationCreates)
						}
						return nil
					},
					// The support URL already has the configured value, so only
					// the description is sent.
					expectLocalizationUpdates(fake, map[string]string{"description": "Neu in 1.1"}),
				),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_UnsetTextsAreNotManaged(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	id := fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "de-DE", Keywords: "alt", WhatsNew: "Fehler behoben"})

	withKeywords := `
  description = "Beschreibung"
  keywords    = "neu"
`
	withoutKeywords := `
  description = "Beschreibung 2"
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", withKeywords),
				Check:  expectLocalizationUpdates(fake, map[string]string{"description": "Beschreibung", "keywords": "neu"}),
			},
			{
				// A text changed outside Terraform that the configuration does not
				// set is no drift.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.appStoreVersions.localizations[id].attributes.WhatsNew = "Elsewhere"
				},
				Config:   appStoreVersionLocalizationConfig(versionID, "de-DE", withKeywords),
				PlanOnly: true,
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", withoutKeywords),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "keywords", "neu"),
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "whats_new", "Elsewhere"),
					expectLocalizationUpdates(fake, map[string]string{"description": "Beschreibung 2"}),
					func(_ *terraform.State) error {
						if a, _ := fake.appStoreVersionLocalization(id); a.Keywords != "neu" {
							return fmt.Errorf("expected the keywords left out of the configuration to stay, got %q", a.Keywords)
						}
						return nil
					},
				),
			},
			{
				// A configured text changed outside Terraform is drift.
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.appStoreVersions.localizations[id].attributes.Description = "Elsewhere"
				},
				Config:             appStoreVersionLocalizationConfig(versionID, "de-DE", withoutKeywords),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", withoutKeywords),
				Check:  expectLocalizationUpdates(fake, map[string]string{"description": "Beschreibung 2"}),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_PromotionalTextOnLiveVersion(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `
  description      = "Beschreibung"
  promotional_text = "Jetzt neu"
`),
			},
			{
				PreConfig: func() { fake.setAppStoreVersionState(versionID, "READY_FOR_DISTRIBUTION") },
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `
  description      = "Beschreibung"
  promotional_text = "Im Angebot"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "promotional_text", "Im Angebot"),
					expectLocalizationUpdates(fake, map[string]string{"promotionalText": "Im Angebot"}),
				),
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `
  description      = "Andere Beschreibung"
  promotional_text = "Im Angebot"
`),
				ExpectError: regexp.MustCompile(`(?s)App Store Version Localization Rejected.*can\s+not\s+be\s+edited\s+at\s+this\s+time`),
			},
			{
				// Destroying it once the version is live only forgets it.
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `
  description      = "Beschreibung"
  promotional_text = "Im Angebot"
`),
				Destroy: true,
				Check: func(_ *terraform.State) error {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					if n := len(fake.appStoreVersions.localizations); n != 1 {
						return fmt.Errorf("expected the localization of the live version to stay in App Store Connect, %d remain", n)
					}
					return nil
				},
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_DeleteRefusedIsForgotten(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	primary := fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: "en-US", Description: "English"})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if _, ok := fake.appStoreVersionLocalization(primary); !ok {
				return fmt.Errorf("expected the primary locale's localization to stay in App Store Connect")
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.appStoreVersions.localizationDeletes != 0 {
				return fmt.Errorf("expected no localization to be deleted, got %d", fake.appStoreVersions.localizationDeletes)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "en-US", `  description = "English"`+"\n"),
				Check:  resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "id", primary),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_DeleteIsIdempotent(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				Check: func(_ *terraform.State) error {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					fake.deleteReportsNotFound = true
					return nil
				},
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_DeletedOutOfBand(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	config := appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					clear(fake.appStoreVersions.localizations)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Beschreibung"),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_CreateAdoptsLocalizationAfterServerError(t *testing.T) {
	fastCreateRetries(t)
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	fake.createFailure = createFailsAfterPersisting

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				Check: func(s *terraform.State) error {
					fake.mu.Lock()
					defer fake.mu.Unlock()
					if n := len(fake.appStoreVersions.localizations); n != 1 {
						return fmt.Errorf("expected the failed create to leave exactly one localization, got %d", n)
					}
					if n := fake.appStoreVersions.localizationCreates; n != 1 {
						return fmt.Errorf("expected the persisted create to be adopted without a second POST, got %d POSTs", n)
					}
					id := s.RootModule().Resources[appStoreVersionLocalizationAddress].Primary.ID
					if localization, ok := fake.appStoreVersions.localizations[id]; !ok || localization.attributes.Description != "Beschreibung" {
						return fmt.Errorf("expected state to adopt the localization the failed create persisted, got %q", id)
					}
					return nil
				},
			},
		},
	})
}

// fastCreateRetries removes the waits between the attempts of a create.
func fastCreateRetries(t *testing.T) {
	t.Helper()
	saved := createRetryDelays
	createRetryDelays = make([]time.Duration, len(saved))
	t.Cleanup(func() { createRetryDelays = saved })
}

func expectLocalizationCreates(fake *fakeAppStoreConnect, want int) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if got := fake.appStoreVersions.localizationCreates; got != want {
			return fmt.Errorf("expected %d create requests to reach App Store Connect, got %d", want, got)
		}
		return nil
	}
}

func expectNoPendingFaults(fake *fakeAppStoreConnect) resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if n := len(fake.faults); n != 0 {
			return fmt.Errorf("expected every injected failure to have been hit, %d left", n)
		}
		return nil
	}
}

func TestAccAppStoreVersionLocalization_CreateRetriesAfterServerErrorWhenNothingWasCreated(t *testing.T) {
	fastCreateRetries(t)
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	fake.createFailure = createFailsBeforePersisting

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Beschreibung"),
					expectLocalizationCreates(fake, 2),
					expectLocalizationUpdates(fake),
				),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_CreateRetriesRateLimit(t *testing.T) {
	fastCreateRetries(t)
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	fake.failRequest("POST", "/appStoreVersionLocalizations", 0, http.StatusTooManyRequests)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Beschreibung"),
					expectLocalizationCreates(fake, 1),
					expectNoPendingFaults(fake),
				),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_CreateGivesUpAfterFourServerErrors(t *testing.T) {
	fastCreateRetries(t)
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	for range len(createRetryDelays) + 1 {
		fake.failRequest("POST", "/appStoreVersionLocalizations", 0, http.StatusInternalServerError)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				ExpectError: regexp.MustCompile(`HTTP\s+500:\s+UNEXPECTED_ERROR`),
			},
		},
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			expectLocalizationCreates(fake, 0),
			expectNoPendingFaults(fake),
		),
	})
}

func TestAccAppStoreVersionLocalization_CreateDoesNotRetryClientErrors(t *testing.T) {
	fastCreateRetries(t)
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	fake.failRequest("POST", "/appStoreVersionLocalizations", 0, http.StatusBadRequest)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				ExpectError: regexp.MustCompile(`HTTP\s+400:\s+UNEXPECTED_ERROR`),
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if fake.appStoreVersions.localizationCreates != 0 || len(fake.appStoreVersions.localizations) != 0 {
				return fmt.Errorf("expected the rejected create not to be tried again, %d creates reached App Store Connect", fake.appStoreVersions.localizationCreates)
			}
			return nil
		},
	})
}

// setupRetryingFake backs the provider with the client the provider uses
// outside tests, which retries reads, updates and deletes, with its waits cut
// to a millisecond.
func setupRetryingFake(t *testing.T) *fakeAppStoreConnect {
	t.Helper()
	credentials, _ := newTestCredentials(t)
	fake := newFakeAppStoreConnect(credentials)
	server := httptest.NewServer(fake.handler())
	t.Cleanup(server.Close)
	tokens := newTokenSource(credentials)
	httpClient := newRetryableClient(tokens)
	retrying := httpClient.Transport.(methodTaggingTransport).next.(*retryablehttp.RoundTripper).Client
	retrying.RetryWaitMin, retrying.RetryWaitMax = time.Millisecond, time.Millisecond
	testAPIClient = newAPIClient(server.URL, httpClient, tokens)
	t.Cleanup(func() { testAPIClient = nil })
	return fake
}

func TestAccAppStoreVersionLocalization_UpdateRetriesServerErrors(t *testing.T) {
	fake := setupRetryingFake(t)
	_, versionID := seedEditableVersion(fake)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n")},
			{
				PreConfig: func() {
					fake.failRequest("PATCH", "/appStoreVersionLocalizations/", 0, http.StatusInternalServerError)
					fake.failRequest("PATCH", "/appStoreVersionLocalizations/", 0, http.StatusInternalServerError)
				},
				Config:           appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Neue Beschreibung"`+"\n"),
				ConfigPlanChecks: expectUpdateInPlace(appStoreVersionLocalizationAddress),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(appStoreVersionLocalizationAddress, "description", "Neue Beschreibung"),
					expectLocalizationUpdates(fake, map[string]string{"description": "Neue Beschreibung"}),
					expectNoPendingFaults(fake),
				),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_UpdateDoesNotRetryClientErrors(t *testing.T) {
	fake := setupRetryingFake(t)
	_, versionID := seedEditableVersion(fake)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n")},
			{
				PreConfig: func() {
					fake.failRequest("PATCH", "/appStoreVersionLocalizations/", 0, http.StatusBadRequest)
				},
				Config:      appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Neue Beschreibung"`+"\n"),
				ExpectError: regexp.MustCompile(`HTTP\s+400:\s+UNEXPECTED_ERROR`),
				Check:       expectLocalizationUpdates(fake),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_DeleteRetriesServerErrors(t *testing.T) {
	fake := setupRetryingFake(t)
	_, versionID := seedEditableVersion(fake)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: appStoreVersionLocalizationConfig(versionID, "de-DE", `  description = "Beschreibung"`+"\n"),
				Check: func(_ *terraform.State) error {
					fake.failRequest("DELETE", "/appStoreVersionLocalizations/", 0, http.StatusServiceUnavailable)
					return nil
				},
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if n := len(fake.appStoreVersions.localizations); n != 0 || len(fake.faults) != 0 {
				return fmt.Errorf("expected the delete to be retried after the 503, %d localizations and %d failures left", n, len(fake.faults))
			}
			return nil
		},
	})
}

func TestAccAppStoreVersionLocalization_UnknownVersion(t *testing.T) {
	setupFake(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      appStoreVersionLocalizationConfig("ASV-MISSING", "de-DE", `  description = "Beschreibung"`+"\n"),
				ExpectError: regexp.MustCompile(`App\s+Store\s+Version\s+Not\s+Found`),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_ImportByVersionAndLocale(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)
	for _, locale := range []string{"de-DE", "fr-FR", "en-GB"} {
		fake.addAppStoreVersionLocalization(versionID, appStoreVersionLocalizationAttributes{Locale: locale, Description: "Example"})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             appStoreVersionLocalizationConfig(versionID, "en-GB", `  description = "Example"`+"\n"),
				ResourceName:       appStoreVersionLocalizationAddress,
				ImportState:        true,
				ImportStateId:      versionID + "/en-GB",
				ImportStatePersist: true,
			},
			{
				Config: appStoreVersionLocalizationConfig(versionID, "en-GB", `  description = "Example"`+"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:  appStoreVersionLocalizationAddress,
				ImportState:   true,
				ImportStateId: versionID + "/en",
				ExpectError:   regexp.MustCompile(`has\s+no\s+localization\s+for\s+the\s+locale\s+"en"`),
			},
			{
				ResourceName:  appStoreVersionLocalizationAddress,
				ImportState:   true,
				ImportStateId: versionID + "/",
				ExpectError:   regexp.MustCompile(`expected\s+an\s+App\s+Store\s+version\s+localization\s+ID\s+or\s+<app_store_version_id>/<locale>`),
			},
		},
	})
}

func TestAccAppStoreVersionLocalization_ConfigValidation(t *testing.T) {
	fake := setupFake(t)
	_, versionID := seedEditableVersion(fake)

	// Lengths count characters, except for keywords, which App Store Connect
	// limits in bytes.
	longest := fmt.Sprintf(`
  description      = %q
  whats_new        = %q
  promotional_text = %q
  keywords         = %q
`, strings.Repeat("ä", 4000), strings.Repeat("ü", 4000), strings.Repeat("ö", 170), strings.Repeat("k", 100))
	steps := []resource.TestStep{
		{
			Config:             appStoreVersionLocalizationConfig(versionID, "de-DE", longest),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
	}
	for attribute, value := range map[string]string{
		"description":      strings.Repeat("a", 4001),
		"whats_new":        strings.Repeat("a", 4001),
		"promotional_text": strings.Repeat("a", 171),
		"keywords":         strings.Repeat("ä", 51),
	} {
		steps = append(steps, resource.TestStep{
			Config:      appStoreVersionLocalizationConfig(versionID, "de-DE", fmt.Sprintf("  %s = %q\n", attribute, value)),
			ExpectError: regexp.MustCompile(`(?s)Invalid\s+Attribute\s+Value\s+Length.*Attribute\s+` + attribute + `\s`),
		})
	}
	steps = append(steps,
		resource.TestStep{
			Config:      appStoreVersionLocalizationConfig(versionID, "", ""),
			ExpectError: regexp.MustCompile(`(?s)locale.*at least 1`),
		},
		resource.TestStep{
			Config:      appStoreVersionLocalizationConfig("", "de-DE", ""),
			ExpectError: regexp.MustCompile(`(?s)app_store_version_id.*at least 1`),
		},
	)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
	})
}

func TestParseAppStoreVersionLocalizationImportID(t *testing.T) {
	for raw, want := range map[string]appStoreVersionLocalizationImportID{
		"ASVL1":                                {id: "ASVL1"},
		"0b0c8e0a-1f9d-4b4e-9f4e-1a2b3c4d5e6f": {id: "0b0c8e0a-1f9d-4b4e-9f4e-1a2b3c4d5e6f"},
		"ASV1/en-US":                           {versionID: "ASV1", locale: "en-US"},
		"ASV1/zh-Hans":                         {versionID: "ASV1", locale: "zh-Hans"},
	} {
		got, err := parseAppStoreVersionLocalizationImportID(raw)
		if err != nil || got != want || got.String() != raw {
			t.Fatalf("parsing %q: expected %+v, got %+v (%v)", raw, want, got, err)
		}
	}
	for _, raw := range []string{"", "/en-US", "ASV1/", "ASV1/en-US/x"} {
		if _, err := parseAppStoreVersionLocalizationImportID(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
}
