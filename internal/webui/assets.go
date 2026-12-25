// Package webui owns the embedded templates and static assets for spellweb.
// The server package provides the data (through Handler) and mounts the
// rendered pages and static files.
package webui

import (
	"embed"
	"io/fs"
)

// assets holds the HTML templates under templates/ and the static files
// (style.css, webui.css, app.js, logo.svg) plus demo media under
// static/demos/. The server package parses templates and serves static files
// from here.
//
//go:embed templates/*.html static/* static/demos/*
var assets embed.FS

// Templates returns the filesystem containing templates/*.html.
func Templates() fs.FS {
	sub, err := fs.Sub(assets, "templates")
	if err != nil {
		panic(err)
	}
	return sub
}

// Static returns the filesystem containing the static assets.
func Static() fs.FS {
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

// Accessible reports whether the embedded assets include every expected file.
// It is used by tests to catch a missing embed pattern at build time.
func Accessible() error {
	required := []string{
		"templates/layout.html", "templates/home.html", "templates/tools.html",
		"templates/tool.html", "templates/command.html", "templates/error.html",
		"templates/install.html", "templates/docs.html", "templates/privacy.html",
		"static/style.css", "static/webui.css", "static/app.js", "static/logo.svg",
		"static/demos/demo-cast.mp4", "static/demos/demo-cast.gif",
		"static/demos/demo-cast-poster.png", "static/demos/demo-search.gif",
		"static/demos/demo-completion.gif", "static/demos/demo-zsh.gif",
		"static/demos/demo-anatomy.mp4", "static/demos/demo-anatomy-poster.png",
		"static/demos/demo-docker-search.mp4", "static/demos/demo-docker-search-poster.png",
		"static/demos/demo-github-cast.mp4", "static/demos/demo-github-cast-poster.png",
	}
	for _, name := range required {
		if _, err := fs.Stat(assets, name); err != nil {
			return err
		}
	}
	return nil
}
