package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"learnwords/internal/domain"
)

// outOfCredit is the AI refusing every call: the Anthropic account has no credit left.
func outOfCredit() error {
	return &domain.AIUnavailableError{Status: 400, Message: "Your credit balance is too low to access the Anthropic API."}
}

// The OCR path's text call refused as unavailable: the photo does not go on to the vision (the
// same AI, refused the same way), the unit is given back and the error says the AI is unavailable.
func TestPhotoOCR_AIUnavailable_NoVisionAndRefunded(t *testing.T) {
	for name, lines := range map[string][]domain.OCRLine{
		"word list (entries call)": ocrInput(85, ocrListPage...),
		"running text (text call)": ocrInput(88, ocrTextPage...),
	} {
		t.Run(name, func(t *testing.T) {
			e := newOCREnv(t, lines)
			e.text.err = fmt.Errorf("translate photo entries: %w", outOfCredit())

			_, err := e.svc.Import(context.Background(), e.user, photoPage(t))
			if !errors.Is(err, domain.ErrAIUnavailable) || errors.Is(err, domain.ErrUpstream) {
				t.Fatalf("err %v: want ErrAIUnavailable (not an upstream error)", err)
			}
			if e.ai.calls != 0 {
				t.Errorf("vision calls %d: the photo must not go on to the vision", e.ai.calls)
			}
			if e.used(t) != 0 || e.visionCount() != 0 {
				t.Errorf("used %d, vision count %d: nothing is charged", e.used(t), e.visionCount())
			}
		})
	}
}

// Any other failure of the text call (a bad answer) still falls back to the vision.
func TestPhotoOCR_ABadAnswerStillFallsBackToTheVision(t *testing.T) {
	e := newOCREnv(t, ocrInput(85, ocrListPage...))
	e.text.err = errors.New("parse photo text json: unexpected end of JSON input")
	res, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if err != nil || found(res) != "Vision" || e.ai.calls != 1 || e.used(t) != 1 {
		t.Fatalf("err %v, words %q, vision calls %d, used %d: want the vision's words, charged once",
			err, found(res), e.ai.calls, e.used(t))
	}
}

// The vision refused as unavailable: the unit and the day's free vision read are given back.
func TestPhotoVision_AIUnavailable_RefundedWithTheVisionRead(t *testing.T) {
	e := newOCREnv(t, poorList)
	e.ai.err = outOfCredit()
	_, err := e.svc.Import(context.Background(), e.user, photoPage(t))
	if !errors.Is(err, domain.ErrAIUnavailable) || errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("err %v: want ErrAIUnavailable", err)
	}
	if e.ai.calls != 1 || e.used(t) != 0 || e.visionCount() != 0 {
		t.Errorf("vision calls %d, used %d, vision count %d: want 1, 0, 0", e.ai.calls, e.used(t), e.visionCount())
	}
}

// Of a big photo's tiles, the AI being unavailable is what the client is told, before a slow tile.
func TestMergeTiles_AIUnavailableFirst(t *testing.T) {
	for _, read := range [][]tileReading{
		{{err: domain.ErrPhotoTooSlow}, {err: outOfCredit()}},
		{{err: outOfCredit()}, {err: domain.ErrPhotoTooSlow}},
		{{err: errors.New("boom")}, {err: outOfCredit()}, {reading: domain.PhotoReading{Status: domain.PhotoUnreadable}}},
	} {
		if _, _, _, err := mergeTiles(read); !errors.Is(err, domain.ErrAIUnavailable) {
			t.Errorf("%v: err %v, want ErrAIUnavailable", read, err)
		}
	}
	if _, _, _, err := mergeTiles([]tileReading{{err: errors.New("boom")}, {err: domain.ErrPhotoTooSlow}}); !errors.Is(err, domain.ErrPhotoTooSlow) {
		t.Errorf("without it, a slow tile is still told: %v", err)
	}
}
