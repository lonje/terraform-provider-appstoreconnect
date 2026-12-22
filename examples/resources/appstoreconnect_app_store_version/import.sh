# By App Store version ID.
terraform import appstoreconnect_app_store_version.ios 00000000-0000-0000-0000-000000000000

# By app ID, platform and version number.
terraform import appstoreconnect_app_store_version.ios "1234567890/IOS/1.2.0"
