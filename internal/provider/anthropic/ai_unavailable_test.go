package anthropic

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"learnwords/internal/domain"
)

// pngPixel stands for an image: the fake API does not look at it.
var pngPixel = []byte("PNG image")

const creditMessage = "Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits."

// typedError is the API's error body with its error type.
func typedError(typ, message string) string {
	return `{"type":"error","error":{"type":"` + typ + `","message":"` + message + `"}}`
}

func TestAPIError_WhatMakesTheAIUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		unavailable bool
		needsAdmin  bool
		retryable   bool
		wantErr     string
	}{
		{"out of credit", 400, typedError("invalid_request_error", creditMessage), true, true, false, "anthropic api: " + creditMessage},
		{"wrong key", 401, typedError("authentication_error", "invalid x-api-key"), true, true, false, "anthropic api: invalid x-api-key"},
		{"forbidden key", 403, typedError("permission_error", "Your API key does not have permission"), true, true, false, "anthropic api: Your API key does not have permission"},
		{"rate limited", 429, typedError("rate_limit_error", "Number of requests has exceeded your rate limit"), true, false, true, "anthropic api: Number of requests has exceeded your rate limit"},
		{"overloaded", 529, typedError("overloaded_error", "Overloaded"), true, false, true, "anthropic api: Overloaded"},
		{"down, no json", 503, "upstream connect error", true, false, true, "anthropic api: 503 Service Unavailable"},
		{"another bad request", 400, typedError("invalid_request_error", "max_tokens: 100000 > 64000, which is the maximum"), false, false, false, "anthropic api: max_tokens: 100000 > 64000, which is the maximum"},
		{"credit balance, but not a request error", 400, typedError("api_error", "credit balance"), false, false, false, "anthropic api: credit balance"},
		{"server error", 500, typedError("api_error", "Internal server error"), false, false, true, "anthropic api: Internal server error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newRecordingAPI(t, tc.status, tc.body)
			var heard []*domain.AIUnavailableError
			c := New("key", "").OnUnavailable(func(e *domain.AIUnavailableError) { heard = append(heard, e) })

			_, err := c.Generate(context.Background(), "der Tisch", "stol")
			_, _, err2 := c.completeMessagesUsage(context.Background(), searchModel, []message{{Role: "user", Content: "hi"}}, "", 100, 5*time.Second)
			for i, err := range []error{err, err2} {
				if err == nil || err.Error() != tc.wantErr {
					t.Errorf("call %d: err %v, want %q (the API's own message)", i, err, tc.wantErr)
				}
				if errors.Is(err, domain.ErrAIUnavailable) != tc.unavailable {
					t.Errorf("call %d: ErrAIUnavailable %v, want %v", i, errors.Is(err, domain.ErrAIUnavailable), tc.unavailable)
				}
				if tc.unavailable && !errors.Is(err, domain.ErrUnavailable) {
					t.Errorf("call %d: ErrAIUnavailable must be an ErrUnavailable", i)
				}
				var re retryableError
				if errors.As(err, &re) != tc.retryable {
					t.Errorf("call %d: retryable %v, want %v", i, errors.As(err, &re), tc.retryable)
				}
				if e, ok := domain.AIUnavailableOf(err); ok && (e.Status != tc.status || e.NeedsAdmin() != tc.needsAdmin) {
					t.Errorf("call %d: %+v, needs admin %v, want status %d, %v", i, e, e.NeedsAdmin(), tc.status, tc.needsAdmin)
				}
			}
			if want := map[bool]int{true: 2, false: 0}[tc.unavailable]; len(heard) != want {
				t.Errorf("the alert hook heard %d answers, want %d", len(heard), want)
			}
		})
	}
}

// Every call of the client turns "out of credit" into ErrAIUnavailable, and makes one request:
// another try or another prompt would be refused the same way.
func TestEveryCall_OutOfCreditIsAIUnavailable_OneRequest(t *testing.T) {
	ctx := domain.WithTranslationLang(domain.WithLang(context.Background(), "de"), "ru")
	words := []domain.StoryWord{{Word: "der Tisch", Translation: "стол"}}
	calls := map[string]func(c *Client) error{
		"example": func(c *Client) error { _, err := c.Generate(ctx, "der Tisch", "стол"); return err },
		"gap form": func(c *Client) error {
			_, err := c.GapForm(ctx, "Das ist ___.", "der Tisch")
			return err
		},
		"photo": func(c *Client) error { _, err := c.ExtractPhotoWords(ctx, pngPixel, "image/png"); return err },
		"photo entries": func(c *Client) error {
			_, _, err := c.TranslatePhotoEntries(ctx, []string{"der Tisch"}, "")
			return err
		},
		"photo text": func(c *Client) error {
			_, _, err := c.PickPhotoTextWords(ctx, "Der Tisch ist groß.")
			return err
		},
		"word check": func(c *Client) error { _, err := c.CheckWord(ctx, "Tisch", "ru"); return err },
		"search":     func(c *Client) error { _, err := c.LookupWord(ctx, "Tisch"); return err },
		"story":      func(c *Client) error { _, err := c.GenerateStory(ctx, words, "Alltag"); return err },
		"proofread": func(c *Client) error {
			_, err := c.ProofreadStory(ctx, "Titel", "Der Tisch ist groß.", words)
			return err
		},
		"story translation": func(c *Client) error {
			_, _, err := c.TranslateStory(ctx, "de", "ru", "Der Tisch ist groß.", []string{"Tisch"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			api := newRecordingAPI(t, http.StatusBadRequest, typedError("invalid_request_error", creditMessage))
			heard := 0
			err := call(New("key", "").OnUnavailable(func(*domain.AIUnavailableError) { heard++ }))
			if !errors.Is(err, domain.ErrAIUnavailable) || !strings.Contains(err.Error(), "credit balance is too low") {
				t.Errorf("err %v: want ErrAIUnavailable with the API's message", err)
			}
			if n := len(api.requestBodies()); n != 1 || heard != 1 {
				t.Errorf("%d requests, the hook heard %d: want 1, 1", n, heard)
			}
		})
	}
}
