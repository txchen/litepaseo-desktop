package distribution

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// RenderAppIconICNS wraps 256x256 (ic08) and 512x512 (ic09) PNG icons in a valid macOS .icns container.
func RenderAppIconICNS() ([]byte, error) {
	png256, err := RenderAppIconPNG(256)
	if err != nil {
		return nil, err
	}
	png512, err := RenderAppIconPNG(512)
	if err != nil {
		return nil, err
	}

	var body bytes.Buffer
	writeChunk := func(tag string, payload []byte) {
		body.WriteString(tag)
		_ = binary.Write(&body, binary.BigEndian, uint32(8+len(payload)))
		body.Write(payload)
	}
	writeChunk("ic08", png256)
	writeChunk("ic09", png512)

	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// RenderAppIconPNG generates a crisp rounded-square LitePaseo Desktop icon PNG at size x size pixels.
// Keeping icon generation self-contained avoids binary asset bloat while providing clean hicolor PNGs.
func RenderAppIconPNG(size int) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fSize := float64(size)
	radius := fSize * 0.22
	cx, cy := fSize/2, fSize/2

	bgTop := [3]float64{28, 37, 65}    // deep slate navy
	bgBot := [3]float64{15, 118, 110}  // teal accent

	for y := 0; y < size; y++ {
		t := float64(y) / fSize
		r := uint8(bgTop[0]*(1-t) + bgBot[0]*t)
		g := uint8(bgTop[1]*(1-t) + bgBot[1]*t)
		b := uint8(bgTop[2]*(1-t) + bgBot[2]*t)

		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			if !inRoundedRect(fx, fy, 1, 1, fSize-2, fSize-2, radius) {
				continue
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})

			// Draw a crisp white lightning/terminal chevron glyph inside the icon.
			dx := (fx - cx) / fSize
			dy := (fy - cy) / fSize
			// Simple ">" chevron + "_" underscore terminal prompt motif
			inChevronTop := math.Abs((dy+0.14)-(dx+0.12)*0.85) < 0.055 && dx >= -0.26 && dx <= 0.02
			inChevronBot := math.Abs((dy-0.10)+(dx+0.12)*0.85) < 0.055 && dx >= -0.26 && dx <= 0.02
			inBar := dy >= 0.14 && dy <= 0.22 && dx >= 0.04 && dx <= 0.28
			if inChevronTop || inChevronBot || inBar {
				img.SetNRGBA(x, y, color.NRGBA{R: 245, G: 250, B: 255, A: 255})
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func inRoundedRect(x, y, left, top, width, height, r float64) bool {
	right := left + width
	bottom := top + height
	if x < left || x > right || y < top || y > bottom {
		return false
	}
	if x >= left+r && x <= right-r {
		return true
	}
	if y >= top+r && y <= bottom-r {
		return true
	}
	var cx, cy float64
	if x < left+r {
		cx = left + r
	} else {
		cx = right - r
	}
	if y < top+r {
		cy = top + r
	} else {
		cy = bottom - r
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}
