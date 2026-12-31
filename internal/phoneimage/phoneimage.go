// Package phoneimage prepares desk-phone wallpapers: it knows each supported model's screen
// size, colour depth and accepted file format, and converts an uploaded picture to match.
package phoneimage

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"regexp"
	"sort"
	"strings"
)

// Profile is one concrete image variant a phone can display.
type Profile struct {
	Width, Height int
	Depth         int    // BMP bits per pixel (16 = RGB565, 24); 0 for JPEG
	Format        string // "jpg" or "bmp"
}

// FileName is the URL/file name for this variant, e.g. wallpaper-320x240-16.bmp.
func (p Profile) FileName() string {
	if p.Format == "bmp" {
		return fmt.Sprintf("wallpaper-%dx%d-%d.bmp", p.Width, p.Height, p.Depth)
	}
	return fmt.Sprintf("wallpaper-%dx%d.jpg", p.Width, p.Height)
}

// ContentType is the HTTP content type for this variant.
func (p Profile) ContentType() string {
	if p.Format == "bmp" {
		return "image/bmp"
	}
	return "image/jpeg"
}

// spec: per-model screen data taken from the 3CX phone-template exports (defaultlogo size and
// bit depth). Models with a bit depth below 8 are monochrome and get no wallpaper.
type spec struct {
	vendor string
	model  string // normalised: upper-case, only A-Z0-9, "SIP-"/"SNOM" prefixes removed
	w, h   int
	depth  int
	ext    string // file type 3CX serves; informational
}

var specs = []spec{
	{"fanvil", "I56A", 1024, 600, 24, "bmp"},
	{"fanvil", "V60P", 320, 240, 24, "bmp"},
	{"fanvil", "V60W", 320, 240, 24, "bmp"},
	{"fanvil", "V61G", 320, 240, 24, "bmp"},
	{"fanvil", "V61W", 320, 240, 24, "bmp"},
	{"fanvil", "V62G", 320, 240, 24, "bmp"},
	{"fanvil", "V62PRO", 320, 240, 16, "bmp"},
	{"fanvil", "V62W", 320, 240, 24, "bmp"},
	{"fanvil", "V63", 320, 240, 16, "bmp"},
	{"fanvil", "V64", 480, 320, 16, "bmp"},
	{"fanvil", "V65", 480, 272, 24, "bmp"},
	{"fanvil", "V66", 1024, 600, 24, "bmp"},
	{"fanvil", "V66PRO", 1024, 600, 24, "bmp"},
	{"fanvil", "W610W", 240, 320, 24, "bmp"},
	{"fanvil", "W611W", 240, 320, 24, "bmp"},
	{"fanvil", "W620W", 240, 320, 24, "bmp"},
	{"fanvil", "X210", 480, 272, 24, "bmp"},
	{"fanvil", "X210IV2", 480, 272, 24, "bmp"},
	{"fanvil", "X210V2", 480, 272, 24, "bmp"},
	{"fanvil", "X303", 320, 240, 16, "bmp"},
	{"fanvil", "X303G", 320, 240, 16, "bmp"},
	{"fanvil", "X303W", 320, 240, 16, "bmp"},
	{"fanvil", "X305", 320, 240, 16, "bmp"},
	{"fanvil", "X3SG", 320, 240, 16, "bmp"},
	{"fanvil", "X3SGPRO", 320, 240, 16, "bmp"},
	{"fanvil", "X3SPPRO", 320, 240, 16, "bmp"},
	{"fanvil", "X3U", 320, 240, 16, "bmp"},
	{"fanvil", "X3UPRO", 320, 240, 16, "bmp"},
	{"fanvil", "X4", 320, 240, 16, "bmp"},
	{"fanvil", "X4U", 320, 240, 16, "bmp"},
	{"fanvil", "X4UV2", 320, 240, 16, "bmp"},
	{"fanvil", "X5S", 480, 320, 16, "bmp"},
	{"fanvil", "X5U", 480, 320, 16, "bmp"},
	{"fanvil", "X5UV2", 480, 320, 16, "bmp"},
	{"fanvil", "X6", 480, 272, 24, "bmp"},
	{"fanvil", "X6U", 480, 272, 24, "bmp"},
	{"fanvil", "X6UV2", 480, 272, 24, "bmp"},
	{"fanvil", "X7", 800, 480, 24, "bmp"},
	{"fanvil", "X7A", 1024, 600, 24, "bmp"},
	{"fanvil", "X7C", 800, 480, 24, "bmp"},
	{"fanvil", "X7CV2", 800, 480, 24, "bmp"},
	{"fanvil", "X7V2", 1024, 600, 24, "bmp"},
	{"grandstream", "GRP2612", 220, 200, 24, "jpg"},
	{"grandstream", "GRP2612P", 220, 200, 24, "jpg"},
	{"grandstream", "GRP2612W", 220, 200, 24, "jpg"},
	{"grandstream", "GRP2613", 320, 240, 24, "jpg"},
	{"grandstream", "GRP2614", 320, 240, 24, "jpg"},
	{"grandstream", "GRP2615", 480, 272, 24, "jpg"},
	{"grandstream", "GRP2616", 480, 272, 24, "jpg"},
	{"grandstream", "GXP2130", 320, 240, 24, "jpg"},
	{"grandstream", "GXP2135", 320, 240, 24, "jpg"},
	{"grandstream", "GXP2140", 480, 272, 24, "jpg"},
	{"grandstream", "GXP2160", 480, 272, 24, "jpg"},
	{"grandstream", "GXP2170", 480, 272, 24, "jpg"},
	{"poly", "VVX250", 320, 240, 24, "png"},
	{"poly", "VVX350", 320, 240, 24, "png"},
	{"poly", "VVX400", 320, 240, 24, "png"},
	{"poly", "VVX401", 320, 240, 24, "png"},
	{"poly", "VVX410", 320, 240, 24, "png"},
	{"poly", "VVX411", 320, 240, 24, "png"},
	{"poly", "VVX450", 480, 272, 24, "png"},
	{"poly", "VVX500", 320, 240, 24, "png"},
	{"poly", "VVX501", 320, 240, 24, "png"},
	{"poly", "VVX600", 480, 272, 24, "png"},
	{"poly", "VVX601", 480, 272, 24, "png"},
	{"snom", "760", 320, 240, 24, "png"},
	{"snom", "D140", 320, 240, 24, "png"},
	{"snom", "D150", 320, 240, 24, "png"},
	{"snom", "D335", 320, 240, 24, "png"},
	{"snom", "D375", 480, 272, 24, "png"},
	{"snom", "D385", 480, 272, 24, "png"},
	{"snom", "D713", 320, 240, 24, "png"},
	{"snom", "D717", 426, 240, 24, "png"},
	{"snom", "D735", 320, 240, 24, "png"},
	{"snom", "D765", 320, 240, 24, "png"},
	{"snom", "D785", 480, 272, 24, "png"},
	{"snom", "D812", 480, 272, 24, "png"},
	{"snom", "D815", 480, 272, 24, "png"},
	{"snom", "D862", 1280, 720, 24, "png"},
	{"snom", "D865", 1280, 720, 24, "png"},
	{"yealink", "T19E2", 132, 64, 1, "dob"},
	{"yealink", "T19PE2", 132, 64, 1, "dob"},
	{"yealink", "T21E2", 132, 64, 1, "dob"},
	{"yealink", "T21PE2", 132, 64, 1, "dob"},
	{"yealink", "T23G", 132, 64, 1, "dob"},
	{"yealink", "T23P", 132, 64, 1, "dob"},
	{"yealink", "T27G", 236, 82, 1, "dob"},
	{"yealink", "T30P", 132, 64, 1, "dob"},
	{"yealink", "T31G", 132, 64, 1, "dob"},
	{"yealink", "T31P", 132, 64, 1, "dob"},
	{"yealink", "T31W", 132, 64, 1, "dob"},
	{"yealink", "T33G", 320, 240, 1, "png"},
	{"yealink", "T33P", 320, 240, 1, "png"},
	{"yealink", "T34W", 320, 240, 1, "png"},
	{"yealink", "T40G", 132, 64, 1, "dob"},
	{"yealink", "T40P", 132, 64, 1, "dob"},
	{"yealink", "T41S", 132, 64, 1, "dob"},
	{"yealink", "T41U", 132, 64, 1, "dob"},
	{"yealink", "T42S", 132, 64, 1, "dob"},
	{"yealink", "T42U", 132, 64, 1, "dob"},
	{"yealink", "T43U", 236, 82, 1, "dob"},
	{"yealink", "T44U", 320, 240, 24, "png"},
	{"yealink", "T44W", 320, 240, 24, "png"},
	{"yealink", "T46S", 480, 272, 24, "png"},
	{"yealink", "T46U", 480, 272, 24, "png"},
	{"yealink", "T48S", 800, 480, 24, "png"},
	{"yealink", "T48U", 800, 480, 24, "png"},
	{"yealink", "T52S", 320, 240, 24, "png"},
	{"yealink", "T53", 236, 82, 1, "dob"},
	{"yealink", "T53C", 480, 320, 24, "png"},
	{"yealink", "T53W", 236, 82, 1, "dob"},
	{"yealink", "T54S", 480, 272, 24, "png"},
	{"yealink", "T54W", 480, 272, 24, "png"},
	{"yealink", "T57W", 800, 480, 24, "png"},
	{"yealink", "T73U", 320, 240, 24, "png"},
	{"yealink", "T73W", 320, 240, 24, "png"},
	{"yealink", "T74U", 480, 272, 24, "png"},
	{"yealink", "T74W", 480, 272, 24, "png"},
	{"yealink", "T77U", 800, 480, 24, "png"},
	{"yealink", "T85W", 960, 480, 24, "png"},
	{"yealink", "T87W", 800, 480, 24, "png"},
}

// families maps the generic model names used by the built-in templates to a representative
// screen when no exact model is known.
var families = map[string]string{
	"poly/VVX":            "poly/VVX400",
	"grandstream/GRP261X": "grandstream/GRP2613",
	"grandstream/GRP":     "grandstream/GRP2613",
	"snom/D7XX":           "snom/D735",
	"snom/D3XX":           "snom/D335",
}

// vendorFormat is the file type each vendor's phones are given.
var vendorFormat = map[string]string{"fanvil": "bmp"}

var (
	nonAlnum   = regexp.MustCompile(`[^A-Z0-9]`)
	byKey      = map[string]spec{}
	fileNameRe = regexp.MustCompile(`^wallpaper-(\d+)x(\d+)(?:-(16|24))?\.(jpg|bmp)$`)
	allByName  = map[string]Profile{}
)

func init() {
	for _, s := range specs {
		byKey[s.vendor+"/"+s.model] = s
		if p, ok := profileFor(s); ok {
			allByName[p.FileName()] = p
		}
	}
	for _, k := range families {
		if s, ok := byKey[k]; ok {
			if p, ok := profileFor(s); ok {
				allByName[p.FileName()] = p
			}
		}
	}
}

func normalise(vendor, model string) string {
	m := strings.ToUpper(model)
	m = strings.TrimPrefix(m, "SIP-")
	if strings.EqualFold(vendor, "snom") {
		m = strings.TrimPrefix(m, "SNOM")
	}
	return nonAlnum.ReplaceAllString(m, "")
}

func profileFor(s spec) (Profile, bool) {
	if s.depth < 8 || s.w <= 0 || s.h <= 0 {
		return Profile{}, false
	}
	if vendorFormat[s.vendor] == "bmp" {
		d := 24
		if s.depth <= 16 {
			d = 16
		}
		return Profile{Width: s.w, Height: s.h, Depth: d, Format: "bmp"}, true
	}
	return Profile{Width: s.w, Height: s.h, Format: "jpg"}, true
}

// ProfileFor returns the wallpaper variant for a phone. ok is false for monochrome or unknown
// models, which should be provisioned without a wallpaper.
func ProfileFor(vendor, model string) (Profile, bool) {
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	key := vendor + "/" + normalise(vendor, model)
	if s, ok := byKey[key]; ok {
		return profileFor(s)
	}
	if fk, ok := families[key]; ok {
		if s, ok := byKey[fk]; ok {
			return profileFor(s)
		}
	}
	return Profile{}, false
}

// ProfileByFileName resolves a requested file name to a known profile. Only profiles that some
// supported model uses are accepted, so arbitrary sizes cannot be requested.
func ProfileByFileName(name string) (Profile, bool) {
	if !fileNameRe.MatchString(name) {
		return Profile{}, false
	}
	p, ok := allByName[name]
	return p, ok
}

// AllProfiles lists every distinct variant, sorted by file name.
func AllProfiles() []Profile {
	out := make([]Profile, 0, len(allByName))
	for _, p := range allByName {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FileName() < out[j].FileName() })
	return out
}

// MaxSourceSide bounds decoded upload dimensions to keep memory use sane.
const MaxSourceSide = 6000

// Render converts src to the profile: centre-crop to the screen's aspect ratio ("cover"), scale,
// then encode (baseline JPEG, or an uncompressed BMP at the profile's colour depth).
func Render(src image.Image, p Profile) ([]byte, error) {
	b := src.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > MaxSourceSide || b.Dy() > MaxSourceSide {
		return nil, fmt.Errorf("source image size %dx%d is not supported", b.Dx(), b.Dy())
	}
	scaled := coverScale(src, p.Width, p.Height)
	var buf bytes.Buffer
	switch p.Format {
	case "jpg":
		if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 88}); err != nil {
			return nil, err
		}
	case "bmp":
		return encodeBMP(scaled, p.Depth)
	default:
		return nil, fmt.Errorf("unknown format %q", p.Format)
	}
	return buf.Bytes(), nil
}

// coverScale fills a w×h canvas with the centre-cropped, resized source.
func coverScale(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	// Flatten onto an opaque RGBA (transparent PNG areas become black).
	cur := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			o := cur.PixOffset(x, y)
			cur.Pix[o+0] = uint8((r * 0xff / 0xffff) * a / 0xffff)
			cur.Pix[o+1] = uint8((g * 0xff / 0xffff) * a / 0xffff)
			cur.Pix[o+2] = uint8((bl * 0xff / 0xffff) * a / 0xffff)
			cur.Pix[o+3] = 0xff
		}
	}
	// Crop to the target aspect ratio.
	cw, ch := cur.Bounds().Dx(), cur.Bounds().Dy()
	if cw*h > ch*w { // too wide
		nw := ch * w / h
		x0 := (cw - nw) / 2
		cur = subImage(cur, image.Rect(x0, 0, x0+nw, ch))
	} else if cw*h < ch*w { // too tall
		nh := cw * h / w
		y0 := (ch - nh) / 2
		cur = subImage(cur, image.Rect(0, y0, cw, y0+nh))
	}
	// Halve with a box filter until within 2x of the target, then one bilinear pass.
	for cur.Bounds().Dx() >= 2*w && cur.Bounds().Dy() >= 2*h {
		cur = halve(cur)
	}
	return bilinear(cur, w, h)
}

func subImage(m *image.RGBA, r image.Rectangle) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.Stride:y*out.Stride+r.Dx()*4], m.Pix[m.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	return out
}

func halve(m *image.RGBA) *image.RGBA {
	w, h := m.Bounds().Dx()/2, m.Bounds().Dy()/2
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum [3]int
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					o := m.PixOffset(2*x+dx, 2*y+dy)
					sum[0] += int(m.Pix[o])
					sum[1] += int(m.Pix[o+1])
					sum[2] += int(m.Pix[o+2])
				}
			}
			o := out.PixOffset(x, y)
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = uint8(sum[0]/4), uint8(sum[1]/4), uint8(sum[2]/4), 0xff
		}
	}
	return out
}

func bilinear(m *image.RGBA, w, h int) *image.RGBA {
	sw, sh := m.Bounds().Dx(), m.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if sw == w && sh == h {
		copy(out.Pix, m.Pix)
		return out
	}
	for y := 0; y < h; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(h) - 0.5
		y0 := int(fy)
		if fy < 0 {
			y0, fy = 0, 0
		}
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := fy - float64(y0)
		for x := 0; x < w; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(w) - 0.5
			x0 := int(fx)
			if fx < 0 {
				x0, fx = 0, 0
			}
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := fx - float64(x0)
			o := out.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				p00 := float64(m.Pix[m.PixOffset(x0, y0)+c])
				p10 := float64(m.Pix[m.PixOffset(x1, y0)+c])
				p01 := float64(m.Pix[m.PixOffset(x0, y1)+c])
				p11 := float64(m.Pix[m.PixOffset(x1, y1)+c])
				top := p00 + (p10-p00)*wx
				bot := p01 + (p11-p01)*wx
				out.Pix[o+c] = uint8(top + (bot-top)*wy + 0.5)
			}
			out.Pix[o+3] = 0xff
		}
	}
	return out
}

// encodeBMP writes a bottom-up uncompressed BMP: 24-bit BGR, or 16-bit RGB565 (BI_BITFIELDS).
func encodeBMP(m *image.RGBA, depth int) ([]byte, error) {
	w, h := m.Bounds().Dx(), m.Bounds().Dy()
	var bytesPP, headerExtra, compression int
	switch depth {
	case 24:
		bytesPP, headerExtra, compression = 3, 0, 0
	case 16:
		bytesPP, headerExtra, compression = 2, 12, 3 // BI_BITFIELDS + three 32-bit masks
	default:
		return nil, fmt.Errorf("unsupported BMP depth %d", depth)
	}
	rowSize := (w*bytesPP + 3) &^ 3
	offset := 14 + 40 + headerExtra
	size := offset + rowSize*h
	buf := make([]byte, size)
	copy(buf[0:2], "BM")
	binary.LittleEndian.PutUint32(buf[2:], uint32(size))
	binary.LittleEndian.PutUint32(buf[10:], uint32(offset))
	binary.LittleEndian.PutUint32(buf[14:], 40)
	binary.LittleEndian.PutUint32(buf[18:], uint32(w))
	binary.LittleEndian.PutUint32(buf[22:], uint32(h))
	binary.LittleEndian.PutUint16(buf[26:], 1)
	binary.LittleEndian.PutUint16(buf[28:], uint16(depth))
	binary.LittleEndian.PutUint32(buf[30:], uint32(compression))
	binary.LittleEndian.PutUint32(buf[34:], uint32(rowSize*h))
	binary.LittleEndian.PutUint32(buf[38:], 2835)
	binary.LittleEndian.PutUint32(buf[42:], 2835)
	if depth == 16 {
		binary.LittleEndian.PutUint32(buf[54:], 0xF800)
		binary.LittleEndian.PutUint32(buf[58:], 0x07E0)
		binary.LittleEndian.PutUint32(buf[62:], 0x001F)
	}
	for y := 0; y < h; y++ {
		row := buf[offset+(h-1-y)*rowSize:]
		for x := 0; x < w; x++ {
			c := color.RGBAModel.Convert(m.At(x, y)).(color.RGBA)
			if depth == 24 {
				row[x*3], row[x*3+1], row[x*3+2] = c.B, c.G, c.R
			} else {
				v := uint16(c.R>>3)<<11 | uint16(c.G>>2)<<5 | uint16(c.B>>3)
				binary.LittleEndian.PutUint16(row[x*2:], v)
			}
		}
	}
	return buf, nil
}
