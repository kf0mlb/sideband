package phoneimage

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func gradient(w, h int) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 128, 255})
		}
	}
	return m
}

func TestProfileFor(t *testing.T) {
	cases := []struct {
		vendor, model string
		want          string
		ok            bool
	}{
		{"fanvil", "X3U", "wallpaper-320x240-16.bmp", true},
		{"fanvil", "x4u", "wallpaper-320x240-16.bmp", true},
		{"fanvil", "X7", "wallpaper-800x480-24.bmp", true},
		{"yealink", "T54W", "wallpaper-480x272.jpg", true},
		{"yealink", "T46S", "wallpaper-480x272.jpg", true},
		{"yealink", "SIP-T48S", "wallpaper-800x480.jpg", true},
		{"yealink", "T31G", "", false}, // monochrome
		{"poly", "VVX", "wallpaper-320x240.jpg", true},
		{"poly", "VVX_601", "wallpaper-480x272.jpg", true},
		{"grandstream", "GRP261x", "wallpaper-320x240.jpg", true},
		{"grandstream", "GRP2615", "wallpaper-480x272.jpg", true},
		{"snom", "D7xx", "wallpaper-320x240.jpg", true},
		{"snom", "snomD375", "wallpaper-480x272.jpg", true},
		{"acme", "X1", "", false},
	}
	for _, c := range cases {
		p, ok := ProfileFor(c.vendor, c.model)
		if ok != c.ok || (ok && p.FileName() != c.want) {
			t.Errorf("%s %s: got %q ok=%v, want %q ok=%v", c.vendor, c.model, p.FileName(), ok, c.want, c.ok)
		}
		if ok {
			if _, found := ProfileByFileName(p.FileName()); !found {
				t.Errorf("%s not resolvable by file name", p.FileName())
			}
		}
	}
	if _, ok := ProfileByFileName("wallpaper-1x1.jpg"); ok {
		t.Error("arbitrary sizes must be rejected")
	}
}

func TestRenderJPEGAndBMP(t *testing.T) {
	src := gradient(1600, 900) // wider than 4:3, exercises crop + downscale
	jp, err := Render(src, Profile{Width: 320, Height: 240, Format: "jpg"})
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(jp))
	if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 240 {
		t.Fatalf("bad jpeg: %v %v", err, img)
	}

	b16, err := Render(src, Profile{Width: 320, Height: 240, Depth: 16, Format: "bmp"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b16[:2]) != "BM" || binary.LittleEndian.Uint16(b16[28:]) != 16 || binary.LittleEndian.Uint32(b16[30:]) != 3 {
		t.Fatalf("bad 16-bit BMP header")
	}
	if len(b16) != 66+320*240*2 {
		t.Fatalf("16-bit BMP size %d", len(b16))
	}
	if len(b16) > 154*1024 {
		t.Fatalf("16-bit BMP over the ~150 KB limit: %d", len(b16))
	}
	b24, err := Render(src, Profile{Width: 480, Height: 272, Depth: 24, Format: "bmp"})
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(b24[28:]) != 24 || len(b24) != 54+((480*3+3)&^3)*272 {
		t.Fatalf("bad 24-bit BMP: len=%d", len(b24))
	}
	// Upscaling a small source must also work.
	if _, err := Render(gradient(100, 100), Profile{Width: 800, Height: 480, Format: "jpg"}); err != nil {
		t.Fatal(err)
	}
}
