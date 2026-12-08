// photo_ocr.go: the OCR-first reading of a photo (feature photo_ocr, German learners only). OCR on
// our own server reads the text; a word list is then parsed here and translated from the shared
// cache (one cheap text call for the words the cache does not have), running text goes to one
// cheap text call, and everything else still goes to the AI's own reading of the image.
package service

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"learnwords/internal/domain"
)

// ocrEntriesPerCall: a word list's entries go to the text model this many per call, the calls at
// once, as the AI's vision reads up to 60 words off one tile. One call for a whole spread (up to
// 240 entries) would write for longer than its time limit.
const ocrEntriesPerCall = 60

// PhotoOCR reads the lines of text off one image (tesseract on our own server: no AI, no cost).
// The lines keep the reading order.
type PhotoOCR interface {
	Read(ctx context.Context, img []byte) ([]domain.OCRLine, error)
}

// PhotoTextAI is the cheap text-only model behind the OCR path. The learning and translation
// languages come from ctx (domain.LangFrom, domain.TranslationLangFrom).
type PhotoTextAI interface {
	// TranslatePhotoEntries corrects the OCR mistakes of word-list entries and translates them, in
	// one call. pageContext is other text of the same page (its headings and other entries) that
	// helps to choose a correction; it is not translated. The entries the model says are not words
	// are left out of the answer.
	TranslatePhotoEntries(ctx context.Context, entries []string, pageContext string) ([]domain.PhotoEntry, domain.AIUsage, error)
	// PickPhotoTextWords picks, in one call, the words and phrases of a text read off a photo that
	// a learner at the text's level would add to their vocabulary (at most 60).
	PickPhotoTextWords(ctx context.Context, text string) ([]domain.PhotoWord, domain.AIUsage, error)
}

// TranslationCache is the shared cache of corrected words and their translations
// (word_translation_cache), keyed by learning language, native language and wordKey.
type TranslationCache interface {
	// Lookup returns the cached translations of keys, by key, and counts a hit on each one found.
	Lookup(ctx context.Context, lang, native string, keys []string) (map[string]domain.WordTranslation, error)
	// Store adds the translations whose keys are not cached yet; a cached key keeps its row.
	Store(ctx context.Context, lang, native string, words []domain.WordTranslation) error
}

// FeatureGate says whether a feature is on for a user (FeatureService): nil, or ErrFeatureDisabled.
type FeatureGate interface {
	Require(ctx context.Context, userID uuid.UUID, feature string) error
}

// WithOCR turns on the OCR-first reading for the German learners whose photo_ocr is on (see
// Import). With any of them nil every photo is read as before.
func (s *PhotoImportService) WithOCR(ocr PhotoOCR, text PhotoTextAI, cache TranslationCache, flags FeatureGate) *PhotoImportService {
	s.ocr, s.text, s.cache, s.flags = ocr, text, cache, flags
	return s
}

// ocrEnabled says whether this photo is read OCR-first: the OCR path is set up (WithOCR), the user
// learns German, the photo was cut into JPEG tiles (tesseract reads no GIF) and the user's
// photo_ocr is on. A flag check that fails is logged and the photo is read as before.
func (s *PhotoImportService) ocrEnabled(ctx context.Context, userID uuid.UUID, split bool) bool {
	if s.ocr == nil || s.text == nil || s.cache == nil || s.flags == nil || !split || domain.LangFrom(ctx) != "de" {
		return false
	}
	err := s.flags.Require(ctx, userID, domain.FeaturePhotoOCR)
	if err != nil && !errors.Is(err, domain.ErrFeatureDisabled) {
		slog.WarnContext(ctx, "photo import: photo_ocr check failed", "user_id", userID, "err", err)
	}
	return err == nil
}

// readByOCR reads the photo OCR-first: tesseract reads its tiles, and the lines decide the path. A
// word list is parsed here and translated from the shared cache, the entries the cache does not
// have by the text model; running text goes to the text model in one call. It returns pathVision
// when the AI's vision must read the photo after all: OCR failed, the lines are neither a list nor
// running text (handwriting, an infographic, low confidence), a text call failed (a bad answer) or
// no word came back. A text call the AI refused as unavailable (domain.ErrAIUnavailable: out of
// credit, a bad key, overloaded) is err instead: the vision would be refused the same way, so the
// photo is not sent there. Counts only are logged: never the image, the text or the words.
func (s *PhotoImportService) readByOCR(ctx context.Context, userID uuid.UUID, tiles [][]byte) (words []domain.PhotoWord, path photoPath, err error) {
	start := time.Now()
	var st ocrStats
	var hits, misses int
	var usage domain.AIUsage
	fallback := "" // why the photo went to the AI's vision after all
	defer func() {
		slog.InfoContext(ctx, "photo-import ocr", "user_id", userID, "path", path, "fallback", fallback,
			"lines", st.Lines, "conf", math.Round(st.MeanConf), "cache_hits", hits, "cache_misses", misses,
			"input_tokens", usage.InputTokens, "output_tokens", usage.OutputTokens,
			"words", len(words), "took_ms", time.Since(start).Milliseconds())
	}()

	lines, err := s.ocrTiles(ctx, tiles)
	if err != nil {
		slog.WarnContext(ctx, "photo import: ocr failed", "user_id", userID, "err", err)
		fallback = "ocr_failed"
		return nil, pathVision, nil
	}
	st = statsOf(lines)
	switch path = decidePhotoPath(lines); path {
	case pathList:
		words, hits, misses, usage, err = s.readList(ctx, lines)
	case pathText:
		words, usage, err = s.text.PickPhotoTextWords(ctx, ocrText(lines, maxOCRTextChars))
	default:
		fallback = "not_list_or_text"
		return nil, pathVision, nil
	}
	switch {
	case errors.Is(err, domain.ErrAIUnavailable):
		slog.WarnContext(ctx, "photo import: ai unavailable", "user_id", userID, "path", path, "err", err)
		fallback = "ai_unavailable" // not to the vision: it is the same AI
		return nil, path, err
	case err != nil:
		slog.WarnContext(ctx, "photo import: ocr text call failed", "user_id", userID, "path", path, "err", err)
		fallback = "text_call_failed"
		return nil, pathVision, nil
	case len(words) == 0:
		fallback = "no_words"
		return nil, pathVision, nil
	}
	return words, path, nil
}

// ocrTiles reads the lines of every tile at once (tesseract itself runs one per CPU) and returns
// them in the tiles' reading order. The first tile that fails stops the others.
func (s *PhotoImportService) ocrTiles(ctx context.Context, tiles [][]byte) ([]domain.OCRLine, error) {
	read := make([][]domain.OCRLine, len(tiles))
	g, gctx := errgroup.WithContext(ctx)
	for i, tile := range tiles {
		g.Go(func() error {
			var err error
			read[i], err = s.ocr.Read(gctx, tile)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return slices.Concat(read...), nil
}

// readList reads a word list: its entries (at most maxPhotoWords, the rest would be cut anyway)
// are looked up in the shared cache, the others corrected and translated by the text model and
// then cached for everyone. A cache that fails only costs its saving: every entry goes to the
// model. The words keep the page's order; a word the model gave for no entry it was sent comes
// last.
func (s *PhotoImportService) readList(ctx context.Context, lines []domain.OCRLine) (words []domain.PhotoWord, hits, misses int, usage domain.AIUsage, err error) {
	list := parseListEntries(lines)
	entries := list.Entries[:min(len(list.Entries), maxPhotoWords)]
	lang, native := domain.LangFrom(ctx), domain.TranslationLangFrom(ctx)
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = wordKey(e.Word)
	}
	cached, err := s.cache.Lookup(ctx, lang, native, keys)
	if err != nil {
		slog.WarnContext(ctx, "photo import: translation cache lookup failed", "err", err)
		cached = nil
	}
	var missed []listEntry
	for i, e := range entries {
		if _, hit := cached[keys[i]]; !hit {
			missed = append(missed, e)
		}
	}
	hits, misses = len(entries)-len(missed), len(missed)

	translated, usage, err := s.translateEntries(ctx, missed, entries, list.Headings)
	if err != nil {
		return nil, hits, misses, usage, err
	}
	s.storeTranslations(ctx, lang, native, translated)

	byRaw := map[string][]domain.PhotoWord{}
	for _, t := range translated {
		byRaw[t.Raw] = append(byRaw[t.Raw], t.PhotoWord)
	}
	for i, e := range entries {
		if c, hit := cached[keys[i]]; hit {
			words = append(words, domain.PhotoWord{Word: c.Word, Article: c.Article, WordType: c.WordType, Translation: c.Translation})
			continue
		}
		words = append(words, byRaw[e.Raw]...)
		delete(byRaw, e.Raw)
	}
	for _, t := range translated { // the model's own order for the rest
		if left, ok := byRaw[t.Raw]; ok {
			words = append(words, left...)
			delete(byRaw, t.Raw)
		}
	}
	return words, hits, misses, usage, nil
}

// translateEntries has the text model correct and translate the entries, ocrEntriesPerCall of them
// per call, the calls at once. Each call gets as context the page's headings and its entries that
// are not in the call. One call failing stops the others and fails them all; the usage is what was
// spent anyway.
func (s *PhotoImportService) translateEntries(ctx context.Context, entries, page []listEntry, headings []string) ([]domain.PhotoEntry, domain.AIUsage, error) {
	if len(entries) == 0 {
		return nil, domain.AIUsage{}, nil
	}
	var chunks [][]listEntry // slices.Chunk is Go 1.23; the image builds with 1.22
	for i := 0; i < len(entries); i += ocrEntriesPerCall {
		chunks = append(chunks, entries[i:min(i+ocrEntriesPerCall, len(entries))])
	}
	results := make([][]domain.PhotoEntry, len(chunks))
	usages := make([]domain.AIUsage, len(chunks))
	g, gctx := errgroup.WithContext(ctx)
	for i, chunk := range chunks {
		raws := make([]string, len(chunk))
		for j, e := range chunk {
			raws[j] = e.Raw
		}
		g.Go(func() error {
			var err error
			results[i], usages[i], err = s.text.TranslatePhotoEntries(gctx, raws, pageContext(headings, page, chunk))
			return err
		})
	}
	err := g.Wait()
	var usage domain.AIUsage
	for _, u := range usages {
		usage.InputTokens += u.InputTokens
		usage.OutputTokens += u.OutputTokens
	}
	if err != nil {
		return nil, usage, err
	}
	return slices.Concat(results...), usage, nil
}

// pageContext is the text that helps the model correct the entries sent: the page's headings, then
// its entries that are not among them, one per line.
func pageContext(headings []string, page, sent []listEntry) string {
	in := make(map[string]bool, len(sent))
	for _, e := range sent {
		in[e.Raw] = true
	}
	lines := slices.Clone(headings)
	for _, e := range page {
		if !in[e.Raw] {
			lines = append(lines, e.Raw)
		}
	}
	return strings.Join(lines, "\n")
}

// storeTranslations caches the words the model corrected and translated, under the key of the
// corrected word (never the OCR text), also when the client has gone: the words are good. A cache
// that fails is logged; the photo is read all the same.
func (s *PhotoImportService) storeTranslations(ctx context.Context, lang, native string, translated []domain.PhotoEntry) {
	if len(translated) == 0 {
		return
	}
	rows := make([]domain.WordTranslation, 0, len(translated))
	for _, t := range translated {
		rows = append(rows, domain.WordTranslation{
			Key: wordKey(t.Word), Word: t.Word, Article: t.Article, WordType: t.WordType, Translation: t.Translation,
		})
	}
	if err := s.cache.Store(context.WithoutCancel(ctx), lang, native, rows); err != nil {
		slog.WarnContext(ctx, "photo import: translation cache store failed", "err", err)
	}
}
