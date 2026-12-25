// Command webgen renders the static Cloudflare Pages frontend into a target
// directory. It reuses the embedded Go templates and assets from
// internal/webui, then writes Pages configuration for headers, redirects, and
// API proxy routes.
package main

import (
	"flag"
	"fmt"
	"os"

	"spellweb/internal/server"
)

func main() {
	out := flag.String("out", "dist/web", "output directory for the static frontend")
	flag.Parse()
	if err := server.WriteStaticSite(*out); err != nil {
		fmt.Fprintf(os.Stderr, "webgen: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("webgen: wrote static frontend to %s\n", *out)
}
