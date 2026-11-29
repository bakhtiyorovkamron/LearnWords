// photo_tiles.go: cuts a big photo (a textbook spread, a tall page) into tiles that are read
// separately, so small print stays legible and the word list is not cut off.
package service

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // decoder

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // decoder
)

const (
	// A side longer than this is cut in two: the width of a spread or landscape page, the height of
	// each part. Smaller photos stay whole.
	tileSplitAbove = 1400
	// Each side of a cut reaches this share of the cut dimension past the middle, so a line on the
	// edge is in both tiles.
	tileOverlapPercent = 6
	maxPhotoTiles      = 4
	tileMaxSide        = 1568 // the AI scales anything larger down
	tileJPEGQuality    = 85
	// A small file can declare a huge image; above this it is not decoded here.
	maxPhotoPixels = 64_000_000
)

// SplitPhoto returns the photo (JPEG, PNG or WebP) as 1, 2 or 4 JPEG tiles in reading order
// (left-top, left-bottom, right-top, right-bottom), turned upright by its EXIF orientation and each
// at most tileMaxSide on the long side.
func SplitPhoto(img []byte) ([][]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("decode photo: %w", err)
	}
	if format != "jpeg" && format != "png" && format != "webp" {
		return nil, fmt.Errorf("decode photo: %s is not split", format)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPhotoPixels {
		return nil, fmt.Errorf("decode photo: %d×%d is too large", cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("decode photo: %w", err)
	}
	orientation := 1
	if format == "jpeg" {
		orientation = exifOrientation(img)
	}
	page := upright(src, orientation)

	var tiles [][]byte
	for _, r := range tileRects(page.Bounds().Dx(), page.Bounds().Dy()) {
		tile, err := encodeTile(page, r)
		if err != nil {
			return nil, err
		}
		tiles = append(tiles, tile)
	}
	return tiles, nil
}

// tileRects is where a w×h photo is cut. A spread or landscape page (aspect ≥ 1.25) is cut into
// left and right halves; each half, or a narrower photo itself, into top and bottom.
func tileRects(w, h int) []image.Rectangle {
	columns := []image.Rectangle{image.Rect(0, 0, w, h)}
	if 4*w >= 5*h && w > tileSplitAbove {
		over := w * tileOverlapPercent / 100
		columns = []image.Rectangle{image.Rect(0, 0, w/2+over, h), image.Rect(w/2-over, 0, w, h)}
	}
	if h <= tileSplitAbove {
		return columns
	}
	over := h * tileOverlapPercent / 100
	rects := make([]image.Rectangle, 0, maxPhotoTiles)
	for _, c := range columns {
		rects = append(rects, image.Rect(c.Min.X, 0, c.Max.X, h/2+over), image.Rect(c.Min.X, h/2-over, c.Max.X, h))
	}
	return rects
}

// encodeTile cuts r out of page, scales it down to tileMaxSide if needed and encodes it as JPEG.
func encodeTile(page *image.RGBA, r image.Rectangle) ([]byte, error) {
	w, h := r.Dx(), r.Dy()
	if long := max(w, h); long > tileMaxSide {
		w, h = max(1, w*tileMaxSide/long), max(1, h*tileMaxSide/long)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == r.Dx() && h == r.Dy() {
		draw.Draw(dst, dst.Bounds(), page, r.Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), page, r, draw.Src, nil)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: tileJPEGQuality}); err != nil {
		return nil, fmt.Errorf("encode tile: %w", err)
	}
	return out.Bytes(), nil
}

// upright copies src onto white (JPEG has no transparency) and applies the EXIF orientation (1-8).
func upright(src image.Image, orientation int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	flat := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, src.Bounds().Min, draw.Over)
	if orientation < 2 || orientation > 8 {
		return flat
	}
	size := image.Rect(0, 0, w, h)
	if orientation >= 5 { // turned a quarter: width and height swap
		size = image.Rect(0, 0, h, w)
	}
	dst := image.NewRGBA(size)
	for y := range h {
		for x := range w {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			from, to := flat.PixOffset(x, y), dst.PixOffset(dx, dy)
			copy(dst.Pix[to:to+4], flat.Pix[from:from+4])
		}
	}
	return dst
}

// exifOrientation reads the Orientation tag of a JPEG; 1 (upright) when there is none or the data
// is malformed.
func exifOrientation(b []byte) int {
	// Segments after the start marker: FF, marker, big-endian length (counting itself), data.
	for i := 2; i+4 <= len(b) && b[i] == 0xFF; {
		marker, n := b[i+1], int(binary.BigEndian.Uint16(b[i+2:]))
		if marker == 0xDA || n < 2 || i+2+n > len(b) { // image data starts, or a broken length
			break
		}
		seg := b[i+4 : i+2+n]
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation finds tag 0x0112 in the first directory of an EXIF (TIFF) block.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if string(t[:2]) == "II" {
		order = binary.LittleEndian
	}
	dir := int64(order.Uint32(t[4:]))
	if dir+2 > int64(len(t)) {
		return 1
	}
	count := int64(order.Uint16(t[dir:]))
	for e := dir + 2; count > 0 && e+12 <= int64(len(t)); e, count = e+12, count-1 {
		if order.Uint16(t[e:]) == 0x0112 {
			if v := int(order.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}
