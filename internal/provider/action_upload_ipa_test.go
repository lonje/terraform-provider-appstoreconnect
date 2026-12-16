package provider

import (
	"context"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUploadIPAPreflight(t *testing.T) {
	for _, tt := range []struct {
		name, platform, bundle, build, builds string
		want                                  bool
	}{
		{"ok", "XROS", "com.example.test", "5", "[]", true},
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
					if tt.name == "processing" {
						w.Write([]byte(`{"data":[{"attributes":{"cfBundleVersion":"5"}}]}`))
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
