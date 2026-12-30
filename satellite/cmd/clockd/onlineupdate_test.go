package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/release"
)

// fakeReleases answers like GitHub's releases/latest endpoint.
type fakeReleases struct {
	status int
	tag    string
	assets []githubAsset
}

func (f *fakeReleases) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("User-Agent") != "clockd/"+version {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		w.WriteHeader(f.status)
		assets := ""
		for _, a := range f.assets {
			assets += fmt.Sprintf(`,{"name": %q, "browser_download_url": %q, "size": %d}`, a.Name, a.URL, a.Size)
		}
		fmt.Fprintf(w, `{"tag_name": %q, "body": "x", "assets": [%s]}`, f.tag, strings.TrimPrefix(assets, ","))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newCheck(t *testing.T, srv *httptest.Server) *onlineCheck {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	o := newOnlineCheck(slog.New(slog.NewTextHandler(io.Discard, nil)), cfg)
	o.api = srv.URL + "/latest"
	return o
}

func TestOnlineCheck(t *testing.T) {
	f := &fakeReleases{status: http.StatusOK}
	o := newCheck(t, f.serve(t))
	ctx := context.Background()
	pkg := func(v string) string { return release.PackageName(v, o.tag) } // what this machine's packages are named by, as on a device

	if st := o.status(); st["enabled"] != false {
		t.Fatalf("on by default: %v", st)
	}
	if _, _, _, err := o.download(ctx); err == nil {
		t.Error("download while off")
	}
	o.cfg.Update(func(c *config.Config) { c.UpdateCheck = true })

	f.tag, f.assets = "v999.0.0", []githubAsset{{Name: "SHA256SUMS", URL: "https://x/SHA256SUMS", Size: 94}, {Name: pkg("999.0.0"), URL: "https://example.invalid/pkg.tar.gz", Size: 9000000}}
	if err := o.check(ctx); err != nil {
		t.Fatal(err)
	}
	if st := o.status(); st["latest"] != "999.0.0" || st["available"] != true || st["size"] != int64(9000000) || st["checked"] == nil {
		t.Errorf("newer: %v", st)
	}
	f.tag, f.assets = "v"+version, []githubAsset{{Name: pkg(version), URL: "https://example.invalid/pkg.tar.gz", Size: 9000000}}
	o.check(ctx)
	if st := o.status(); st["available"] != false {
		t.Errorf("same version: %v", st)
	}
	f.tag, f.assets = "v999.0.0", []githubAsset{{Name: "something-else.tar.gz", URL: "https://example.invalid/pkg.tar.gz", Size: 9000000}} // a release without a package for this device
	o.check(ctx)
	if st := o.status(); st["available"] != false {
		t.Errorf("no package: %v", st)
	}
	if _, _, _, err := o.download(ctx); err == nil {
		t.Error("download without a package")
	}
	f.status = http.StatusForbidden // e.g. rate limited
	if err := o.check(ctx); err == nil {
		t.Error("403 accepted")
	}
	if st := o.status(); st["error"] == nil || st["latest"] != "999.0.0" {
		t.Errorf("error kept the last result? %v", st)
	}
	f.status, f.tag = http.StatusOK, "nightly"
	if err := o.check(ctx); err == nil {
		t.Error("a tag without a version accepted")
	}
}

// A release carries one package per architecture; each device takes its own
// (the clock arm64, the Echo Dot 2 armv7) and never the other's.
func TestOnlineCheckPackagePerArch(t *testing.T) {
	assets := []githubAsset{
		{Name: "SHA256SUMS", URL: "https://x/SHA256SUMS", Size: 94},
		{Name: "clockd-999.0.0-arm64.tar.gz", URL: "https://example.invalid/clockd-arm64.tar.gz", Size: 9000000},
		{Name: "clockd-999.0.0-armv7.tar.gz", URL: "https://example.invalid/clockd-armv7.tar.gz", Size: 8800000},
	}
	for arch, want := range map[string]int64{"arm64": 9000000, "armv7": 8800000} {
		if a, ok := packageAsset(assets, "999.0.0", arch); !ok || a.Size != want {
			t.Errorf("packageAsset(%s) = %+v, %v", arch, a, ok)
		}
		// and through the whole check: a device of that architecture is offered its own package
		f := &fakeReleases{status: http.StatusOK, tag: "v999.0.0", assets: assets}
		o := newCheck(t, f.serve(t))
		o.tag = arch
		o.cfg.Update(func(c *config.Config) { c.UpdateCheck = true })
		if err := o.check(context.Background()); err != nil {
			t.Fatal(err)
		}
		if st := o.status(); st["available"] != true || st["size"] != want {
			t.Errorf("GOARCH=%s: %v", arch, st)
		}
		o.mu.Lock()
		asset := o.asset
		o.mu.Unlock()
		if want := fmt.Sprintf("https://example.invalid/clockd-%s.tar.gz", arch); asset != want {
			t.Errorf("GOARCH=%s: asset %s, want %s", arch, asset, want)
		}
	}
	// only the own name, and only over https
	for name, a := range map[string][]githubAsset{
		"nothing":       nil,
		"other version": {{Name: "clockd-998.0.0-armv7.tar.gz", URL: "https://x/a"}},
		"plain http":    {{Name: "clockd-999.0.0-armv7.tar.gz", URL: "http://x/a"}},
	} {
		if got, ok := packageAsset(a, "999.0.0", "armv7"); ok {
			t.Errorf("%s: %s taken", name, got.URL)
		}
	}
}
