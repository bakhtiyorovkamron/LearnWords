package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

type gameFixture struct {
	moveFixture
	games *GameRepository
}

func newGameFixture(t *testing.T) gameFixture {
	f := newMoveFixture(t)
	return gameFixture{f, NewGameRepository(f.pool)}
}

func (f gameFixture) save(t *testing.T, user uuid.UUID, key, game string, score int, of *int) (domain.GameRecord, bool, *int) {
	t.Helper()
	spec, ok := domain.GameByName(game)
	if !ok {
		t.Fatalf("no game %q", game)
	}
	rec, isNew, prev, err := f.games.SaveResult(context.Background(), user, key, spec, score, of)
	if err != nil {
		t.Fatal(err)
	}
	return rec, isNew, prev
}

func (f gameFixture) records(t *testing.T, user uuid.UUID, key string) map[string]domain.GameRecord {
	t.Helper()
	recs, err := f.games.Records(context.Background(), user, key)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]domain.GameRecord{}
	for _, r := range recs {
		out[r.Game] = r
	}
	return out
}

func TestGameRecords_BestKept_PlaysCounted(t *testing.T) {
	f := newGameFixture(t)
	of := func(n int) *int { return &n }

	if rec, isNew, prev := f.save(t, f.user, "all", domain.GameArticles, 400, nil); !isNew || prev != nil || rec.Best != 400 || rec.Plays != 1 || rec.BestOf != nil {
		t.Errorf("first: %+v %v %v", rec, isNew, prev)
	}
	if rec, isNew, prev := f.save(t, f.user, "all", domain.GameArticles, 250, nil); isNew || prev != nil || rec.Best != 400 || rec.Plays != 2 {
		t.Errorf("fewer points: %+v %v %v", rec, isNew, prev)
	}
	if rec, isNew, _ := f.save(t, f.user, "all", domain.GameArticles, 400, nil); isNew || rec.Best != 400 || rec.Plays != 3 {
		t.Errorf("tie: %+v %v", rec, isNew)
	}
	if rec, isNew, prev := f.save(t, f.user, "all", domain.GameArticles, 560, nil); !isNew || prev == nil || *prev != 400 || rec.Best != 560 || rec.Plays != 4 {
		t.Errorf("more points: %+v %v %v", rec, isNew, prev)
	}

	f.save(t, f.user, "all", domain.GameAssemble, 6, of(10))
	if rec, isNew, prev := f.save(t, f.user, "all", domain.GameAssemble, 7, of(9)); !isNew || *prev != 6 || rec.Best != 7 || *rec.BestOf != 9 {
		t.Errorf("assemble better: %+v %v %v", rec, isNew, prev)
	}
	f.save(t, f.user, "all", domain.GameAssemble, 3, of(10))

	got := f.records(t, f.user, "all")
	if a := got[domain.GameArticles]; len(got) != 2 || a.Best != 560 || a.Plays != 4 || a.BestOf != nil {
		t.Errorf("articles as stored: %+v", got)
	}
	if b := got[domain.GameAssemble]; b.Best != 7 || b.BestOf == nil || *b.BestOf != 9 || b.Plays != 3 {
		t.Errorf("assemble as stored: %+v", b)
	}
}

func TestGameRecords_SeparatePerFolderAndUser(t *testing.T) {
	f := newGameFixture(t)
	other := newMoveFixture(t).user
	folder := f.folder(t, f.user).String()

	f.save(t, f.user, "all", domain.GameArticles, 400, nil)
	f.save(t, f.user, folder, domain.GameArticles, 600, nil)
	f.save(t, other, "all", domain.GameArticles, 200, nil)

	if got := f.records(t, f.user, "all"); got[domain.GameArticles].Best != 400 || got[domain.GameArticles].Plays != 1 {
		t.Errorf("all: %+v", got)
	}
	if got := f.records(t, f.user, folder); got[domain.GameArticles].Best != 600 || got[domain.GameArticles].Plays != 1 {
		t.Errorf("folder: %+v", got)
	}
	if got := f.records(t, f.user, "none"); len(got) != 0 {
		t.Errorf("none: %+v", got)
	}
	if got := f.records(t, other, "all"); got[domain.GameArticles].Best != 200 {
		t.Errorf("the other user: %+v", got)
	}
	if recs, err := f.games.Records(context.Background(), uuid.New(), "all"); err != nil || recs == nil || len(recs) != 0 {
		t.Errorf("nobody: %v %v (an empty list, not null)", recs, err)
	}
}

func TestGameRecords_FolderOwned(t *testing.T) {
	f := newGameFixture(t)
	other := newMoveFixture(t).user
	mine, theirs := f.folder(t, f.user), f.folder(t, other)
	ctx := context.Background()
	for id, want := range map[uuid.UUID]bool{mine: true, theirs: false, uuid.New(): false} {
		if ok, err := f.games.FolderOwned(ctx, f.user, id); err != nil || ok != want {
			t.Errorf("%s: %v %v, want %v", id, ok, err, want)
		}
	}
}
