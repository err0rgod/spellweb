package server

import (
	"net/http/httptest"
	"testing"
)

func TestRemoteIP(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		realIP     string
		cfIP       string
		forwarded  string
		trust      bool
		want       string
	}{
		{"direct", "203.0.113.5:4242", "", "", "", false, "203.0.113.5"},
		{"untrusted proxy header ignored", "127.0.0.1:5555", "198.51.100.7", "", "", false, "127.0.0.1"},
		{"trusted loopback real ip", "127.0.0.1:5555", "198.51.100.7", "", "", true, "198.51.100.7"},
		{"trusted loopback cf header", "127.0.0.1:5555", "", "198.51.100.8", "", true, "198.51.100.8"},
		{"trusted loopback forwarded first", "127.0.0.1:5555", "", "", "198.51.100.9, 10.0.0.1", true, "198.51.100.9"},
		{"trusted ipv6 loopback", "[::1]:5555", "198.51.100.10", "", "", true, "198.51.100.10"},
		{"trusted ignores remote peer headers", "203.0.113.5:4242", "198.51.100.7", "", "", true, "203.0.113.5"},
		{"trusted rejects malformed header", "127.0.0.1:5555", "not-an-ip", "", "", true, "127.0.0.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if tc.cfIP != "" {
				req.Header.Set("CF-Connecting-IP", tc.cfIP)
			}
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if got := remoteIP(req, tc.trust); got != tc.want {
				t.Fatalf("remoteIP = %q, want %q", got, tc.want)
			}
		})
	}
}
