package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"learnwords/internal/domain"
)

// translationCacheFixture is the shared photo translation cache; the tests keep to learning
// languages of their own (lang), whose rows are deleted at the end.
type translationCacheFixture struct {
	pool *pgxpool.Pool
	repo *WordTranslationRepository
}

func newTranslationCacheFixture(t *testing.T) translationCacheFixture {
	t.Helper()
	pool := testPool(t)
	return translationCacheFixture{pool: pool, repo: NewWordTranslationRepository(pool)}
}

// lang is a learning language no other test uses; its rows are deleted when the test ends.
func (f translationCacheFixture) lang(t *testing.T) string {
	lang := "t-" + uuid.NewString()
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM word_translation_cache WHERE lang = $1`, lang) //nolint:errcheck
	})
	return lang
}

func (f translationCacheFixture) store(t *testing.T, lang, native string, words ...domain.WordTranslation) {
	t.Helper()
	if err := f.repo.Store(context.Background(), lang, native, words); err != nil {
		t.Fatal(err)
	}
}

func (f translationCacheFixture) lookup(t *testing.T, lang, native string, keys ...string) map[string]domain.WordTranslation {
	t.Helper()
	got, err := f.repo.Lookup(context.Background(), lang, native, keys)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// cachedRow is a row as the table has it; created_at is text, so rows compare exactly.
type cachedRow struct {
	word, wordType, translation string
	article                     *string
	hits                        int
	createdAt                   string
}

func (r cachedRow) String() string {
	article := "NULL"
	if r.article != nil {
		article = strconv.Quote(*r.article)
	}
	return fmt.Sprintf("{%q %s %q %q hits=%d created=%s}", r.word, article, r.wordType, r.translation, r.hits, r.createdAt)
}

// row reads a row straight from the table (ok=false when there is none).
func (f translationCacheFixture) row(t *testing.T, lang, native, key string) (r cachedRow, ok bool) {
	t.Helper()
	err := f.pool.QueryRow(context.Background(), `
		SELECT word, word_type, translation, article, hits, created_at::text FROM word_translation_cache
		WHERE lang = $1 AND native = $2 AND word_key = $3`, lang, native, key).
		Scan(&r.word, &r.wordType, &r.translation, &r.article, &r.hits, &r.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return cachedRow{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, true
}

func (f translationCacheFixture) hits(t *testing.T, lang, native, key string) int {
	t.Helper()
	r, ok := f.row(t, lang, native, key)
	if !ok {
		t.Fatalf("%s is not cached", key)
	}
	return r.hits
}

func (f translationCacheFixture) count(t *testing.T, lang string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM word_translation_cache WHERE lang = $1`, lang).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func showTranslation(w domain.WordTranslation) string {
	article := "<nil>"
	if w.Article != nil {
		article = strconv.Quote(*w.Article)
	}
	return fmt.Sprintf("{%q %q %s %q %q}", w.Key, w.Word, article, w.WordType, w.Translation)
}

// wantTranslation compares every field, the article by value.
func wantTranslation(t *testing.T, got, want domain.WordTranslation) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %s, want %s", showTranslation(got), showTranslation(want))
	}
}

func TestWordTranslationCache_StoreThenLookupRoundTrip(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	noun := domain.WordTranslation{Key: "sehenswürdigkeit", Word: "Sehenswürdigkeit", Article: ptr("die"), WordType: "noun", Translation: "достопримечательность"}
	verb := domain.WordTranslation{Key: "einsteigen", Word: "einsteigen", WordType: "verb", Translation: "садиться (в транспорт)"}
	phrase := domain.WordTranslation{Key: "eine ausbildung machen", Word: "eine Ausbildung machen", Article: ptr(" "), WordType: "phrase", Translation: "получать профобразование"}
	f.store(t, lang, "ru", noun, verb, phrase)

	got := f.lookup(t, lang, "ru", "sehenswürdigkeit", "einsteigen", "eine ausbildung machen", "badeurlaub")
	if len(got) != 3 {
		t.Fatalf("got %d translations, want 3: %v", len(got), got)
	}
	wantTranslation(t, got["sehenswürdigkeit"], noun)
	wantTranslation(t, got["einsteigen"], verb)
	phrase.Article = nil // a blank article is no article
	wantTranslation(t, got["eine ausbildung machen"], phrase)
	if _, ok := got["badeurlaub"]; ok {
		t.Error("a key that is not cached is in the map")
	}
	for _, key := range []string{"einsteigen", "eine ausbildung machen"} {
		if r, ok := f.row(t, lang, "ru", key); !ok || r.article != nil {
			t.Errorf("%s: %v (cached: %v), want a row with a NULL article", key, r, ok)
		}
	}
}

func TestWordTranslationCache_LookupCountsOneHitPerLookup(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	f.store(t, lang, "ru",
		domain.WordTranslation{Key: "gleis", Word: "Gleis", Article: ptr("das"), WordType: "noun", Translation: "путь (на вокзале)"},
		domain.WordTranslation{Key: "zoo", Word: "Zoo", Article: ptr("der"), WordType: "noun", Translation: "зоопарк"})
	if h := f.hits(t, lang, "ru", "gleis"); h != 0 {
		t.Fatalf("a new row has %d hits", h)
	}

	f.lookup(t, lang, "ru", "gleis")
	if got := f.lookup(t, lang, "ru", "gleis", "zoo", "gleis", "strand"); len(got) != 2 {
		t.Fatalf("got %d translations, want 2: %v", len(got), got)
	}
	if got := f.lookup(t, lang, "ru", "strand"); len(got) != 0 {
		t.Fatalf("a missing key was found: %v", got)
	}
	if g, z := f.hits(t, lang, "ru", "gleis"), f.hits(t, lang, "ru", "zoo"); g != 2 || z != 1 {
		t.Errorf("hits: gleis %d, zoo %d; want 2 and 1 (a repeated key is one hit)", g, z)
	}
	if _, ok := f.row(t, lang, "ru", "strand"); ok {
		t.Error("a lookup created a row")
	}
}

func TestWordTranslationCache_StoreKeepsTheCachedRow(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	first := domain.WordTranslation{Key: "bank", Word: "Bank", Article: ptr("die"), WordType: "noun", Translation: "банк"}
	f.store(t, lang, "ru", first)
	f.lookup(t, lang, "ru", "bank")
	before, ok := f.row(t, lang, "ru", "bank")
	if !ok || before.hits != 1 {
		t.Fatalf("after one lookup: %v (cached: %v), want 1 hit", before, ok)
	}

	other := domain.WordTranslation{Key: "bank", Word: "Bänke", Article: ptr("der"), WordType: "other", Translation: "скамейка"}
	strand := domain.WordTranslation{Key: "strand", Word: "Strand", Article: ptr("der"), WordType: "noun", Translation: "пляж"}
	f.store(t, lang, "ru", other, strand)

	if after, _ := f.row(t, lang, "ru", "bank"); !reflect.DeepEqual(after, before) {
		t.Errorf("the cached row changed: %v, was %v", after, before)
	}
	got := f.lookup(t, lang, "ru", "bank", "strand")
	wantTranslation(t, got["bank"], first)
	wantTranslation(t, got["strand"], strand) // the new key of the same call went in
}

func TestWordTranslationCache_StoreFirstOfRepeatedKeysWins(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	karte := domain.WordTranslation{Key: "karte", Word: "Karte", Article: ptr("die"), WordType: "noun", Translation: "карта"}
	gepaeck := domain.WordTranslation{Key: "gepäck", Word: "Gepäck", Article: ptr("das"), WordType: "noun", Translation: "багаж"}
	f.store(t, lang, "ru",
		domain.WordTranslation{Key: "karte", Word: "Karte", Article: ptr("die"), WordType: "noun"}, // incomplete: does not claim the key
		karte,
		domain.WordTranslation{Key: "karte", Word: "Karten", Article: ptr("die"), WordType: "noun", Translation: "открытки"},
		gepaeck,
		domain.WordTranslation{Key: "gepäck", Word: "Gepäck", WordType: "noun", Translation: "поклажа"})

	if n := f.count(t, lang); n != 2 {
		t.Fatalf("%d rows, want 2", n)
	}
	got := f.lookup(t, lang, "ru", "karte", "gepäck")
	wantTranslation(t, got["karte"], karte)
	wantTranslation(t, got["gepäck"], gepaeck)
}

// incompleteTranslations are entries the cache must not take: each lacks one of the fields.
var incompleteTranslations = []domain.WordTranslation{
	{Key: "", Word: "Hund", Article: ptr("der"), WordType: "noun", Translation: "собака"},
	{Key: " ", Word: "Hund", Article: ptr("der"), WordType: "noun", Translation: "собака"},
	{Key: "hund", Word: "", Article: ptr("der"), WordType: "noun", Translation: "собака"},
	{Key: "hund", Word: "Hund", Article: ptr("der"), WordType: "", Translation: "собака"},
	{Key: "hund", Word: "Hund", Article: ptr("der"), WordType: "noun", Translation: " "},
}

func TestWordTranslationCache_IncompleteOrNoEntriesStoreNothing(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	f.store(t, lang, "ru", incompleteTranslations...)
	f.store(t, lang, "ru")
	if n := f.count(t, lang); n != 0 {
		t.Errorf("%d rows stored, want none", n)
	}
	for _, keys := range [][]string{nil, {}, {"", "  "}} {
		if got := f.lookup(t, lang, "ru", keys...); got == nil || len(got) != 0 {
			t.Errorf("lookup %q: %v, want an empty map", keys, got)
		}
	}
}

// With nothing to look up or store there is no query at all: the repository has no pool here,
// so any query would panic. Runs without a database.
func TestWordTranslationCache_NothingToDoMakesNoQuery(t *testing.T) {
	repo, ctx := NewWordTranslationRepository(nil), context.Background()
	for _, keys := range [][]string{nil, {}, {"", " "}} {
		got, err := repo.Lookup(ctx, "de", "ru", keys)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("lookup %q: %v, %v; want an empty map", keys, got, err)
		}
	}
	for _, words := range [][]domain.WordTranslation{nil, {}, incompleteTranslations} {
		if err := repo.Store(ctx, "de", "ru", words); err != nil {
			t.Errorf("store %d entries: %v", len(words), err)
		}
	}
}

func TestWordTranslationCache_LangAndNativeIsolateRows(t *testing.T) {
	f := newTranslationCacheFixture(t)
	de, other := f.lang(t), f.lang(t)
	entry := func(translation string) domain.WordTranslation {
		return domain.WordTranslation{Key: "bekannte", Word: "Bekannte", Article: ptr("der/die"), WordType: "noun", Translation: translation}
	}
	f.store(t, de, "ru", entry("знакомый"))
	f.store(t, de, "en", entry("acquaintance"))
	f.store(t, other, "ru", entry("другой язык"))

	for _, c := range []struct{ lang, native, want string }{
		{de, "ru", "знакомый"}, {de, "en", "acquaintance"}, {other, "ru", "другой язык"},
	} {
		wantTranslation(t, f.lookup(t, c.lang, c.native, "bekannte")["bekannte"], entry(c.want))
	}
	if got := f.lookup(t, de, "uz", "bekannte"); len(got) != 0 {
		t.Errorf("found in another native language: %v", got)
	}
	if got := f.lookup(t, f.lang(t), "ru", "bekannte"); len(got) != 0 {
		t.Errorf("found in another learning language: %v", got)
	}
	for _, c := range []struct{ lang, native string }{{de, "ru"}, {de, "en"}, {other, "ru"}} {
		if h := f.hits(t, c.lang, c.native, "bekannte"); h != 1 {
			t.Errorf("%s/%s: %d hits, want 1 (its own lookup only)", c.lang, c.native, h)
		}
	}
}

// Stores and lookups of the same words at the same time, the keys in opposite orders, neither
// fail (no deadlock: rows are inserted and locked in key order) nor lose a hit.
func TestWordTranslationCache_ConcurrentStoresAndLookups(t *testing.T) {
	f := newTranslationCacheFixture(t)
	lang := f.lang(t)
	const workers, rounds, words = 8, 5, 40
	forward, backward := make([]domain.WordTranslation, words), make([]domain.WordTranslation, words)
	keys, reversed := make([]string, words), make([]string, words)
	for i := range words {
		w := domain.WordTranslation{Key: fmt.Sprintf("wort%02d", i), Word: fmt.Sprintf("Wort%02d", i), WordType: "noun", Translation: "слово"}
		forward[i], backward[words-1-i] = w, w
		keys[i], reversed[words-1-i] = w.Key, w.Key
	}

	run := func(job func(worker int) error) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for worker := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- job(worker)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx := context.Background()
	run(func(worker int) error {
		if worker%2 == 0 {
			return f.repo.Store(ctx, lang, "ru", forward)
		}
		return f.repo.Store(ctx, lang, "ru", backward)
	})
	if n := f.count(t, lang); n != words {
		t.Fatalf("%d rows, want %d", n, words)
	}
	run(func(worker int) error {
		for range rounds {
			order := keys
			if worker%2 == 1 {
				order = reversed
			}
			got, err := f.repo.Lookup(ctx, lang, "ru", order)
			if err != nil {
				return err
			}
			if len(got) != words {
				return fmt.Errorf("found %d of %d words", len(got), words)
			}
		}
		return nil
	})
	for _, key := range keys {
		if h := f.hits(t, lang, "ru", key); h != workers*rounds {
			t.Errorf("%s: %d hits, want %d", key, h, workers*rounds)
		}
	}
}
