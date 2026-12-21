package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

var gzipRespWriterPool = sync.Pool{
	New: func() any {
		return &gzipResponseWriter{}
	},
}

// asciiContainsFold reports whether s contains lowercase ASCII needle without allocating.
func asciiContainsFold(s, needle string) bool {
	n := len(needle)
	if n == 0 || len(s) < n {
		return false
	}
	for i := 0; i <= len(s)-n; i++ {
		match := true
		for j := 0; j < n; j++ {
			c := s[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// asciiEqualFold reports whether a equals lowercase ASCII literal b without allocating.
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != b[i] {
			return false
		}
	}
	return true
}

// isCompressibleContentType reports whether the given Content-Type benefits from gzip compression.
// Binary media and PDFs are explicitly excluded so downloads remain fast and unmodified.
func isCompressibleContentType(ct string) bool {
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = ct[:semi]
	}
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false
	}
	if len(ct) >= 5 && asciiEqualFold(ct[:5], "text/") {
		return true
	}
	return asciiEqualFold(ct, "application/json") ||
		asciiEqualFold(ct, "application/javascript") ||
		asciiEqualFold(ct, "application/x-javascript") ||
		asciiEqualFold(ct, "application/xml") ||
		asciiEqualFold(ct, "image/svg+xml")
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	decided     bool
	compressing bool
	statusCode  int
}

func (g *gzipResponseWriter) decide(status int) {
	if g.decided {
		return
	}
	g.decided = true
	g.statusCode = status

	h := g.Header()
	if status == http.StatusNoContent || status == http.StatusNotModified || (status >= 100 && status < 200) {
		g.compressing = false
		return
	}
	if h.Get("Content-Encoding") != "" {
		g.compressing = false
		return
	}
	if !isCompressibleContentType(h.Get("Content-Type")) {
		g.compressing = false
		return
	}

	g.compressing = true
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")

	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	g.gz = gw
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.decide(code)
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.compressing && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.compressing && g.gz != nil {
		_ = g.gz.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *gzipResponseWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}

// Gzip compresses text, HTML, CSS, JavaScript, JSON, and SVG responses for clients that accept gzip.
// This reduces payload size by roughly 75-80% on slow mobile connections while skipping PDFs and images.
func Gzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method == http.MethodHead || !asciiContainsFold(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		grw := gzipRespWriterPool.Get().(*gzipResponseWriter)
		grw.ResponseWriter = w
		grw.gz = nil
		grw.wroteHeader = false
		grw.decided = false
		grw.compressing = false
		grw.statusCode = 0
		defer func() {
			grw.Close()
			grw.ResponseWriter = nil
			gzipRespWriterPool.Put(grw)
		}()
		next.ServeHTTP(grw, r)
	})
}
