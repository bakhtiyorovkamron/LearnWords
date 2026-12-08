package service

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// AIAlertStore remembers when an alert was last sent (AIAlertRepository), across restarts.
type AIAlertStore interface {
	// ClaimAlert records that an alert of kind is sent now unless one was sent within every; ok =
	// the caller may send it.
	ClaimAlert(ctx context.Context, kind string, every time.Duration) (ok bool, err error)
}

// AdminLister lists the admins who are not banned (PurchaseRepository).
type AdminLister interface {
	AdminIDs(ctx context.Context) ([]uuid.UUID, error)
}

// UserNotifier writes to a user's linked Telegram chat (TelegramService); sent = false when there is none.
type UserNotifier interface {
	NotifyUser(ctx context.Context, userID uuid.UUID, text string) (sent bool, err error)
}

const (
	aiAlertKind      = "ai_unavailable"
	aiAlertEvery     = time.Hour
	aiAlertTimeout   = 30 * time.Second
	aiAlertReasonMax = 300 // runes of the API's message in the alert
)

// AIAlertService tells the admins in Telegram that the AI does not work and someone has to act: the
// Anthropic account is out of credit or its key is wrong or forbidden. A rate limit or an overload
// passes by itself and is not told. At most once an hour: a timestamp in memory, so a burst of failed
// calls costs nothing, and a row in the database (ai_alerts), so a restart does not send it again.
type AIAlertService struct {
	store  AIAlertStore
	admins AdminLister
	tg     UserNotifier
	now    func() time.Time

	mu   sync.Mutex
	last time.Time // when this process last let an alert through
	wg   sync.WaitGroup
}

func NewAIAlertService(store AIAlertStore, admins AdminLister, tg UserNotifier) *AIAlertService {
	return &AIAlertService{store: store, admins: admins, tg: tg, now: time.Now}
}

// Report is the Anthropic client's OnUnavailable. It never blocks: the alert is sent in the background.
func (s *AIAlertService) Report(e *domain.AIUnavailableError) {
	if e == nil || !e.NeedsAdmin() {
		return
	}
	s.mu.Lock()
	now := s.now()
	if !s.last.IsZero() && now.Sub(s.last) < aiAlertEvery {
		s.mu.Unlock()
		return
	}
	s.last = now
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.send(e.Message)
	}()
}

// Wait blocks until the alerts started so far are sent (tests; graceful shutdown).
func (s *AIAlertService) Wait() { s.wg.Wait() }

func (s *AIAlertService) send(reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), aiAlertTimeout)
	defer cancel()
	ok, err := s.store.ClaimAlert(ctx, aiAlertKind, aiAlertEvery)
	switch {
	case err != nil: // the hour in memory still holds: better one alert too many than none
		slog.ErrorContext(ctx, "ai alert: recording it failed, sending anyway", "err", err)
	case !ok:
		return // sent within the hour (before a restart, or by another server)
	}
	ids, err := s.admins.AdminIDs(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "ai alert: listing the admins failed", "err", err)
		return
	}
	text := AIAlertText(reason)
	sent := 0
	for _, id := range ids {
		ok, err := s.tg.NotifyUser(ctx, id, text)
		if err != nil {
			slog.WarnContext(ctx, "ai alert: telegram failed", "admin", id, "err", err)
		}
		if ok {
			sent++
		}
	}
	slog.WarnContext(ctx, "ai alert", "reason", reason, "admins", len(ids), "sent", sent)
}

// AIAlertText is the admin's Telegram message; reason is the API's own message.
func AIAlertText(reason string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	if r := []rune(reason); len(r) > aiAlertReasonMax {
		reason = string(r[:aiAlertReasonMax]) + "…"
	}
	reason = strings.TrimRight(reason, ". ")
	return "⚠️ yodla: ИИ не работает — " + reason + ". Пополните баланс Anthropic."
}
