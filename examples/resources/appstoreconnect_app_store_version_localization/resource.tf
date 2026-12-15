data "appstoreconnect_app" "example" {
  bundle_id = "com.example.app"
}

data "appstoreconnect_app_store_version" "ios" {
  app_id   = data.appstoreconnect_app.example.id
  platform = "IOS"
}

resource "appstoreconnect_app_store_version_localization" "de_de" {
  app_store_version_id = data.appstoreconnect_app_store_version.ios.id
  locale               = "de-DE"
  description          = "Eine Beispiel-App, die zeigt, wie es geht."
  keywords             = "beispiel,app,demo"
  promotional_text     = "Jetzt mit neuen Beispielen."
  support_url          = "https://example.com/de/support"
  whats_new            = "Fehlerbehebungen und Verbesserungen."
}
