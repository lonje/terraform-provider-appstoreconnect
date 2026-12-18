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
	s.Schema = schema.Schema{Description: "Explicitly deliver one signed IPA, or one signed Mac App Store installer package, with Xcode altool. No release or review submission. Requires APP_STORE_CONNECT_KEY_FILE.", Attributes: map[string]schema.Attribute{}}
	for k, d := range map[string]string{"file": "Local .ipa path, or .pkg path for MAC_OS", "app_id": "Numeric Apple app ID", "sha256": "Expected SHA-256 digest", "version": "Marketing version", "build_number": "CFBundleVersion", "platform": "IOS, TV_OS, VISION_OS (.ipa) or MAC_OS (.pkg)"} {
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
		s.Diagnostics.AddError("App Store delivery failed", err.Error())
	}
}

type ipaInfo struct {
	Bundle    string   `json:"CFBundleIdentifier"`
	Version   string   `json:"CFBundleShortVersionString"`
	Build     string   `json:"CFBundleVersion"`
	Platforms []string `json:"CFBundleSupportedPlatforms"`
}

func checkDigest(f *os.File, digest string) (int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return 0, fmt.Errorf("package SHA-256 mismatch")
	}
	return n, nil
}

func readIPA(ctx context.Context, file, digest string) (ipaInfo, error) {
	var info ipaInfo
	f, err := os.Open(file)
	if err != nil {
		return info, err
	}
	defer f.Close()
	n, err := checkDigest(f, digest)
	if err != nil {
		return info, err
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
	return parsePlist(ctx, rc)
}

func parsePlist(ctx context.Context, r io.Reader) (ipaInfo, error) {
	var info ipaInfo
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = io.LimitReader(r, 4<<20)
	raw, err := cmd.Output()
	if err != nil {
		return info, fmt.Errorf("invalid Info.plist: %w", err)
	}
	err = json.Unmarshal(raw, &info)
	return info, err
}

// pkgutilPath is a variable only so tests can stand in for pkgutil.
var pkgutilPath = "/usr/sbin/pkgutil"

// Mac App Store packages are signed with a Mac Installer Distribution
// (formerly 3rd Party Mac Developer Installer) certificate.
var storeInstallerCert = regexp.MustCompile(`(?m)^\s*1\. (3rd Party Mac Developer Installer|Mac Installer Distribution): `)

func readPKG(ctx context.Context, file, digest string) (ipaInfo, error) {
	var info ipaInfo
	f, err := os.Open(file)
	if err != nil {
		return info, err
	}
	_, err = checkDigest(f, digest)
	f.Close()
	if err != nil {
		return info, err
	}
	out, err := exec.CommandContext(ctx, pkgutilPath, "--check-signature", file).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("Status: signed by")) || !storeInstallerCert.Match(out) {
		return info, fmt.Errorf("package is not signed with a Mac App Store installer certificate")
	}
	tmp, err := os.MkdirTemp("", "appstoreconnect-pkg-")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "expanded")
	if out, err := exec.CommandContext(ctx, pkgutilPath, "--expand-full", file, root).CombinedOutput(); err != nil {
		return info, fmt.Errorf("cannot expand package: %w: %s", err, bytes.TrimSpace(out))
	}
	// The top-level app bundles in the component payloads; apps nested in an
	// app (helpers, login items) are skipped, and symlinks are not followed.
	var plists []string
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasSuffix(d.Name(), ".app") {
			plists = append(plists, filepath.Join(path, "Contents", "Info.plist"))
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return info, err
	}
	if len(plists) != 1 {
		return info, fmt.Errorf("package must contain exactly one app bundle, found %d", len(plists))
	}
	if st, err := os.Lstat(plists[0]); err != nil || !st.Mode().IsRegular() {
		return info, fmt.Errorf("missing app Info.plist")
	}
	pf, err := os.Open(plists[0])
	if err != nil {
		return info, err
	}
	defer pf.Close()
	return parsePlist(ctx, pf)
}

// packageIsPKG checks that the file type fits the platform: .pkg for MAC_OS
// only, .ipa for every other platform.
func packageIsPKG(platform, file string) (bool, error) {
	ext := strings.ToLower(filepath.Ext(file))
	switch {
	case platform == "MAC_OS" && ext == ".pkg":
		return true, nil
	case platform != "MAC_OS" && ext == ".ipa":
		return false, nil
	}
	return false, fmt.Errorf("platform %s needs a %s file", platform, map[bool]string{true: ".pkg", false: ".ipa"}[platform == "MAC_OS"])
}

func (a *uploadIPA) preflight(ctx context.Context, v uploadInput, info ipaInfo) (string, error) {
	platform := map[string][2]string{"IOS": {"iPhoneOS", "ios"}, "VISION_OS": {"XROS", "visionos"}, "TV_OS": {"AppleTVOS", "appletvos"}, "MAC_OS": {"MacOSX", "macos"}}[v.Platform.ValueString()]
	id := v.App.ValueString()
	platformOK := len(info.Platforms) == 1 && info.Platforms[0] == platform[0]
	if platform[0] == "MacOSX" && len(info.Platforms) == 0 {
		// Mac app bundles need not declare CFBundleSupportedPlatforms.
		platformOK = true
	}
	if !regexp.MustCompile("^[0-9]+$").MatchString(id) || platform[0] == "" || !platformOK || info.Version != v.Version.ValueString() || info.Build != v.Build.ValueString() || info.Build == "" || info.Bundle == "" {
		return "", fmt.Errorf("invalid app ID or package platform, version or build mismatch")
	}
	var app struct {
		Data struct{ Attributes struct{ BundleID string } }
	}
	if err := a.cfg.client.get(ctx, "/v1/apps/"+id, nil, &app); err != nil {
		return "", err
	}
	if app.Data.Attributes.BundleID != info.Bundle {
		return "", fmt.Errorf("Apple app and package bundle identifiers differ")
	}
	var result struct{ Data []json.RawMessage }
	if err := a.cfg.client.get(ctx, "/v1/builds", url.Values{"filter[app]": {id}, "filter[version]": {info.Build}, "filter[preReleaseVersion.platform]": {v.Platform.ValueString()}, "limit": {"1"}}, &result); err != nil {
		return "", err
	}
	if result.Data == nil || len(result.Data) > 0 {
		return "", fmt.Errorf("cannot confirm build number %s is unused for app %s", info.Build, id)
	}
	// A delivery may take several minutes to appear in /builds.
	type delivery struct {
		ID         string
		Attributes struct {
			Version      string `json:"cfBundleShortVersionString"`
			Platform     string
			UploadedDate *string
			State        struct{ State string }
			Build        string `json:"cfBundleVersion"`
		}
	}
	uploads, err := listAll[delivery](ctx, a.cfg.client, "/v1/apps/"+id+"/buildUploads", nil)
	if err != nil {
		return "", err
	}
	for _, upload := range uploads {
		if upload.Attributes.Build == info.Build {
			// Xcode may reserve an empty upload during local export. Only accept
			// the explicitly selected reservation, before any files are sent.
			attr := upload.Attributes
			// Apple allows the same build number on different platforms.
			// Unknown platforms and explicitly selected reservations stay guarded.
			if attr.Platform != "" && attr.Platform != v.Platform.ValueString() &&
				(upload.ID == "" || upload.ID != os.Getenv("APP_STORE_CONNECT_EMPTY_UPLOAD_ID")) {
				continue
			}
			if upload.ID != "" && upload.ID == os.Getenv("APP_STORE_CONNECT_EMPTY_UPLOAD_ID") &&
				attr.Platform == v.Platform.ValueString() && attr.Version == info.Version &&
				attr.State.State == "AWAITING_UPLOAD" && attr.UploadedDate == nil {
				var files struct{ Data []json.RawMessage }
				err := a.cfg.client.get(ctx, "/v1/buildUploads/"+upload.ID+"/buildUploadFiles", nil, &files)
				if err == nil && files.Data != nil && len(files.Data) == 0 {
					continue
				}
			}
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
	isPKG, err := packageIsPKG(v.Platform.ValueString(), file)
	if err != nil {
		return err
	}
	read := readIPA
	if isPKG {
		read = readPKG
	}
	info, err := read(ctx, file, v.SHA.ValueString())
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
