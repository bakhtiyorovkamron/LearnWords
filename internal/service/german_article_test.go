package service

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

func TestLeadingArticles(t *testing.T) {
	for word, want := range map[string]struct {
		articles []string
		rest     string
	}{
		"das Glück":                {[]string{"das"}, "Glück"},
		"das das Glück":            {[]string{"das", "das"}, "Glück"},
		"das das das Glück":        {[]string{"das", "das", "das"}, "Glück"},
		"Das Glück":                {[]string{"Das"}, "Glück"},
		"der/die Bekannte":         {[]string{"der/die"}, "Bekannte"},
		"der/die der/die Bekannte": {[]string{"der/die", "der/die"}, "Bekannte"},
		"die das Glück":            {[]string{"die", "das"}, "Glück"},
		"eine Katze":               {[]string{"eine"}, "Katze"},
		"den Tisch decken":         {[]string{"den"}, "Tisch decken"},
		"das Ein und Alles":        {[]string{"das"}, "Ein und Alles"}, // "Ein" belongs to the noun
		"Glück":                    {nil, "Glück"},
		"der die das":              {nil, "der die das"}, // no noun after them
		"die":                      {nil, "die"},
		"dasGlück":                 {nil, "dasGlück"},
		"Ein und Alles":            {nil, "Ein und Alles"}, // the rest "und Alles" is no noun
		"einsteigen":               {nil, "einsteigen"},
		// saved once split at every "/"
		"der / die Bekannte":              {[]string{"der/die"}, "Bekannte"},
		"der / die der / die Bekannte":    {[]string{"der/die", "der/die"}, "Bekannte"},
		"der / die die Bekannte":          {[]string{"der/die", "die"}, "Bekannte"},
		"der der / die Bekannte":          {[]string{"der", "der/die"}, "Bekannte"},
		"der/das Joghurt":                 {[]string{"der/das"}, "Joghurt"},
		"der / die / das":                 {nil, "der / die / das"},
		"der / die Bekannte / der Freund": {[]string{"der/die"}, "Bekannte / der Freund"},
	} {
		articles, rest := leadingArticles(word)
		if !slices.Equal(articles, want.articles) || rest != want.rest {
			t.Errorf("leadingArticles(%q) = %q, %q; want %q, %q", word, articles, rest, want.articles, want.rest)
		}
	}
}

func TestDedupeArticle(t *testing.T) {
	for word, want := range map[string]string{
		"das das Glück":            "das Glück",
		"das das das Glück":        "das Glück",
		"der/die der/die Bekannte": "der/die Bekannte",
		"die das Glück":            "die Glück", // the first is what was the Article field
		"das Glück":                "das Glück",
		"Glück":                    "Glück",
		"der die das":              "der die das",
		"das Ein und Alles":        "das Ein und Alles",
		"eine Ausbildung machen":   "eine Ausbildung machen",
		// saved once split at every "/"
		"der / die der / die Bekannte": "der/die Bekannte",
		"der / die die Bekannte":       "der/die Bekannte",
		"der der / die Bekannte":       "der Bekannte",       // the first group is what was the Article field
		"der / die Bekannte":           "der / die Bekannte", // one group: CardWord joins it
	} {
		if got := dedupeArticle(word); got != want {
			t.Errorf("dedupeArticle(%q) = %q, want %q", word, got, want)
		}
	}
}

// importOne imports a photo the AI reads as the single word w, for a learner of lang.
func importOne(t *testing.T, lang string, w domain.PhotoWord) domain.PhotoWord {
	t.Helper()
	e := newPhotoEnv([]domain.PhotoWord{w}, nil)
	res, err := e.svc.Import(domain.WithLang(context.Background(), lang), e.user, pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Words) != 1 {
		t.Fatalf("words: %+v", res.Words)
	}
	return res.Words[0]
}

func TestPhotoImport_NoDoubledArticles(t *testing.T) {
	noun := func(word string, article *string) domain.PhotoWord {
		return domain.PhotoWord{Word: word, Article: article, WordType: "noun", Translation: "x"}
	}
	for name, c := range map[string]struct {
		in            domain.PhotoWord
		word, article string // article "" = none
		full          string
	}{
		"word with its article, and the article":       {noun("das Glück", sp("das")), "Glück", "das", "das Glück"},
		"word with its article, no article":            {noun("das Glück", nil), "Glück", "das", "das Glück"},
		"word with its article, a blank article":       {noun("das Glück", sp(" ")), "Glück", "das", "das Glück"},
		"word without it, and the article":             {noun("Glück", sp("das")), "Glück", "das", "das Glück"},
		"the article twice in the word":                {noun("das das Glück", nil), "Glück", "das", "das Glück"},
		"the article twice, and the article":           {noun("das das Glück", sp("das")), "Glück", "das", "das Glück"},
		"a different article in the word":              {noun("die Glück", sp("das")), "Glück", "das", "das Glück"},
		"a capital article in the word":                {noun("Das Glück", nil), "Glück", "das", "das Glück"},
		"der/die in the word":                          {noun("der/die Bekannte", nil), "Bekannte", "der/die", "der/die Bekannte"},
		"der/die in the word, and the article":         {noun("der/die Bekannte", sp("der/die")), "Bekannte", "der/die", "der/die Bekannte"},
		"der/das in the word":                          {noun("der/das Joghurt", nil), "Joghurt", "der/das", "der/das Joghurt"},
		"der / die in the word":                        {noun("der / die Bekannte", nil), "Bekannte", "der/die", "der/die Bekannte"},
		"an indefinite article is dropped":             {noun("ein Hund", nil), "Hund", "", "Hund"},
		"a noun that starts with an article-like word": {noun("Ein und Alles", sp("das")), "Ein und Alles", "das", "das Ein und Alles"},
		"a phrase keeps its article": {
			domain.PhotoWord{Word: "eine Ausbildung machen", WordType: "phrase", Translation: "x"}, "eine Ausbildung machen", "", "eine Ausbildung machen",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := importOne(t, "de", c.in)
			article := ""
			if got.Article != nil {
				article = *got.Article
			}
			if got.Word != c.word || article != c.article || got.FullWord != c.full {
				t.Errorf("word %q, article %q, full %q; want %q, %q, %q", got.Word, article, got.FullWord, c.word, c.article, c.full)
			}
		})
	}

	// Only German words lose an article: a French noun stays as the AI gave it.
	if got := importOne(t, "fr", domain.PhotoWord{Word: "des Alpes", WordType: "noun", Translation: "x"}); got.FullWord != "des Alpes" {
		t.Errorf("a French noun: %+v", got)
	}
}

// add saves word through SearchService.Add for a German learner and returns the card's word and
// its context's text.
func add(t *testing.T, word string) (card, source string) {
	t.Helper()
	ctxSvc, repo := newContextSvc()
	search := NewSearchService(nil, noWords{}, ctxSvc, nil)
	if _, err := search.Add(ctxFor("ru"), uuid.New(), AddInput{Word: word, Translation: "x"}); err != nil {
		t.Fatalf("%q: %v", word, err)
	}
	if len(repo.saved) != 1 {
		t.Fatalf("%q: %d cards", word, len(repo.saved))
	}
	return repo.saved[0].Word, repo.context.SourceText
}

func TestSearchAdd_ADoubledArticleIsSavedOnce(t *testing.T) {
	for word, want := range map[string]string{
		"das das Glück":            "das Glück",
		"der/die der/die Bekannte": "der/die Bekannte",
		"das Glück":                "das Glück",
		"der die das":              "der die das",
	} {
		if card, source := add(t, word); card != want || source != want {
			t.Errorf("%q saved as card %q, context %q; want %q", word, card, source, want)
		}
	}
	// Doubled and split at every "/", as an old photo import and the old saving made it.
	for word, want := range map[string]string{
		"der / die der / die Bekannte": "der/die Bekannte",
		"der / die die Bekannte":       "der/die Bekannte",
		"der / die Bekannte":           "der/die Bekannte",
	} {
		if card, _ := add(t, word); card != want {
			t.Errorf("%q saved as card %q, want %q", word, card, want)
		}
	}
}

func TestIsDefiniteArticle(t *testing.T) {
	for a, want := range map[string]bool{
		"der": true, "Das": true, "der/die": true, "der/das": true,
		"den": false, "ein": false, "": false, "der/": false, "der/ein": false,
	} {
		if got := isDefiniteArticle(a); got != want {
			t.Errorf("isDefiniteArticle(%q) = %v, want %v", a, got, want)
		}
	}
}
