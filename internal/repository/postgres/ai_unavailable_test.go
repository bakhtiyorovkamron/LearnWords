package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
	"learnwords/internal/service"
)

// The alert is claimed once an hour; a restart (a new repository) sees the same row.
func TestAIAlert_ClaimOnceAnHour(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	kind := "test_" + uuid.NewString()
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM ai_alerts WHERE kind = $1`, kind) }) //nolint:errcheck

	claim := func() bool {
		t.Helper()
		ok, err := NewAIAlertRepository(pool).ClaimAlert(ctx, kind, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !claim() {
		t.Fatal("the first alert may be sent")
	}
	if claim() {
		t.Fatal("a second one within the hour may not")
	}
	if _, err := pool.Exec(ctx, `UPDATE ai_alerts SET sent_at = now() - interval '61 minutes' WHERE kind = $1`, kind); err != nil {
		t.Fatal(err)
	}
	if !claim() || claim() {
		t.Fatal("after an hour: exactly one more")
	}
}

// The example backfill finds the cards of the window without an example, the newest first, and
// leaves out the ones it gave up on.
func TestCardsWithoutExample(t *testing.T) {
	f := newTrFixture(t)
	ctx := domain.WithTranslationLang(domain.WithLang(context.Background(), "de"), "ru")
	svc := service.NewContextService(f.contexts, f.cards, service.Providers{}) // no AI: nothing fills them
	day := func(d int) time.Time { return time.Date(2001, 1, d, 12, 0, 0, 0, time.UTC) }
	card := func(word, example string, created time.Time) uuid.UUID {
		t.Helper()
		res, err := svc.Create(ctx, f.user, service.CreateContextInput{Text: word, Meaning: "x", ExampleSentence: example, ExampleTranslation: example})
		if err != nil {
			t.Fatal(err)
		}
		id := res.Cards[0].ID
		if _, err := f.pool.Exec(ctx, `UPDATE word_cards SET created_at = $1 WHERE id = $2`, created, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	older := card("eins", "", day(5))
	_ = card("zwei", "Das ist ___.", day(5)) // has one
	_ = card("drei", "", day(9))             // after the window
	given := card("vier", "", day(6))
	newer := card("fünf", "", day(7))

	ids := func(skip []uuid.UUID, limit int) []uuid.UUID {
		t.Helper()
		cards, err := f.cards.CardsWithoutExample(ctx, day(1), day(8), skip, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []uuid.UUID
		for _, c := range cards {
			if c.UserID == f.user {
				out = append(out, c.ID)
			}
		}
		return out
	}
	if got := ids(nil, 50); len(got) != 3 || got[0] != newer || got[1] != given || got[2] != older {
		t.Errorf("got %v, want [%v %v %v]", got, newer, given, older)
	}
	if got := ids([]uuid.UUID{given}, 50); len(got) != 2 || got[0] != newer || got[1] != older {
		t.Errorf("skip: got %v", got)
	}
	if got := ids(nil, 1); len(got) != 1 || got[0] != newer {
		t.Errorf("limit: got %v", got)
	}
}
