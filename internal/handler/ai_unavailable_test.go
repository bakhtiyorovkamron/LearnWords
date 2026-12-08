package handler

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"learnwords/internal/domain"
	"learnwords/internal/service"
)

func outOfCredit() error {
	return &domain.AIUnavailableError{Status: 400, Message: "Your credit balance is too low to access the Anthropic API."}
}

// The AI being unavailable is a 503 with its own code, however the service wrapped it; a feature
// that is not configured stays a 503 without one.
func TestWriteError_AIUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, c := range map[string]struct {
		err  error
		code any
	}{
		"as it is":               {outOfCredit(), "ai_unavailable"},
		"wrapped as upstream":    {fmt.Errorf("%w: %w", domain.ErrUpstream, outOfCredit()), "ai_unavailable"},
		"the sentinel":           {domain.ErrAIUnavailable, "ai_unavailable"},
		"not configured":         {domain.ErrUnavailable, nil},
		"an upstream failure":    {fmt.Errorf("%w: boom", domain.ErrUpstream), nil},
		"overloaded, retried 3x": {fmt.Errorf("story generation failed after 3 attempts: %w", &domain.AIUnavailableError{Status: 529, Message: "Overloaded"}), "ai_unavailable"},
	} {
		r := gin.New()
		r.GET("/x", func(ctx *gin.Context) { writeError(ctx, c.err) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		m := decode(t, w)
		wantStatus := 503
		if name == "an upstream failure" {
			wantStatus = 502
		}
		if w.Code != wantStatus || m["code"] != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// countingReader is the AI's vision; it counts its calls.
type countingReader struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (r *countingReader) ExtractPhotoWords(context.Context, []byte, string) (domain.PhotoReading, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return domain.PhotoReading{Status: domain.PhotoOK, Words: []domain.PhotoWord{{Word: "Vision", WordType: "noun", Translation: "зрение"}}}, r.err
}

// textPageOCR reads a page of running German text off every image.
type textPageOCR struct{}

func (textPageOCR) Read(context.Context, []byte) ([]domain.OCRLine, error) {
	var lines []domain.OCRLine
	for _, s := range []string{
		"Am Wochenende fahren wir mit dem Zug nach Hamburg.",
		"Der Zug fährt schon um acht Uhr vom Hauptbahnhof ab.",
		"Unsere Fahrkarten haben wir gestern im Internet gekauft.",
		"In Hamburg besuchen wir zuerst den Hafen und das Rathaus.",
		"Am Abend essen wir in einem kleinen Restaurant am Wasser.",
		"Am Sonntag fahren wir müde, aber glücklich nach Hause.",
		"Am Montag beginnt dann wieder die Arbeit im Büro.",
		"Meine Kollegen fragen sicher, wie die Reise war.",
	} {
		lines = append(lines, domain.OCRLine{Text: s, Conf: 88})
	}
	return lines, nil
}

// refusedText is the cheap text model, refused like the whole AI.
type refusedText struct{ calls int }

func (t *refusedText) TranslatePhotoEntries(context.Context, []string, string) ([]domain.PhotoEntry, domain.AIUsage, error) {
	t.calls++
	return nil, domain.AIUsage{}, fmt.Errorf("translate photo entries: %w", outOfCredit())
}

func (t *refusedText) PickPhotoTextWords(context.Context, string) ([]domain.PhotoWord, domain.AIUsage, error) {
	t.calls++
	return nil, domain.AIUsage{}, fmt.Errorf("pick photo text words: %w", outOfCredit())
}

type noCache struct{}

func (noCache) Lookup(context.Context, string, string, []string) (map[string]domain.WordTranslation, error) {
	return nil, nil
}
func (noCache) Store(context.Context, string, string, []domain.WordTranslation) error { return nil }

func pagePhoto(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A photo read OCR-first whose text call the AI refuses (out of credit): 503 ai_unavailable, the
// vision is never asked, and the photo is not charged.
func TestPhotoImport_AIUnavailable_Is503_NoVision_NotCharged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := uuid.New()
	feats := service.NewFeatureService(&memFeatures{ov: map[string]domain.FeatureOverride{}})
	if err := feats.Set(context.Background(), user, domain.FeaturePhotoOCR, true, nil); err != nil {
		t.Fatal(err)
	}
	vision, text := &countingReader{}, &refusedText{}
	svc := service.NewPhotoImportService(vision, noWords{}, feats).WithOCR(textPageOCR{}, text, noCache{}, feats)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
	r.POST("/photo-import", NewPhotoHandler(svc).Import)

	w := upload(r, "image", pagePhoto(t))
	if m := decode(t, w); w.Code != 503 || m["code"] != "ai_unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if text.calls != 1 || vision.calls != 0 {
		t.Errorf("text calls %d, vision calls %d: want 1, 0", text.calls, vision.calls)
	}
	st, _ := feats.State(context.Background(), user, domain.FeaturePhotoImport)
	if st.UsedToday != 0 || *st.Remaining != defaultPhotoLimit {
		t.Errorf("charged: %+v", st)
	}

	// The vision refused the same way (photo_ocr off): 503 ai_unavailable, not charged either.
	_ = feats.Set(context.Background(), user, domain.FeaturePhotoOCR, false, nil)
	vision.err = outOfCredit()
	w = upload(r, "image", pagePhoto(t))
	if m := decode(t, w); w.Code != 503 || m["code"] != "ai_unavailable" || vision.calls == 0 {
		t.Fatalf("vision: %d %s, calls %d", w.Code, w.Body, vision.calls)
	}
	st, _ = feats.State(context.Background(), user, domain.FeaturePhotoImport)
	if st.UsedToday != 0 {
		t.Errorf("charged: %+v", st)
	}
}
