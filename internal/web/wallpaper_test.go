package web

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sideband/internal/config"
	"sideband/internal/phoneimage"
	"sideband/internal/store"
)

func TestPhoneSpecificWallpaperVariants(t *testing.T) {
	t.Chdir(t.TempDir())
	st, err := store.Open(filepath.Join(t.TempDir(), "wp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer("", config.Default(), st, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	ext, _ := st.GetExtensionByNumber("1001")
	tmpls, _ := st.ListPhoneTemplates()
	add := func(mac, vendor, model string) {
		for _, tm := range tmpls {
			if tm.Vendor == vendor {
				if _, err := st.CreateProvisionedPhone(store.ProvisionedPhone{MAC: mac, Vendor: vendor, Model: model, ExtensionID: ext.ID, TemplateID: tm.ID}); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("no template for %s", vendor)
	}
	add("0c383e000001", "fanvil", "X3U")
	add("805ec0000001", "yealink", "T54W")

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "pbx.test:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Fanvil X3U: config points at the 320x240 16-bit BMP, generated from the built-in default image.
	cfg := get("/prov/0c383e000001.cfg").Body.String()
	m := regexp.MustCompile(`<Auto_Etc_Url>http://pbx.test:8080(/prov/[^<]+)</Auto_Etc_Url>`).FindStringSubmatch(cfg)
	if m == nil || !strings.HasSuffix(m[1], "wallpaper-320x240-16.bmp") {
		t.Fatalf("fanvil config should reference its BMP variant:\n%s", cfg)
	}
	rec := get(m[1])
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/bmp" || rec.Body.Len() != 66+320*240*2 {
		t.Fatalf("bad fanvil BMP: code=%d type=%s len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// Yealink T54W: JPEG at 480x272, and Config: name matches the downloaded file.
	ycfg := get("/prov/805ec0000001.cfg").Body.String()
	if !strings.Contains(ycfg, "wallpaper_upload.url = http://pbx.test:8080/prov/wallpaper-480x272.jpg") ||
		!strings.Contains(ycfg, "phone_setting.backgrounds = Config:wallpaper-480x272.jpg") {
		t.Fatalf("yealink config should reference its own JPEG variant:\n%s", ycfg)
	}
	rec = get("/prov/wallpaper-480x272.jpg")
	img, err := jpeg.Decode(rec.Body)
	if err != nil || img.Bounds().Dx() != 480 || img.Bounds().Dy() != 272 {
		t.Fatalf("bad yealink jpeg: %v", err)
	}

	// Unknown/arbitrary sizes are rejected.
	if rec := get("/prov/wallpaper-9999x9999.jpg"); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unsupported size, got %d", rec.Code)
	}

	// Uploading a new picture regenerates every variant from it.
	up := image.NewRGBA(image.Rect(0, 0, 1000, 700))
	for y := 0; y < 700; y++ {
		for x := 0; x < 1000; x++ {
			up.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var enc bytes.Buffer
	_ = jpeg.Encode(&enc, up, nil)
	decoded, err := decodeWallpaperUpload(&enc)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveCustomWallpaper(decoded); err != nil {
		t.Fatal(err)
	}
	n, err := prepareAllWallpaperVariants(decoded)
	if err != nil || n != len(phoneimage.AllProfiles()) {
		t.Fatalf("prepared %d of %d: %v", n, len(phoneimage.AllProfiles()), err)
	}
	for _, p := range phoneimage.AllProfiles() {
		if _, err := os.Stat(filepath.Join(wallpaperVariantDir, p.FileName())); err != nil {
			t.Fatalf("missing variant %s", p.FileName())
		}
	}
	rec = get("/prov/wallpaper-480x272.jpg")
	img, _ = jpeg.Decode(rec.Body)
	r, g, b, _ := img.At(240, 136).RGBA()
	if r>>8 < 200 || g>>8 > 60 || b>>8 > 60 {
		t.Fatalf("expected the uploaded red picture after upload, got rgb=%d,%d,%d", r>>8, g>>8, b>>8)
	}
	// Too-small uploads are refused.
	small := image.NewRGBA(image.Rect(0, 0, 50, 50))
	enc.Reset()
	_ = jpeg.Encode(&enc, small, nil)
	if _, err := decodeWallpaperUpload(&enc); err == nil {
		t.Fatalf("expected tiny image to be rejected")
	}
}
