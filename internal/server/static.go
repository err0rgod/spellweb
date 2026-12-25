package server

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"spellweb/internal/webui"
)

// staticSiteHeaders is the Cloudflare Pages _headers file for the static
// frontend. It mirrors the security headers set by the Go server and nginx.
const staticSiteHeaders = `/*
  X-Content-Type-Options: nosniff
  X-Frame-Options: DENY
  Referrer-Policy: no-referrer
  Permissions-Policy: geolocation=(), microphone=(), camera=()
  Strict-Transport-Security: max-age=31536000; includeSubDomains
  Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; media-src 'self'; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'

/static/*
  Cache-Control: public, max-age=3600
`

// staticSiteRedirects keeps the old root demo URL working.
const staticSiteRedirects = `/demo-cast.mp4 /static/demos/demo.mp4 302
`

// staticSiteRoutes limits Pages Functions middleware to the API surface and
// the two client-hydrated shells so static assets are served directly from
// Pages.
const staticSiteRoutes = `{
  "version": 1,
  "include": ["/api/*", "/v1/*", "/admin/*", "/healthz", "/tools/*", "/command/*"],
  "exclude": []
}
`

// staticSiteMarker identifies pages generated for the Cloudflare Pages
// frontend. app.js uses it to hydrate client-side routes without touching
// server-rendered pages.
const staticSiteMarker = ` data-spellweb-static="1"`

// toolShellBody is the loading state rendered into the static /tools/{tool}
// shell before app.js fetches /api/tool/{tool}.
const toolShellBody = `<section class="page-head" role="status">
  <p class="crumbs"><a href="/tools">Tools</a></p>
  <h1>Loading tool...</h1>
  <p class="lede">Fetching commands and flags from the spellbook.</p>
</section>`

// commandShellBody is the loading state rendered into the static
// /command/{id} shell before app.js fetches /api/command/{id}.
const commandShellBody = `<section class="page-head" role="status">
  <p class="crumbs"><a href="/tools">Tools</a></p>
  <h1>Loading command...</h1>
  <p class="lede">Fetching command anatomy from the spellbook.</p>
</section>`

const toolsShellBody = `<section class="page-head" role="status">
  <h1>Tools</h1>
  <p class="lede">Loading installed tools.</p>
</section>`

// WriteStaticSite renders the static frontend used by Cloudflare Pages into
// outDir. It reuses the embedded Go templates and copies the embedded static
// assets, then writes Pages configuration for headers, redirects, and routes.
func WriteStaticSite(outDir string) error {
	if strings.TrimSpace(outDir) == "" {
		return fmt.Errorf("output directory is required")
	}
	pages, err := parsePages()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	pagesToWrite := []struct {
		name string
		path string
		data pageRender
	}{
		{
			name: "home.html",
			path: "index.html",
			data: pageRender{
				Title:  "spell - ask for a command",
				Active: "home",
				Data:   HomeData{CastEnabled: true},
			},
		},
		{
			name: "install.html",
			path: "install/index.html",
			data: pageRender{Title: "spell - install", Active: "install"},
		},
		{
			name: "docs.html",
			path: "docs/index.html",
			data: pageRender{Title: "spell - docs", Active: "docs"},
		},
		{
			name: "privacy.html",
			path: "privacy/index.html",
			data: pageRender{Title: "spell - privacy", Active: ""},
		},
		{
			name: "error.html",
			path: "404.html",
			data: pageRender{Title: "spell - not found", Error: "Page not found."},
		},
	}
	for _, p := range pagesToWrite {
		content, err := executePage(pages, p.name, p.data)
		if err != nil {
			return err
		}
		if err := writeStaticFile(outDir, p.path, []byte(addStaticMarker(content))); err != nil {
			return err
		}
	}

	layout, err := parseLayout()
	if err != nil {
		return err
	}
	shells := []struct {
		path   string
		title  string
		active string
		body   string
	}{
		{"tools/index.html", "spell - tools", "tools", toolsShellBody},
		{"tool/index.html", "spell - tool", "tools", toolShellBody},
		{"command/index.html", "spell - command", "tools", commandShellBody},
	}
	for _, shell := range shells {
		content, err := renderShell(layout, pageRender{Title: shell.title, Active: shell.active}, shell.body)
		if err != nil {
			return err
		}
		if err := writeStaticFile(outDir, shell.path, []byte(addStaticMarker(content))); err != nil {
			return err
		}
	}

	configFiles := map[string]string{
		"robots.txt":   robotsTxt,
		"_headers":     staticSiteHeaders,
		"_redirects":   staticSiteRedirects,
		"_routes.json": staticSiteRoutes,
	}
	for name, body := range configFiles {
		if err := writeStaticFile(outDir, name, []byte(body)); err != nil {
			return err
		}
	}

	if err := copyStaticAssets(outDir); err != nil {
		return err
	}
	return nil
}

func addStaticMarker(html string) string {
	return strings.Replace(html, "<body", "<body"+staticSiteMarker, 1)
}

func executePage(pages *pageSet, name string, data pageRender) (string, error) {
	t, ok := pages.tmpl[name]
	if !ok {
		return "", fmt.Errorf("unknown page template %q", name)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func parseLayout() (*template.Template, error) {
	src, err := fs.ReadFile(webui.Templates(), "layout.html")
	if err != nil {
		return nil, err
	}
	t, err := template.New("layout.html").Funcs(templateFuncs()).Parse(string(src))
	if err != nil {
		return nil, err
	}
	return t, nil
}

func renderShell(layout *template.Template, data pageRender, body string) (string, error) {
	var buf bytes.Buffer
	if err := layout.ExecuteTemplate(&buf, "head", data); err != nil {
		return "", err
	}
	buf.WriteString(body)
	if err := layout.ExecuteTemplate(&buf, "foot", data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func writeStaticFile(outDir, name string, body []byte) error {
	target := filepath.Join(outDir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, body, 0o644)
}

func copyStaticAssets(outDir string) error {
	assets := webui.Static()
	return fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(outDir, "static", filepath.FromSlash(path)), 0o755)
		}
		data, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		return writeStaticFile(outDir, "static/"+path, data)
	})
}
