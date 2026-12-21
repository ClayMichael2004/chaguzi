package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestConcurrencyLimitBulkhead(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	h := ConcurrencyLimit(1)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/vote", nil))
		done <- rec.Code
	}()
	<-started

	// Excess concurrent request must be shed with 503 + Retry-After
	shedRec := httptest.NewRecorder()
	h.ServeHTTP(shedRec, httptest.NewRequest(http.MethodGet, "/vote", nil))
	if shedRec.Code != http.StatusServiceUnavailable || shedRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 503 + Retry-After under saturation, got %d retry=%q", shedRec.Code, shedRec.Header().Get("Retry-After"))
	}

	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("expected in-flight request to complete with 200, got %d", code)
	}

	// Slot must be released after completion
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/vote", nil))
	if afterRec.Code != http.StatusOK {
		t.Fatalf("expected released slot to allow 200, got %d", afterRec.Code)
	}
}

func TestConcurrencyLimitExemptsHealthProbes(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	h := ConcurrencyLimit(1)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/slow", nil))
	}()
	<-started

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /healthz to bypass concurrency limit, got %d", rec.Code)
	}
	close(release)
	<-done
}

func TestHostValidationPreventsSpoofing(t *testing.T) {
	h := HostValidation([]string{"vote.school.ac.ke", "localhost"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	okReq := httptest.NewRequest(http.MethodGet, "/", nil)
	okReq.Host = "vote.school.ac.ke:443"
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected allowed host to return 200, got %d", okRec.Code)
	}

	badReq := httptest.NewRequest(http.MethodGet, "/", nil)
	badReq.Host = "evil.attacker.example"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected spoofed Host header to return 400, got %d", badRec.Code)
	}

	probeReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	probeReq.Host = "127.0.0.1:8080"
	probeRec := httptest.NewRecorder()
	h.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("expected /healthz to bypass host allowlist, got %d", probeRec.Code)
	}
}

func TestResolveClientIPRejectsSpoofedHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.10:54321"
	req.Header.Set("CF-Connecting-IP", "not-an-ip; DROP TABLE ballots")
	req.Header.Set("X-Forwarded-For", "bogus-header, 203.0.113.5")
	if got := ResolveClientIP(req, true); got != "198.51.100.10" {
		t.Fatalf("expected malformed proxy headers to fall back to RemoteAddr IP, got %q", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "10.0.0.1:1234"
	req2.Header.Set("X-Forwarded-For", "203.0.113.42, 10.0.0.1")
	if got := ResolveClientIP(req2, true); got != "203.0.113.42" {
		t.Fatalf("expected valid X-Forwarded-For IP, got %q", got)
	}
}

func TestSecurityHeadersIncludeCOOPAndCORP(t *testing.T) {
	h := SecurityHeaders("", false)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Fatalf("expected COOP same-origin, got %q", rec.Header().Get("Cross-Origin-Opener-Policy"))
	}
	if rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("expected CORP same-origin, got %q", rec.Header().Get("Cross-Origin-Resource-Policy"))
	}
}
