data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

data "appstoreconnect_build" "example" {
  app_id         = data.appstoreconnect_app.example.id
  platform       = "IOS"
  version_string = "1.2.0"
  build_number   = "42"
}
