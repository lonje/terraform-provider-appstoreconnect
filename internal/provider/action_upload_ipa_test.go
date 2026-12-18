package provider

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadIPAPreflight(t *testing.T) {
	t.Setenv("APP_STORE_CONNECT_EMPTY_UPLOAD_ID", "reservation")
	for _, tt := range []struct {
		name, platform, bundle, build, builds string
		want                                  bool
	}{
		{"ok", "XROS", "com.example.test", "5", "[]", true},
		{"reserved", "XROS", "com.example.test", "5", "[]", true},
		{"started", "XROS", "com.example.test", "5", "[]", false},
		{"processing", "XROS", "com.example.test", "5", "[]", false},
		{"duplicate", "XROS", "com.example.test", "5", "[{}]", false},
		{"unknown", "XROS", "com.example.test", "5", "null", false},
		{"platform", "iPhoneOS", "com.example.test", "5", "[]", false},
		{"bundle", "XROS", "com.example.other", "5", "[]", false},
		{"build", "XROS", "com.example.test", "4", "[]", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error(r.Method)
				}
				switch r.URL.Path {
				case "/v1/apps/123":
					w.Write([]byte(`{"data":{"attributes":{"bundleId":"com.example.test"}}}`))
				case "/v1/apps/123/buildUploads":
					if tt.name == "reserved" || tt.name == "started" {
						w.Write([]byte(`{"data":[{"id":"reservation","attributes":{"cfBundleVersion":"5","cfBundleShortVersionString":"1.0","platform":"VISION_OS","state":{"state":"AWAITING_UPLOAD"}}}]}`))
					} else if tt.name == "processing" {
						w.Write([]byte(`{"data":[{"attributes":{"cfBundleVersion":"5"}}]}`))
					} else {
						w.Write([]byte(`{"data":[]}`))
					}
				case "/v1/buildUploads/reservation/buildUploadFiles":
					if tt.name == "started" {
						w.Write([]byte(`{"data":[{}]}`))
					} else {
						w.Write([]byte(`{"data":[]}`))
					}
				case "/v1/builds":
					if r.URL.Query().Get("filter[app]") != "123" || r.URL.Query().Get("filter[version]") != "5" {
						t.Error(r.URL)
					}
					w.Write([]byte(`{"data":` + tt.builds + `}`))
				default:
					t.Error(r.URL)
				}
			}))
			defer s.Close()
			creds, _ := newTestCredentials(t)
			a := uploadIPA{cfg: &uploadConfig{client: newAPIClient(s.URL, s.Client(), newTokenSource(creds))}}
			v := uploadInput{App: types.StringValue("123"), Build: types.StringValue("5"), Version: types.StringValue("1.0"), Platform: types.StringValue("VISION_OS")}
			kind, err := a.preflight(context.Background(), v, ipaInfo{Bundle: tt.bundle, Version: "1.0", Build: tt.build, Platforms: []string{tt.platform}})
			if (err == nil) != tt.want || (tt.want && kind != "visionos") {
				t.Fatalf("got %q %v", kind, err)
			}
		})
	}
}

func TestUploadPreflightMacOS(t *testing.T) {
	t.Setenv("APP_STORE_CONNECT_EMPTY_UPLOAD_ID", "reservation")
	for _, tt := range []struct {
		name      string
		platforms []string
		upload    string
		files     string
		want      bool
	}{
		{"ok", []string{"MacOSX"}, "", "", true},
		{"undeclared", nil, "", "", true},
		{"reserved", []string{"MacOSX"}, "MAC_OS", "[]", true},
		{"ios delivered", []string{"MacOSX"}, "IOS", "", true},
		{"mac delivered", []string{"MacOSX"}, "MAC_OS", "", false},
		{"started", []string{"MacOSX"}, "MAC_OS", "[{}]", false},
		{"other platform reservation", []string{"MacOSX"}, "IOS", "[]", false},
		{"ios plist", []string{"iPhoneOS"}, "", "", false},
		{"two platforms", []string{"MacOSX", "iPhoneOS"}, "", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/apps/123":
					w.Write([]byte(`{"data":{"attributes":{"bundleId":"com.example.test"}}}`))
				case "/v1/apps/123/buildUploads":
					if tt.upload != "" && tt.files == "" {
						w.Write([]byte(`{"data":[{"id":"prior","attributes":{"cfBundleVersion":"5","platform":"` + tt.upload + `","state":{"state":"COMPLETE"}}}]}`))
					} else if tt.upload != "" {
						w.Write([]byte(`{"data":[{"id":"reservation","attributes":{"cfBundleVersion":"5","cfBundleShortVersionString":"1.0","platform":"` + tt.upload + `","state":{"state":"AWAITING_UPLOAD"}}}]}`))
					} else {
						w.Write([]byte(`{"data":[]}`))
					}
				case "/v1/buildUploads/reservation/buildUploadFiles":
					w.Write([]byte(`{"data":` + tt.files + `}`))
				case "/v1/builds":
					if r.URL.Query().Get("filter[preReleaseVersion.platform]") != "MAC_OS" {
						t.Error(r.URL)
					}
					w.Write([]byte(`{"data":[]}`))
				default:
					t.Error(r.URL)
				}
			}))
			defer s.Close()
			creds, _ := newTestCredentials(t)
			a := uploadIPA{cfg: &uploadConfig{client: newAPIClient(s.URL, s.Client(), newTokenSource(creds))}}
			v := uploadInput{App: types.StringValue("123"), Build: types.StringValue("5"), Version: types.StringValue("1.0"), Platform: types.StringValue("MAC_OS")}
			kind, err := a.preflight(context.Background(), v, ipaInfo{Bundle: "com.example.test", Version: "1.0", Build: "5", Platforms: tt.platforms})
			if (err == nil) != tt.want || (tt.want && kind != "macos") {
				t.Fatalf("got %q %v", kind, err)
			}
		})
	}
}

func TestUploadPackageKind(t *testing.T) {
	for _, tt := range []struct {
		platform, file string
		pkg, ok        bool
	}{
		{"MAC_OS", "/x/Game.pkg", true, true},
		{"MAC_OS", "/x/Game.PKG", true, true},
		{"MAC_OS", "/x/Game.ipa", false, false},
		{"IOS", "/x/Game.ipa", false, true},
		{"VISION_OS", "/x/Game.pkg", false, false},
		{"TV_OS", "/x/Game.zip", false, false},
	} {
		pkg, err := packageIsPKG(tt.platform, tt.file)
		if pkg != tt.pkg || (err == nil) != tt.ok {
			t.Errorf("%s %s: got %v %v", tt.platform, tt.file, pkg, err)
		}
	}
}

// fakePkgutil stands in for /usr/sbin/pkgutil: the signature report comes from
// FAKE_PKG_SIGNATURE and the expanded tree from FAKE_PKG_LAYOUT.
const fakePkgutil = `#!/bin/sh
plist() {
	mkdir -p "$1/Contents"
	cat > "$1/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.example.test</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>CFBundleVersion</key><string>42</string>
<key>CFBundleSupportedPlatforms</key><array><string>MacOSX</string></array>
</dict></plist>
PLIST
}
case "$1" in
--check-signature)
	case "$FAKE_PKG_SIGNATURE" in
	store) printf 'Package "x":\n   Status: signed by a certificate trusted by macOS\n   Certificate Chain:\n    1. 3rd Party Mac Developer Installer: Example (TEAM)\n' ;;
	distribution) printf '   Status: signed by a certificate trusted by macOS\n   Certificate Chain:\n    1. Mac Installer Distribution: Example (TEAM)\n' ;;
	developerid) printf '   Status: signed by a developer certificate issued by Apple for distribution\n   Certificate Chain:\n    1. Developer ID Installer: Example (TEAM)\n' ;;
	*) printf '   Status: no signature\n'; exit 1 ;;
	esac ;;
--expand-full)
	[ -e "$3" ] && exit 1
	mkdir -p "$3/Game.pkg/Payload"
	case "$FAKE_PKG_LAYOUT" in
	one) plist "$3/Game.pkg/Payload/Game.app" ;;
	nested) plist "$3/Game.pkg/Payload/Game.app"; plist "$3/Game.pkg/Payload/Game.app/Contents/Library/LoginItems/Helper.app" ;;
	two) plist "$3/Game.pkg/Payload/Game.app"; plist "$3/Game.pkg/Payload/Other.app" ;;
	symlink) mkdir -p "$3/Game.pkg/Payload/Game.app/Contents"; ln -s /etc/hosts "$3/Game.pkg/Payload/Game.app/Contents/Info.plist" ;;
	esac ;;
*) exit 2 ;;
esac
`

func TestUploadReadPKG(t *testing.T) {
	if _, err := os.Stat("/usr/bin/plutil"); err != nil {
		t.Skip("needs macOS plutil")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "pkgutil")
	if err := os.WriteFile(tool, []byte(fakePkgutil), 0o755); err != nil {
		t.Fatal(err)
	}
	old := pkgutilPath
	pkgutilPath = tool
	t.Cleanup(func() { pkgutilPath = old })
	file := filepath.Join(dir, "Game.pkg")
	if err := os.WriteFile(file, []byte("package bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("package bytes")))
	for _, tt := range []struct {
		name, signature, layout, digest string
		want                            bool
	}{
		{"ok", "store", "one", digest, true},
		{"distribution certificate", "distribution", "one", digest, true},
		{"nested helper", "store", "nested", digest, true},
		{"digest", "store", "one", strings.Repeat("0", 64), false},
		{"unsigned", "none", "one", digest, false},
		{"developer id", "developerid", "one", digest, false},
		{"two apps", "store", "two", digest, false},
		{"no app", "store", "none", digest, false},
		{"symlinked plist", "store", "symlink", digest, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FAKE_PKG_SIGNATURE", tt.signature)
			t.Setenv("FAKE_PKG_LAYOUT", tt.layout)
			info, err := readPKG(context.Background(), file, tt.digest)
			if (err == nil) != tt.want {
				t.Fatalf("got %+v %v", info, err)
			}
			if tt.want && (info.Bundle != "com.example.test" || info.Version != "1.2.3" || info.Build != "42" || len(info.Platforms) != 1 || info.Platforms[0] != "MacOSX") {
				t.Fatalf("got %+v", info)
			}
		})
	}
}
