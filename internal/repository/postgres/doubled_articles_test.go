package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"learnwords/migrations"
)

// Migration 60 keeps the first of the articles a German card's word starts with twice, on the card
// and on its own context, and touches nothing else.
func TestMigration60_DoubledArticles(t *testing.T) {
	f := newMoveFixture(t)
	up, err := migrations.FS.ReadFile("000060_doubled_articles.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ card, context uuid.UUID }
	add := func(word, source, lang string) row {
		r := row{uuid.New(), uuid.New()}
		f.exec(t, `INSERT INTO contexts (id, user_id, source_text, language) VALUES ($1, $2, $3, $4)`, r.context, f.user, source, lang)
		f.exec(t, `INSERT INTO word_cards (id, context_id, user_id, word, translation, language) VALUES ($1, $2, $3, $4, 'x', $5)`,
			r.card, r.context, f.user, word, lang)
		return r
	}
	cases := []struct {
		word, source, lang   string
		wantWord, wantSource string
	}{
		{"das das Glück", "das das Glück", "de", "das Glück", "das Glück"},
		{"das Glück", "das Glück", "de", "das Glück", "das Glück"},
		{"der/die der/die Bekannte", "der/die der/die Bekannte", "de", "der/die Bekannte", "der/die Bekannte"},
		{"das das das Haus", "das das das Haus", "de", "das Haus", "das Haus"},
		{"Das das Glück", "Das das Glück", "de", "Das Glück", "Das Glück"},
		{"das das Ärgernis", "das das Ärgernis", "de", "das Ärgernis", "das Ärgernis"},
		{"der die das", "der die das", "de", "der die das", "der die das"}, // no noun after them
		{"das das Glück", "das das Glück", "fr", "das das Glück", "das das Glück"},
		// a pasted text that starts with "Die die": not the card's word, so it stays
		{"die Stadt", "Die die Stadt lieben, kommen zurück.", "de", "die Stadt", "Die die Stadt lieben, kommen zurück."},
	}
	rows := make([]row, len(cases))
	for i, c := range cases {
		rows[i] = add(c.word, c.source, c.lang)
	}
	f.exec(t, string(up))
	f.exec(t, string(up)) // idempotent
	for i, c := range cases {
		var word, source string
		if err := f.pool.QueryRow(context.Background(),
			`SELECT w.word, c.source_text FROM word_cards w JOIN contexts c ON c.id = w.context_id WHERE w.id = $1`,
			rows[i].card).Scan(&word, &source); err != nil {
			t.Fatal(err)
		}
		if word != c.wantWord || source != c.wantSource {
			t.Errorf("%q (%s): card %q, context %q; want %q, %q", c.word, c.lang, word, source, c.wantWord, c.wantSource)
		}
	}
}
