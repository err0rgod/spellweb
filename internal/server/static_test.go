package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteStaticSite(t *testing.T) {
	out := t.TempDir()
	if err := WriteStaticSite(out); err != nil {
		t.Fatalf("WriteStaticSite: %v", err)
	}
	wantFiles := []string{
		"index.html",
		"install/index.html",
		"docs/index.html",
		"privacy/index.html",
		"tools/index.html",
		"tool/index.html",
		"command/index.html",
		"404.html",
		"robots.txt",
		"_headers",
		"_redirects",
		"_routes.json",
		"static/app.js",
		"static/style.css",
		"static/webui.css",
		"static/logo.svg",
		"static/demos/demo.mp4",
		"static/demos/demo-poster.png",
	}
	for _, rel := range wantFiles {
		info, err := os.Stat(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing generated file %s: %v", rel, err)
		}
		if info.Size() == 0 {
			t.Errorf("generated file %s is empty", rel)
		}
	}

	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, name := range []string{"index.html", "install/index.html", "docs/index.html", "privacy/index.html", "tools/index.html", "tool/index.html", "command/index.html", "404.html"} {
		page := read(name)
		if !strings.Contains(page, staticSiteMarker) {
			t.Errorf("%s missing static marker", name)
		}
		if !strings.Contains(page, `src="/static/app.js?v=`) {
			t.Errorf("%s missing fingerprinted app.js script", name)
		}
	}
	home := read("index.html")
	for _, want := range []string{`data-cast-form`, `data-example-fill="undo last commit"`, "/static/demos/demo.mp4"} {
		if !strings.Contains(home, want) {
			t.Errorf("home missing %q", want)
		}
	}
	if got := strings.TrimSpace(read("robots.txt")); !strings.Contains(got, "Allow: /") {
		t.Errorf("robots.txt = %q", got)
	}
	if !strings.Contains(read("_headers"), "Content-Security-Policy:") {
		t.Error("_headers missing CSP")
	}
	redirects := read("_redirects")
	if !strings.Contains(redirects, "/demo-cast.mp4 /static/demos/demo.mp4 302") {
		t.Errorf("_redirects missing demo redirect")
	}
	routes := read("_routes.json")
	for _, want := range []string{`"/api/*"`, `"/tools/*"`, `"/command/*"`} {
		if !strings.Contains(routes, want) {
			t.Errorf("_routes.json missing %s", want)
		}
	}
}

func TestAPIConfig(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
	})
	res := env.do("GET", "/api/config", nil, nil)
	body := env.json(res)
	if res.StatusCode != 200 || body["cast_enabled"] != true {
		t.Fatalf("cast enabled config: status=%d body=%v", res.StatusCode, body)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("config Cache-Control = %q", cc)
	}

	env = newTestEnv(t, nil)
	res = env.do("GET", "/api/config", nil, nil)
	body = env.json(res)
	if res.StatusCode != 200 || body["cast_enabled"] != false {
		t.Fatalf("cast disabled config: status=%d body=%v", res.StatusCode, body)
	}
}
