package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// ExampleBacklog finds the recent cards that still have no example and stores the one written for
// them (WordCardRepository).
type ExampleBacklog interface {
	// CardsWithoutExample: the cards created in [from, to) without an example sentence, the newest
	// first, at most limit, leaving out the cards in skip.
	CardsWithoutExample(ctx context.Context, from, to time.Time, skip []uuid.UUID, limit int) ([]domain.WordCard, error)
	exampleSaver
}

const (
	exampleBackfillEvery = 15 * time.Minute
	exampleBackfillAge   = 7 * 24 * time.Hour // older cards stay as they are
	exampleBackfillBatch = 50                 // cards in one round
	// exampleBackfillGrace: a younger card still belongs to the background generation that started
	// when it was saved (generateExampleAsync, bgExampleTimeout).
	exampleBackfillGrace = 2 * time.Minute
	// exampleBackfillTries: a card whose example failed this many times for another reason than the
	// AI being unavailable (a word the model keeps answering badly) is left alone.
	exampleBackfillTries = 3
)

// ExampleBackfill writes the examples the background generation could not (the AI was out of
// credit or overloaded when the card was saved): every 15 minutes, for up to 50 cards of the last 7
// days without one, one at a time. The AI being unavailable stops the round at once; the cards left
// wait for the next round.
type ExampleBackfill struct {
	cards ExampleBacklog
	gen   ExampleGenerator
	now   func() time.Time

	mu       sync.Mutex
	failures map[uuid.UUID]backfillFailure // in memory: a restart gives every card its tries again
}

type backfillFailure struct {
	n     int
	first time.Time
}

func NewExampleBackfill(cards ExampleBacklog, gen ExampleGenerator) *ExampleBackfill {
	return &ExampleBackfill{cards: cards, gen: gen, now: time.Now, failures: map[uuid.UUID]backfillFailure{}}
}

// Run does a round every exampleBackfillEvery until ctx is done.
func (b *ExampleBackfill) Run(ctx context.Context) {
	t := time.NewTicker(exampleBackfillEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if filled, err := b.RunOnce(ctx); err != nil || filled > 0 {
				slog.InfoContext(ctx, "example backfill", "filled", filled, "err", err)
			}
		}
	}
}

// RunOnce is one round: it fills what it can and returns how many cards got an example. err is the
// AI being unavailable (the round stopped there), the cards' query failing or ctx ending; a card
// that fails for another reason is skipped (and counted, see exampleBackfillTries).
func (b *ExampleBackfill) RunOnce(ctx context.Context) (filled int, err error) {
	now := b.now()
	cards, err := b.cards.CardsWithoutExample(ctx, now.Add(-exampleBackfillAge), now.Add(-exampleBackfillGrace),
		b.givenUp(now), exampleBackfillBatch)
	if err != nil {
		return 0, err
	}
	for i, card := range cards {
		if ctx.Err() != nil {
			return filled, ctx.Err()
		}
		cctx, cancel := context.WithTimeout(ctx, bgExampleTimeout)
		err := fillExample(cctx, b.gen, b.cards, card)
		cancel()
		switch {
		case err == nil:
			filled++
			b.forget(card.ID)
		case errors.Is(err, domain.ErrAIUnavailable):
			slog.WarnContext(ctx, "example backfill: the AI is unavailable, stopping the round",
				"filled", filled, "left", len(cards)-i, "err", err)
			return filled, err
		default:
			b.failed(card.ID, now)
			slog.WarnContext(ctx, "example backfill: a card failed", "card", card.ID, "err", err)
		}
	}
	return filled, nil
}

// givenUp lists the cards that failed exampleBackfillTries times, and forgets the failures of cards
// too old to be looked at anyway.
func (b *ExampleBackfill) givenUp(now time.Time) []uuid.UUID {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []uuid.UUID
	for id, f := range b.failures {
		switch {
		case now.Sub(f.first) > exampleBackfillAge:
			delete(b.failures, id)
		case f.n >= exampleBackfillTries:
			ids = append(ids, id)
		}
	}
	return ids
}

func (b *ExampleBackfill) failed(id uuid.UUID, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := b.failures[id]
	if f.n == 0 {
		f.first = now
	}
	f.n++
	b.failures[id] = f
}

func (b *ExampleBackfill) forget(id uuid.UUID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.failures, id)
}
