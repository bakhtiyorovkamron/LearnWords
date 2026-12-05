package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"learnwords/internal/domain"
)

// WordTranslationRepository is the shared translation cache of the OCR-first photo reading
// (word_translation_cache): words as the model corrected them, with their translations, for all
// users. It is not word_translations, the translations of the users' own cards.
type WordTranslationRepository struct{ pool *pgxpool.Pool }

func NewWordTranslationRepository(pool *pgxpool.Pool) *WordTranslationRepository {
	return &WordTranslationRepository{pool: pool}
}

// Lookup returns the cached translations of keys (wordKey values, matched as given), by key, and
// counts a hit on each one found in the same statement. A key that is not cached is absent from
// the map; with no keys there is no query. The rows are locked in key order, so lookups of the
// same words at the same time wait for each other instead of deadlocking.
func (r *WordTranslationRepository) Lookup(ctx context.Context, lang, native string, keys []string) (map[string]domain.WordTranslation, error) {
	found := map[string]domain.WordTranslation{}
	keys = distinctKeys(keys)
	if len(keys) == 0 {
		return found, nil
	}
	rows, err := r.pool.Query(ctx, `
		WITH hit AS (
			SELECT word_key FROM word_translation_cache
			WHERE lang = $1 AND native = $2 AND word_key = ANY($3)
			ORDER BY word_key FOR UPDATE)
		UPDATE word_translation_cache c SET hits = c.hits + 1
		FROM hit
		WHERE c.lang = $1 AND c.native = $2 AND c.word_key = hit.word_key
		RETURNING c.word_key, c.word, c.article, c.word_type, c.translation`, lang, native, keys)
	if err != nil {
		return nil, fmt.Errorf("look up word translations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var w domain.WordTranslation
		if err := rows.Scan(&w.Key, &w.Word, &w.Article, &w.WordType, &w.Translation); err != nil {
			return nil, fmt.Errorf("look up word translations: %w", err)
		}
		found[w.Key] = w
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look up word translations: %w", err)
	}
	return found, nil
}

// Store adds the translations whose keys are not cached yet, in one statement; a cached key keeps
// its row and its hits (ON CONFLICT DO NOTHING). A row is never corrected later and every user
// gets it, so only complete entries go in: one with a blank key, word, word type or translation is
// skipped (a missing word type is not guessed as "other"; the word is simply asked again next
// time). Of the complete entries with the same key the first wins, and a nil or blank Article is
// stored as NULL. The rows are inserted in key order, so stores of the same words at the same
// time wait for each other instead of deadlocking.
func (r *WordTranslationRepository) Store(ctx context.Context, lang, native string, words []domain.WordTranslation) error {
	var keys, texts, types, translations []string
	var articles []*string
	seen := make(map[string]bool, len(words))
	for _, w := range words {
		if blank(w.Key) || blank(w.Word) || blank(w.WordType) || blank(w.Translation) || seen[w.Key] {
			continue
		}
		seen[w.Key] = true
		article := w.Article
		if article != nil && blank(*article) {
			article = nil
		}
		keys, texts, articles = append(keys, w.Key), append(texts, w.Word), append(articles, article)
		types, translations = append(types, w.WordType), append(translations, w.Translation)
	}
	if len(keys) == 0 {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO word_translation_cache (lang, native, word_key, word, article, word_type, translation)
		SELECT $1, $2, k, w, a, t, tr
		FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[]) AS u(k, w, a, t, tr)
		ORDER BY k
		ON CONFLICT DO NOTHING`, lang, native, keys, texts, articles, types, translations)
	if err != nil {
		return fmt.Errorf("store word translations: %w", err)
	}
	return nil
}

// distinctKeys drops the blank keys (never stored, so never found) and the repeated ones.
func distinctKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if !blank(k) && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }
