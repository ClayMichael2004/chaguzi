package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"sort"
)

//go:embed static/*
var staticFS embed.FS

var assetVersion string

func init() {
	assetVersion = computeAssetVersion()
}

func computeAssetVersion() string {
	var paths []string
	_ = fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, p)
		}
		return nil
	})
	sort.Strings(paths)

	h := sha256.New()
	for _, p := range paths {
		_, _ = h.Write([]byte(p))
		if data, err := fs.ReadFile(staticFS, p); err == nil {
			_, _ = h.Write(data)
		}
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)[:12]
}

// AssetVersion returns a deterministic 12-char content hash of all embedded static assets
// so templates can bust browser caches whenever CSS or JS files change.
func AssetVersion() string {
	return assetVersion
}

// StaticHandler serves embedded CSS and JS assets with nosniff and cache headers.
func StaticHandler() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("ETag", `"`+assetVersion+`"`)
		if r.URL.Query().Get("v") == assetVersion {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		fileServer.ServeHTTP(w, r)
	})
}
