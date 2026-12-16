package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.ProviderWithActions = (*appStoreConnectProvider)(nil)

type uploadConfig struct {
	client        *apiClient
	issuer, keyID string
}
type uploadIPA struct{ cfg *uploadConfig }
type uploadInput struct {
	App      types.String `tfsdk:"app_id"`
	File     types.String `tfsdk:"file"`
	SHA      types.String `tfsdk:"sha256"`
	Build    types.String `tfsdk:"build_number"`
	Version  types.String `tfsdk:"version"`
	Platform types.String `tfsdk:"platform"`
}

func (*appStoreConnectProvider) Actions(context.Context) []func() action.Action {
	return []func() action.Action{func() action.Action { return &uploadIPA{} }}
}

func (*uploadIPA) Metadata(_ context.Context, r action.MetadataRequest, s *action.MetadataResponse) {
	s.TypeName = r.ProviderTypeName + "_upload_ipa"
}

func (*uploadIPA) Schema(_ context.Context, _ action.SchemaRequest, s *action.SchemaResponse) {
	s.Schema = schema.Schema{Description: "Explicitly deliver one signed IPA with Xcode altool. No release or review submission. Requires APP_STORE_CONNECT_KEY_FILE.", Attributes: map[string]schema.Attribute{}}
	for k, d := range map[string]string{"file": "Local IPA path", "app_id": "Numeric Apple app ID", "sha256": "Expected SHA-256 digest", "version": "Marketing version", "build_number": "CFBundleVersion", "platform": "IOS, TV_OS or VISION_OS"} {
		s.Schema.Attributes[k] = schema.StringAttribute{Required: true, Description: d}
	}
}

func (a *uploadIPA) Configure(_ context.Context, r action.ConfigureRequest, s *action.ConfigureResponse) {
	if r.ProviderData == nil {
		return
	}
	var ok bool
	a.cfg, ok = r.ProviderData.(*uploadConfig)
	if !ok {
		s.Diagnostics.AddError("Invalid upload configuration", "Expected App Store Connect credentials.")
	}
}

func (a *uploadIPA) Invoke(ctx context.Context, r action.InvokeRequest, s *action.InvokeResponse) {
	var v uploadInput
	s.Diagnostics.Append(r.Config.Get(ctx, &v)...)
	if s.Diagnostics.HasError() {
		return
	}
	if err := a.deliver(ctx, v); err != nil {
		s.Diagnostics.AddError("IPA delivery failed", err.Error())
	}
}

type ipaInfo struct {
	Bundle    string   `json:"CFBundleIdentifier"`
	Version   string   `json:"CFBundleShortVersionString"`
	Build     string   `json:"CFBundleVersion"`
	Platforms []string `json:"CFBundleSupportedPlatforms"`
}

func readIPA(ctx context.Context, file, digest string) (ipaInfo, error) {
	var info ipaInfo
	f, err := os.Open(file)
	if err != nil {
		return info, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return info, err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return info, fmt.Errorf("IPA SHA-256 mismatch")
	}
	z, err := zip.NewReader(f, n)
	if err != nil {
		return info, err
	}
	var plist *zip.File
	for _, entry := range z.File {
		if ok, _ := filepath.Match("Payload/*.app/Info.plist", entry.Name); ok {
			if plist != nil {
				return info, fmt.Errorf("multiple app bundles")
			}
			plist = entry
		}
	}
	if plist == nil {
		return info, fmt.Errorf("missing app Info.plist")
	}
	rc, err := plist.Open()
	if err != nil {
		return info, err
	}
	defer rc.Close()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = io.LimitReader(rc, 4<<20)
	raw, err := cmd.Output()
	if err != nil {
		return info, fmt.Errorf("invalid Info.plist: %w", err)
	}
	err = json.Unmarshal(raw, &info)
	return info, err
}

func (a *uploadIPA) preflight(ctx context.Context, v uploadInput, info ipaInfo) (string, error) {
	platform := map[string][2]string{"IOS": {"iPhoneOS", "ios"}, "VISION_OS": {"XROS", "visionos"}, "TV_OS": {"AppleTVOS", "appletvos"}}[v.Platform.ValueString()]
	id := v.App.ValueString()
	if !regexp.MustCompile("^[0-9]+$").MatchString(id) || platform[0] == "" || len(info.Platforms) != 1 || info.Platforms[0] != platform[0] || info.Version != v.Version.ValueString() || info.Build != v.Build.ValueString() || info.Build == "" || info.Bundle == "" {
		return "", fmt.Errorf("invalid app ID or IPA platform, version or build mismatch")
	}
	var app struct {
		Data struct{ Attributes struct{ BundleID string } }
	}
	if err := a.cfg.client.get(ctx, "/v1/apps/"+id, nil, &app); err != nil {
		return "", err
	}
	if app.Data.Attributes.BundleID != info.Bundle {
		return "", fmt.Errorf("Apple app and IPA bundle identifiers differ")
	}
	var result struct{ Data []json.RawMessage }
	if err := a.cfg.client.get(ctx, "/v1/builds", url.Values{"filter[app]": {id}, "filter[version]": {info.Build}, "limit": {"1"}}, &result); err != nil {
		return "", err
	}
	if result.Data == nil || len(result.Data) > 0 {
		return "", fmt.Errorf("cannot confirm build number %s is unused for app %s", info.Build, id)
	}
	// A delivery may take several minutes to appear in /builds.
	type delivery struct {
		Attributes struct {
			Build string `json:"cfBundleVersion"`
		}
	}
	uploads, err := listAll[delivery](ctx, a.cfg.client, "/v1/apps/"+id+"/buildUploads", nil)
	if err != nil {
		return "", err
	}
	for _, upload := range uploads {
		if upload.Attributes.Build == info.Build {
			return "", fmt.Errorf("Apple already has a delivery for build %s of app %s", info.Build, id)
		}
	}
	return platform[1], nil
}

func (a *uploadIPA) deliver(ctx context.Context, v uploadInput) error {
	if a.cfg == nil {
		return fmt.Errorf("missing provider configuration")
	}
	key := os.Getenv("APP_STORE_CONNECT_KEY_FILE")
	if filepath.Base(key) != "AuthKey_"+a.cfg.keyID+".p8" {
		return fmt.Errorf("set APP_STORE_CONNECT_KEY_FILE to the configured AuthKey_<id>.p8")
	}
	if _, err := os.Stat(key); err != nil {
		return err
	}
	file, err := filepath.Abs(v.File.ValueString())
	if err != nil {
		return err
	}
	info, err := readIPA(ctx, file, v.SHA.ValueString())
	if err != nil {
		return err
	}
	kind, err := a.preflight(ctx, v, info)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/xcrun", "altool", "--upload-app", "-f", file, "-t", kind, "--apiKey", a.cfg.keyID, "--apiIssuer", a.cfg.issuer)
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "APP_STORE_CONNECT_PRIVATE_KEY=") && !strings.HasPrefix(env, "API_PRIVATE_KEYS_DIR=") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Env = append(cmd.Env, "API_PRIVATE_KEYS_DIR="+filepath.Dir(key))
	output, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(output, []byte("UPLOAD SUCCEEDED")) {
		return fmt.Errorf("altool did not confirm delivery. Check App Store Connect before retrying")
	}
	return nil
}
