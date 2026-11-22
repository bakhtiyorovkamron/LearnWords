package domain

import (
	"errors"
	"testing"
)

func TestValidateGameResult(t *testing.T) {
	of := func(n int) *int { return &n }
	for _, c := range []struct {
		name  string
		game  string
		score int
		of    *int
		ok    bool
	}{
		{"articles: points", GameArticles, 340, nil, true},
		{"articles: no points", GameArticles, 0, nil, true},
		{"articles: the most", GameArticles, 100_000, nil, true},
		{"articles: over the most", GameArticles, 100_001, nil, false},
		{"articles: negative", GameArticles, -1, nil, false},
		{"articles: with of", GameArticles, 17, of(20), false},
		{"assemble: 7/10", GameAssemble, 7, of(10), true},
		{"assemble: none right", GameAssemble, 0, of(4), true},
		{"assemble: all right", GameAssemble, 10, of(10), true},
		{"assemble: no of", GameAssemble, 7, nil, false},
		{"assemble: of 0", GameAssemble, 0, of(0), false},
		{"assemble: of over 10", GameAssemble, 7, of(11), false},
		{"assemble: more than of", GameAssemble, 5, of(4), false},
		{"assemble: negative", GameAssemble, -1, of(10), false},
		{"pairs is gone", "pairs", 42_000, nil, false},
		{"unknown game", "sprint", 10, nil, false},
		{"no game", "", 10, nil, false},
	} {
		spec, err := ValidateGameResult(c.game, c.score, c.of)
		if c.ok && (err != nil || spec.Name != c.game) {
			t.Errorf("%s: %v %+v", c.name, err, spec)
		}
		if !c.ok && !errors.Is(err, ErrValidation) {
			t.Errorf("%s: want ErrValidation, got %v", c.name, err)
		}
	}
}

func TestGameCatalog(t *testing.T) {
	articles, okA := GameByName(GameArticles)
	assemble, okB := GameByName(GameAssemble)
	if !okA || !okB || articles.LowerIsBetter || articles.NeedsOf || assemble.LowerIsBetter || !assemble.NeedsOf {
		t.Errorf("articles %+v, assemble %+v", articles, assemble)
	}
	if len(GameCatalog) != 2 || GameCatalog[0].Name != GameArticles || GameCatalog[1].Name != GameAssemble {
		t.Errorf("catalog %+v", GameCatalog)
	}
	if _, ok := GameByName("pairs"); ok {
		t.Error("pairs is still in the catalog")
	}
}

func TestGameMerge(t *testing.T) {
	of := func(n int) *int { return &n }
	articles, _ := GameByName(GameArticles)
	assemble, _ := GameByName(GameAssemble)
	timed := GameSpec{Name: "timed", LowerIsBetter: true} // no timed game in the catalog now; Merge still handles one
	stored := func(best int, bestOf *int) *GameRecord { return &GameRecord{Best: best, BestOf: bestOf, Plays: 3} }

	for _, c := range []struct {
		name     string
		spec     GameSpec
		stored   *GameRecord
		score    int
		of       *int
		best     int
		bestOf   *int
		newBest  bool
		previous *int
	}{
		{"timed: first", timed, nil, 40_000, nil, 40_000, nil, true, nil},
		{"timed: faster is better", timed, stored(40_000, nil), 35_000, nil, 35_000, nil, true, of(40_000)},
		{"timed: slower is worse", timed, stored(40_000, nil), 45_000, nil, 40_000, nil, false, nil},
		{"articles: first", articles, nil, 340, nil, 340, nil, true, nil},
		{"articles: more points is better", articles, stored(340, nil), 520, nil, 520, nil, true, of(340)},
		{"articles: fewer is worse", articles, stored(340, nil), 120, nil, 340, nil, false, nil},
		{"articles: a tie is no record", articles, stored(340, nil), 340, nil, 340, nil, false, nil},
		{"assemble: first", assemble, nil, 6, of(10), 6, of(10), true, nil},
		{"assemble: more is better", assemble, stored(6, of(10)), 7, of(8), 7, of(8), true, of(6)},
		{"assemble: fewer is worse", assemble, stored(6, of(10)), 4, of(10), 6, of(10), false, nil},
		{"assemble: a tie keeps the old of", assemble, stored(6, of(10)), 6, of(6), 6, of(10), false, nil},
	} {
		rec, isNew, prev := c.spec.Merge(c.stored, c.score, c.of)
		wantPlays := 1
		if c.stored != nil {
			wantPlays = c.stored.Plays + 1
		}
		if rec.Game != c.spec.Name || rec.Best != c.best || !sameInt(rec.BestOf, c.bestOf) || rec.Plays != wantPlays ||
			isNew != c.newBest || !sameInt(prev, c.previous) {
			t.Errorf("%s: %+v new=%v prev=%v", c.name, rec, isNew, prev)
		}
	}
}

func sameInt(a, b *int) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
