package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// fakeOCR answers every image with read.
type fakeOCR struct {
	read  func(ctx context.Context, img []byte) ([]domain.OCRLine, error)
	mu    sync.Mutex // tiles are read concurrently
	calls int
}

func (f *fakeOCR) Read(ctx context.Context, img []byte) ([]domain.OCRLine, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.read(ctx, img)
}

// fakeText is the text model. An entry is corrected by fix when it is there, else taken as it is
// ("der Bahnhof" → noun Bahnhof with der); dropAll leaves every entry out. The text call answers
// with textWords.
type fakeText struct {
	fix       map[string]domain.PhotoWord
	dropAll   bool
	textWords []domain.PhotoWord
	err       error

	mu         sync.Mutex
	entryCalls [][]string
	contexts   []string
	texts      []string
}

func (f *fakeText) TranslatePhotoEntries(_ context.Context, entries []string, pageContext string) ([]domain.PhotoEntry, domain.AIUsage, error) {
	f.mu.Lock()
	f.entryCalls = append(f.entryCalls, entries)
	f.contexts = append(f.contexts, pageContext)
	f.mu.Unlock()
	if f.err != nil {
		return nil, domain.AIUsage{InputTokens: 100}, f.err
	}
	var out []domain.PhotoEntry
	for _, e := range entries {
		if f.dropAll {
			continue
		}
		w, ok := f.fix[e]
		if !ok {
			w = asWord(e)
		}
		out = append(out, domain.PhotoEntry{Raw: e, PhotoWord: w})
	}
	return out, domain.AIUsage{InputTokens: 100, OutputTokens: 40 * len(out)}, nil
}

func (f *fakeText) PickPhotoTextWords(_ context.Context, text string) ([]domain.PhotoWord, domain.AIUsage, error) {
	f.mu.Lock()
	f.texts = append(f.texts, text)
	f.mu.Unlock()
	if f.err != nil {
		return nil, domain.AIUsage{InputTokens: 100}, f.err
	}
	return f.textWords, domain.AIUsage{InputTokens: 100, OutputTokens: 40 * len(f.textWords)}, nil
}

// asWord is an entry taken as it is: a noun with its article, or a word of type "other".
func asWord(entry string) domain.PhotoWord {
	for _, article := range []string{"der/die", "der", "die", "das"} {
		if word, ok := strings.CutPrefix(entry, article+" "); ok {
			return domain.PhotoWord{Word: word, Article: sp(article), WordType: "noun", Translation: "≈" + word}
		}
	}
	return domain.PhotoWord{Word: entry, WordType: "other", Translation: "≈" + entry}
}

// fakeCache is the shared translation cache, by key.
type fakeCache struct {
	rows      map[string]domain.WordTranslation
	lookupErr error

	mu       sync.Mutex
	lookedUp []string
	stored   []domain.WordTranslation
	langs    []string // lang/native of every call
}

func (c *fakeCache) Lookup(_ context.Context, lang, native string, keys []string) (map[string]domain.WordTranslation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.langs = append(c.langs, lang+"/"+native)
	c.lookedUp = append(c.lookedUp, keys...)
	if c.lookupErr != nil {
		return nil, c.lookupErr
	}
	found := map[string]domain.WordTranslation{}
	for _, k := range keys {
		if row, ok := c.rows[k]; ok {
			found[k] = row
		}
	}
	return found, nil
}

func (c *fakeCache) Store(_ context.Context, lang, native string, words []domain.WordTranslation) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.langs = append(c.langs, lang+"/"+native)
	c.stored = append(c.stored, words...)
	return nil
}

func (c *fakeCache) storedKeys() []string {
	var keys []string
	for _, w := range c.stored {
		keys = append(keys, w.Key)
	}
	return keys
}

type failingGate struct{}

func (failingGate) Require(context.Context, uuid.UUID, string) error { return errors.New("db down") }

// ocrEnv is a photo import with the OCR path on for its user. OCR reads lines off every image;
// the AI's vision would find the single word "Vision".
type ocrEnv struct {
	photoEnv
	ocr   *fakeOCR
	text  *fakeText
	cache *fakeCache
}

func newOCREnv(t *testing.T, lines []domain.OCRLine) ocrEnv {
	t.Helper()
	e := newPhotoEnv([]domain.PhotoWord{{Word: "Vision", WordType: "noun", Translation: "зрение"}}, nil)
	o := &fakeOCR{read: func(context.Context, []byte) ([]domain.OCRLine, error) { return lines, nil }}
	text := &fakeText{}
	cache := &fakeCache{rows: map[string]domain.WordTranslation{}}
	e.svc.WithOCR(o, text, cache, e.feats)
	if err := e.feats.Set(context.Background(), e.user, domain.FeaturePhotoOCR, true, nil); err != nil {
		t.Fatal(err)
	}
	return ocrEnv{e, o, text, cache}
}

// photoPage is a photo of one page: it is read as one JPEG tile.
func photoPage(t *testing.T) []byte { return jpegOf(t, blank(800, 600)) }

func words(res *domain.PhotoImportResult) map[string]domain.PhotoWord {
	out := map[string]domain.PhotoWord{}
	for _, w := range res.Words {
		out[w.Word] = w
	}
	return out
}

func TestPhotoOCR_WordList_CacheFirstThenTheTextModel(t *testing.T) {
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	e.cache.rows["bahnhof"] = domain.WordTranslation{Key: "bahnhof", Word: "Bahnhof", Article: sp("der"), WordType: "noun", Translation: "vokzal"}
	ctx := domain.WithTranslationLang(context.Background(), "uz")

	res, err := e.svc.Import(ctx, e.user, photoPage(t))
	if err != nil {
		t.Fatal(err)
	}
	want := "Badeurlaub|Sehenswürdigkeit|einsteigen|Karte|Gepäck|Bekannte|eine Ausbildung machen|er ist Mechaniker / von Beruf|Bahnhof|Gleis"
	if found(res) != want {
		t.Errorf("words %q,\n want %q (the page's order)", found(res), want)
	}
	if w := words(res)["Bahnhof"]; w.Translation != "vokzal" || w.FullWord != "der Bahnhof" {
		t.Errorf("Bahnhof comes from the cache: %+v", w)
	}
	if w := words(res)["Bekannte"]; w.FullWord != "der/die Bekannte" {
		t.Errorf("Bekannte: %+v", w)
	}
	if e.ai.calls != 0 || e.ocr.calls != 1 {
		t.Errorf("vision calls %d, ocr calls %d: a word list is read without the AI's vision", e.ai.calls, e.ocr.calls)
	}
	if len(e.text.entryCalls) != 1 || len(e.text.entryCalls[0]) != 9 || slices.Contains(e.text.entryCalls[0], "der Bahnhof") {
		t.Errorf("one text call with the 9 entries the cache does not have: %q", e.text.entryCalls)
	}
	if ctx := e.text.contexts[0]; !strings.Contains(ctx, "Wichtige Wörter") || !strings.Contains(ctx, "der Bahnhof") || strings.Contains(ctx, "der Badeurlaub") {
		t.Errorf("the context is the headings and the entries not sent: %q", ctx)
	}
	if len(e.text.texts) != 0 {
		t.Errorf("no running-text call for a list: %q", e.text.texts)
	}
	if keys := e.cache.storedKeys(); len(keys) != 9 || slices.Contains(keys, "bahnhof") || !slices.Contains(keys, "badeurlaub") {
		t.Errorf("the model's 9 words are cached: %q", keys)
	}
	for _, l := range e.cache.langs {
		if l != "de/uz" {
			t.Errorf("cache used for %s, want de/uz", l)
		}
	}
	if e.used(t) != 1 || res.Tiles != 1 || res.Partial {
		t.Errorf("used %d, tiles %d, partial %v", e.used(t), res.Tiles, res.Partial)
	}
}

func TestPhotoOCR_ACorrectedWordIsCachedUnderItsOwnKey(t *testing.T) {
	lines := ocrEntries(8)
	lines[1] = "das Glels, -e" // OCR misread "Gleis"
	e := newOCREnv(t, ocrInput(85, lines...))
	e.text.fix = map[string]domain.PhotoWord{"das Glels": {Word: "Gleis", Article: sp("das"), WordType: "noun", Translation: "путь"}}

	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := words(res)["Gleis"]; !ok || w.Translation != "путь" {
		t.Errorf("the corrected word: %+v", res.Words)
	}
	if keys := e.cache.storedKeys(); !slices.Contains(keys, "gleis") || slices.Contains(keys, "glels") {
		t.Errorf("cached under the corrected word, never the OCR text: %q", keys)
	}
	if !slices.Contains(e.cache.lookedUp, "glels") {
		t.Errorf("the lookup is by what OCR read: %q", e.cache.lookedUp)
	}
}

func TestPhotoOCR_RunningText_OneTextCall(t *testing.T) {
	lines := ocrInput(88, ocrTextPage...)
	e := newOCREnv(t, lines)
	e.text.textWords = []domain.PhotoWord{
		{Word: "Hafen", Article: sp("der"), WordType: "noun", Translation: "порт"},
		{Word: "Rathaus", Article: sp("das"), WordType: "noun", Translation: "ратуша"},
	}
	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil {
		t.Fatal(err)
	}
	if found(res) != "Hafen|Rathaus" || e.ai.calls != 0 {
		t.Errorf("words %q, vision calls %d", found(res), e.ai.calls)
	}
	if len(e.text.texts) != 1 || e.text.texts[0] != ocrText(lines, maxOCRTextChars) {
		t.Errorf("one call with the OCR text: %q", e.text.texts)
	}
	if len(e.text.entryCalls) != 0 || len(e.cache.lookedUp) != 0 || len(e.cache.stored) != 0 {
		t.Errorf("running text uses neither the entries call nor the cache: %d calls, %q looked up, %d stored",
			len(e.text.entryCalls), e.cache.lookedUp, len(e.cache.stored))
	}
}

func TestPhotoOCR_FallsBackToTheAIsVision(t *testing.T) {
	list, text := ocrInput(85, ocrListPage...), ocrInput(88, ocrTextPage...)
	for name, c := range map[string]struct {
		lines []domain.OCRLine
		setup func(e ocrEnv)
	}{
		"neither a list nor running text": {ocrInput(95, "der Bahnhof", "das Gleis", "die Karte"), nil},
		"a list read poorly":              {ocrInput(60, ocrListPage...), nil},
		"ocr failed": {list, func(e ocrEnv) {
			e.ocr.read = func(context.Context, []byte) ([]domain.OCRLine, error) { return nil, errors.New("tesseract crashed") }
		}},
		"the entries call failed":        {list, func(e ocrEnv) { e.text.err = errors.New("boom") }},
		"the text call failed":           {text, func(e ocrEnv) { e.text.err = errors.New("boom") }},
		"the model left every entry out": {list, func(e ocrEnv) { e.text.dropAll = true }},
		"no word in the running text":    {text, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newOCREnv(t, c.lines)
			if c.setup != nil {
				c.setup(e)
			}
			res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
			if err != nil {
				t.Fatal(err)
			}
			if found(res) != "Vision" || e.ai.calls != 1 || e.ocr.calls != 1 || e.used(t) != 1 {
				t.Errorf("words %q, vision calls %d, ocr calls %d, used %d: want the vision's words, charged once",
					found(res), e.ai.calls, e.ocr.calls, e.used(t))
			}
		})
	}
}

func TestPhotoOCR_OnlyForGermanLearnersWithTheFlagOn(t *testing.T) {
	list := ocrInput(85, ocrListPage...)
	for name, c := range map[string]struct {
		ctx   context.Context
		img   func(t *testing.T) []byte
		setup func(t *testing.T, e ocrEnv)
	}{
		"photo_ocr off": {setup: func(t *testing.T, e ocrEnv) {
			if err := e.feats.Set(context.Background(), e.user, domain.FeaturePhotoOCR, false, nil); err != nil {
				t.Fatal(err)
			}
		}},
		"learning French":                    {ctx: domain.WithLang(context.Background(), "fr")},
		"a photo that is not cut into tiles": {img: func(*testing.T) []byte { return pngBytes }},
		"the flag check fails": {setup: func(_ *testing.T, e ocrEnv) {
			e.svc.WithOCR(e.ocr, e.text, e.cache, failingGate{})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newOCREnv(t, list)
			ctx, img := context.Background(), photoPage(t)
			if c.ctx != nil {
				ctx = c.ctx
			}
			if c.img != nil {
				img = c.img(t)
			}
			if c.setup != nil {
				c.setup(t, e)
			}
			res, err := e.svc.Import(ctx, e.user, img)
			if err != nil {
				t.Fatal(err)
			}
			if found(res) != "Vision" || e.ocr.calls != 0 || e.ai.calls != 1 {
				t.Errorf("words %q, ocr calls %d, vision calls %d: want the photo read as before", found(res), e.ocr.calls, e.ai.calls)
			}
		})
	}

	// The flag is on for everyone: with no override the OCR reads the photo, not the vision.
	e := newPhotoEnv([]domain.PhotoWord{{Word: "Vision", Translation: "зрение"}}, nil)
	o := &fakeOCR{read: func(context.Context, []byte) ([]domain.OCRLine, error) { return list, nil }}
	e.svc.WithOCR(o, &fakeText{}, &fakeCache{rows: map[string]domain.WordTranslation{}}, e.feats)
	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil || o.calls != 1 || e.ai.calls != 0 || found(res) == "Vision" {
		t.Errorf("photo_ocr by default: %v, ocr calls %d, vision calls %d", err, o.calls, e.ai.calls)
	}
}

// listEntries is a word list of n nouns, "der Begriffaa" to "der Begriff…", one per line.
func listEntries(n int) []string {
	lines := make([]string, n)
	for i := range n {
		lines[i] = fmt.Sprintf("der Begriff%c%c%c", 'a'+i/676, 'a'+i/26%26, 'a'+i%26)
	}
	return lines
}

func TestPhotoOCR_ABigListGoesInParallelCallsOf60(t *testing.T) {
	lines := listEntries(130)
	e := newOCREnv(t, ocrInput(90, lines...))
	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, call := range e.text.entryCalls {
		sizes = append(sizes, len(call))
	}
	slices.Sort(sizes)
	if !slices.Equal(sizes, []int{10, 60, 60}) {
		t.Errorf("calls of %v entries, want 60, 60 and 10", sizes)
	}
	for i, call := range e.text.entryCalls {
		for _, entry := range call {
			if strings.Contains(e.text.contexts[i], entry) {
				t.Errorf("call %d has its own entry %q in its context", i, entry)
			}
		}
		if n := strings.Count(e.text.contexts[i], "\n") + 1; n != 130-len(call) {
			t.Errorf("call %d: %d context lines, want the %d other entries", i, n, 130-len(call))
		}
	}
	var want []string
	for _, l := range lines {
		want = append(want, strings.TrimPrefix(l, "der "))
	}
	if found(res) != strings.Join(want, "|") {
		t.Errorf("the words must keep the page's order whichever call answers first")
	}

	// A list longer than the answer can be: only the first 240 entries are sent.
	e = newOCREnv(t, ocrInput(90, listEntries(300)...))
	if _, err := e.svc.Import(context.Background(), e.user, photoPage(t)); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for _, call := range e.text.entryCalls {
		sent += len(call)
	}
	if sent != maxPhotoWords || len(e.text.entryCalls) != 4 {
		t.Errorf("%d entries in %d calls, want %d in 4", sent, len(e.text.entryCalls), maxPhotoWords)
	}
}

func TestPhotoOCR_TheTilesLinesAreReadInReadingOrder(t *testing.T) {
	page := blank(2000, 1500)
	for i, p := range []image.Point{{100, 100}, {100, 1300}, {1800, 100}, {1800, 1300}} {
		// a mark of its own size in each quarter, so no two tiles are the same bytes
		draw.Draw(page, image.Rect(p.X, p.Y, p.X+20*(i+1), p.Y+40), image.Black, image.Point{}, draw.Src)
	}
	img := jpegOf(t, page)
	tiles, err := SplitPhoto(img)
	if err != nil || len(tiles) != 4 {
		t.Fatal(len(tiles), err)
	}
	perTile := [][]string{
		{"der Bahnhof, ¨-e", "das Gleis, -e"}, {"die Karte, -n", "der Zug, ¨-e"},
		{"die Fahrkarte, -n", "pünktlich"}, {"eine Fahrkarte kaufen", "der Koffer, -"},
	}
	e := newOCREnv(t, nil)
	e.ocr.read = func(_ context.Context, b []byte) ([]domain.OCRLine, error) {
		for i, tile := range tiles {
			if bytes.Equal(tile, b) {
				time.Sleep(time.Duration(4-i) * 5 * time.Millisecond) // the last tile answers first
				return ocrInput(85, perTile[i]...), nil
			}
		}
		return nil, errors.New("not a tile of this page")
	}
	res, err := e.svc.Import(context.Background(), e.user, img)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Bahnhof|Gleis|Karte|Zug|Fahrkarte|pünktlich|eine Fahrkarte kaufen|Koffer"; found(res) != want {
		t.Errorf("words %q, want %q", found(res), want)
	}
	if e.ocr.calls != 4 || e.ai.calls != 0 || res.Tiles != 4 || e.used(t) != 1 {
		t.Errorf("ocr calls %d, vision calls %d, tiles %d, used %d", e.ocr.calls, e.ai.calls, res.Tiles, e.used(t))
	}
}

func TestPhotoOCR_ACacheThatFailsSendsEveryEntryToTheModel(t *testing.T) {
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	e.cache.rows["bahnhof"] = domain.WordTranslation{Key: "bahnhof", Word: "Bahnhof", WordType: "noun", Translation: "vokzal"}
	e.cache.lookupErr = errors.New("db down")
	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(e.text.entryCalls) != 1 || len(e.text.entryCalls[0]) != 10 || len(res.Words) != 10 || e.ai.calls != 0 {
		t.Errorf("entries sent %q, %d words, vision calls %d", e.text.entryCalls, len(res.Words), e.ai.calls)
	}
}

func TestPhotoOCR_ClientGoneDuringOCR_NoVisionAndRefunded(t *testing.T) {
	e := newOCREnv(t, nil)
	started := make(chan struct{})
	e.ocr.read = func(ctx context.Context, _ []byte) ([]domain.OCRLine, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("error: %v", err)
	}
	if e.ai.calls != 0 || e.used(t) != 0 {
		t.Errorf("vision calls %d, used %d: nobody is waiting, so no vision call and no charge", e.ai.calls, e.used(t))
	}
}
