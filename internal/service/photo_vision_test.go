package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"learnwords/internal/domain"
)

// The vision cap: of a day's free photos, at most domain.FreeVisionPhotos go to the AI's vision.

// poorList is a word list OCR reads too poorly to trust: the photo goes to the vision.
var poorList = ocrInput(60, ocrListPage...)

// readsAs makes OCR read lines off every photo from now on.
func (e ocrEnv) readsAs(lines []domain.OCRLine) {
	e.ocr.read = func(context.Context, []byte) ([]domain.OCRLine, error) { return lines, nil }
}

// visionCount is today's count of free photos read by the vision.
func (e photoEnv) visionCount() int {
	return e.repo.used(domain.PhotoVisionCounter, domain.FeatureDay(time.Now()))
}

func (e photoEnv) state(t *testing.T) domain.FeatureState {
	t.Helper()
	st, err := e.feats.State(context.Background(), e.user, domain.FeaturePhotoImport)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// The third free photo of a day that needs the vision, with no bought photo: photo_needs_ai, no
// vision call and nothing charged. A printed list is still read, by OCR.
func TestPhotoVision_TheThirdWithoutCreditsNeedsAI(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, poorList)
	for i := range domain.FreeVisionPhotos {
		if res, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil || found(res) != "Vision" {
			t.Fatalf("vision photo %d: %v", i+1, err)
		}
	}
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrPhotoNeedsAI) {
		t.Fatalf("third vision photo: %v", err)
	}
	if st := e.state(t); e.ai.calls != 2 || st.UsedToday != 2 || *st.Remaining != defaultPhotoLimit-2 || e.visionCount() != 2 {
		t.Errorf("vision calls %d, used %d, remaining %d, vision count %d: want 2, 2, %d, 2",
			e.ai.calls, st.UsedToday, *st.Remaining, e.visionCount(), defaultPhotoLimit-2)
	}

	e.readsAs(ocrInput(85, ocrListPage...))
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil || e.ai.calls != 2 || e.used(t) != 3 {
		t.Errorf("a printed list after it: %v, vision calls %d, used %d", err, e.ai.calls, e.used(t))
	}
}

// With bought photos, one of them pays for the third vision photo instead of the free unit; a
// failed reading gives it back.
func TestPhotoVision_TheThirdWithCreditsCostsOneCredit(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, poorList)
	e.repo.setCredits(domain.FeaturePhotoImport, 3)
	for range domain.FreeVisionPhotos {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.svc.Import(ctx, e.user, photoPage(t))
	if err != nil || found(res) != "Vision" || res.Credits != 2 || res.Remaining == nil || *res.Remaining != defaultPhotoLimit-2 {
		t.Fatalf("third vision photo: %+v, %v", res, err)
	}
	if st := e.state(t); st.Credits != 2 || st.UsedToday != 2 || e.visionCount() != 2 || e.ai.calls != 3 {
		t.Errorf("credits %d, used %d, vision count %d, vision calls %d: want one credit and no free unit",
			st.Credits, st.UsedToday, e.visionCount(), e.ai.calls)
	}

	e.ai.err = errors.New("boom")
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrUpstream) {
		t.Fatal(err)
	}
	if st := e.state(t); st.Credits != 2 || st.UsedToday != 2 {
		t.Errorf("a failed reading costs nothing: credits %d, used %d", st.Credits, st.UsedToday)
	}
}

// Photos OCR reads as a list or as running text never count: the two free vision reads are all
// still there after them.
func TestPhotoVision_ListAndTextPathsNeverCount(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	e.text.textWords = []domain.PhotoWord{{Word: "Hafen", Article: sp("der"), WordType: "noun", Translation: "порт"}}
	for range 3 {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatal(err)
		}
	}
	e.readsAs(ocrInput(88, ocrTextPage...))
	for range 3 {
		if res, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil || found(res) != "Hafen" {
			t.Fatalf("running text: %v", err)
		}
	}
	if e.visionCount() != 0 || e.ai.calls != 0 || e.used(t) != 6 {
		t.Fatalf("vision count %d, vision calls %d, used %d", e.visionCount(), e.ai.calls, e.used(t))
	}
	e.readsAs(poorList)
	for i := range domain.FreeVisionPhotos {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatalf("vision photo %d after the lists: %v", i+1, err)
		}
	}
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrPhotoNeedsAI) {
		t.Errorf("third vision photo: %v", err)
	}
}

// An admin's "off" for photo_ocr: the photo goes to the vision, and counts as a free vision read.
func TestPhotoVision_PhotoOCROffStillUsesTheVision(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	if err := e.feats.Set(ctx, e.user, domain.FeaturePhotoOCR, false, nil); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Import(ctx, e.user, photoPage(t))
	if err != nil || found(res) != "Vision" || e.ocr.calls != 0 || e.ai.calls != 1 || e.visionCount() != 1 {
		t.Errorf("%v: words %q, ocr calls %d, vision calls %d, vision count %d", err, found(res), e.ocr.calls, e.ai.calls, e.visionCount())
	}
}

// A vision reading that ends up costing nothing (a failed call, a rejected photo) gives its free
// vision read back with the unit.
func TestPhotoVision_APhotoThatCostsNothingIsNotCounted(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, poorList)
	e.ai.err = errors.New("boom")
	for range domain.FreeVisionPhotos + 1 {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrUpstream) {
			t.Fatal(err)
		}
	}
	e.ai.err, e.ai.status = nil, domain.PhotoUnreadable
	if _, err := e.svc.Import(ctx, e.user, photoPage(t)); !errors.Is(err, domain.ErrPhotoUnreadable) {
		t.Fatal(err)
	}
	if e.visionCount() != 0 || e.used(t) != 0 {
		t.Fatalf("vision count %d, used %d: want 0, 0", e.visionCount(), e.used(t))
	}
	e.ai.status = ""
	for i := range domain.FreeVisionPhotos {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatalf("vision photo %d: %v", i+1, err)
		}
	}
}

// A photo a bought credit pays for (the free ones used up: an admin's limit of 0 here) may always
// go to the vision, and does not count.
func TestPhotoVision_APhotoPaidByACreditIsNotCapped(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, poorList)
	if err := e.feats.Set(ctx, e.user, domain.FeaturePhotoImport, true, ip(0)); err != nil {
		t.Fatal(err)
	}
	e.repo.setCredits(domain.FeaturePhotoImport, domain.FreeVisionPhotos+2)
	for i := range domain.FreeVisionPhotos + 2 {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatalf("bought photo %d: %v", i+1, err)
		}
	}
	if st := e.state(t); st.Credits != 0 || e.visionCount() != 0 || e.ai.calls != domain.FreeVisionPhotos+2 {
		t.Errorf("credits %d, vision count %d, vision calls %d", st.Credits, e.visionCount(), e.ai.calls)
	}
}
