package media

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestSanitizeImageBlocksSVGAndResizesPNG(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, _, err := SanitizeImage(svg); err == nil {
		t.Fatal("expected SVG upload to be rejected")
	}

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

	out, ct, err := SanitizeImage(buf.Bytes())
	if err != nil {
		t.Fatalf("SanitizeImage failed: %v", err)
	}
	if ct != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %s", ct)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode output config: %v", err)
	}
	if cfg.Width != 512 || cfg.Height != 256 {
		t.Fatalf("expected 512x256, got %dx%d", cfg.Width, cfg.Height)
	}
}
