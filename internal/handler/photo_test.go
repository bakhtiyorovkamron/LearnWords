package handler

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"learnwords/internal/domain"
	"learnwords/internal/service"
)

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)

// okReader answers with one word; a non-empty status makes it reject the photo instead.
type okReader struct{ status string }

func (r okReader) ExtractPhotoWords(context.Context, []byte, string) (domain.PhotoReading, error) {
	art := "der"
	return domain.PhotoReading{Status: r.status, Words: []domain.PhotoWord{{Word: "Hund", Article: &art, WordType: "noun", Translation: "собака"}}}, nil
}

type noWords struct{}

func (noWords) HasWord(context.Context, uuid.UUID, ...string) (bool, error) { return false, nil }

func photoEnv(t *testing.T) (*gin.Engine, *service.FeatureService, uuid.UUID) {
	gin.SetMode(gin.TestMode)
	user := uuid.New()
	feats := service.NewFeatureService(&memFeatures{ov: map[string]domain.FeatureOverride{}})
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
	r.POST("/photo-import", NewPhotoHandler(service.NewPhotoImportService(okReader{}, noWords{}, feats)).Import)
	return r, feats, user
}

func upload(r *gin.Engine, field string, data []byte) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if field != "" {
		fw, _ := mw.CreateFormFile(field, "page.png")
		fw.Write(data) //nolint:errcheck
	}
	mw.Close()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/photo-import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	r.ServeHTTP(w, req)
	return w
}

func TestPhotoImport_Success(t *testing.T) {
	r, _, _ := photoEnv(t)
	w := upload(r, "image", png)
	m := decode(t, w)
	words, _ := m["words"].([]any)
	if w.Code != 200 || len(words) != 1 || m["remaining"] != float64(defaultPhotoLimit-1) || m["credits"] != float64(0) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if first := words[0].(map[string]any); first["full_word"] != "der Hund" || first["already_added"] != false {
		t.Errorf("%v", first)
	}
}

func TestPhotoImport_Errors(t *testing.T) {
	r, feats, user := photoEnv(t)
	for name, c := range map[string]struct {
		field string
		data  []byte
		want  int
	}{
		"no file":      {"", nil, 400},
		"wrong field":  {"file", png, 400},
		"not an image": {"image", []byte("just text, not a picture"), 400},
		"over 5 MB":    {"image", append(append([]byte{}, png...), make([]byte, service.MaxPhotoBytes)...), 413},
		"way too big":  {"image", make([]byte, service.MaxPhotoBytes+2<<20), 413},
	} {
		if w := upload(r, c.field, c.data); w.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", name, w.Code, c.want, w.Body)
		}
	}

	// the daily limit (an admin's 2, within the free vision reads): that many photos, the next one
	// is a 429 with the limit
	limit := domain.FreeVisionPhotos
	if err := feats.Set(context.Background(), user, domain.FeaturePhotoImport, true, &limit); err != nil {
		t.Fatal(err)
	}
	for i := range limit {
		if w := upload(r, "image", png); w.Code != 200 {
			t.Fatalf("photo %d: %d", i+1, w.Code)
		}
	}
	w := upload(r, "image", png)
	if m := decode(t, w); w.Code != 429 || m["code"] != "daily_limit" || m["limit"] != float64(limit) || m["credits"] != float64(0) {
		t.Errorf("limit: %d %s", w.Code, w.Body)
	}

	// switched off
	_ = feats.Set(context.Background(), user, domain.FeaturePhotoImport, false, nil)
	w = upload(r, "image", png)
	if m := decode(t, w); w.Code != 403 || m["code"] != "feature_disabled" {
		t.Errorf("disabled: %d %s", w.Code, w.Body)
	}
}

func TestPhotoImport_RejectedPhotoIs422_AndNotCharged(t *testing.T) {
	for status, code := range map[string]string{
		domain.PhotoNotDocument: "photo_not_document",
		domain.PhotoUnreadable:  "photo_unreadable",
	} {
		gin.SetMode(gin.TestMode)
		user := uuid.New()
		feats := service.NewFeatureService(&memFeatures{ov: map[string]domain.FeatureOverride{}})
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
		r.POST("/photo-import", NewPhotoHandler(service.NewPhotoImportService(okReader{status: status}, noWords{}, feats)).Import)

		for range defaultPhotoLimit + 2 { // more than the daily limit: rejected photos never use it up
			w := upload(r, "image", png)
			if m := decode(t, w); w.Code != 422 || m["code"] != code {
				t.Fatalf("%s: %d %s", status, w.Code, w.Body)
			}
		}
		st, _ := feats.State(context.Background(), user, domain.FeaturePhotoImport)
		if st.UsedToday != 0 || *st.Remaining != defaultPhotoLimit {
			t.Errorf("%s: %+v", status, st)
		}
	}
}

// After the free photos of the day the purchased ones are spent; when both are gone it is a 429
// with the limit and the (empty) balance.
func TestPhotoImport_SpendsCreditsAfterTheFreeOnes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := uuid.New()
	mem := &memFeatures{ov: map[string]domain.FeatureOverride{}}
	if _, err := mem.AddCredits(context.Background(), user, domain.FeaturePhotoImport, 2, domain.CreditPurchase, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	feats := service.NewFeatureService(mem)
	limit := domain.FreeVisionPhotos // an admin's limit: the free photos stay within the free vision reads
	if err := feats.Set(context.Background(), user, domain.FeaturePhotoImport, true, &limit); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
	r.POST("/photo-import", NewPhotoHandler(service.NewPhotoImportService(okReader{}, noWords{}, feats)).Import)

	for i := range limit {
		w := upload(r, "image", png)
		if m := decode(t, w); w.Code != 200 || m["remaining"] != float64(limit-1-i) || m["credits"] != float64(2) {
			t.Fatalf("free photo %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	for _, left := range []float64{1, 0} {
		w := upload(r, "image", png)
		if m := decode(t, w); w.Code != 200 || m["remaining"] != float64(0) || m["credits"] != left {
			t.Fatalf("purchased photo, %v left: %d %s", left, w.Code, w.Body)
		}
	}
	w := upload(r, "image", png)
	if m := decode(t, w); w.Code != 429 || m["code"] != "daily_limit" || m["limit"] != float64(limit) || m["credits"] != float64(0) {
		t.Errorf("both used up: %d %s", w.Code, w.Body)
	}
}

// Of the 10 free photos, 2 a day may be read by the vision (every photo here is: there is no OCR).
// The third is a 422 photo_needs_ai and costs nothing; with a bought photo, that pays instead.
func TestPhotoImport_VisionCap(t *testing.T) {
	r, feats, user := photoEnv(t)
	ctx := context.Background()
	for i := range domain.FreeVisionPhotos {
		if w := upload(r, "image", png); w.Code != 200 {
			t.Fatalf("vision photo %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w := upload(r, "image", png)
	if m := decode(t, w); w.Code != 422 || m["code"] != "photo_needs_ai" {
		t.Fatalf("third vision photo: %d %s", w.Code, w.Body)
	}
	if st, _ := feats.State(ctx, user, domain.FeaturePhotoImport); st.UsedToday != 2 || *st.Remaining != defaultPhotoLimit-2 {
		t.Errorf("photo_needs_ai must cost nothing: %+v", st)
	}

	mem := &memFeatures{ov: map[string]domain.FeatureOverride{}}
	feats = service.NewFeatureService(mem)
	if _, err := mem.AddCredits(ctx, user, domain.FeaturePhotoImport, 1, domain.CreditPurchase, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	r = gin.New()
	r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
	r.POST("/photo-import", NewPhotoHandler(service.NewPhotoImportService(okReader{}, noWords{}, feats)).Import)
	for range domain.FreeVisionPhotos {
		if w := upload(r, "image", png); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	w = upload(r, "image", png)
	if m := decode(t, w); w.Code != 200 || m["credits"] != float64(0) || m["remaining"] != float64(defaultPhotoLimit-2) {
		t.Errorf("with a bought photo: %d %s", w.Code, w.Body)
	}
	if w := upload(r, "image", png); w.Code != 422 || decode(t, w)["code"] != "photo_needs_ai" {
		t.Errorf("the bought photo is spent: %d %s", w.Code, w.Body)
	}
}

type tooSlowReader struct{}

func (tooSlowReader) ExtractPhotoWords(context.Context, []byte, string) (domain.PhotoReading, error) {
	return domain.PhotoReading{}, fmt.Errorf("%w: anthropic request: Client.Timeout exceeded", domain.ErrPhotoTooSlow)
}

// A page the AI could not read in time: 502 with its own code (the client says "take half the
// page"), no internals in the message, and the unit is not spent.
func TestPhotoImport_TooSlowIs502WithCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := uuid.New()
	feats := service.NewFeatureService(&memFeatures{ov: map[string]domain.FeatureOverride{}})
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(userIDKey, user) }, NativeLang())
	r.POST("/photo-import", NewPhotoHandler(service.NewPhotoImportService(tooSlowReader{}, noWords{}, feats)).Import)

	w := upload(r, "image", png)
	if m := decode(t, w); w.Code != 502 || m["code"] != "photo_too_slow" || m["error"] != "the photo took too long to read" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if st, _ := feats.State(context.Background(), user, domain.FeaturePhotoImport); st.UsedToday != 0 {
		t.Errorf("used %d, want 0", st.UsedToday)
	}
}
