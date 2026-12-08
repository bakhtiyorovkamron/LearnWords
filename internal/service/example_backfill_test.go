package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// backlog is the cards without an example; the query's arguments are recorded.
type backlog struct {
	mu      sync.Mutex
	cards   []domain.WordCard
	from    time.Time
	to      time.Time
	skip    []uuid.UUID
	limit   int
	updated []uuid.UUID
}

func (b *backlog) CardsWithoutExample(_ context.Context, from, to time.Time, skip []uuid.UUID, limit int) ([]domain.WordCard, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.from, b.to, b.skip, b.limit = from, to, skip, limit
	var out []domain.WordCard
	for _, c := range b.cards {
		if !slices.Contains(skip, c.ID) && !slices.Contains(b.updated, c.ID) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (b *backlog) UpdateExample(_ context.Context, _, id uuid.UUID, _, _, _, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updated = append(b.updated, id)
	return nil
}

// scriptedExamples answers each word with its error from errs (none: an example).
type scriptedExamples struct {
	mu    sync.Mutex
	errs  map[string]error
	asked []string
	langs [][2]string
}

func (g *scriptedExamples) Generate(ctx context.Context, word, _ string) (domain.Example, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, word)
	g.langs = append(g.langs, [2]string{domain.LangFrom(ctx), domain.TranslationLangFrom(ctx)})
	if err := g.errs[word]; err != nil {
		return domain.Example{}, err
	}
	return domain.Example{SentenceWithGap: "___", Translation: "t"}, nil
}

func backlogCard(word string) domain.WordCard {
	return domain.WordCard{ID: uuid.New(), UserID: uuid.New(), Word: word, Translation: "x", Language: "de", TranslationLanguage: ptrString("uz")}
}

// The AI being unavailable stops the round at that card: the cards after it are not asked for and
// stay without an example for the next round.
func TestExampleBackfill_StopsWhenTheAIIsUnavailable(t *testing.T) {
	cards := &backlog{cards: []domain.WordCard{backlogCard("eins"), backlogCard("zwei"), backlogCard("drei"), backlogCard("vier")}}
	gen := &scriptedExamples{errs: map[string]error{"zwei": outOfCredit()}}
	b := NewExampleBackfill(cards, gen)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }

	filled, err := b.RunOnce(context.Background())
	if !errors.Is(err, domain.ErrAIUnavailable) || filled != 1 {
		t.Fatalf("filled %d, err %v: want 1, ErrAIUnavailable", filled, err)
	}
	if !slices.Equal(gen.asked, []string{"eins", "zwei"}) || len(cards.updated) != 1 {
		t.Errorf("asked %q, updated %d: the round stops at the refused card", gen.asked, len(cards.updated))
	}
	if !cards.from.Equal(now.Add(-7*24*time.Hour)) || !cards.to.Equal(now.Add(-2*time.Minute)) || cards.limit != 50 {
		t.Errorf("query from %v to %v, limit %d: want the last 7 days (minus the 2 fresh minutes), 50", cards.from, cards.to, cards.limit)
	}
	if gen.langs[0] != [2]string{"de", "uz"} {
		t.Errorf("languages %v: they come from the card", gen.langs[0])
	}

	// The AI is back: the next round fills the rest, and the refused card was not counted as failed.
	gen.errs = nil
	if filled, err := b.RunOnce(context.Background()); err != nil || filled != 3 || len(cards.skip) != 0 {
		t.Errorf("next round: filled %d, err %v, skipped %v: want 3, nil, none", filled, err, cards.skip)
	}
}

// A card the model keeps failing on for another reason does not stop the round, and after
// exampleBackfillTries rounds it is left alone.
func TestExampleBackfill_ACardThatKeepsFailingIsGivenUp(t *testing.T) {
	bad := backlogCard("kaputt")
	cards := &backlog{cards: []domain.WordCard{bad, backlogCard("gut")}}
	gen := &scriptedExamples{errs: map[string]error{"kaputt": errors.New("example is incomplete")}}
	b := NewExampleBackfill(cards, gen)

	if filled, err := b.RunOnce(context.Background()); err != nil || filled != 1 {
		t.Fatalf("filled %d, err %v: a bad card does not stop the round", filled, err)
	}
	for range exampleBackfillTries - 1 {
		_, _ = b.RunOnce(context.Background())
	}
	asked := len(gen.asked)
	_, _ = b.RunOnce(context.Background())
	if !slices.Equal(cards.skip, []uuid.UUID{bad.ID}) || len(gen.asked) != asked {
		t.Errorf("skip %v, asked again %v: the card that failed %d times is left alone",
			cards.skip, len(gen.asked) != asked, exampleBackfillTries)
	}
	if asked != exampleBackfillTries+1 { // "gut" once, "kaputt" every round
		t.Errorf("asked %q", gen.asked)
	}
}

// A word with spelling variants gets the example of its first one.
func TestFillExample_FirstVariant(t *testing.T) {
	gen := &scriptedExamples{}
	if err := fillExample(context.Background(), gen, &backlog{}, backlogCard("der Samstag / der Sonnabend")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gen.asked, []string{"der Samstag"}) {
		t.Errorf("asked %q", gen.asked)
	}
}
