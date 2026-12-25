package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestPrivacyPageAndFooterLink(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.calls = nil
	res := env.do("GET", "/privacy", nil, nil)
	page := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("privacy status = %d body=%s", res.StatusCode, page)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("privacy content type = %q", ct)
	}
	for _, want := range []string{
		"<h1>Privacy</h1>",
		"Offline CLI search",
		"SPELLWEB_TELEMETRY=0",
		`href="/privacy"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("privacy page missing %q", want)
		}
	}
	if len(env.fake.calls) != 0 {
		t.Fatalf("privacy page invoked spell: %v", env.fake.calls)
	}

	res = env.do("GET", "/", nil, nil)
	home := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("home status = %d body=%s", res.StatusCode, home)
	}
	if !strings.Contains(home, `href="/privacy"`) {
		t.Fatal("home page is missing the footer privacy link")
	}
}
