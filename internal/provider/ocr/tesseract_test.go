package ocr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sampleRows is tesseract 5 TSV as it reads a word list, with what other versions and line ends
// add: a whole-number confidence, a word without one (-1), an empty word, rows without the text
// field.
var sampleRows = [][]string{
	{"level", "page_num", "block_num", "par_num", "line_num", "word_num", "left", "top", "width", "height", "conf", "text"},
	{"1", "1", "0", "0", "0", "0", "0", "0", "3136", "2200", "-1", ""},
	{"2", "1", "1", "0", "0", "0", "122", "114", "478", "58", "-1", ""},
	{"3", "1", "1", "1", "0", "0", "122", "114", "478", "58", "-1", ""},
	{"4", "1", "1", "1", "1", "0", "122", "114", "478", "58", "-1", ""},
	{"5", "1", "1", "1", "1", "1", "122", "114", "256", "58", "90.519981", "Wichtige"},
	{"5", "1", "1", "1", "1", "2", "402", "114", "198", "46", "89.480019", "Wörter"},
	{"2", "1", "2", "0", "0", "0", "124", "274", "1238", "892", "-1", ""},
	{"3", "1", "2", "1", "0", "0", "124", "274", "552", "54", "-1", ""},
	{"4", "1", "2", "1", "1", "0", "124", "274", "552", "54", "-1", ""},
	{"5", "1", "2", "1", "1", "1", "124", "274", "94", "46", "96", "der"},
	{"5", "1", "2", "1", "1", "2", "244", "274", "350", "54", "93.5", "Badeurlaub,"},
	{"5", "1", "2", "1", "1", "3", "622", "286", "54", "34", "95", "-e"},
	{"3", "1", "2", "2", "0", "0", "124", "394", "1238", "178", "-1", ""},
	{"4", "1", "2", "2", "1", "0", "124", "394", "800", "58", "-1", ""},
	{"5", "1", "2", "2", "1", "1", "124", "394", "84", "46", "92.25", "die"},
	{"5", "1", "2", "2", "1", "2", "234", "394", "538", "58", "-1", "Sehenswürdigkeit,"},
	{"5", "1", "2", "2", "1", "3", "780", "394", "10", "58", "95", " "},
	{"5", "1", "2", "2", "1", "4", "800", "406", "90", "34", "91.75", "-en"},
	{"4", "1", "2", "2", "2", "0", "124", "514", "1238", "62", "-1"},
	{"5", "1", "2", "2", "2", "1", "124", "514", "340", "62", "71.507294", "ein|steigen,"},
	{"5", "1", "2", "2", "2", "2", "494", "526", "56", "34", "93", "er"},
	{"5", "1", "2", "2", "2", "3", "574", "514", "164", "58", "92.673317", "steigt"},
	{"5", "1", "2", "2", "2", "4", "764", "514", "100", "54", "91.764587", "ein,"},
	{"4", "1", "2", "2", "3", "0", "124", "600", "40", "40", "-1", ""},
	{"5", "1", "2", "2", "3", "1", "124", "600", "20", "40", "95", ""},
	{"5", "1", "2", "2", "3", "2", "150", "600", "20", "40", "95"},
	{"3", "1", "2", "3", "0", "0", "124", "754", "504", "58", "-1", ""},
	{"4", "1", "2", "3", "1", "0", "124", "754", "504", "58", "-1", ""},
	{"5", "1", "2", "3", "1", "1", "124", "754", "220", "58", "96.290001", "Gepäck"},
	{"5", "1", "2", "3", "1", "2", "372", "754", "132", "58", "92.5", "(Sg.)"},
}

// sampleTSV is sampleRows with Windows line ends and no line end after the last row.
var sampleTSV = func() string {
	rows := make([]string, len(sampleRows))
	for i, r := range sampleRows {
		rows[i] = strings.Join(r, "\t")
	}
	return strings.Join(rows, "\r\n")
}()

// sampleLines is what sampleTSV reads as.
var sampleLines = []Line{
	{Text: "Wichtige Wörter", Conf: (90.519981 + 89.480019) / 2},
	{Text: "der Badeurlaub, -e", Conf: (96 + 93.5 + 95) / 3},
	// The word without a confidence is text only; the empty word is nothing.
	{Text: "die Sehenswürdigkeit, -en", Conf: (92.25 + 91.75) / 2},
	{Text: "ein|steigen, er steigt ein,", Conf: (71.507294 + 93 + 92.673317 + 91.764587) / 4},
	// Line 3 of that paragraph has no word: it is not a line.
	{Text: "Gepäck (Sg.)", Conf: (96.290001 + 92.5) / 2},
}

func sameLines(got, want []Line) bool {
	return slices.EqualFunc(got, want, func(a, b Line) bool {
		return a.Text == b.Text && math.Abs(a.Conf-b.Conf) < 1e-9
	})
}

func TestParseTSV_GroupsTheWordsIntoLines(t *testing.T) {
	if got := parseTSV(sampleTSV); !sameLines(got, sampleLines) {
		t.Errorf("parseTSV:\n got %+v\nwant %+v", got, sampleLines)
	}
	lf := strings.ReplaceAll(sampleTSV, "\r\n", "\n") + "\n"
	if got := parseTSV(lf); !sameLines(got, sampleLines) {
		t.Errorf("parseTSV with \\n line ends:\n got %+v\nwant %+v", got, sampleLines)
	}
	for _, empty := range []string{"", strings.Join(sampleRows[0], "\t") + "\n", "Empty page!!\n"} {
		if got := parseTSV(empty); len(got) != 0 {
			t.Errorf("parseTSV(%q) = %+v, want no lines", empty, got)
		}
	}
}

func jpegOf(tb testing.TB, img image.Image) []byte {
	tb.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 85}); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

func pngOf(tb testing.TB, img image.Image) []byte {
	tb.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

// page is a white w×h image with a black bar in the top quarter and a red block in the bottom right.
func page(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/10, h/10, w*9/10, h/4), image.Black, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/2, h/2, w*9/10, h*9/10), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	return img
}

// prepared runs prepare and decodes its PNG, which must be gray.
func prepared(t *testing.T, img []byte) *image.Gray {
	t.Helper()
	out, err := prepare(img)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("prepare must give a PNG")
	}
	dec, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode the PNG: %v", err)
	}
	g, ok := dec.(*image.Gray)
	if !ok {
		t.Fatalf("prepare must give a gray PNG, got %T", dec)
	}
	return g
}

func near(got, want uint8, tolerance int) bool {
	d := int(got) - int(want)
	return -tolerance <= d && d <= tolerance
}

func TestPrepare_GrayPNGTwiceTheSize(t *testing.T) {
	const w, h = 300, 200
	rgb := page(w, h)
	gray := image.NewGray(rgb.Bounds())
	draw.Draw(gray, gray.Bounds(), rgb, image.Point{}, draw.Src)
	for name, c := range map[string]struct {
		img       []byte
		tolerance int // JPEG is lossy
	}{
		"color JPEG": {jpegOf(t, rgb), 6},  // decodes to *image.YCbCr: its luma plane is used
		"gray JPEG":  {jpegOf(t, gray), 6}, // decodes to *image.Gray
		"PNG":        {pngOf(t, rgb), 0},   // decodes to *image.RGBA
	} {
		got := prepared(t, c.img)
		if got.Bounds() != image.Rect(0, 0, 2*w, 2*h) {
			t.Errorf("%s: %v, want exactly twice %d×%d", name, got.Bounds(), w, h)
			continue
		}
		// In the doubled image: paper above the bar, the bar, the red block (luma 76).
		for _, p := range []struct {
			x, y int
			want uint8
		}{{2 * w / 2, 2 * h / 20, 255}, {2 * w / 2, 2 * h / 6, 0}, {2 * w * 7 / 10, 2 * h * 7 / 10, 76}} {
			if v := got.GrayAt(p.x, p.y).Y; !near(v, p.want, c.tolerance) {
				t.Errorf("%s: gray at (%d,%d) = %d, want %d", name, p.x, p.y, v, p.want)
			}
		}
	}
}

func TestPrepare_TransparentIsWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 60)) // transparent
	draw.Draw(img, image.Rect(10, 20, 90, 40), image.Black, image.Point{}, draw.Src)
	got := prepared(t, pngOf(t, img))
	if got.Bounds() != image.Rect(0, 0, 200, 120) || got.GrayAt(10, 10).Y != 255 || got.GrayAt(100, 60).Y != 0 {
		t.Errorf("%v, paper %d, bar %d: want 200×120, 255 and 0", got.Bounds(), got.GrayAt(10, 10).Y, got.GrayAt(100, 60).Y)
	}
}

func TestPrepare_CapsTheLongSide(t *testing.T) {
	if got := prepared(t, jpegOf(t, page(2500, 1000))); got.Bounds() != image.Rect(0, 0, 4000, 1600) {
		t.Errorf("2500×1000: %v, want 4000×1600", got.Bounds())
	}
	for _, c := range []struct{ w, h, wantW, wantH int }{
		{1568, 1100, 3136, 2200}, // the service's largest tile: exactly twice
		{1100, 1568, 2200, 3136},
		{2000, 10, 4000, 20},
		{2500, 1000, 4000, 1600},
		{1000, 8000, 500, 4000}, // over the cap as it is: smaller
		{9000, 1, 4000, 1},      // never 0
	} {
		if w, h := outSize(c.w, c.h); w != c.wantW || h != c.wantH {
			t.Errorf("outSize(%d, %d) = %d×%d, want %d×%d", c.w, c.h, w, h, c.wantW, c.wantH)
		}
	}
}

// pngHeader is the start of a PNG declaring a w×h gray image: all that image.DecodeConfig reads.
func pngHeader(w, h uint32) []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 0, 0, 0, 0) // 8-bit gray, deflate, adaptive filter, not interlaced
	out := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), 13)
	out = append(out, ihdr...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(ihdr))
}

func TestPrepare_RefusesHugeAndBrokenImages(t *testing.T) {
	if _, err := prepare(pngHeader(10000, 5000)); err == nil || !strings.Contains(err.Error(), "10000×5000") {
		t.Errorf("50 M pixels must be refused for their size before decoding: %v", err)
	}
	for name, img := range map[string][]byte{
		"garbage":    []byte("this is not an image"),
		"cut JPEG":   jpegOf(t, page(300, 200))[:300],
		"empty file": nil,
	} {
		if _, err := prepare(img); err == nil || !strings.HasPrefix(err.Error(), "ocr: ") {
			t.Errorf("%s: %v, want an ocr: error", name, err)
		}
	}
}

// recolored is blockText with its paper and ink in other shades of gray.
func recolored(text string, dot int, paper, ink uint8) *image.Gray {
	img := blockText(text, dot)
	for i, v := range img.Pix {
		if v == 255 {
			img.Pix[i] = paper
		} else {
			img.Pix[i] = ink
		}
	}
	return img
}

// darkMode is text as a dark-mode screen shows it: light gray letters (200) on near-black (30).
func darkMode(text string, dot int) *image.Gray { return recolored(text, dot, 30, 200) }

// shares is a 100×100 gray image made of the given shades, each on its share of the pixels (in %).
func shares(parts ...[2]int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, 100, 100))
	i := 0
	for _, p := range parts {
		for range p[1] * 100 {
			img.Pix[i] = uint8(p[0])
			i++
		}
	}
	return img
}

func TestLightOnDark(t *testing.T) {
	// A white page with a dark-mode screenshot pasted in its middle.
	pasted := image.NewGray(image.Rect(0, 0, 900, 400))
	draw.Draw(pasted, pasted.Bounds(), image.White, image.Point{}, draw.Src)
	shot := darkMode("HALLO WELT", 6) // 408×90
	at := image.Rect(250, 150, 250+shot.Rect.Dx(), 150+shot.Rect.Dy())
	draw.Draw(pasted, at, shot, image.Point{}, draw.Src)

	for name, c := range map[string]struct {
		img  *image.Gray
		want bool
	}{
		"dark-mode screenshot":                       {darkMode("HALLO WELT", 6), true},
		"dark mode, the text 4% of it":               {shares([2]int{30, 95}, [2]int{45, 1}, [2]int{200, 4}), true},
		"black text on white":                        {blockText("HALLO WELT", 6), false},
		"a dim page: paper 80, text 30":              {recolored("HALLO WELT", 6, 80, 30), false},
		"gray UI, white text: median 120":            {recolored("HALLO WELT", 6, 120, 250), false},
		"all black":                                  {shares([2]int{0, 100}), false},
		"black with a few bright specks":             {shares([2]int{0, 99}, [2]int{255, 1}), false},
		"the screenshot cut out of the page":         {pasted.SubImage(at).(*image.Gray), true}, // reads only its Rect, by Stride
		"the page around it is still black on white": {pasted, false},
	} {
		if got := lightOnDark(c.img); got != c.want {
			t.Errorf("%s: lightOnDark = %v, want %v", name, got, c.want)
		}
	}
}

func TestPrepare_InvertsLightTextOnDark(t *testing.T) {
	const dot = 6
	shot := darkMode("HALLO WELT", dot) // 408×90: not a whole number of JPEG blocks, so its luma rows are padded
	rgb := image.NewRGBA(shot.Rect)
	draw.Draw(rgb, rgb.Rect, shot, image.Point{}, draw.Src)
	dim := recolored("HALLO WELT", dot, 80, 30)
	// In the doubled image: the background left of the H, and the middle of the H's left stroke.
	bg, ink := image.Pt(2*dot, 2*dot), image.Pt(9*dot, 15*dot)
	for name, c := range map[string]struct {
		img             []byte
		wantBG, wantInk uint8
		tolerance       int // JPEG is lossy
	}{
		"dark mode, PNG":        {pngOf(t, shot), 225, 55, 0},
		"dark mode, color JPEG": {jpegOf(t, rgb), 225, 55, 12}, // decodes to *image.YCbCr: its luma plane is inverted
		"dim page: as it is":    {pngOf(t, dim), 80, 30, 0},
	} {
		got := prepared(t, c.img)
		if got.Bounds() != image.Rect(0, 0, 2*shot.Rect.Dx(), 2*shot.Rect.Dy()) {
			t.Errorf("%s: %v, want twice %v", name, got.Bounds(), shot.Rect)
			continue
		}
		if v := got.GrayAt(bg.X, bg.Y).Y; !near(v, c.wantBG, c.tolerance) {
			t.Errorf("%s: background %d, want %d", name, v, c.wantBG)
		}
		if v := got.GrayAt(ink.X, ink.Y).Y; !near(v, c.wantInk, c.tolerance) {
			t.Errorf("%s: letters %d, want %d", name, v, c.wantInk)
		}
	}
}

// textTile is a JPEG of the size of the service's largest tiles: lines of dark letter-like strokes
// on slightly uneven paper.
func textTile(tb testing.TB) []byte {
	const w, h = 1568, 1100
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(1))
	for y := range h {
		for x := range w {
			v := uint8(215 + r.Intn(30))
			if y%40 >= 10 && y%40 < 34 && (x/4)%3 == 0 && r.Intn(4) > 0 {
				v = uint8(20 + r.Intn(40))
			}
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = v, v-5, v-10, 255
		}
	}
	return jpegOf(tb, img)
}

// BenchmarkPrepare prepares a 1568×1100 JPEG tile (~80 ms on an i5-12400F: decoding 25, the
// scaling 47, the PNG 6).
func BenchmarkPrepare(b *testing.B) {
	img := textTile(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := prepare(img); err != nil {
			b.Fatal(err)
		}
	}
}

// The Read tests run the test binary itself as tesseract: with fakeEnv set it runs only
// TestFakeTesseract, which acts by the mode in fakeEnv.
const (
	fakeEnv     = "LEARNWORDS_FAKE_TESSERACT"
	fakeLockEnv = "LEARNWORDS_FAKE_TESSERACT_LOCK" // the lock file of the "serial" mode
)

// The fake is given fakeW×fakeH images, so it gets a 2×-sized gray PNG on stdin.
const fakeW, fakeH = 120, 80

func newFake(t *testing.T, mode string) *Tesseract {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeEnv, mode)
	return &Tesseract{
		bin: exe, lang: "deu", timeout: 20 * time.Second, slots: make(chan struct{}, 2),
		dir:    filepath.Join(t.TempDir(), "work"), // not made yet
		prefix: []string{"-test.run=^TestFakeTesseract$", "--"},
	}
}

func fakeImage(t *testing.T) []byte { return jpegOf(t, page(fakeW, fakeH)) }

// TestFakeTesseract is the fake tesseract when a Read test runs the test binary as one, and does
// nothing otherwise.
func TestFakeTesseract(t *testing.T) {
	if mode := os.Getenv(fakeEnv); mode != "" {
		os.Exit(fakeTesseract(mode)) // before the testing package prints anything to stdout
	}
}

// fakeTesseract checks that it was run as Read runs tesseract, then by mode: "ok" prints
// sampleTSV, "pwd" a line with its working directory, "slow" never ends, "fail" fails as tesseract
// does without its model, "serial" holds a lock file for a while (and fails if another one has it).
func fakeTesseract(mode string) int {
	fail := func(format string, args ...any) int {
		fmt.Fprintf(os.Stderr, "fake tesseract: "+format+"\n", args...)
		return 2
	}
	want := []string{"stdin", "stdout", "-l", "deu", "--psm", "3", "tsv"}
	if args := os.Args[1:]; len(args) < len(want) || !slices.Equal(args[len(args)-len(want):], want) {
		return fail("run with %q, want them to end with %q", args, want)
	}
	if v := os.Getenv("OMP_THREAD_LIMIT"); v != "1" {
		return fail("OMP_THREAD_LIMIT=%q, want 1", v)
	}
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fail("read stdin: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(in))
	if err != nil {
		return fail("stdin is not a PNG: %v", err)
	}
	if _, ok := img.(*image.Gray); !ok || img.Bounds() != image.Rect(0, 0, 2*fakeW, 2*fakeH) {
		return fail("stdin is a %T of %v, want a %d×%d *image.Gray", img, img.Bounds(), 2*fakeW, 2*fakeH)
	}
	switch mode {
	case "ok":
		fmt.Print(sampleTSV)
	case "pwd":
		dir, err := os.Getwd()
		if err != nil {
			return fail("getwd: %v", err)
		}
		fmt.Printf("%s\n5\t1\t1\t1\t1\t1\t0\t0\t10\t10\t96\t%s\n", strings.Join(sampleRows[0], "\t"), dir)
	case "slow":
		time.Sleep(time.Minute)
	case "fail":
		fmt.Fprintln(os.Stderr, "Error opening data file /usr/share/tessdata/deu.traineddata")
		fmt.Fprintln(os.Stderr, "Failed loading language 'deu'")
		return 1
	case "serial":
		lock := os.Getenv(fakeLockEnv)
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fail("another tesseract is running: %v", err)
		}
		f.Close()
		time.Sleep(300 * time.Millisecond)
		if err := os.Remove(lock); err != nil {
			return fail("remove the lock: %v", err)
		}
		fmt.Print(sampleTSV)
	default:
		return fail("unknown mode %q", mode)
	}
	return 0
}

func TestRead_RunsTesseractOnThePreparedImage(t *testing.T) {
	lines, err := newFake(t, "ok").Read(context.Background(), fakeImage(t))
	if err != nil || !sameLines(lines, sampleLines) {
		t.Errorf("Read: %+v, %v; want %+v", lines, err, sampleLines)
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	sa, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(sa, sb)
}

func TestRead_RunsTesseractInItsOwnDirectory(t *testing.T) {
	tess := newFake(t, "pwd")
	lines, err := tess.Read(context.Background(), fakeImage(t))
	if err != nil || len(lines) != 1 {
		t.Fatalf("Read: %+v, %v", lines, err)
	}
	if !sameDir(t, lines[0].Text, tess.dir) {
		t.Errorf("tesseract ran in %s, want %s (made by Read)", lines[0].Text, tess.dir)
	}

	// A directory that cannot be made: tesseract runs in ours.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tess.dir = filepath.Join(file, "work")
	lines, err = tess.Read(context.Background(), fakeImage(t))
	if err != nil || len(lines) != 1 {
		t.Fatalf("Read without a work directory: %+v, %v", lines, err)
	}
	if wd, _ := os.Getwd(); !sameDir(t, lines[0].Text, wd) {
		t.Errorf("tesseract ran in %s, want our own %s", lines[0].Text, wd)
	}
}

func TestRead_KillsATesseractThatTakesTooLong(t *testing.T) {
	tess := newFake(t, "slow")
	tess.timeout = 500 * time.Millisecond
	start := time.Now()
	_, err := tess.Read(context.Background(), fakeImage(t))
	if err == nil || err.Error() != "ocr: tesseract timed out after 500ms" {
		t.Errorf("Read: %v, want it to say it timed out", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Error("Read's own timeout must not look like the caller's deadline")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("Read took %v: the slow tesseract must be killed", took)
	}
}

func TestRead_TesseractFailingGivesItsStderr(t *testing.T) {
	_, err := newFake(t, "fail").Read(context.Background(), fakeImage(t))
	if err == nil || !strings.HasPrefix(err.Error(), "ocr: tesseract: exit status 1: ") ||
		!strings.Contains(err.Error(), "deu.traineddata Failed loading language 'deu'") {
		t.Errorf("Read: %v, want the exit status and stderr", err)
	}
}

func TestRead_NoMoreTesseractsThanSlots(t *testing.T) {
	tess := newFake(t, "serial")
	tess.slots = make(chan struct{}, 1)
	t.Setenv(fakeLockEnv, filepath.Join(t.TempDir(), "running"))
	img := fakeImage(t)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = tess.Read(context.Background(), img)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("Read %d: %v (two tesseracts ran at once)", i, err)
		}
	}
}

// busy is a Tesseract whose only slot another Read has.
func busy(timeout time.Duration) *Tesseract {
	t := &Tesseract{bin: "tesseract", lang: "deu", timeout: timeout, slots: make(chan struct{}, 1)}
	t.slots <- struct{}{}
	return t
}

func TestRead_WaitingForASlotEnds(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		start := time.Now()
		_, err := busy(time.Minute).Read(ctx, fakeImage(t))
		if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
			t.Errorf("Read: %v after %v, want context.Canceled at once", err, time.Since(start))
		}
	})
	t.Run("the caller's deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		if _, err := busy(time.Minute).Read(ctx, fakeImage(t)); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Read: %v, want context.DeadlineExceeded", err)
		}
	})
	t.Run("its own timeout", func(t *testing.T) {
		_, err := busy(100*time.Millisecond).Read(context.Background(), fakeImage(t))
		if err == nil || err.Error() != "ocr: waiting for a free tesseract timed out after 100ms" {
			t.Errorf("Read: %v, want it to say it timed out", err)
		}
	})
}

func TestAvailable_LooksForTheBinary(t *testing.T) {
	if err := (&Tesseract{bin: "learnwords-no-such-tesseract"}).Available(); err == nil {
		t.Error("a binary that does not exist must not be available")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Tesseract{bin: exe}).Available(); err != nil {
		t.Errorf("an existing binary: %v", err)
	}
}

// blockFont is a 5×7 dot font with the letters of the real tesseract test.
var blockFont = map[rune][7]string{
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'H': {"#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'O': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'W': {"#...#", "#...#", "#...#", "#.#.#", "#.#.#", "#.#.#", ".#.#."},
}

// blockText is text in blockFont, black on white, each dot dot×dot pixels.
func blockText(text string, dot int) *image.Gray {
	n := len([]rune(text))
	img := image.NewGray(image.Rect(0, 0, (6*n+8)*dot, 15*dot))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i, r := range []rune(text) {
		for row, dots := range blockFont[r] {
			for col, c := range dots {
				if c == '#' {
					x, y := (4+6*i+col)*dot, (4+row)*dot
					draw.Draw(img, image.Rect(x, y, x+dot, y+dot), image.Black, image.Point{}, draw.Src)
				}
			}
		}
	}
	return img
}

// TestRead_RealTesseract reads a printed line with the real tesseract where it is installed (in
// the Docker image; skipped elsewhere).
func TestRead_RealTesseract(t *testing.T) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		t.Skip("tesseract is not installed")
	}
	tess := New()
	if err := tess.Available(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	lines, err := tess.Read(context.Background(), jpegOf(t, blockText("HALLO WELT", 6)))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	t.Logf("read %+v in %v", lines, time.Since(start))
	if len(lines) != 1 || !strings.Contains(lines[0].Text, "HALLO") || lines[0].Conf < 50 || lines[0].Conf > 100 {
		t.Errorf("Read: %+v, want the line HALLO WELT", lines)
	}

	// The same line on a dark-mode screen: light letters on near-black.
	lines, err = tess.Read(context.Background(), jpegOf(t, darkMode("HALLO WELT", 6)))
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0].Text, "HALLO") {
		t.Errorf("Read of dark mode: %+v, %v, want the line HALLO WELT", lines, err)
	}

	// A blank page has no lines, and that is no error.
	blank := image.NewGray(image.Rect(0, 0, 400, 300))
	draw.Draw(blank, blank.Bounds(), image.White, image.Point{}, draw.Src)
	if lines, err := tess.Read(context.Background(), pngOf(t, blank)); err != nil || len(lines) != 0 {
		t.Errorf("Read of a blank page: %+v, %v", lines, err)
	}
}
