// photo_ocr_parse.go: what the OCR-first path makes of the lines OCR read off a photo, without
// any AI: which way the photo is read (decidePhotoPath) and the entries of a word list
// (parseListEntries).
package service

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"learnwords/internal/domain"
)

// photoPath is the way a photo is read.
type photoPath string

const (
	pathList   photoPath = "list"   // a word list: parsed here, translated from the cache or by one text call
	pathText   photoPath = "text"   // running text: one text call picks the words
	pathVision photoPath = "vision" // anything else: the AI reads the image itself, as without OCR
)

// The thresholds of decidePhotoPath.
const (
	listMinLines      = 8   // lines of a list (wrapped lines joined, headings not counted)
	listMinConf       = 70  // mean word confidence of the photo
	listMinEntryShare = 0.6 // share of the list's lines that are short entries
	textMinLines      = 5   // lines of running text
	textMinConf       = 75
	// maxOCRTextChars: the text sent on the "text" path is cut to this many characters.
	maxOCRTextChars = 6000
)

// What makes a line running text (runningTextLines).
const (
	textLineMinWords    = 5  // words of the line
	textLineWordPercent = 70 // of them at least this share are real words
)

// maxParenWrapLines: an open parenthesis takes the next lines into its entry only when it closes
// within this many lines, so one misread ")" does not swallow the rest of a list.
const maxParenWrapLines = 3

// ocrStats sums up what OCR read off a photo, for the decision and the log.
type ocrStats struct {
	Lines    int     // lines with at least one letter
	MeanConf float64 // the mean confidence of their words (each line weighs as many words as it has)
}

// statsOf sums up the OCR lines of a photo: how many of the tidied lines have a letter, and the
// mean confidence of their words.
func statsOf(lines []domain.OCRLine) ocrStats {
	var st ocrStats
	var confSum float64
	words := 0
	for _, l := range normalizeLines(lines) {
		n := len(strings.Fields(l.Text))
		st.Lines++
		confSum += l.Conf * float64(n)
		words += n
	}
	if words > 0 {
		st.MeanConf = confSum / float64(words)
	}
	return st
}

// decidePhotoPath decides from the OCR lines of a photo (all its tiles, in reading order) how it
// is read: a word list (enough lines, most of them short entries, read with confidence), running
// text (enough lines of sentences, read with more confidence), or else by the AI's vision.
func decidePhotoPath(lines []domain.OCRLine) photoPath {
	st := statsOf(lines)
	texts := lineTexts(normalizeLines(lines))
	content, entries := 0, 0
	for _, line := range joinWrapped(texts) {
		if _, ok := headingOf(line); ok {
			continue
		}
		content++
		if _, ok := lineEntries(line); ok {
			entries++
		}
	}
	switch {
	case content >= listMinLines && st.MeanConf >= listMinConf &&
		float64(entries) >= listMinEntryShare*float64(content):
		return pathList
	case runningTextLines(texts) >= textMinLines && st.MeanConf >= textMinConf && hasSentenceEnd(texts):
		return pathText
	default:
		return pathVision
	}
}

// listEntry is an entry of a word list as parsed from the OCR text (not corrected yet).
type listEntry struct {
	Raw      string  // what is sent to the model on a cache miss: the article and the word ("der Badeurlaub", "einsteigen")
	Word     string  // the word without its article ("Badeurlaub")
	Article  *string // der | die | das | der/die; nil when there is none
	WordType string  // noun | verb | phrase | other
}

// parsedList is a word list read off a photo: its entries in page order (deduplicated by
// wordKey) and its headings (context for the model's corrections, never words themselves).
type parsedList struct {
	Entries  []listEntry
	Headings []string
}

// parseListEntries turns the OCR lines of a word list into its entries: wrapped lines are joined,
// headings set aside, and every other line is cleaned down to its word and kept when it is an
// entry, the first one of each word only.
func parseListEntries(lines []domain.OCRLine) parsedList {
	var out parsedList
	seenWords, seenHeadings := map[string]bool{}, map[string]bool{}
	for _, line := range joinWrapped(lineTexts(normalizeLines(lines))) {
		if heading, ok := headingOf(line); ok {
			if !seenHeadings[heading] { // the tiles overlap: a heading may be read twice
				seenHeadings[heading] = true
				out.Headings = append(out.Headings, heading)
			}
			continue
		}
		entries, _ := lineEntries(line)
		for _, entry := range entries {
			if key := wordKey(entry.Word); !seenWords[key] {
				seenWords[key] = true
				out.Entries = append(out.Entries, entry)
			}
		}
	}
	return out
}

// lineEntries cleans a line of a word list down to its entries: one, or one per noun of a pair
// ("der Lehrer, - / die Lehrerin, -nen"). It returns false when the line is not a short entry.
func lineEntries(line string) ([]listEntry, bool) {
	var entries []listEntry
	for _, part := range splitNounPair(line) {
		entry, ok := classifyEntry(cleanEntry(part))
		if !ok {
			return nil, false
		}
		entries = append(entries, entry)
	}
	return entries, true
}

// splitNounPair splits a line at the "/" outside brackets when every part of it starts with an
// article and a noun ("der Lehrer, - / die Lehrerin, -nen"); any other line ("der/die Bekannte",
// "er ist Mechaniker / von Beruf") stays whole.
func splitNounPair(line string) []string {
	var parts []string
	depth, start := 0, 0
	for i, r := range line {
		switch r {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case '/':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(line[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(line[start:]))
	if len(parts) < 2 {
		return []string{line}
	}
	for _, part := range parts {
		if !nounStart.MatchString(part) {
			return []string{line}
		}
	}
	return parts
}

// ocrText is the text of the OCR lines as sent on the "text" path: the tidied lines that have a
// letter, one per line, at most maxChars characters (runes). It is cut at the end of the last
// whole line that fits; a first line longer than that is cut at maxChars.
func ocrText(lines []domain.OCRLine, maxChars int) string {
	var b strings.Builder
	size := 0
	for i, l := range normalizeLines(lines) {
		n := utf8.RuneCountInString(l.Text)
		if i > 0 {
			n++ // the line break before it
		}
		if size+n > maxChars {
			if i == 0 {
				return firstRunes(l.Text, maxChars)
			}
			break
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.Text)
		size += n
	}
	return b.String()
}

// firstRunes is s cut to at most n runes.
func firstRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	for i := range s { // i: the byte offset of each rune
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// lineMarker is a bullet or a number in front of a line: "1. ", "2) ", "a) ", "- ", "* ", "• ",
// "□". A number, a letter or a dash counts only with a space after it ("-e" is a plural note).
var lineMarker = regexp.MustCompile(`^(?:(?:\d{1,3}[.)]|[a-zA-Z]\)|[-–—*|])\s+|[•·▪▫■□●○◦‣►▸☐✓✔]\s*)+`)

// normalizeLine tidies an OCR line: "¦" read as "|", whitespace (NBSP too) collapsed and trimmed,
// a leading bullet or number marker dropped.
func normalizeLine(s string) string {
	return lineMarker.ReplaceAllString(collapseSpaces(strings.ReplaceAll(s, "¦", "|")), "")
}

// normalizeLines tidies the lines and drops those without a letter (page numbers, rules of dashes).
func normalizeLines(lines []domain.OCRLine) []domain.OCRLine {
	out := make([]domain.OCRLine, 0, len(lines))
	for _, l := range lines {
		if text := normalizeLine(l.Text); hasLetter(text) {
			out = append(out, domain.OCRLine{Text: text, Conf: l.Conf})
		}
	}
	return out
}

// lineTexts is the text of each line.
func lineTexts(lines []domain.OCRLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

// collapseSpaces makes every run of whitespace (strings.Fields: NBSP and the other Unicode spaces
// too) a single space and trims the ends.
func collapseSpaces(s string) string { return strings.Join(strings.Fields(s), " ") }

// hasLetter says whether s has a letter of any alphabet.
func hasLetter(s string) bool { return strings.IndexFunc(s, unicode.IsLetter) >= 0 }

// joinWrapped joins each line that continues the one before it (an entry wrapped onto the next
// line) to that line.
func joinWrapped(lines []string) []string {
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if n := len(out); n > 0 && continuesLine(out[n-1], lines[i:]) {
			out[n-1] = joinLine(out[n-1], line)
			continue
		}
		out = append(out, line)
	}
	return out
}

// continuesLine says whether the first of lines continues prev: it is the rest of an open
// parenthesis, an alternative that starts with "/", or a lowercase line after a mark no entry
// ends with, unless it starts a noun entry of its own ("der Arzt /" + "die Ärztin" are two).
func continuesLine(prev string, lines []string) bool {
	line := lines[0]
	switch {
	case parenClosesWithin(openParens(prev), lines):
		return true
	case strings.HasPrefix(line, "/"):
		return true
	default:
		return startsLower(line) && endsOpen(prev) && !nounStart.MatchString(line)
	}
}

// openParens is how many of the "(" in s are not closed.
func openParens(s string) int { return strings.Count(s, "(") - strings.Count(s, ")") }

// parenClosesWithin says whether open parentheses close within the first maxParenWrapLines lines.
func parenClosesWithin(open int, lines []string) bool {
	if open <= 0 {
		return false
	}
	for _, line := range lines[:min(len(lines), maxParenWrapLines)] {
		if open += openParens(line); open <= 0 {
			return true
		}
	}
	return false
}

// endsOpen says whether a line ends where no entry ends: on "," "/" "|" "(", in a word broken with
// a hyphen ("Sehenswür-"; not a plural note ", -"), or on "und", "oder", "bzw.".
func endsOpen(s string) bool {
	if hyphenated(s) {
		return true
	}
	if last, _ := utf8.DecodeLastRuneInString(s); strings.ContainsRune(",/|(", last) {
		return true
	}
	words := strings.Fields(s)
	return len(words) > 0 && isConjunction(words[len(words)-1])
}

// hyphenated says whether s ends in a word broken with a hyphen: a hyphen right after a letter.
func hyphenated(s string) bool {
	last, size := utf8.DecodeLastRuneInString(s)
	if !isHyphen(last) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(s[:len(s)-size])
	return unicode.IsLetter(before)
}

// isHyphen says whether r is a hyphen as OCR reads one: "-", the Unicode hyphens U+2010 and
// U+2011, the soft hyphen U+00AD or "¬".
func isHyphen(r rune) bool { return r == '-' || r == 0x2010 || r == 0x2011 || r == 0xAD || r == '¬' }

// isConjunction says whether w is "und", "oder" or "bzw.", which go on to another word.
func isConjunction(w string) bool { return w == "und" || w == "oder" || w == "bzw." }

// joinLine appends a wrapped line to the line it continues. A word broken with a hyphen is joined
// back ("Sehenswür-" + "digkeit" → "Sehenswürdigkeit") unless "und"/"oder" follows ("Bus- und
// Bahnfahrt"); a word broken at "|" or after "(" is joined without a space; anything else with one.
func joinLine(prev, line string) string {
	first, _, _ := strings.Cut(line, " ")
	switch {
	case hyphenated(prev) && startsLower(line) && !isConjunction(first):
		_, size := utf8.DecodeLastRuneInString(prev)
		return prev[:len(prev)-size] + line
	case strings.HasSuffix(prev, "|") || strings.HasSuffix(prev, "("):
		return prev + line
	default:
		return prev + " " + line
	}
}

// startsLower says whether s starts with a lowercase letter.
func startsLower(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLower(r)
}

// headingPunct: a line with any of these is an entry or a sentence, not a heading.
const headingPunct = `,;|()[]/=¨".!?`

// headingOf returns a line that is a heading ("Wichtige Wörter", "Am Bahnhof:", "WORTSCHATZ",
// "Lektion 3: Unterwegs") without its trailing ":": 1-4 words, each capitalised or a number, and
// none of the punctuation of an entry or a sentence. ok is false for any other line ("der
// Bahnhof", "Freund, -e").
func headingOf(line string) (heading string, ok bool) {
	heading = strings.TrimSpace(strings.TrimSuffix(line, ":"))
	words := strings.Fields(heading)
	if len(words) == 0 || len(words) > 4 || strings.ContainsAny(heading, headingPunct) {
		return "", false
	}
	for _, w := range words {
		first, _ := utf8.DecodeRuneInString(w)
		if !unicode.IsUpper(first) && !isNumber(strings.TrimSuffix(w, ":")) && w != "&" {
			return "", false
		}
	}
	return heading, true
}

// isNumber says whether w is all digits.
func isNumber(w string) bool {
	return w != "" && strings.IndexFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

// cleanEntry cuts a line of a word list down to its word or phrase, in this order: write-in
// blanks, groups in brackets, a translation after a dash, a verb's conjugation, a noun's plural
// note and the separators left at the end, the separable-verb mark.
func cleanEntry(line string) string {
	s := trimBlanks(line)
	s = dropBracketGroups(s)
	s = dropTranslation(s)
	s = conjugationTail.ReplaceAllString(s, "${1}")
	for { // a plural note and the separators or blanks after it can hide one another
		t := trimTail(dropPluralNote(s))
		if t == s {
			break
		}
		s = t
	}
	return collapseSpaces(dropSeparableMarks(s))
}

var (
	// underscores: a write-in blank of underscores, anywhere in the line.
	underscores = regexp.MustCompile(`_+`)
	// dotBlank: a write-in blank at the end: three dots or more, or "…".
	dotBlank = regexp.MustCompile(`(?:\s*\.){3,}\s*$|\s*…[\s.…]*$`)
	// dashBlank: a write-in blank at the end: two dashes or more after a space.
	dashBlank = regexp.MustCompile(`\s+[-–—]{2,}$`)
	// dashEnd: a single en or em dash at the end, after a space but not after a comma (", –" is a
	// plural note); the rune before it is kept.
	dashEnd = regexp.MustCompile(`([^,\s])\s+[–—]$`)
)

// trimBlanks drops write-in blanks: underscores anywhere, dots, "…" or dashes at the end
// ("der Bahnhof ________", "das Gleis, -e ……").
func trimBlanks(s string) string {
	s = collapseSpaces(underscores.ReplaceAllString(s, " "))
	for {
		t := dotBlank.ReplaceAllString(s, "")
		t = dashBlank.ReplaceAllString(t, "")
		t = strings.TrimSpace(dashEnd.ReplaceAllString(t, "${1}"))
		if t == s {
			return s
		}
		s = t
	}
}

var (
	// bracketGroup: a "( … )" or "[ … ]" group with the spaces before it, innermost first.
	bracketGroup = regexp.MustCompile(`\s*(?:\([^()]*\)|\[[^\[\]]*\])`)
	// openBracket: a "(" or "[" that is not closed, and the rest of the line.
	openBracket = regexp.MustCompile(`\s*[(\[].*$`)
)

// dropBracketGroups drops every group in brackets, nested ones too ("das Gepäck (Sg.)", "die
// Karte, -n (Kann ich mit Karte zahlen?)"), and an unclosed bracket with the rest of the line.
func dropBracketGroups(s string) string {
	for {
		t := bracketGroup.ReplaceAllString(s, "")
		if t == s {
			return openBracket.ReplaceAllString(s, "")
		}
		s = t
	}
}

// dropTranslation cuts off a translation set off by a spaced dash or "=" ("der Bahnhof – вокзал");
// a dash right after a comma is a plural note (", - …") and stays.
func dropTranslation(s string) string {
	words := strings.Fields(s)
	for i := 1; i < len(words)-1; i++ {
		switch words[i] {
		case "-", "–", "—", "=":
			if !strings.HasSuffix(words[i-1], ",") {
				return strings.Join(words[:i], " ")
			}
		}
	}
	return s
}

// conjugationTail: an infinitive ("sich" before it and "|" or "·" in it allowed) followed by its
// conjugation (", er steigt ein, ist eingestiegen", ", hat gekauft"); the infinitive is kept.
var conjugationTail = regexp.MustCompile(`^((?:sich\s+)?[a-zäöüß][a-zäöüß|·]*n)\s*,\s*(?:er|sie|es|man|du|hat|ist)(?:[\s/].*)?$`)

// pluralMark is a noun's plural note as OCR reads it: an umlaut mark (¨, or a quote, = ~ : or a
// combining U+0308) and/or a dash (- – —), then the ending: "-e", "-en", "-", "¨-er", "¨e", "=e".
const pluralMark = `(?:[¨"“”„=~:\x{0308}]+\s?[-–—]?|[-–—])[¨"“”„=~:\x{0308}]*\s?[a-zäöüß]{0,3}`

var (
	// pluralAfterComma: a plural note at the end after a comma ("der Badeurlaub, -e").
	pluralAfterComma = regexp.MustCompile(`\s*,\s*` + pluralMark + `$`)
	// pluralBare: a plural note at the end without the comma ("der Badeurlaub -e"); it is cut only
	// after a noun with its article.
	pluralBare = regexp.MustCompile(`\s+` + pluralMark + `$`)
	// numberNote: "Sg.", "Pl.", "nur Sg." or "nur Pl." at the end ("die Leute nur Pl.").
	numberNote = regexp.MustCompile(`(?:\s*,\s*|\s+)(?:nur\s+)?(?:Sg|Pl|sg|pl)\.?$`)
)

// dropPluralNote drops a noun's plural note or its "Sg."/"Pl." at the end.
func dropPluralNote(s string) string {
	s = numberNote.ReplaceAllString(s, "")
	s = pluralAfterComma.ReplaceAllString(s, "")
	if nounStart.MatchString(s) {
		s = pluralBare.ReplaceAllString(s, "")
	}
	return s
}

// tailJunk: separators left at the end of an entry (, ; : / | – — -) and stray closing brackets.
var tailJunk = regexp.MustCompile(`[\s,;:/|–—)\]-]+$`)

// trimTail drops the separators and write-in blanks left at the end of an entry.
func trimTail(s string) string {
	for {
		t := trimBlanks(tailJunk.ReplaceAllString(s, ""))
		if t == s {
			return s
		}
		s = t
	}
}

// dropSeparableMarks removes the separable-verb mark "|" or "·" inside a word ("ein|steigen" →
// "einsteigen").
func dropSeparableMarks(s string) string {
	if !strings.ContainsAny(s, "|·") {
		return s
	}
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		inWord := i > 0 && i+1 < len(runes) && unicode.IsLetter(runes[i-1]) && unicode.IsLetter(runes[i+1])
		if (r == '|' || r == '·') && inWord {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var (
	// nounStart: a lowercase article and a capitalised word: "der Bahnhof", "der/die Bekannte",
	// "die / der Bekannte".
	nounStart = regexp.MustCompile(`^(der|die|das|der\s?/\s?die|die\s?/\s?der)\s+(\p{Lu}.*)$`)
	// verbEntry: an infinitive, maybe with "sich": "einsteigen", "sich freuen", "wechseln", "ändern".
	verbEntry = regexp.MustCompile(`^(?:sich )?[a-zäöüß]+(?:en|eln|ern)$`)
	// entryWord: a word of an entry: a letter, then letters with ' - / maybe in them, in quotes or
	// not, maybe after a "/" ("der Arzt /die Ärztin").
	entryWord = regexp.MustCompile(`^[„“”"‚‘’'«»‹›/]*\pL[\pL\pM'’\-\x{2010}/]*[„“”"‚‘’'«»‹›]*$`)
)

// entryAbbrevs are the dictionary abbreviations an entry may have ("jdn. anrufen", "warten auf
// + Akk.").
var entryAbbrevs = map[string]bool{
	"jdn.": true, "jdm.": true, "jds.": true, "etw.": true,
	"jmd.": true, "jmdn.": true, "jmdm.": true, "jmds.": true,
	"Akk.": true, "Dat.": true, "Gen.": true,
}

// classifyEntry tells what a cleaned line of a word list is: a noun with its article, a verb, a
// phrase or a single word ("other"). ok is false for anything else: a sentence, a long line, OCR
// garbage.
func classifyEntry(s string) (entry listEntry, ok bool) {
	if letterCount(s) < 2 {
		return listEntry{}, false
	}
	if m := nounStart.FindStringSubmatch(s); m != nil && wordCount(m[2]) <= 4 && plainEntry(m[2]) {
		article := strings.ReplaceAll(m[1], " ", "")
		if article == "die/der" {
			article = "der/die"
		}
		return listEntry{Raw: article + " " + m[2], Word: m[2], Article: &article, WordType: "noun"}, true
	}
	if verbEntry.MatchString(s) {
		return listEntry{Raw: s, Word: s, WordType: "verb"}, true
	}
	words := wordCount(s)
	if words == 0 || words > 5 || startsWithDigit(s) || !plainEntry(s) {
		return listEntry{}, false
	}
	if words == 1 {
		return listEntry{Raw: s, Word: s, WordType: "other"}, true
	}
	return listEntry{Raw: s, Word: s, WordType: "phrase"}, true
}

// plainEntry says whether every word of s is a plain word (no sentence punctuation: . ! ? ; : ,),
// a dictionary abbreviation, a number or one of the connectors / & +.
func plainEntry(s string) bool {
	for _, w := range strings.Fields(s) {
		if !entryWord.MatchString(w) && !entryAbbrevs[w] && !isNumber(w) && w != "/" && w != "&" && w != "+" {
			return false
		}
	}
	return true
}

// wordCount is how many words of s have a letter ("/" is not a word).
func wordCount(s string) int {
	n := 0
	for _, w := range strings.Fields(s) {
		if hasLetter(w) {
			n++
		}
	}
	return n
}

// letterCount is how many letters s has.
func letterCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// startsWithDigit says whether s starts with a digit.
func startsWithDigit(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsDigit(r)
}

var (
	// textWord: a word of running text: letters (a hyphen or an apostrophe inside allowed), with
	// punctuation or quotes around them or not ("„Hallo,", "(Kann", "geht's?").
	textWord = regexp.MustCompile(`^\p{P}*\pL[\pL\pM]*(?:['’\-\x{2010}][\pL\pM]+)*\p{P}*$`)
	// sentenceEnd: the end of a sentence: a letter, then . ! or ?, maybe a closing quote or
	// bracket, then a space or the end of the line.
	sentenceEnd = regexp.MustCompile(`\pL[.!?]+[\p{Pf}\p{Pe}"']*(?:\s|$)`)
)

// runningTextLines counts the lines of running text: textLineMinWords words or more, at least
// textLineWordPercent of them real words.
func runningTextLines(lines []string) int {
	n := 0
	for _, line := range lines {
		words := strings.Fields(line)
		if len(words) < textLineMinWords {
			continue
		}
		wordLike := 0
		for _, w := range words {
			if textWord.MatchString(w) {
				wordLike++
			}
		}
		if wordLike*100 >= len(words)*textLineWordPercent {
			n++
		}
	}
	return n
}

// hasSentenceEnd says whether any of the lines ends a sentence.
func hasSentenceEnd(lines []string) bool {
	for _, line := range lines {
		if sentenceEnd.MatchString(line) {
			return true
		}
	}
	return false
}
