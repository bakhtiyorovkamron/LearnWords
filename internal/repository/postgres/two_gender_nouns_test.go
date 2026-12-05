package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"learnwords/migrations"
)

// Migration 61 joins the articles of a noun of two genders that were stored split ("der / die
// Bekannte"), and touches nothing else.
func TestMigration61_TwoGenderNouns(t *testing.T) {
	f := newMoveFixture(t)
	up, err := migrations.FS.ReadFile("000061_two_gender_nouns.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ word, lang, want string }{
		{"der / die Bekannte", "de", "der/die Bekannte"},
		{"der / das Joghurt", "de", "der/das Joghurt"},
		{"Der / die Bekannte", "de", "Der/die Bekannte"},
		{"der / die Ärztin", "de", "der/die Ärztin"}, // an umlaut capital
		{"der / die Bekannte / der / die Verwandte", "de", "der/die Bekannte / der/die Verwandte"},
		{"der Freund / der / die Bekannte", "de", "der Freund / der/die Bekannte"},
		{"der/die Bekannte", "de", "der/die Bekannte"},
		{"der Samstag / der Sonnabend", "de", "der Samstag / der Sonnabend"},
		{"der / die / das", "de", "der / die / das"}, // no noun after them
		{"der / die Bekannte", "fr", "der / die Bekannte"},
	}
	ids := make([]uuid.UUID, len(cases))
	for i, c := range cases {
		ids[i] = uuid.New()
		ctxID := uuid.New()
		f.exec(t, `INSERT INTO contexts (id, user_id, source_text, language) VALUES ($1, $2, $3, $4)`, ctxID, f.user, c.word, c.lang)
		f.exec(t, `INSERT INTO word_cards (id, context_id, user_id, word, translation, language) VALUES ($1, $2, $3, $4, 'x', $5)`,
			ids[i], ctxID, f.user, c.word, c.lang)
	}
	f.exec(t, string(up))
	f.exec(t, string(up)) // idempotent
	for i, c := range cases {
		var word string
		if err := f.pool.QueryRow(context.Background(), `SELECT word FROM word_cards WHERE id = $1`, ids[i]).Scan(&word); err != nil {
			t.Fatal(err)
		}
		if word != c.want {
			t.Errorf("%q (%s): %q, want %q", c.word, c.lang, word, c.want)
		}
	}
}
