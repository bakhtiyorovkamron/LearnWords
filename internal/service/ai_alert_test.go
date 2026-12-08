package service

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// alertStore is the ai_alerts table: the last time each kind was sent, on a clock the test moves.
type alertStore struct {
	mu   sync.Mutex
	now  func() time.Time
	sent map[string]time.Time
}

func (s *alertStore) ClaimAlert(_ context.Context, kind string, every time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.sent[kind]; ok && s.now().Sub(last) < every {
		return false, nil
	}
	s.sent[kind] = s.now()
	return true, nil
}

type adminList []uuid.UUID

func (a adminList) AdminIDs(context.Context) ([]uuid.UUID, error) { return a, nil }

// telegramInbox records what each user was sent; users without a chat get nothing.
type telegramInbox struct {
	mu     sync.Mutex
	linked map[uuid.UUID]bool
	got    map[uuid.UUID][]string
}

func (t *telegramInbox) NotifyUser(_ context.Context, userID uuid.UUID, text string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.linked[userID] {
		return false, nil
	}
	t.got[userID] = append(t.got[userID], text)
	return true, nil
}

type alertEnv struct {
	svc   *AIAlertService
	store *alertStore
	tg    *telegramInbox
	admin uuid.UUID
	clock *time.Time
}

func newAlertEnv() alertEnv {
	admin, unlinked := uuid.New(), uuid.New() // only the first has Telegram linked
	clock := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	store := &alertStore{now: now, sent: map[string]time.Time{}}
	tg := &telegramInbox{linked: map[uuid.UUID]bool{admin: true}, got: map[uuid.UUID][]string{}}
	svc := NewAIAlertService(store, adminList{admin, unlinked}, tg)
	svc.now = now
	return alertEnv{svc, store, tg, admin, &clock}
}

// restarted is the server after a restart: nothing in memory, the same database.
func (e alertEnv) restarted() *AIAlertService {
	svc := NewAIAlertService(e.store, adminList{e.admin}, e.tg)
	svc.now = func() time.Time { return *e.clock }
	return svc
}

func (e alertEnv) report(svc *AIAlertService, err *domain.AIUnavailableError) {
	svc.Report(err)
	svc.Wait()
}

func credit() *domain.AIUnavailableError {
	return &domain.AIUnavailableError{Status: 400, Message: "Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits."}
}

func TestAIAlert_OnceAnHour(t *testing.T) {
	e := newAlertEnv()
	e.report(e.svc, credit())
	e.report(e.svc, credit())
	e.report(e.svc, &domain.AIUnavailableError{Status: 401, Message: "invalid x-api-key"})
	*e.clock = e.clock.Add(59 * time.Minute)
	e.report(e.svc, credit())
	e.report(e.restarted(), credit()) // a restart within the hour: the database remembers

	got := e.tg.got[e.admin]
	if len(got) != 1 {
		t.Fatalf("%d alerts within an hour: %q", len(got), got)
	}
	want := "⚠️ yodla: ИИ не работает — Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits. Пополните баланс Anthropic."
	if got[0] != want {
		t.Errorf("alert %q,\n want %q", got[0], want)
	}

	*e.clock = e.clock.Add(2 * time.Minute) // an hour after the first
	e.report(e.svc, &domain.AIUnavailableError{Status: 401, Message: "invalid x-api-key"})
	if got := e.tg.got[e.admin]; len(got) != 2 || got[1] != "⚠️ yodla: ИИ не работает — invalid x-api-key. Пополните баланс Anthropic." {
		t.Errorf("after the hour: %q", got)
	}
}

// A rate limit or an overload passes by itself: the admin is not told.
func TestAIAlert_NotForWhatPassesByItself(t *testing.T) {
	e := newAlertEnv()
	for _, status := range []int{429, 529, 503} {
		e.report(e.svc, &domain.AIUnavailableError{Status: status, Message: "Overloaded"})
	}
	if len(e.tg.got) != 0 || len(e.store.sent) != 0 {
		t.Errorf("alerts %v, recorded %v: want none", e.tg.got, e.store.sent)
	}
	e.report(e.svc, &domain.AIUnavailableError{Status: 403, Message: "forbidden"})
	if len(e.tg.got[e.admin]) != 1 {
		t.Errorf("a forbidden key is told: %v", e.tg.got)
	}
}

// Report never waits for Telegram: a burst of failed calls is let through once, in the background.
func TestAIAlert_ABurstSendsOne(t *testing.T) {
	e := newAlertEnv()
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); e.svc.Report(credit()) }()
	}
	wg.Wait()
	e.svc.Wait()
	if n := len(e.tg.got[e.admin]); n != 1 {
		t.Errorf("%d alerts", n)
	}
}

func TestAIAlertText_LongReasonIsCut(t *testing.T) {
	text := AIAlertText(strings.Repeat("x", 1000))
	if n := len([]rune(text)); n > aiAlertReasonMax+80 {
		t.Errorf("%d runes", n)
	}
}
