data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

data "appstoreconnect_app_store_version" "ios" {
  app_id   = data.appstoreconnect_app.example.id
  platform = "IOS"
}

resource "appstoreconnect_app_store_version_localization" "en_us" {
  app_store_version_id = data.appstoreconnect_app_store_version.ios.id
  locale               = "en-US"
}

# The 6.3" iPhone screenshots of the en-US page, in this order.
resource "appstoreconnect_app_screenshot_placements" "iphone_en_us" {
  app_store_version_localization_id = appstoreconnect_app_store_version_localization.en_us.id
  placement_group                   = "IPHONE_DYNAMIC_ISLAND_MEDIUM_PROFILE"
  images = [
    for file in ["01-play.png", "02-levels.png", "03-shop.png"] : {
      file     = "${path.module}/screenshots/en-US/iphone/${file}"
      checksum = filemd5("${path.module}/screenshots/en-US/iphone/${file}")
    }
  ]
}
