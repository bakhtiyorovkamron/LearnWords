package service

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// germanArticle is a German article at the start of a text, and the spaces after it, in any case:
// "das Glück", "eine Katze", or the articles of a noun of two genders joined by "/", with or
// without spaces around it ("der/die Bekannte", "der / die Bekannte": how saving once split it).
var germanArticle = regexp.MustCompile(`(?i)^((?:der|die|das)(?:\s*/\s*(?:der|die|das))+|der|die|das|den|dem|des|ein|eine)\s+`)

// leadingArticles splits a German word into the articles it starts with and the rest: "das das
// Glück" → [das das] and "Glück". The rest must start with a capital letter, as a German noun
// does, so an article-like word that belongs to the noun stays: "das Ein und Alles" → [das] and
// "Ein und Alles", and "der die das" (a card of the three articles) has none. The articles are
// returned as written, those of a noun of two genders joined without spaces: "der / die der / die
// Bekannte" → [der/die der/die] and "Bekannte".
func leadingArticles(word string) (articles []string, rest string) {
	type cut struct {
		article, rest string
	}
	var cuts []cut
	for s := word; ; {
		m := germanArticle.FindStringSubmatchIndex(s)
		if m == nil {
			break
		}
		cuts = append(cuts, cut{strings.Join(strings.Fields(s[m[2]:m[3]]), ""), s[m[1]:]})
		s = s[m[1]:]
	}
	for n := len(cuts); n > 0; n-- {
		if first, _ := utf8.DecodeRuneInString(cuts[n-1].rest); unicode.IsUpper(first) {
			for _, c := range cuts[:n] {
				articles = append(articles, c.article)
			}
			return articles, cuts[n-1].rest
		}
	}
	return nil, word
}

// isDefiniteArticle says whether a is an article a noun is stored with: der, die, das, or those of
// a noun of two genders ("der/die", "der/das").
func isDefiniteArticle(a string) bool {
	for _, part := range strings.Split(a, "/") {
		if !isGermanArticle(part) {
			return false
		}
	}
	return true
}

// dedupeArticle keeps the first of the articles a German word starts with: "das das Glück" → "das
// Glück", "der/die der/die Bekannte" and its split form "der / die der / die Bekannte" →
// "der/die Bekannte". A word with one article or none is returned as it is.
func dedupeArticle(word string) string {
	articles, rest := leadingArticles(word)
	if len(articles) < 2 {
		return word
	}
	return articles[0] + " " + rest
}
