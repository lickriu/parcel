package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Keep memory bounded when multiple large photos arrive together.
var decoders = make(chan struct{}, 2)

func (s *server) preview(ctx context.Context, t *transfer) bool {
	switch strings.ToLower(filepath.Ext(t.Name)) {
	case ".jpg", ".jpeg", ".png", ".webp":
	default:
		return false
	}
	if t.Size > 16<<20 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case decoders <- struct{}{}:
		defer func() { <-decoders }()
	case <-ctx.Done():
		return false
	}
	source, err := s.store.open(ctx, t)
	if err != nil {
		return false
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, t.Size))
	if err != nil {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 20000000/cfg.Height {
		return false
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	scale := min(1.0, 960.0/float64(max(cfg.Width, cfg.Height)))
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(cfg.Width)*scale)), max(1, int(float64(cfg.Height)*scale))))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var result bytes.Buffer
	if jpeg.Encode(&result, dst, &jpeg.Options{Quality: 76}) != nil {
		return false
	}
	return os.WriteFile(s.data.path(t.ID, "preview.jpg"), result.Bytes(), 0600) == nil
}
