package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipMiddlewareCompressesTextAssets(t *testing.T) {
	payload := strings.Repeat("body { color: #0b3d2c; background: #ffffff; }\n", 80)
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/static/css/style.css", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", rec.Header().Get("Vary"))
	}
	if rec.Body.Len() >= len(payload) {
		t.Fatalf("expected compressed size (%d) < raw size (%d)", rec.Body.Len(), len(payload))
	}

	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader failed: %v", err)
	}
	defer gr.Close()
	decoded, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("gzip read failed: %v", err)
	}
	if string(decoded) != payload {
		t.Fatal("decompressed body does not match original payload")
	}
}

func TestGzipMiddlewareCompressesJSON(t *testing.T) {
	payload := `{"status":"ready","message":"` + strings.Repeat("ok", 40) + `"}`
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected JSON response to be gzipped, got %q", rec.Header().Get("Content-Encoding"))
	}
}

func TestGzipMiddlewareSkipsWithoutAcceptEncoding(t *testing.T) {
	payload := "<html><body>hello world</body></html>"
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(payload))
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected no Content-Encoding when client does not accept gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding even without gzip, got %q", rec.Header().Get("Vary"))
	}
	if rec.Body.String() != payload {
		t.Fatalf("expected uncompressed payload, got %q", rec.Body.String())
	}
}

func TestGzipMiddlewareSkipsBinaryPDFAndPNG(t *testing.T) {
	cases := []struct {
		name string
		ct   string
		body []byte
	}{
		{"pdf", "application/pdf", []byte("%PDF-1.4 mock report bytes")},
		{"png", "image/png", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}},
		{"jpeg", "image/jpeg", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				_, _ = w.Write(tc.body)
			}))
			req := httptest.NewRequest(http.MethodGet, "/file."+tc.name, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Header().Get("Content-Encoding") != "" {
				t.Fatalf("expected %s to NOT be gzipped, got %q", tc.name, rec.Header().Get("Content-Encoding"))
			}
			if rec.Body.String() != string(tc.body) {
				t.Fatalf("expected raw %s bytes", tc.name)
			}
		})
	}
}
