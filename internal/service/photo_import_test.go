package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)

type fakeReader struct {
	words  []domain.PhotoWord
	status string // "" = ok
	err    error
	mu     sync.Mutex // tiles are read concurrently
	calls  int
}

func (f *fakeReader) ExtractPhotoWords(context.Context, []byte, string) (domain.PhotoReading, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return domain.PhotoReading{Status: f.status, Words: f.words}, f.err
}

type fakeExists map[string]bool

func (f fakeExists) HasWord(_ context.Context, _ uuid.UUID, forms ...string) (bool, error) {
	for _, x := range forms {
		if f[strings.ToLower(x)] {
			return true, nil
		}
	}
	return false, nil
}

func sp(s string) *string { return &s }

type photoEnv struct {
	svc   *PhotoImportService
	ai    *fakeReader
	feats *FeatureService
	repo  *memFeatureRepo
	user  uuid.UUID
}

func newPhotoEnv(words []domain.PhotoWord, aiErr error) photoEnv {
	ai := &fakeReader{words: words, err: aiErr}
	repo := newMemFeatureRepo()
	feats := NewFeatureService(repo)
	return photoEnv{NewPhotoImportService(ai, fakeExists{"katze": true}, feats), ai, feats, repo, uuid.New()}
}

func (e photoEnv) used(t *testing.T) int {
	t.Helper()
	st, err := e.feats.State(context.Background(), e.user, domain.FeaturePhotoImport)
	if err != nil {
		t.Fatal(err)
	}
	return st.UsedToday
}

func TestPhotoImport_OnePhotoOneUnit_ResultCleaned(t *testing.T) {
	e := newPhotoEnv([]domain.PhotoWord{
		{Word: " Hund ", Article: sp("der"), WordType: "noun", Translation: "собака"},
		{Word: "Hund", Article: sp("der"), WordType: "noun", Translation: "пёс"}, // duplicate
		{Word: "Katze", Article: sp("die"), WordType: "noun", Translation: "кошка"},
		{Word: "laufen", Article: sp("das"), WordType: "verb", Translation: "бежать"}, // article only for nouns
		{Word: "", Translation: "пусто"},
		{Word: "Baum", WordType: "noun", Translation: ""},
	}, nil)
	res, err := e.svc.Import(context.Background(), e.user, pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Words) != 3 {
		t.Fatalf("words: %+v", res.Words)
	}
	if res.Words[0].FullWord != "der Hund" || res.Words[0].AlreadyAdded {
		t.Errorf("first: %+v", res.Words[0])
	}
	if !res.Words[1].AlreadyAdded || res.Words[1].FullWord != "die Katze" {
		t.Errorf("an existing word is flagged (matched without the article): %+v", res.Words[1])
	}
	if res.Words[2].FullWord != "laufen" || res.Words[2].Article != nil {
		t.Errorf("verb: %+v", res.Words[2])
	}
	if res.Remaining == nil || *res.Remaining != defaultPhotoLimit-1 || e.used(t) != 1 || res.Credits != 0 {
		t.Errorf("one photo = one unit: remaining %v, credits %d, used %d", res.Remaining, res.Credits, e.used(t))
	}
}

func TestPhotoImport_AIFailureRefunds(t *testing.T) {
	e := newPhotoEnv(nil, errors.New("boom"))
	_, err := e.svc.Import(context.Background(), e.user, pngBytes)
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("error: %v", err)
	}
	if e.ai.calls != 1 || e.used(t) != 0 {
		t.Errorf("calls %d, used %d: a failed call must not cost quota", e.ai.calls, e.used(t))
	}
}

// 10 free photos a day. These are word lists the OCR reads (no vision: they never meet the vision
// cap); the next photo is refused before OCR or any AI looks at it.
func TestPhotoImport_LimitAndSwitch_StopBeforeTheAI(t *testing.T) {
	ctx := context.Background()
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	for i := range defaultPhotoLimit {
		if _, err := e.svc.Import(ctx, e.user, photoPage(t)); err != nil {
			t.Fatalf("photo %d: %v", i+1, err)
		}
	}
	_, err := e.svc.Import(ctx, e.user, photoPage(t))
	if n, ok := domain.DailyLimitOf(err); !errors.Is(err, domain.ErrDailyLimit) || !ok || n != 10 {
		t.Fatalf("photo over the limit: %v", err)
	}
	if e.ocr.calls != defaultPhotoLimit || e.ai.calls != 0 {
		t.Errorf("ocr calls %d (want %d), vision calls %d (want 0)", e.ocr.calls, defaultPhotoLimit, e.ai.calls)
	}

	e2 := newPhotoEnv(nil, nil)
	_ = e2.feats.Set(ctx, e2.user, domain.FeaturePhotoImport, false, nil)
	if _, err := e2.svc.Import(ctx, e2.user, pngBytes); !errors.Is(err, domain.ErrFeatureDisabled) || e2.ai.calls != 0 {
		t.Errorf("disabled: %v, calls %d", err, e2.ai.calls)
	}
}

func TestPhotoImport_RefusedInputIsNeverCharged(t *testing.T) {
	ctx := context.Background()
	e := newPhotoEnv(nil, nil)
	for name, img := range map[string][]byte{
		"empty":   nil,
		"text":    []byte("hello, this is not an image"),
		"pdf":     []byte("%PDF-1.4 ..."),
		"too big": append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, MaxPhotoBytes)...),
	} {
		if _, err := e.svc.Import(ctx, e.user, img); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	noAI := NewPhotoImportService(nil, fakeExists{}, e.feats)
	if _, err := noAI.Import(ctx, e.user, pngBytes); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("no API key: %v", err)
	}
	if e.ai.calls != 0 || e.used(t) != 0 {
		t.Errorf("calls %d, used %d", e.ai.calls, e.used(t))
	}
}

func TestPhotoImport_CapsTheList(t *testing.T) {
	var many []domain.PhotoWord
	for i := range maxPhotoWords + 30 {
		many = append(many, domain.PhotoWord{Word: fmt.Sprintf("w%d", i), Translation: "x"})
	}
	e := newPhotoEnv(many, nil)
	res, err := e.svc.Import(context.Background(), e.user, pngBytes)
	if err != nil || len(res.Words) != maxPhotoWords {
		t.Errorf("%d words, %v", len(res.Words), err)
	}
}

func TestPhotoImport_RejectedPhotoIsRefunded(t *testing.T) {
	ctx := context.Background()
	for status, want := range map[string]error{
		domain.PhotoNotDocument: domain.ErrPhotoNotDocument,
		domain.PhotoUnreadable:  domain.ErrPhotoUnreadable,
	} {
		e := newPhotoEnv([]domain.PhotoWord{{Word: "Hund", Translation: "собака"}}, nil)
		e.ai.status = status
		// one good photo first, so "unchanged" is not just zero
		e.ai.status = ""
		if _, err := e.svc.Import(ctx, e.user, pngBytes); err != nil {
			t.Fatal(err)
		}
		e.ai.status = status
		if _, err := e.svc.Import(ctx, e.user, pngBytes); !errors.Is(err, want) {
			t.Fatalf("%s: %v", status, err)
		}
		if e.ai.calls != 2 || e.used(t) != 1 {
			t.Errorf("%s: calls %d, used %d — the rejected photo must not stay charged", status, e.ai.calls, e.used(t))
		}
		st, _ := e.feats.State(ctx, e.user, domain.FeaturePhotoImport)
		if *st.Remaining != defaultPhotoLimit-1 {
			t.Errorf("%s: remaining %d, want %d", status, *st.Remaining, defaultPhotoLimit-1)
		}
	}
}

func TestPhotoImport_RefundIsCalledOnce(t *testing.T) {
	q := &countingQuota{}
	svc := NewPhotoImportService(&fakeReader{status: domain.PhotoUnreadable}, fakeExists{}, q)
	if _, err := svc.Import(context.Background(), uuid.New(), pngBytes); !errors.Is(err, domain.ErrPhotoUnreadable) {
		t.Fatal(err)
	}
	if q.consumed != 1 || q.refunded != 1 {
		t.Errorf("consumed %d, refunded %d", q.consumed, q.refunded)
	}
	if r := q.refundedWith; r.FromCredits != 1 || r.FromDaily != 0 || r.Day != "2026-10-29" {
		t.Errorf("the refund must carry what Consume took: %+v", r)
	}
}

type countingQuota struct {
	consumed, refunded int
	refundedWith       domain.ConsumeResult
}

func (q *countingQuota) Consume(context.Context, uuid.UUID, string, int) (domain.ConsumeResult, error) {
	q.consumed++
	n := 3
	return domain.ConsumeResult{FromCredits: 1, DailyRemaining: &n, Credits: 7, Day: "2026-10-29"}, nil
}
func (q *countingQuota) Refund(_ context.Context, _ uuid.UUID, _ string, res domain.ConsumeResult) error {
	q.refunded++
	q.refundedWith = res
	return nil
}

// The photo is paid by a credit, so these are never needed.
func (q *countingQuota) SpendCredits(context.Context, uuid.UUID, string, int) (domain.ConsumeResult, error) {
	return domain.ConsumeResult{}, errors.New("not expected")
}
func (q *countingQuota) CountDaily(context.Context, uuid.UUID, string, int) (string, bool, error) {
	return "", false, errors.New("not expected")
}
func (q *countingQuota) UncountDaily(context.Context, uuid.UUID, string, string) error {
	return errors.New("not expected")
}

// After the free photos of the day the purchased ones are used; a failed AI call gives the credit
// back, and when both are gone it is the daily limit with the balance. (An admin's limit of 2 keeps
// the free photos, read by the vision, within the day's free vision reads.)
func TestPhotoImport_CreditsAfterTheFreePhotos(t *testing.T) {
	ctx := context.Background()
	e := newPhotoEnv([]domain.PhotoWord{{Word: "Hund", Translation: "собака"}}, nil)
	const limit = domain.FreeVisionPhotos
	if err := e.feats.Set(ctx, e.user, domain.FeaturePhotoImport, true, ip(limit)); err != nil {
		t.Fatal(err)
	}
	e.repo.setCredits(domain.FeaturePhotoImport, 2)
	for range limit {
		if _, err := e.svc.Import(ctx, e.user, pngBytes); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.svc.Import(ctx, e.user, pngBytes)
	if err != nil || *res.Remaining != 0 || res.Credits != 1 {
		t.Fatalf("first credit: %+v %v", res, err)
	}
	e.ai.err = errors.New("boom")
	if _, err := e.svc.Import(ctx, e.user, pngBytes); !errors.Is(err, domain.ErrUpstream) {
		t.Fatal(err)
	}
	if st, _ := e.feats.State(ctx, e.user, domain.FeaturePhotoImport); st.Credits != 1 || st.UsedToday != limit {
		t.Fatalf("the failed call's credit is back: %+v", st)
	}
	e.ai.err = nil
	if res, err := e.svc.Import(ctx, e.user, pngBytes); err != nil || res.Credits != 0 {
		t.Fatalf("last credit: %+v %v", res, err)
	}
	_, err = e.svc.Import(ctx, e.user, pngBytes)
	if n, ok := domain.CreditsOf(err); !errors.Is(err, domain.ErrDailyLimit) || !ok || n != 0 {
		t.Fatalf("all used: %v", err)
	}
}

// blockingReader stands for an AI call still running when the client disconnects: it waits for
// ctx to be cancelled and fails with ctx's error, as the HTTP call does.
type blockingReader struct{ started chan struct{} }

func (r blockingReader) ExtractPhotoWords(ctx context.Context, _ []byte, _ string) (domain.PhotoReading, error) {
	close(r.started)
	<-ctx.Done()
	return domain.PhotoReading{}, ctx.Err()
}

// liveCtxQuota is countingQuota that also checks Refund gets a ctx that is not cancelled (the
// database would refuse to run the refund with a cancelled one).
type liveCtxQuota struct {
	countingQuota
	refundCtxErr error
}

func (q *liveCtxQuota) Refund(ctx context.Context, u uuid.UUID, f string, res domain.ConsumeResult) error {
	q.refundCtxErr = ctx.Err()
	return q.countingQuota.Refund(ctx, u, f, res)
}

func TestPhotoImport_ClientDisconnectDuringAICallRefunds(t *testing.T) {
	ai := blockingReader{started: make(chan struct{})}
	q := &liveCtxQuota{}
	svc := NewPhotoImportService(ai, fakeExists{}, q)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-ai.started; cancel() }() // the client goes away while the AI is reading

	_, err := svc.Import(ctx, uuid.New(), pngBytes)
	if !errors.Is(err, domain.ErrUpstream) || errors.Is(err, domain.ErrPhotoTooSlow) {
		t.Fatalf("error: %v", err)
	}
	if q.consumed != 1 || q.refunded != 1 {
		t.Errorf("consumed %d, refunded %d: a cancelled request must give the unit back", q.consumed, q.refunded)
	}
	if q.refundCtxErr != nil {
		t.Errorf("refund ran with a cancelled ctx: %v", q.refundCtxErr)
	}
	if r := q.refundedWith; r.FromCredits != 1 || r.Day != "2026-10-29" {
		t.Errorf("the refund must carry what Consume took: %+v", r)
	}

	// the same with the real quota: the unit is back
	e := newPhotoEnv(nil, nil)
	ai2 := blockingReader{started: make(chan struct{})}
	e.svc = NewPhotoImportService(ai2, fakeExists{}, e.feats)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() { <-ai2.started; cancel2() }()
	if _, err := e.svc.Import(ctx2, e.user, pngBytes); err == nil {
		t.Fatal("a cancelled request must fail")
	}
	if e.used(t) != 0 {
		t.Errorf("used %d after a cancelled request, want 0", e.used(t))
	}
}

func TestPhotoImport_TooSlowIsRefundedAndKeepsItsError(t *testing.T) {
	e := newPhotoEnv(nil, fmt.Errorf("%w: anthropic request: context deadline exceeded", domain.ErrPhotoTooSlow))
	_, err := e.svc.Import(context.Background(), e.user, pngBytes)
	if !errors.Is(err, domain.ErrPhotoTooSlow) || !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("error: %v", err)
	}
	if e.used(t) != 0 {
		t.Errorf("used %d: a timed-out call must not cost quota", e.used(t))
	}
}

// tileScript answers each tile by its position on the page, found by the tile's own bytes.
type tileScript struct {
	tiles   [][]byte
	answers []tileReading
	mu      sync.Mutex
	calls   int
}

func (r *tileScript) ExtractPhotoWords(_ context.Context, img []byte, mediaType string) (domain.PhotoReading, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	for i, tile := range r.tiles {
		if bytes.Equal(tile, img) && mediaType == "image/jpeg" {
			// the later a tile in reading order, the sooner it answers: the merge must not care
			time.Sleep(time.Duration(len(r.tiles)-i) * 5 * time.Millisecond)
			return r.answers[i].reading, r.answers[i].err
		}
	}
	return domain.PhotoReading{}, errors.New("not a tile of this page")
}

// spreadEnv is a spread (4 tiles) whose tiles answer as scripted.
func spreadEnv(t *testing.T, answers ...tileReading) (photoEnv, *tileScript, []byte) {
	t.Helper()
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
	e := newPhotoEnv(nil, nil)
	ai := &tileScript{tiles: tiles, answers: answers}
	e.svc = NewPhotoImportService(ai, fakeExists{}, e.feats)
	return e, ai, img
}

func tileWords(words ...string) tileReading {
	r := tileReading{reading: domain.PhotoReading{Status: domain.PhotoOK}}
	for _, w := range words {
		r.reading.Words = append(r.reading.Words, domain.PhotoWord{Word: w, WordType: "noun", Translation: "x"})
	}
	return r
}

func found(res *domain.PhotoImportResult) string {
	var out []string
	for _, w := range res.Words {
		out = append(out, w.Word)
	}
	return strings.Join(out, "|")
}

func TestPhotoImport_Tiles_MergedInReadingOrderWithoutDuplicates_ChargedOnce(t *testing.T) {
	e, ai, img := spreadEnv(t,
		tileWords("der Strand, ¨-e", "Meer"),
		tileWords("Strand", "die  Insel, -n"),
		tileWords("MEER", "Insel", "Zimmer, -"),
		tileWords("Berg, =e", "das Zimmer", "Berg"),
	)
	res, err := e.svc.Import(context.Background(), e.user, img)
	if err != nil {
		t.Fatal(err)
	}
	// "der Strand, ¨-e": the article goes from the word into Article (stripArticles).
	if want := "Strand, ¨-e|Meer|Insel, -n|Zimmer, -|Berg, =e"; found(res) != want {
		t.Errorf("words %q, want %q", found(res), want)
	}
	if res.Words[0].FullWord != "der Strand, ¨-e" || res.Words[2].FullWord != "die Insel, -n" {
		t.Errorf("full words %q, %q", res.Words[0].FullWord, res.Words[2].FullWord)
	}
	if res.Partial || res.Tiles != 4 || ai.calls != 4 {
		t.Errorf("partial %v, tiles %d, calls %d", res.Partial, res.Tiles, ai.calls)
	}
	if e.used(t) != 1 || res.Remaining == nil || *res.Remaining != defaultPhotoLimit-1 {
		t.Errorf("one photo = one unit however many tiles: used %d", e.used(t))
	}
}

func TestPhotoImport_Tiles_SomeFailing_IsPartial(t *testing.T) {
	for name, lost := range map[string]tileReading{
		"call failed": {err: errors.New("boom")},
		"too slow":    {err: domain.ErrPhotoTooSlow},
		"unreadable":  {reading: domain.PhotoReading{Status: domain.PhotoUnreadable}},
	} {
		e, _, img := spreadEnv(t, tileWords("Hund"), lost, tileWords("Katze"), tileWords("Maus"))
		res, err := e.svc.Import(context.Background(), e.user, img)
		if err != nil || !res.Partial || found(res) != "Hund|Katze|Maus" || e.used(t) != 1 {
			t.Errorf("%s: %+v %v, used %d", name, res, err, e.used(t))
		}
	}
	// a part without study material (a picture) loses nothing
	notDoc := tileReading{reading: domain.PhotoReading{Status: domain.PhotoNotDocument}}
	e, _, img := spreadEnv(t, tileWords("Hund"), notDoc, notDoc, notDoc)
	if res, err := e.svc.Import(context.Background(), e.user, img); err != nil || res.Partial || found(res) != "Hund" {
		t.Errorf("not_document beside words: %+v %v", res, err)
	}
}

func TestPhotoImport_Tiles_NoneRead_ErrorAndRefund(t *testing.T) {
	boom := tileReading{err: errors.New("boom")}
	slow := tileReading{err: domain.ErrPhotoTooSlow}
	notDoc := tileReading{reading: domain.PhotoReading{Status: domain.PhotoNotDocument}}
	unreadable := tileReading{reading: domain.PhotoReading{Status: domain.PhotoUnreadable}}
	for name, c := range map[string]struct {
		answers []tileReading
		want    error
	}{
		"all failed":              {[]tileReading{boom, boom, boom, boom}, domain.ErrUpstream},
		"one of them too slow":    {[]tileReading{boom, slow, boom, boom}, domain.ErrPhotoTooSlow},
		"failed and not_document": {[]tileReading{boom, notDoc, notDoc, notDoc}, domain.ErrUpstream},
		"unreadable":              {[]tileReading{notDoc, unreadable, notDoc, notDoc}, domain.ErrPhotoUnreadable},
		"no study material":       {[]tileReading{notDoc, notDoc, notDoc, notDoc}, domain.ErrPhotoNotDocument},
	} {
		e, _, img := spreadEnv(t, c.answers...)
		res, err := e.svc.Import(context.Background(), e.user, img)
		if res != nil || !errors.Is(err, c.want) || e.used(t) != 0 {
			t.Errorf("%s: %+v, %v (want %v), used %d", name, res, err, c.want, e.used(t))
		}
	}
}
