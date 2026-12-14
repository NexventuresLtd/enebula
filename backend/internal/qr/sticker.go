package qr

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"

	rscqr "rsc.io/qr"
)

// Sticker geometry: each QR module is StickerScale pixels and the code has a
// quiet zone of StickerQuietZone white modules on every side.
const (
	StickerScale     = 10
	StickerQuietZone = 4
)

// Sticker renders url as a printable black-on-white QR code PNG, error
// correction level M (as the legacy generator). Unlike the legacy sticker it
// carries no caption: the admin console labels it.
func Sticker(url string) ([]byte, error) {
	code, err := rscqr.Encode(url, rscqr.M)
	if err != nil {
		return nil, fmt.Errorf("qr: encode: %w", err)
	}
	// Drawn here: rsc.io/qr's Code.Image ignores Scale and the quiet zone
	// when it reads pixels, so its image is not a scannable code.
	side := (code.Size + 2*StickerQuietZone) * StickerScale
	img := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{color.Gray{Y: 0xFF}, color.Gray{Y: 0}})
	for my := 0; my < code.Size; my++ {
		for mx := 0; mx < code.Size; mx++ {
			if !code.Black(mx, my) {
				continue
			}
			x0, y0 := (mx+StickerQuietZone)*StickerScale, (my+StickerQuietZone)*StickerScale
			for y := y0; y < y0+StickerScale; y++ {
				for x := x0; x < x0+StickerScale; x++ {
					img.SetColorIndex(x, y, 1)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("qr: png: %w", err)
	}
	return buf.Bytes(), nil
}
