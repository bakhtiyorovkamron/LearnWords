// Package ocr reads the text off an image with tesseract, a program in the runtime image: it runs
// on our own server, so a photo read this way costs no AI call.
package ocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // decoder
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // decoder

	"learnwords/internal/domain"
)

// Line is a line of text read off an image, with the mean confidence of its words (0-100).
type Line = domain.OCRLine

const (
	// readTimeout bounds one Read (waiting for a free slot included).
	readTimeout = 20 * time.Second
	// A small file can declare a huge image; above this it is not decoded.
	maxPixels = 40_000_000
	// The long side of the image tesseract reads is at most this. The service's tiles (≤ 1568 px)
	// are always doubled exactly.
	maxSide = 4000
	// The upscaling goes through an RGBA band of this many rows.
	bandRows = 64
	// This much of the end of tesseract's stderr is kept for the error message.
	maxStderr = 2 << 10
	// An image whose median gray is below this, and whose background is at its dark end, is light
	// text on a dark background (a dark-mode screenshot): it is inverted, see lightOnDark.
	darkMedian = 100
)

// slots lets one tesseract per CPU run at a time on the whole server: each runs on one thread
// (OMP_THREAD_LIMIT=1), and a burst of photos waits for a slot instead of starting dozens of them.
var slots = make(chan struct{}, max(1, runtime.NumCPU()))

// errTimedOut is the cause of a Read that ran out of its own time.
var errTimedOut = errors.New("ocr: read timed out")

// Tesseract runs the tesseract binary: `tesseract stdin stdout -l deu --psm 3 tsv`. It is safe
// for concurrent use.
type Tesseract struct {
	bin     string
	lang    string
	timeout time.Duration
	slots   chan struct{} // the server's semaphore (slots); tests use their own
	dir     string        // where tesseract runs, see workDir; "" runs it in our own directory
	prefix  []string      // arguments before tesseract's own: only the tests' fake tesseract needs them
}

// New returns the German reader (tesseract with the deu model).
func New() *Tesseract {
	return &Tesseract{
		bin: "tesseract", lang: "deu", timeout: readTimeout, slots: slots,
		dir: filepath.Join(os.TempDir(), "learnwords-tesseract"),
	}
}

// Available reports whether the tesseract binary can be found (it is in the Docker image, maybe
// not on a developer's machine).
func (t *Tesseract) Available() error {
	if _, err := exec.LookPath(t.bin); err != nil {
		return fmt.Errorf("ocr: %w", err)
	}
	return nil
}

// Read returns the lines of text of img (JPEG, PNG or WebP, upright) in reading order. The whole
// call, waiting for a free tesseract included, takes at most 20 s. Running out of that time is an
// error of its own, not context.DeadlineExceeded: the caller's ctx is still live and can go on
// without OCR. When ctx itself ends, the error wraps ctx.Err().
func (t *Tesseract) Read(ctx context.Context, img []byte) ([]Line, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, t.timeout, errTimedOut)
	defer cancel()
	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	case <-ctx.Done():
		return nil, t.stopped(ctx, "waiting for a free tesseract")
	}
	page, err := prepare(img)
	if err != nil {
		return nil, err
	}
	tsv, err := t.run(ctx, page)
	if err != nil {
		return nil, err
	}
	return parseTSV(tsv), nil
}

// stopped is the error of a Read that ctx stopped during the step named by what.
func (t *Tesseract) stopped(ctx context.Context, what string) error {
	if errors.Is(context.Cause(ctx), errTimedOut) {
		return fmt.Errorf("ocr: %s timed out after %v", what, t.timeout)
	}
	return fmt.Errorf("ocr: %s: %w", what, ctx.Err())
}

// run runs tesseract on the prepared image and returns the TSV it printed.
func (t *Tesseract) run(ctx context.Context, img []byte) (string, error) {
	args := make([]string, 0, len(t.prefix)+7)
	args = append(append(args, t.prefix...), "stdin", "stdout", "-l", t.lang, "--psm", "3", "tsv")
	cmd := exec.CommandContext(ctx, t.bin, args...)
	cmd.Dir = t.workDir()
	cmd.Stdin = bytes.NewReader(img)
	var stdout bytes.Buffer
	var stderr stderrTail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Several run at once, one CPU each: tesseract's OpenMP would take all the cores for each.
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	// Once it is killed (ctx), its pipes are not waited for long.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", t.stopped(ctx, "tesseract")
		}
		if msg := stderr.String(); msg != "" {
			return "", fmt.Errorf("ocr: tesseract: %w: %s", err, msg)
		}
		return "", fmt.Errorf("ocr: tesseract: %w", err)
	}
	return stdout.String(), nil
}

// workDir is the directory tesseract runs in. Alpine 3.20's tesseract is built with OpenCL: on
// start it times the devices it could use (0.1-0.3 s, and ~1 KB of stderr) unless it finds the
// result of an earlier run in its working directory, where it then saves it. Our own directory is
// "/", which the app's user cannot write, so that would happen on every run; in a directory of our
// own it happens once. The directory is made again if a cleaner removed it; "" if it cannot be made.
func (t *Tesseract) workDir() string {
	if t.dir == "" || os.MkdirAll(t.dir, 0o700) != nil {
		return ""
	}
	return t.dir
}

// stderrTail keeps the last maxStderr bytes written to it: the end of tesseract's stderr says why
// it failed (the start is often the OpenCL timing).
type stderrTail struct{ b []byte }

func (w *stderrTail) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > maxStderr {
		p = p[len(p)-maxStderr:]
	}
	w.b = append(w.b, p...)
	if over := len(w.b) - maxStderr; over > 0 {
		w.b = w.b[:copy(w.b, w.b[over:])]
	}
	return n, nil
}

// String is the kept stderr on one line.
func (w *stderrTail) String() string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(string(w.b), "")), " ")
}

// prepare turns img into what tesseract reads best: shades of gray at twice the size (small print
// gets enough pixels per letter), dark text on light (light text on dark is inverted, see
// lightOnDark), as a PNG. It takes ~80 ms for a 1568×1100 JPEG tile because every
// step stays on a fast path: a JPEG's luma plane already is its gray image, the scaling writes
// into an *image.RGBA band (the only destination x/image/draw is fast with), and the PNG is
// stored, not compressed (deflating ~7 MB that only go down a pipe took 200 ms, more than all the
// rest).
func prepare(img []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("ocr: decode image: %w", err)
	}
	if px := int64(cfg.Width) * int64(cfg.Height); px == 0 || px > maxPixels {
		return nil, fmt.Errorf("ocr: decode image: a %d×%d image is not read", cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(img))
	if err != nil {
		return nil, fmt.Errorf("ocr: decode image: %w", err)
	}
	w, h := outSize(src.Bounds().Dx(), src.Bounds().Dy())
	g := grayOf(src)
	if lightOnDark(g) {
		invert(g) // before the upscaling: a quarter of the pixels, and the same result
	}
	gray := upscale(g, w, h)

	var out bytes.Buffer
	out.Grow(w*h + h + w*h/1024 + 1024) // the pixels, a filter byte a row, chunk and block headers
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&out, gray); err != nil {
		return nil, fmt.Errorf("ocr: encode image: %w", err)
	}
	return out.Bytes(), nil
}

// outSize is the size tesseract gets a w×h image in: twice as big, the long side at most maxSide.
func outSize(w, h int) (int, int) {
	long := max(w, h)
	if 2*long <= maxSide {
		return 2 * w, 2 * h
	}
	return max(1, w*maxSide/long), max(1, h*maxSide/long)
}

// grayOf is src in shades of gray, anything transparent on white. A JPEG's luma plane is used as
// it is.
func grayOf(src image.Image) *image.Gray {
	switch m := src.(type) {
	case *image.Gray:
		return m
	case *image.YCbCr:
		return &image.Gray{Pix: m.Y, Stride: m.YStride, Rect: m.Rect}
	}
	b := src.Bounds()
	flat := image.NewRGBA(b)
	draw.Draw(flat, b, image.White, image.Point{}, draw.Src)
	draw.Draw(flat, b, src, b.Min, draw.Over)
	gray := image.NewGray(b)
	for i := range gray.Pix {
		r, g, bl := uint32(flat.Pix[4*i]), uint32(flat.Pix[4*i+1]), uint32(flat.Pix[4*i+2])
		gray.Pix[i] = uint8((19595*r + 38470*g + 7471*bl + 1<<15) >> 16) // the luma of color.GrayModel
	}
	return gray
}

// lightOnDark reports whether g is light text on a dark background, like a dark-mode screenshot:
// its median gray (the background) is below darkMedian and nearer its darkest pixels than its
// brightest (the 1st and 99th percentiles, so that a few specks do not count). tesseract is made
// for dark text on light paper. A page photographed in a dim room is dark too, but its paper is
// at the bright end, the text below it: that one is not inverted.
func lightOnDark(g *image.Gray) bool {
	var hist [256]int
	w, h := g.Rect.Dx(), g.Rect.Dy()
	for y := range h {
		for _, v := range g.Pix[y*g.Stride : y*g.Stride+w] {
			hist[v]++
		}
	}
	at := func(q float64) int { // the q-th quantile: the first gray with q of the pixels at or below it
		target, seen := q*float64(w*h), 0
		for v, n := range hist {
			if seen += n; float64(seen) >= target {
				return v
			}
		}
		return 255
	}
	p1, median, p99 := at(0.01), at(0.5), at(0.99)
	return median < darkMedian && median-p1 < p99-median
}

// invert turns g into its negative, in place. A JPEG's luma plane is inverted only inside
// g.Rect: the padding past the end of its rows is never read.
func invert(g *image.Gray) {
	w := g.Rect.Dx()
	for y := range g.Rect.Dy() {
		row := g.Pix[y*g.Stride : y*g.Stride+w]
		for x, v := range row {
			row[x] = 255 - v
		}
	}
}

// upscale scales g to w×h with bilinear interpolation (ApproxBiLinear is exactly that when it
// scales up; draw.BiLinear and CatmullRom are kernels that allocate ~110 MB of floats for a tile
// and took 3× as long). x/image/draw is fast only into an *image.RGBA, so the rows are scaled
// into a small RGBA band, reused, and copied into the gray result from there.
func upscale(g *image.Gray, w, h int) *image.Gray {
	if w == g.Rect.Dx() && h == g.Rect.Dy() {
		return g
	}
	out := image.NewGray(image.Rect(0, 0, w, h))
	rows := min(bandRows, h)
	band := make([]uint8, 4*w*rows)
	for y0 := 0; y0 < h; y0 += rows {
		y1 := min(y0+rows, h)
		// The band is rows y0..y1 of the result: the scaler fills only those.
		dst := &image.RGBA{Pix: band, Stride: 4 * w, Rect: image.Rect(0, y0, w, y1)}
		draw.ApproxBiLinear.Scale(dst, out.Rect, g, g.Rect, draw.Src, nil)
		for y := y0; y < y1; y++ {
			from := band[(y-y0)*4*w : (y-y0+1)*4*w]
			to := out.Pix[y*out.Stride : y*out.Stride+w]
			for x := range to {
				to[x] = from[4*x] // gray in, so R = G = B
			}
		}
	}
	return out
}

// parseTSV reads the TSV tesseract prints: its words (the rows of level 5) grouped into their
// lines by page, block, paragraph and line number, in the order the lines first appear. A line's
// text is its words joined by a space, its Conf the mean confidence of its words that have one
// (≥ 0; 0 if none has). Empty words are skipped, and so are lines without a word.
func parseTSV(tsv string) []Line {
	type line struct {
		words []string
		sum   float64
		n     int
	}
	var lines []*line
	byKey := map[[4]string]*line{}
	for _, row := range strings.Split(tsv, "\n") {
		// level page_num block_num par_num line_num word_num left top width height conf text
		f := strings.SplitN(strings.TrimRight(row, "\r"), "\t", 12)
		if len(f) < 11 || f[0] != "5" {
			continue // the header, a page, block, paragraph or line, the empty row at the end
		}
		var word string
		if len(f) == 12 {
			word = strings.TrimSpace(f[11])
		}
		if word == "" {
			continue
		}
		key := [4]string{f[1], f[2], f[3], f[4]}
		l := byKey[key]
		if l == nil {
			l = &line{}
			byKey[key] = l
			lines = append(lines, l)
		}
		l.words = append(l.words, word)
		if conf, err := strconv.ParseFloat(strings.TrimSpace(f[10]), 64); err == nil && conf >= 0 {
			l.sum += conf
			l.n++
		}
	}
	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		var conf float64
		if l.n > 0 {
			conf = l.sum / float64(l.n)
		}
		out = append(out, Line{Text: strings.Join(l.words, " "), Conf: conf})
	}
	return out
}
