package service

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"learnwords/internal/domain"
)

func TestSplitVariants(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"der Samstag / der Sonnabend", []string{"der Samstag", "der Sonnabend"}},
		{"Samstag/Sonnabend", []string{"Samstag", "Sonnabend"}},
		{"  a /  b / c ", []string{"a", "b", "c"}},
		{"Samstag", nil},
		{"Samstag /", nil},
		{"Ich gehe heute nach Hause / und dann schlafe ich lange", nil},
		// a "/" between articles: one noun of two genders, not two spellings
		{"der/die Bekannte", nil},
		{"der / die Bekannte", nil},
		{"Der/die Bekannte", nil},
		{"der/das Joghurt", nil},
		{"der/die/das", nil},
		{"der/die Bekannte / der/die Verwandte", []string{"der/die Bekannte", "der/die Verwandte"}},
		{"der / die Bekannte / der Freund", []string{"der/die Bekannte", "der Freund"}},
	}
	for _, c := range cases {
		if got := SplitVariants(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("SplitVariants(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestCardWord(t *testing.T) {
	for text, want := range map[string]string{
		"der Samstag / der Sonnabend": "der Samstag / der Sonnabend",
		"Samstag/Sonnabend":           "Samstag / Sonnabend",
		"der/die Bekannte":            "der/die Bekannte",
		"der / die Bekannte":          "der/die Bekannte",
		"der/die Bekannte/der Freund": "der/die Bekannte / der Freund",
		"der/die/das":                 "der/die/das",
		"Samstag /":                   "Samstag /",
		"Hund":                        "Hund",
		"Ich gehe heute nach Hause / und dann schlafe ich lange": "Ich gehe heute nach Hause / und dann schlafe ich lange",
	} {
		if got := CardWord(text); got != want {
			t.Errorf("CardWord(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestCreate_ANounOfTwoGendersIsOneWord(t *testing.T) {
	for _, text := range []string{"der/die Bekannte", "der / die Bekannte"} {
		svc, repo := newContextSvc()
		if _, err := svc.Create(ctxFor("ru"), uuid.New(), CreateContextInput{Text: text, Meaning: "знакомый"}); err != nil {
			t.Fatal(err)
		}
		if len(repo.saved) != 1 || repo.saved[0].Word != "der/die Bekannte" {
			t.Errorf("%q saved as %+v, want the card der/die Bekannte", text, repo.saved)
		}
	}
}

func TestIsArticle_ArticlesOfTwoGenders(t *testing.T) {
	for s, want := range map[string]bool{
		"der": true, "der/die": true, "Der/die": true, "der/das": true, "der/die/das": true,
		"und/oder": false, "der/": false, "/die": false, "der/Hund": false, "Hund": false,
	} {
		if got := isArticle(s); got != want {
			t.Errorf("isArticle(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestANounOfTwoGenders_GapAndDuplicate(t *testing.T) {
	if s, answer := gapExample("Meine Bekannte wohnt in Berlin.", "der/die Bekannte"); s != "Meine ___ wohnt in Berlin." || answer != "Bekannte" {
		t.Errorf("gap: %q, %q", s, answer)
	}
	ctxSvc, _ := newContextSvc()
	search := NewSearchService(nil, fakeExists{"bekannte": true}, ctxSvc, nil)
	if _, err := search.Add(ctxFor("ru"), uuid.New(), AddInput{Word: "der/die Bekannte", Translation: "x"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("an existing Bekannte: %v", err)
	}
}

func TestIsCheckable_ANounOfTwoGendersIsNotChecked(t *testing.T) {
	for word, want := range map[string]bool{
		"der/die Bekannte": false, "der Samstag / der Sonnabend": false, "der Bekannte": true, "und/oder": true,
	} {
		if got := isCheckable(word); got != want {
			t.Errorf("isCheckable(%q) = %v, want %v", word, got, want)
		}
	}
}
