package distribution

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderAppIconPNG(t *testing.T) {
	for _, sz := range []int{48, 128, 256} {
		data, err := RenderAppIconPNG(sz)
		if err != nil {
			t.Fatalf("render %dpx icon: %v", sz, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("decode %dpx icon: %v", sz, err)
		}
		if img.Bounds().Dx() != sz || img.Bounds().Dy() != sz {
			t.Fatalf("got %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), sz, sz)
		}
	}
}

func TestRenderAppIconICNS(t *testing.T) {
	data, err := RenderAppIconICNS()
	if err != nil {
		t.Fatalf("render icns: %v", err)
	}
	if len(data) < 16 || string(data[:4]) != "icns" {
		t.Fatalf("invalid icns header: %x", data[:min(len(data), 8)])
	}
}
