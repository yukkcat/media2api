// Package web serves the production console bundled with the Media2API
// binary. The Docker build replaces the placeholder files in dist/ with the
// frontend build output; local Go builds keep a small placeholder page while
// Vite remains the local development server.
package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// The frontend build is copied into this directory by the production image
// build. Keeping a tracked placeholder makes ordinary `go test ./...` work
// before the frontend has been built.
//
//go:embed dist
var bundled embed.FS

var staticFS, _ = fs.Sub(bundled, "dist")

// Handler serves the bundled React application. Existing files are returned
// directly; navigation requests fall back to index.html for SPA routing.
func Handler() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			response.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		requested := path.Clean("/" + request.URL.Path)
		if requested == "/" {
			requested = "/index.html"
		}
		file := strings.TrimPrefix(requested, "/")
		if info, err := fs.Stat(staticFS, file); err == nil && !info.IsDir() {
			serveFile(response, request, file, false)
			return
		}

		// Client-side routes (for example /settings) should load the app shell.
		serveFile(response, request, "index.html", true)
	})
}

func serveFile(response http.ResponseWriter, request *http.Request, name string, fallback bool) {
	contents, err := fs.ReadFile(staticFS, name)
	if err != nil {
		http.NotFound(response, request)
		return
	}
	if strings.HasPrefix(name, "assets/") {
		response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if contentType := mime.TypeByExtension(path.Ext(name)); contentType != "" {
		response.Header().Set("Content-Type", contentType)
	} else {
		response.Header().Set("Content-Type", http.DetectContentType(contents))
	}
	if fallback {
		response.Header().Set("X-Media2API-SPA-Fallback", "true")
	}
	if request.Method == http.MethodHead {
		response.WriteHeader(http.StatusOK)
		return
	}
	_, _ = response.Write(contents)
}
