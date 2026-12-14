data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

# A free app.
resource "appstoreconnect_app_price_schedule" "example" {
  app_id         = data.appstoreconnect_app.example.id
  base_territory = "USA"
  customer_price = "0"
}
