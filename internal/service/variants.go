package service

import "strings"

// maxVariantWords limits how long one spelling variant may be ("der Samstag" = 2 words).
const maxVariantWords = 3

// SplitVariants detects input like "der Samstag / der Sonnabend" — one word with several
// equivalent spellings. It returns the trimmed variants, or nil if the text is not of that form
// (e.g. a normal phrase, or a sentence that happens to contain "/"). A "/" between articles is no
// such split: "der/die Bekannte" is one noun of two genders (variantParts).
func SplitVariants(text string) []string {
	out := variantParts(text)
	if len(out) < 2 {
		return nil
	}
	for _, p := range out {
		if len(strings.Fields(p)) > maxVariantWords {
			return nil
		}
	}
	return out
}

// CardWord is the word a card keeps of text: its spelling variants joined by " / " ("der Samstag /
// der Sonnabend"), or a noun of two genders with its articles written together ("der / die
// Bekannte" → "der/die Bekannte"); any other text as it is.
func CardWord(text string) string {
	if variants := SplitVariants(text); variants != nil {
		return strings.Join(variants, " / ")
	}
	if parts := variantParts(text); len(parts) == 1 && strings.Contains(parts[0], "/") {
		return parts[0]
	}
	return text
}

// variantParts splits text at its "/" into trimmed parts, leaving out empty ones. A part that is a
// lone German article joins the part after it, written "der/die": the articles of a noun that
// takes either ("der/die Bekannte", "der/das Joghurt"), not spellings of their own. Articles with
// no part after them ("der/die/das") stay one part.
func variantParts(text string) []string {
	if !strings.Contains(text, "/") {
		return nil
	}
	var out []string
	articles := "" // the lone articles so far, waiting for their noun
	for _, p := range strings.Split(text, "/") {
		p = strings.Join(strings.Fields(p), " ")
		switch {
		case p == "":
		case isGermanArticle(p):
			articles = joinSlash(articles, p)
		default:
			out = append(out, joinSlash(articles, p))
			articles = ""
		}
	}
	if articles != "" {
		out = append(out, articles)
	}
	return out
}

// isGermanArticle says whether s is der, die or das, in any case.
func isGermanArticle(s string) bool {
	switch strings.ToLower(s) {
	case "der", "die", "das":
		return true
	}
	return false
}

// joinSlash joins a and b with "/"; an empty a gives b.
func joinSlash(a, b string) string {
	if a == "" {
		return b
	}
	return a + "/" + b
}
