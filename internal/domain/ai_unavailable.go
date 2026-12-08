package domain

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrAIUnavailable: the AI service refuses to work for everyone right now — the account is out of
// credit, the API key is wrong or forbidden, or the API is rate-limited or overloaded. It is an
// ErrUnavailable; the client is told to try again in a few minutes and nothing is charged.
var ErrAIUnavailable = fmt.Errorf("%w: the AI service is unavailable", ErrUnavailable)

// AIUnavailableError is the API's answer behind ErrAIUnavailable: its HTTP status and its own message.
type AIUnavailableError struct {
	Status  int
	Message string
}

func (e *AIUnavailableError) Error() string { return "anthropic api: " + e.Message }

func (e *AIUnavailableError) Unwrap() error { return ErrAIUnavailable }

// NeedsAdmin: waiting does not help, someone has to act (top up the balance, fix the key) — out of
// credit (a 400 about the credit balance), 401 or 403. A rate limit or an overload passes by itself.
func (e *AIUnavailableError) NeedsAdmin() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden || e.Status == http.StatusBadRequest
}

// AIUnavailableOf returns the API's answer behind an ErrAIUnavailable error.
func AIUnavailableOf(err error) (*AIUnavailableError, bool) {
	var e *AIUnavailableError
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
