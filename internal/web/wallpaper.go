package web

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"sideband/internal/phoneimage"
)

const (
	customWallpaperPath = "uploads/wallpaper.jpg"
	wallpaperVariantDir = "uploads/wallpapers"
)

var wallpaperMu sync.Mutex

// wallpaperSource returns the current wallpaper picture: the uploaded one, or the built-in default.
func wallpaperSource() (image.Image, error) {
	data, err := os.ReadFile(customWallpaperPath)
	if err != nil || len(data) == 0 {
		data, err = staticFS.ReadFile("static/wallpaper.jpg")
		if err != nil {
			return nil, err
		}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// wallpaperVariant returns the converted wallpaper for a profile, generating (and caching to disk)
// it from the current source picture when missing. This covers the built-in default image too.
func wallpaperVariant(p phoneimage.Profile) ([]byte, error) {
	path := filepath.Join(wallpaperVariantDir, p.FileName())
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		return data, nil
	}
	wallpaperMu.Lock()
	defer wallpaperMu.Unlock()
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		return data, nil
	}
	src, err := wallpaperSource()
	if err != nil {
		return nil, err
	}
	data, err := phoneimage.Render(src, p)
	if err != nil {
		return nil, err
	}
	writeFileAtomic(path, data)
	return data, nil
}

func writeFileAtomic(path string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

// resetWallpaperVariants discards cached variants; they are regenerated from the current source.
func resetWallpaperVariants() {
	wallpaperMu.Lock()
	defer wallpaperMu.Unlock()
	_ = os.RemoveAll(wallpaperVariantDir)
}

// prepareAllWallpaperVariants converts src for every supported screen profile, so a bad image
// is caught at upload time and phones never wait on conversion.
func prepareAllWallpaperVariants(src image.Image) (int, error) {
	wallpaperMu.Lock()
	defer wallpaperMu.Unlock()
	_ = os.RemoveAll(wallpaperVariantDir)
	n := 0
	for _, p := range phoneimage.AllProfiles() {
		data, err := phoneimage.Render(src, p)
		if err != nil {
			return n, fmt.Errorf("%s: %w", p.FileName(), err)
		}
		writeFileAtomic(filepath.Join(wallpaperVariantDir, p.FileName()), data)
		n++
	}
	return n, nil
}

// serveWallpaperVariant serves /prov/wallpaper-<w>x<h>[-<depth>].<jpg|bmp>.
func (s *Server) serveWallpaperVariant(w http.ResponseWriter, r *http.Request, name string) {
	p, ok := phoneimage.ProfileByFileName(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := wallpaperVariant(p)
	if err != nil {
		http.Error(w, "wallpaper unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", p.ContentType())
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(data)
}

// decodeWallpaperUpload reads and validates an uploaded picture (JPEG or PNG).
func decodeWallpaperUpload(f io.Reader) (image.Image, error) {
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width > phoneimage.MaxSourceSide || cfg.Height > phoneimage.MaxSourceSide {
		return nil, fmt.Errorf("image is %dx%d; the maximum is %dx%d", cfg.Width, cfg.Height, phoneimage.MaxSourceSide, phoneimage.MaxSourceSide)
	}
	if cfg.Width < 160 || cfg.Height < 120 {
		return nil, fmt.Errorf("image is %dx%d; it must be at least 160x120", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, err
}

// saveCustomWallpaper stores the uploaded picture (re-encoded as high-quality JPEG) as the source.
func saveCustomWallpaper(img image.Image) error {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(customWallpaperPath), 0o755); err != nil {
		return err
	}
	tmp := customWallpaperPath + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, customWallpaperPath)
}
