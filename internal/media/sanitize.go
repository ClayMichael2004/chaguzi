package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"strings"

	"golang.org/x/image/draw"
)

const (
	MaxUploadBytes = 4 << 20 // 4 MB
	MaxDimension   = 512
)

// SanitizeImage validates magic bytes, rejects SVGs and unsupported formats,
// strips all EXIF/metadata by decoding and re-encoding to JPEG, and scales down to <= 512x512.
func SanitizeImage(raw []byte) ([]byte, string, error) {
	if len(raw) == 0 {
		return nil, "", errors.New("empty image upload")
	}
	if len(raw) > MaxUploadBytes {
		return nil, "", errors.New("image exceeds 4 MB limit")
	}

	head := strings.ToLower(strings.TrimSpace(string(raw[:min(len(raw), 256)])))
	if strings.Contains(head, "<svg") || strings.Contains(head, "<?xml") {
		return nil, "", errors.New("SVG images are not permitted")
	}

	mimeType := http.DetectContentType(raw)
	switch mimeType {
	case "image/jpeg", "image/png", "image/gif":
	default:
		return nil, "", fmt.Errorf("unsupported image type %q; upload JPEG or PNG", mimeType)
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("invalid image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8000 || cfg.Height > 8000 {
		return nil, "", errors.New("image dimensions out of bounds")
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("decode image: %w", err)
	}

	dst := resizeToFit(src, MaxDimension)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, "", fmt.Errorf("re-encode jpeg: %w", err)
	}
	return out.Bytes(), "image/jpeg", nil
}

func resizeToFit(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w := b.Dx()
	h := b.Dy()
	if w <= maxDim && h <= maxDim {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
		return dst
	}

	var nw, nh int
	if w >= h {
		nw = maxDim
		nh = max(1, (h*maxDim)/w)
	} else {
		nh = maxDim
		nw = max(1, (w*maxDim)/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}
