package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"learnwords/migrations"
)

// Migration 62 fixes a noun of two genders that got its article twice and was then split at every
// "/" ("der / die der / die Bekannte"). The migrations run as a deploy runs them: 60, 61, then 62.
func TestMigration62_DoubledAndSplitTwoGenderNouns(t *testing.T) {
	f := newMoveFixture(t)
	var ups []string
	for _, name := range []string{"000060_doubled_articles.up.sql", "000061_two_gender_nouns.up.sql", "000062_doubled_two_gender_articles.up.sql"} {
		b, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		ups = append(ups, string(b))
	}
	cases := []struct{ word, lang, want string }{
		{"der / die der / die Bekannte", "de", "der/die Bekannte"},
		{"der / die die Bekannte", "de", "der/die Bekannte"},
		{"der der / die Bekannte", "de", "der Bekannte"}, // the first group was the article
		{"der/die der/die Bekannte", "de", "der/die Bekannte"},
		{"der / das der / das Joghurt", "de", "der/das Joghurt"},
		{"der / die der / die Ärztin", "de", "der/die Ärztin"},
		{"der / die der / die Bekannte / der Freund", "de", "der/die Bekannte / der Freund"},
		{"das das Glück", "de", "das Glück"},
		{"der / die Bekannte", "de", "der/die Bekannte"},
		{"der/die Bekannte", "de", "der/die Bekannte"},
		{"der Samstag / der Sonnabend", "de", "der Samstag / der Sonnabend"},
		{"der / die / das", "de", "der / die / das"}, // no noun after them
		{"der die das", "de", "der die das"},
		{"der / die der / die Bekannte", "fr", "der / die der / die Bekannte"},
	}
	ids := make([]uuid.UUID, len(cases))
	for i, c := range cases {
		ids[i] = uuid.New()
		ctxID := uuid.New()
		f.exec(t, `INSERT INTO contexts (id, user_id, source_text, language) VALUES ($1, $2, $3, $4)`, ctxID, f.user, c.word, c.lang)
		f.exec(t, `INSERT INTO word_cards (id, context_id, user_id, word, translation, language) VALUES ($1, $2, $3, $4, 'x', $5)`,
			ids[i], ctxID, f.user, c.word, c.lang)
	}
	for _, up := range ups {
		f.exec(t, up)
	}
	f.exec(t, ups[2]) // idempotent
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
