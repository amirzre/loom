// Package dashboard embeds the built Svelte application. Node is only needed
// to rebuild assets; a checkout with committed assets builds with Go alone.
package dashboard

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

// contentSecurityPolicy restricts the dashboard shell to its own bundled assets.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

//go:embed all:dist
var assets embed.FS

// Handler serves the embedded application shell and its assets. Unknown paths
// and directory listings return 404; it serves no operational data or secrets.
func Handler() http.Handler {
	files, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	server := http.FileServerFS(files)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")

		if r.URL.Path == "/index.html" {
			http.NotFound(w, r)
			return
		}

		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		info, statErr := fs.Stat(files, path)
		allowed := path == "index.html" ||
			path == "favicon.svg" ||
			strings.HasPrefix(path, "assets/")
		if statErr != nil || info.IsDir() || !allowed {
			http.NotFound(w, r)
			return
		}

		if strings.HasPrefix(path, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		server.ServeHTTP(w, r)
	})
}
