data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

data "appstoreconnect_build" "example" {
  app_id         = data.appstoreconnect_app.example.id
  platform       = "IOS"
  version_string = "1.2.0"
  build_number   = "42"
}

resource "appstoreconnect_app_store_version" "ios" {
  app_id         = data.appstoreconnect_app.example.id
  platform       = "IOS"
  version_string = "1.2.0"
  build_id       = data.appstoreconnect_build.example.id
  copyright      = "2026 Example Inc."
  release_type   = "AFTER_APPROVAL"

  lifecycle {
    prevent_destroy = true
  }
}
