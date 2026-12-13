package media

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestSanitizeImageSecurityAndResize(t *testing.T) {
	// 1. Block SVG & XML payloads
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, _, err := SanitizeImage(svg); err == nil {
		t.Fatal("expected SVG upload to be rejected")
	}
	xmlSvg := []byte(`<?xml version="1.0"?><svg><script>alert(1)</script></svg>`)
	if _, _, err := SanitizeImage(xmlSvg); err == nil {
		t.Fatal("expected XML SVG upload to be rejected")
	}

	// 2. Block HTML disguised as image
	if _, _, err := SanitizeImage([]byte("<html><body><script>alert(1)</script></body></html>")); err == nil {
		t.Fatal("expected HTML payload to be rejected")
	}

	// 3. Block empty and oversized (>4MB) payloads
	if _, _, err := SanitizeImage(nil); err == nil {
		t.Fatal("expected empty upload to be rejected")
	}
	oversized := make([]byte, MaxUploadBytes+1)
	if _, _, err := SanitizeImage(oversized); err == nil {
		t.Fatal("expected >4MB upload to be rejected")
	}

	// 4. Block corrupt JPEG header
	if _, _, err := SanitizeImage([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}); err == nil {
		t.Fatal("expected corrupt truncated JPEG to be rejected")
	}

	// 5. Re-encode PNG -> JPEG, resize <= 512, and strip appended metadata comments
	img := image.NewRGBA(image.Rect(0, 0, 1024, 512))
	for y := 0; y < 512; y++ {
		for x := 0; x < 1024; x++ {
			img.Set(x, y, color.RGBA{R: 10, G: 120, B: 80, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	// Append trailing comment payload (polyglot attempt)
	payload := append(buf.Bytes(), []byte("SECRET_EXIF_GPS_LAT_LON_<script>alert(1)</script>")...)

	out, ct, err := SanitizeImage(payload)
	if err != nil {
		t.Fatalf("SanitizeImage failed: %v", err)
	}
	if ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %s", ct)
	}
	if bytes.Contains(out, []byte("SECRET_EXIF_GPS")) || bytes.Contains(out, []byte("<script>")) {
		t.Fatal("expected re-encoded JPEG to strip trailing metadata/payload bytes")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode output config: %v", err)
	}
	if cfg.Width != 512 || cfg.Height != 256 {
		t.Fatalf("expected 512x256, got %dx%d", cfg.Width, cfg.Height)
	}
}
