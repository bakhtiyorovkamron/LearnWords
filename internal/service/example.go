package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

// ExampleGenerator produces an example sentence for a word (implemented by the Anthropic client).
type ExampleGenerator interface {
	Generate(ctx context.Context, word, translation string) (domain.Example, error)
}

const (
	maxExampleWordLen = 100
	maxExampleTransLn = 500
	bgExampleTimeout  = 45 * time.Second
)

// GenerateExample returns an AI-generated example sentence (not saved).
func (s *ContextService) GenerateExample(ctx context.Context, word, translation string) (*domain.Example, error) {
	ctx, span := tracer.Start(ctx, "ContextService.GenerateExample")
	defer span.End()

	word, translation = strings.TrimSpace(word), strings.TrimSpace(translation)
	if word == "" || translation == "" {
		return nil, fmt.Errorf("%w: word and translation are required", domain.ErrValidation)
	}
	if len([]rune(word)) > maxExampleWordLen || len([]rune(translation)) > maxExampleTransLn {
		return nil, fmt.Errorf("%w: word or translation too long", domain.ErrValidation)
	}
	if s.p.Examples == nil {
		return nil, domain.ErrUnavailable
	}
	ex, err := s.p.Examples.Generate(ctx, word, translation)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("%w: %w", domain.ErrUpstream, err) // ErrAIUnavailable stays visible
	}
	return &ex, nil
}

// generateExampleAsync fills the example for a freshly saved card in the background,
// so the user's request is not blocked by the LLM call. A card it cannot fill (the AI unavailable,
// a bad answer) stays without an example: the example backfill tries again later.
func (s *ContextService) generateExampleAsync(card domain.WordCard) {
	if s.p.Examples == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bgExampleTimeout)
		defer cancel()
		time.Sleep(time.Second) // let the create request finish first
		if err := fillExample(ctx, s.p.Examples, s.cards, card); err != nil {
			slog.Warn("background example generation failed", "card", card.ID, "err", err)
		}
	}()
}

// exampleSaver stores a card's example (WordCardRepository).
type exampleSaver interface {
	UpdateExample(ctx context.Context, userID, id uuid.UUID, sentence, gapAnswer, translation, translationLang string) error
}

// fillExample generates the example of a saved card and stores it. The request that saved the card
// is over, so the languages are taken from the card: the sentence is in its learning language, its
// translation in the language the card's own translation is written in — never a default. A word
// with spelling variants ("der Samstag / der Sonnabend") gets an example for the first one.
func fillExample(ctx context.Context, gen ExampleGenerator, cards exampleSaver, card domain.WordCard) error {
	native := ""
	if card.TranslationLanguage != nil {
		native = *card.TranslationLanguage
	}
	ctx = domain.WithTranslationLang(domain.WithLang(ctx, card.Language), native)
	word := card.Word
	if variants := SplitVariants(word); variants != nil {
		word = variants[0]
	}
	ex, err := gen.Generate(ctx, word, card.Translation)
	if err != nil {
		return err
	}
	if err := cards.UpdateExample(ctx, card.UserID, card.ID, ex.SentenceWithGap, ex.GapAnswer, ex.Translation, domain.TranslationLangFrom(ctx)); err != nil {
		return fmt.Errorf("saving the generated example: %w", err)
	}
	return nil
}
