package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"learnwords/internal/domain"
)

// MaxPhotoBytes is the largest image accepted (the AI's own limit for an image is 5 MB).
const MaxPhotoBytes = 5 << 20

// maxPhotoWords: the merged answer is cut to this many words (maxPhotoTiles full tiles of 60).
const maxPhotoWords = 240

// PhotoReader reads the vocabulary off an image. The learning and translation languages come from ctx.
type PhotoReader interface {
	ExtractPhotoWords(ctx context.Context, image []byte, mediaType string) (domain.PhotoReading, error)
}

// PhotoQuota is the user's photo quota: free daily units, then purchased credits, and the daily
// count of free photos read by the AI's vision (FeatureService).
type PhotoQuota interface {
	Consume(ctx context.Context, userID uuid.UUID, feature string, n int) (domain.ConsumeResult, error)
	Refund(ctx context.Context, userID uuid.UUID, feature string, res domain.ConsumeResult) error
	SpendCredits(ctx context.Context, userID uuid.UUID, feature string, n int) (domain.ConsumeResult, error)
	CountDaily(ctx context.Context, userID uuid.UUID, counter string, limit int) (day string, ok bool, err error)
	UncountDaily(ctx context.Context, userID uuid.UUID, counter, day string) error
}

type PhotoImportService struct {
	ai    PhotoReader // nil → no API key
	words WordExistence
	quota PhotoQuota
	// The OCR-first reading (WithOCR); off while any of them is nil.
	ocr   PhotoOCR
	text  PhotoTextAI
	cache TranslationCache
	flags FeatureGate
}

func NewPhotoImportService(ai PhotoReader, words WordExistence, quota PhotoQuota) *PhotoImportService {
	return &PhotoImportService{ai: ai, words: words, quota: quota}
}

var photoTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}

// Import reads the words off a photo, a big one in tiles read in parallel. For a German learner
// with photo_ocr on, OCR on our own server reads it first (readByOCR) and the AI's vision only
// when OCR cannot do it, or fails. One photo = one unit of the user's photo_import quota (a free
// daily unit, or a purchased credit once those are used up), however many tiles and whichever way
// it is read; it is taken just before the reading and given back to the same source if nothing
// could be read. A free photo goes to the vision only within the day's free vision reads
// (allowVision). Everything that can be refused without the AI (bad image, no API key, feature
// off, limit reached) happens before any AI cost. The AI refusing as unavailable (out of credit,
// a bad key, overloaded) is domain.ErrAIUnavailable, the photo given back: the OCR path's text call
// refused does not go on to the vision, which is the same AI.
func (s *PhotoImportService) Import(ctx context.Context, userID uuid.UUID, image []byte) (*domain.PhotoImportResult, error) {
	if len(image) == 0 {
		return nil, fmt.Errorf("%w: image is empty", domain.ErrValidation)
	}
	if len(image) > MaxPhotoBytes {
		return nil, fmt.Errorf("%w: image is larger than %d MB", domain.ErrValidation, MaxPhotoBytes>>20)
	}
	mediaType := http.DetectContentType(image)
	if !photoTypes[mediaType] {
		return nil, fmt.Errorf("%w: image must be JPEG, PNG, WebP or GIF", domain.ErrValidation)
	}
	if s.ai == nil {
		return nil, domain.ErrUnavailable
	}

	spent, err := s.quota.Consume(ctx, userID, domain.FeaturePhotoImport, 1)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	tiles, splitErr := SplitPhoto(image)
	if splitErr != nil {
		// A GIF, or something we cannot decode: the AI gets the file as it is.
		slog.WarnContext(ctx, "photo import: not split", "user_id", userID, "err", splitErr)
		tiles = [][]byte{image}
	} else {
		mediaType = "image/jpeg"
	}

	var found []domain.PhotoWord
	var perTile []int
	partial := false
	path := pathVision
	var vision visionPass
	if s.ocrEnabled(ctx, userID, splitErr == nil) {
		found, path, err = s.readByOCR(ctx, userID, tiles)
	}
	if err == nil && path == pathVision && ctx.Err() == nil {
		if spent, vision, err = s.allowVision(ctx, userID, spent); err == nil {
			found, perTile, partial, err = mergeTiles(s.readTiles(ctx, tiles, mediaType))
		}
	}
	if ctx.Err() != nil { // the client went away: nobody gets the words, so nothing is charged
		err = fmt.Errorf("%w: %v", domain.ErrUpstream, ctx.Err())
	}
	var words []domain.PhotoWord
	if err != nil {
		// refund does not use the (possibly cancelled) ctx.
		s.refund(ctx, userID, spent)
		s.uncountVision(ctx, userID, vision)
	} else {
		words, err = s.clean(ctx, userID, found)
	}
	// Counts only: never the image or the words.
	slog.InfoContext(ctx, "photo-import", "user_id", userID, "path", path, "vision", vision.how, "tiles", len(tiles), "words_per_tile", perTile,
		"merged", len(words), "partial", partial, "ok", err == nil, "took_ms", time.Since(start).Milliseconds())
	if err != nil {
		return nil, err
	}
	return &domain.PhotoImportResult{
		Words: words, Remaining: spent.DailyRemaining, Credits: spent.Credits,
		Partial: partial, Tiles: len(tiles),
	}, nil
}

// tileReading is the AI's answer for one tile.
type tileReading struct {
	reading domain.PhotoReading
	err     error
}

// readTiles reads every tile at once (each call has its own time limit); one failing does not
// stop the others. The answers keep the tiles' order.
func (s *PhotoImportService) readTiles(ctx context.Context, tiles [][]byte, mediaType string) []tileReading {
	out := make([]tileReading, len(tiles))
	var g errgroup.Group
	g.SetLimit(maxPhotoTiles)
	for i, tile := range tiles {
		g.Go(func() error {
			out[i].reading, out[i].err = s.ai.ExtractPhotoWords(ctx, tile, mediaType)
			return nil
		})
	}
	_ = g.Wait()
	return out
}

// mergeTiles joins the words of the tiles that could be read, in reading order. partial: some of
// the photo was lost (a failed call or an unreadable tile; a tile with no study material is not a
// loss). When no tile could be read it returns why: a failed call before the AI's own verdicts,
// the AI being unavailable (domain.ErrAIUnavailable) before any other failure.
func mergeTiles(read []tileReading) (words []domain.PhotoWord, perTile []int, partial bool, err error) {
	var failed error
	ok, unreadable := 0, 0
	for _, r := range read {
		n := 0
		switch {
		case r.err != nil:
			if failed == nil || errors.Is(r.err, domain.ErrAIUnavailable) ||
				(errors.Is(r.err, domain.ErrPhotoTooSlow) && !errors.Is(failed, domain.ErrAIUnavailable)) {
				failed = r.err
			}
			partial = true
		case r.reading.Status == domain.PhotoUnreadable:
			unreadable++
			partial = true
		case r.reading.Status == domain.PhotoNotDocument:
		default:
			ok++
			n = len(r.reading.Words)
			words = append(words, r.reading.Words...)
		}
		perTile = append(perTile, n)
	}
	switch {
	case ok > 0:
		return words, perTile, partial, nil
	case errors.Is(failed, domain.ErrAIUnavailable):
		return nil, perTile, false, failed // the client is told to try again later, nothing charged
	case errors.Is(failed, domain.ErrPhotoTooSlow):
		return nil, perTile, false, failed // already an upstream error, with its own message for the client
	case failed != nil:
		return nil, perTile, false, fmt.Errorf("%w: %v", domain.ErrUpstream, failed)
	case unreadable > 0:
		return nil, perTile, false, domain.ErrPhotoUnreadable
	default:
		return nil, perTile, false, domain.ErrPhotoNotDocument
	}
}

// visionPass says how a photo was let through to the AI's vision (allowVision). how: "free" (one
// of the day's free vision reads, counted on day), "credit" (a bought credit pays for the photo),
// "credit_instead" (a credit pays instead of the free unit), "needs_ai" (refused); "" = no vision.
type visionPass struct {
	how, day string
}

// allowVision decides whether a photo may be read by the AI's vision, the expensive reading. A
// photo a bought credit pays for always may. A free one may while fewer than
// domain.FreeVisionPhotos free photos went to the vision today; it is counted here. Past them a
// bought credit pays for the photo instead of the free unit (the free unit is given back), and
// without one it is ErrPhotoNeedsAI. paid is what pays for the photo now: the caller refunds it on
// any error, as it does spent.
func (s *PhotoImportService) allowVision(ctx context.Context, userID uuid.UUID, spent domain.ConsumeResult) (paid domain.ConsumeResult, pass visionPass, err error) {
	if spent.FromCredits > 0 {
		return spent, visionPass{how: "credit"}, nil
	}
	day, ok, err := s.quota.CountDaily(ctx, userID, domain.PhotoVisionCounter, domain.FreeVisionPhotos)
	if err != nil {
		return spent, visionPass{}, err
	}
	if ok {
		return spent, visionPass{how: "free", day: day}, nil
	}
	credit, err := s.quota.SpendCredits(ctx, userID, domain.FeaturePhotoImport, 1)
	if errors.Is(err, domain.ErrDailyLimit) {
		return spent, visionPass{how: "needs_ai"}, domain.ErrPhotoNeedsAI
	}
	if err != nil {
		return spent, visionPass{}, err
	}
	s.refund(ctx, userID, spent) // the free unit: the credit pays for this photo
	if spent.DailyRemaining != nil {
		left := *spent.DailyRemaining + spent.FromDaily
		credit.DailyRemaining = &left
	}
	return credit, visionPass{how: "credit_instead"}, nil
}

// uncountVision gives back the free vision read of a photo that ended up costing nothing.
func (s *PhotoImportService) uncountVision(ctx context.Context, userID uuid.UUID, pass visionPass) {
	if pass.day == "" {
		return
	}
	if err := s.quota.UncountDaily(context.WithoutCancel(ctx), userID, domain.PhotoVisionCounter, pass.day); err != nil {
		slog.ErrorContext(ctx, "photo import: vision count give-back failed", "user_id", userID, "err", err)
	}
}

// refund gives the photo's unit back to where it came from (also when the request was cancelled).
func (s *PhotoImportService) refund(ctx context.Context, userID uuid.UUID, spent domain.ConsumeResult) {
	if err := s.quota.Refund(context.WithoutCancel(ctx), userID, domain.FeaturePhotoImport, spent); err != nil {
		slog.ErrorContext(ctx, "photo import: refund failed", "user_id", userID, "err", err)
	}
}

// pluralNote is a dictionary's plural ending after the word: ", -e", ", -n", ", =e", ", ¨-er".
var pluralNote = regexp.MustCompile(`\s*,\s*[-–=~"¨⸚\x{0308}]+[a-zäöüß()]*$`)

// wordKey is what makes two entries the same word: the German word in lower case without its
// article and plural note, spaces collapsed.
func wordKey(word string) string {
	key := strings.ToLower(strings.Join(strings.Fields(word), " "))
	for _, article := range []string{"der ", "die ", "das "} {
		if rest, ok := strings.CutPrefix(key, article); ok {
			key = rest
			break
		}
	}
	return pluralNote.ReplaceAllString(key, "")
}

// clean trims the AI's list: drops entries without a word or translation and duplicates, caps the
// length, takes a German noun's article out of its word (stripArticles), fills FullWord and marks
// the words the user already has.
func (s *PhotoImportService) clean(ctx context.Context, userID uuid.UUID, found []domain.PhotoWord) ([]domain.PhotoWord, error) {
	german := domain.LangFrom(ctx) == "de"
	out := make([]domain.PhotoWord, 0, len(found))
	seen := map[string]bool{}
	for _, w := range found {
		w.Word = strings.Join(strings.Fields(w.Word), " ")
		w.Translation = strings.Join(strings.Fields(w.Translation), " ")
		if w.Article != nil {
			if a := strings.TrimSpace(*w.Article); a == "" || w.WordType != "noun" {
				w.Article = nil
			} else {
				w.Article = &a
			}
		}
		if german && w.WordType == "noun" {
			stripArticles(&w)
		}
		if w.Word == "" || w.Translation == "" || len([]rune(w.Word)) > 100 || len([]rune(w.Translation)) > 500 {
			continue
		}
		w.FullWord = w.Full()
		key := wordKey(w.Word)
		if seen[key] {
			continue
		}
		seen[key] = true
		has, err := s.words.HasWord(ctx, userID, w.FullWord, w.Word)
		if err != nil {
			return nil, err
		}
		w.AlreadyAdded = has
		out = append(out, w)
		if len(out) == maxPhotoWords {
			break
		}
	}
	return out, nil
}

// stripArticles takes the articles a German noun's word starts with out of the word: the AI
// sometimes answers "das Glück" with the article "das", which would be shown and saved as "das das
// Glück". An empty Article is filled from them (the first der, die, das or der/die); a given one is
// the AI's answer for the article and stays, even when the word's own differs. Only a word whose
// rest starts with a capital letter loses anything (see leadingArticles).
func stripArticles(w *domain.PhotoWord) {
	articles, rest := leadingArticles(w.Word)
	if len(articles) == 0 {
		return
	}
	w.Word = rest
	if w.Article != nil {
		return
	}
	for _, a := range articles {
		if isDefiniteArticle(a) {
			a = strings.ToLower(a)
			w.Article = &a
			return
		}
	}
}
