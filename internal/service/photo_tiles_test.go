package service

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func blank(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	return img
}

// withOrientation puts an EXIF block carrying only the Orientation tag right after the JPEG's start.
func withOrientation(jpg []byte, o uint16, order binary.ByteOrder) []byte {
	tiff := []byte("MM")
	if order == binary.ByteOrder(binary.LittleEndian) {
		tiff = []byte("II")
	}
	u16 := func(v uint16) { b := make([]byte, 2); order.PutUint16(b, v); tiff = append(tiff, b...) }
	u32 := func(v uint32) { b := make([]byte, 4); order.PutUint32(b, v); tiff = append(tiff, b...) }
	u16(42)
	u32(8) // the first directory
	u16(1) // one entry
	u16(0x0112)
	u16(3) // SHORT
	u32(1)
	u16(o)
	u16(0)
	u32(0)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, 0xFF, 0xE1, byte((len(seg)+2)>>8), byte(len(seg)+2))
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func decodeTile(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("a tile must be a JPEG: %v", err)
	}
	return img
}

func isDark(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	return r < 0x6000 && g < 0x6000 && b < 0x6000
}

func TestSplitPhoto_TileCountsAndSizes(t *testing.T) {
	for name, c := range map[string]struct {
		w, h, tiles int
	}{
		"spread":                   {3000, 2000, 4},
		"spread shrunk to 3200":    {3200, 2400, 4},
		"tall page":                {1200, 1700, 2},
		"small photo":              {900, 700, 1},
		"low landscape":            {2000, 900, 2},
		"square above the height":  {1500, 1500, 2},
		"just under the threshold": {1400, 1100, 1},
	} {
		tiles, err := SplitPhoto(jpegOf(t, blank(c.w, c.h)))
		if err != nil || len(tiles) != c.tiles {
			t.Errorf("%s %d×%d: %d tiles (%v), want %d", name, c.w, c.h, len(tiles), err, c.tiles)
			continue
		}
		for i, tile := range tiles {
			b := decodeTile(t, tile).Bounds()
			if max(b.Dx(), b.Dy()) > tileMaxSide {
				t.Errorf("%s tile %d: %d×%d is over %d", name, i, b.Dx(), b.Dy(), tileMaxSide)
			}
		}
	}
}

func TestTileRects_OverlapAndReadingOrder(t *testing.T) {
	got := tileRects(3000, 2000) // 6%: 180 px across, 120 px down
	want := []image.Rectangle{
		image.Rect(0, 0, 1680, 1120), image.Rect(0, 880, 1680, 2000), // left: top, bottom
		image.Rect(1320, 0, 3000, 1120), image.Rect(1320, 880, 3000, 2000), // right: top, bottom
	}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tile %d: %v, want %v", i, got[i], want[i])
		}
	}
}

func TestSplitPhoto_ALineOnTheCutIsInBothTiles(t *testing.T) {
	img := blank(1200, 1700)
	draw.Draw(img, image.Rect(0, 840, 1200, 860), image.Black, image.Point{}, draw.Src) // across the middle
	tiles, err := SplitPhoto(jpegOf(t, img))
	if err != nil || len(tiles) != 2 {
		t.Fatal(len(tiles), err)
	}
	top, bottom := decodeTile(t, tiles[0]), decodeTile(t, tiles[1])
	// top is 0..952, bottom 748..1700: the line is at 850 of the page
	if !isDark(top, 600, 850) || !isDark(bottom, 600, 850-748) {
		t.Error("the line on the cut must be in both tiles")
	}
}

func TestSplitPhoto_EXIFOrientationIsAppliedFirst(t *testing.T) {
	// Stored lying down (900×700 sensor data) with a black block in the top-left corner.
	img := blank(900, 700)
	draw.Draw(img, image.Rect(0, 0, 200, 100), image.Black, image.Point{}, draw.Src)
	jpg := jpegOf(t, img)

	for _, c := range []struct {
		o            uint16
		w, h         int
		darkX, darkY int // inside the block after turning
	}{
		{1, 900, 700, 100, 50},
		{3, 900, 700, 800, 650}, // upside down
		{6, 700, 900, 650, 100}, // a quarter clockwise: the corner moves to the top right
		{8, 700, 900, 50, 800},  // a quarter the other way: to the bottom left
	} {
		for _, order := range []binary.ByteOrder{binary.BigEndian, binary.LittleEndian} {
			tiles, err := SplitPhoto(withOrientation(jpg, c.o, order))
			if err != nil || len(tiles) != 1 {
				t.Fatal(c.o, len(tiles), err)
			}
			got := decodeTile(t, tiles[0])
			if got.Bounds().Dx() != c.w || got.Bounds().Dy() != c.h || !isDark(got, c.darkX, c.darkY) {
				t.Errorf("orientation %d (%v): %v, dark at (%d,%d) = %v", c.o, order, got.Bounds(), c.darkX, c.darkY, isDark(got, c.darkX, c.darkY))
			}
		}
	}

	// a phone held upright: 2000×1500 stored, turned → a 1500×2000 page, so top and bottom only
	tiles, err := SplitPhoto(withOrientation(jpegOf(t, blank(2000, 1500)), 6, binary.BigEndian))
	if err != nil || len(tiles) != 2 {
		t.Errorf("split after turning: %d tiles, %v", len(tiles), err)
	}
}

func TestSplitPhoto_TransparencyBecomesWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 500, 500)) // fully transparent
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	tiles, err := SplitPhoto(b.Bytes())
	if err != nil || len(tiles) != 1 || isDark(decodeTile(t, tiles[0]), 250, 250) {
		t.Fatalf("%d %v", len(tiles), err)
	}
}

func TestSplitPhoto_Refuses(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 10, 10), color.Palette{color.White}), nil); err != nil {
		t.Fatal(err)
	}
	huge := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x4e\x20\x00\x00\x4e\x20\x08\x02\x00\x00\x00") // 20000×20000
	huge = binary.BigEndian.AppendUint32(huge, crc32.ChecksumIEEE(huge[12:]))
	if _, err := SplitPhoto(huge); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("a huge image must be refused by its size, before decoding: %v", err)
	}
	for name, data := range map[string][]byte{"garbage": pngBytes, "gif": g.Bytes(), "huge": huge} {
		if tiles, err := SplitPhoto(data); err == nil {
			t.Errorf("%s: %d tiles, want an error", name, len(tiles))
		}
	}
}

func TestExifOrientation_MalformedIsUpright(t *testing.T) {
	full := withOrientation(jpegOf(t, blank(10, 10)), 6, binary.BigEndian)
	for n := range 40 {
		_ = exifOrientation(full[:n]) // must not panic on a cut-off file
	}
	if got := exifOrientation(full); got != 6 {
		t.Errorf("orientation %d", got)
	}
	if got := exifOrientation(jpegOf(t, blank(10, 10))); got != 1 {
		t.Errorf("no EXIF: %d", got)
	}
}
