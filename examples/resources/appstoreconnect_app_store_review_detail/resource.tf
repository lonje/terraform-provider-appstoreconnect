resource "appstoreconnect_app_store_review_detail" "ios" {
  app_store_version_id = appstoreconnect_app_store_version.ios.id
  contact_first_name   = "Ada"
  contact_last_name    = "Lovelace"
  contact_phone        = "+15555550100"
  contact_email        = "review@example.com"
  notes                = "No sign-in is needed. Open the library and pick any item."
}
