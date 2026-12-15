data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

# The iOS version being prepared for the next release.
data "appstoreconnect_app_store_version" "ios" {
  app_id        = data.appstoreconnect_app.example.id
  platform      = "IOS"
  editable_only = true
}
