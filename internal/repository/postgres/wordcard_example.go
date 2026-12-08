package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"learnwords/internal/domain"
)

// UpdateExample stores the example sentence and its translation (written in exampleLang) for a card
// owned by the user. When the card's own translation language is that same language, the example is
// also in its cache entry; cached translations into other languages (of the previous example) are
// dropped to be regenerated.
func (r *WordCardRepository) UpdateExample(ctx context.Context, userID, id uuid.UUID, sentence, gapAnswer, translation, exampleLang string) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var lang *string
		var cardTranslation string
		err := tx.QueryRow(ctx, `
			UPDATE word_cards SET example_sentence = $1, example_translation = $2, example_gap_answer = NULLIF($6, ''),
			  example_translation_language = CASE WHEN btrim($2) <> '' THEN $5 END
			WHERE id = $3 AND user_id = $4
			RETURNING translation_language, translation`, sentence, translation, id, userID, exampleLang, gapAnswer).Scan(&lang, &cardTranslation)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		if lang == nil {
			return nil
		}
		cached := translation
		if *lang != exampleLang {
			cached = "" // an example in another language must not sit in this language's cache entry
		}
		return replaceTranslationCache(ctx, tx, id, *lang, cardTranslation, cached)
	})
}

// replaceTranslationCache makes (lang → translation, exampleTranslation) the cache entry of the
// word and drops its entries for every other language: they are regenerated from the new meaning.
func replaceTranslationCache(ctx context.Context, tx pgx.Tx, wordID uuid.UUID, lang, translation, exampleTranslation string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM word_translations WHERE word_id = $1 AND language <> $2`, wordID, lang); err != nil {
		return err
	}
	if translation == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO word_translations (word_id, language, translation, example_translation)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (word_id, language) DO UPDATE
		SET translation = EXCLUDED.translation, example_translation = EXCLUDED.example_translation`,
		wordID, lang, translation, exampleTranslation)
	return err
}

// CardsWithoutExample returns the cards created in [from, to) that still have no example sentence,
// the newest first, at most limit, leaving out the cards in skip (the example backfill).
func (r *WordCardRepository) CardsWithoutExample(ctx context.Context, from, to time.Time, skip []uuid.UUID, limit int) ([]domain.WordCard, error) {
	if skip == nil {
		skip = []uuid.UUID{} // NOT (id = ANY(NULL)) would leave out every card
	}
	rows, err := r.pool.Query(ctx, `
		SELECT `+cardCols+` FROM word_cards
		WHERE example_sentence = '' AND created_at >= $1 AND created_at < $2 AND NOT (id = ANY($3::uuid[]))
		ORDER BY created_at DESC LIMIT $4`, from, to, skip, limit)
	if err != nil {
		return nil, err
	}
	return collectCards(rows)
}
