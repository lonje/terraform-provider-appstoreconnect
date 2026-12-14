data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

# The app shows third-party content, such as music licensed under CC BY.
resource "appstoreconnect_app_content_rights_declaration" "example" {
  app_id                     = data.appstoreconnect_app.example.id
  content_rights_declaration = "USES_THIRD_PARTY_CONTENT"
}
