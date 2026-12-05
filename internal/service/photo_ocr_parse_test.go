package service

import (
	"math"
	"slices"
	"testing"

	"learnwords/internal/domain"
)

// ocrInput is OCR lines all read with the same confidence.
func ocrInput(conf float64, texts ...string) []domain.OCRLine {
	lines := make([]domain.OCRLine, len(texts))
	for i, text := range texts {
		lines[i] = domain.OCRLine{Text: text, Conf: conf}
	}
	return lines
}

// entryParts is what the tests check of a listEntry; Article is "" when the entry has none.
type entryParts struct{ Raw, Word, Article, WordType string }

func entryPartsOf(entries []listEntry) []entryParts {
	out := make([]entryParts, len(entries))
	for i, e := range entries {
		out[i] = entryParts{Raw: e.Raw, Word: e.Word, WordType: e.WordType}
		if e.Article != nil {
			out[i].Article = *e.Article
		}
	}
	return out
}

func nounParts(article, word string) entryParts {
	return entryParts{Raw: article + " " + word, Word: word, Article: article, WordType: "noun"}
}

func verbParts(word string) entryParts { return entryParts{Raw: word, Word: word, WordType: "verb"} }

func phraseParts(text string) entryParts {
	return entryParts{Raw: text, Word: text, WordType: "phrase"}
}

func otherParts(word string) entryParts { return entryParts{Raw: word, Word: word, WordType: "other"} }

// checkParsed parses the lines and checks the entries and headings it finds.
func checkParsed(t *testing.T, lines []string, want []entryParts, wantHeadings []string) {
	t.Helper()
	got := parseListEntries(ocrInput(90, lines...))
	if parts := entryPartsOf(got.Entries); !slices.Equal(parts, want) {
		t.Errorf("entries of %q:\n got %+v\nwant %+v", lines, parts, want)
	}
	if !slices.Equal(got.Headings, wantHeadings) {
		t.Errorf("headings of %q: %q, want %q", lines, got.Headings, wantHeadings)
	}
}

func TestParseListEntries_SpecLines(t *testing.T) {
	for name, c := range map[string]struct {
		lines    []string
		want     []entryParts
		headings []string
	}{
		"plural note": {
			lines: []string{"der Badeurlaub, -e"},
			want:  []entryParts{{Raw: "der Badeurlaub", Word: "Badeurlaub", Article: "der", WordType: "noun"}},
		},
		"longer plural note": {
			lines: []string{"die Sehenswürdigkeit, -en"},
			want:  []entryParts{{Raw: "die Sehenswürdigkeit", Word: "Sehenswürdigkeit", Article: "die", WordType: "noun"}},
		},
		"separable verb with its conjugation": {
			lines: []string{"ein|steigen, er steigt ein, ist eingestiegen"},
			want:  []entryParts{{Raw: "einsteigen", Word: "einsteigen", WordType: "verb"}},
		},
		"example in parentheses": {
			lines: []string{"die Karte, -n (Kann ich mit Karte zahlen?)"},
			want:  []entryParts{{Raw: "die Karte", Word: "Karte", Article: "die", WordType: "noun"}},
		},
		"singular only": {
			lines: []string{"das Gepäck (Sg.)"},
			want:  []entryParts{{Raw: "das Gepäck", Word: "Gepäck", Article: "das", WordType: "noun"}},
		},
		"both articles": {
			lines: []string{"der/die Bekannte, -n"},
			want:  []entryParts{{Raw: "der/die Bekannte", Word: "Bekannte", Article: "der/die", WordType: "noun"}},
		},
		"phrase": {
			lines: []string{"eine Ausbildung machen"},
			want:  []entryParts{{Raw: "eine Ausbildung machen", Word: "eine Ausbildung machen", WordType: "phrase"}},
		},
		"phrase wrapped after a slash": {
			lines: []string{"er ist Mechaniker /", "von Beruf"},
			want: []entryParts{{
				Raw: "er ist Mechaniker / von Beruf", Word: "er ist Mechaniker / von Beruf", WordType: "phrase",
			}},
		},
		"heading": {
			lines:    []string{"Wichtige Wörter"},
			headings: []string{"Wichtige Wörter"},
		},
	} {
		t.Run(name, func(t *testing.T) { checkParsed(t, c.lines, c.want, c.headings) })
	}
}

func TestParseListEntries_SpecPageInPageOrder(t *testing.T) {
	checkParsed(t, ocrListPage, []entryParts{
		nounParts("der", "Badeurlaub"),
		nounParts("die", "Sehenswürdigkeit"),
		verbParts("einsteigen"),
		nounParts("die", "Karte"),
		nounParts("das", "Gepäck"),
		nounParts("der/die", "Bekannte"),
		phraseParts("eine Ausbildung machen"),
		phraseParts("er ist Mechaniker / von Beruf"),
		nounParts("der", "Bahnhof"),
		nounParts("das", "Gleis"),
	}, []string{"Wichtige Wörter"})
}

func TestParseListEntries_CleansEntryLines(t *testing.T) {
	for line, want := range map[string]entryParts{
		// Write-in lines.
		"der Bahnhof ________":     nounParts("der", "Bahnhof"),
		"das Gleis, -e ……":         nounParts("das", "Gleis"),
		"die Fahrkarte ..........": nounParts("die", "Fahrkarte"),
		"der Bus ----":             nounParts("der", "Bus"),
		"der Zug –":                nounParts("der", "Zug"),
		// Plural notes as printed and as OCR reads them.
		"das Wort, ¨-er":     nounParts("das", "Wort"),
		"der Fluss, =e":      nounParts("der", "Fluss"),
		"der Lehrer, -":      nounParts("der", "Lehrer"),
		"das Auto, -s":       nounParts("das", "Auto"),
		`das Buch, "-er`:     nounParts("das", "Buch"),
		"die Freundin, -nen": nounParts("die", "Freundin"),
		"die Mutter, ¨":      nounParts("die", "Mutter"),
		"das Ergebnis, -se":  nounParts("das", "Ergebnis"),
		"der Koffer, –":      nounParts("der", "Koffer"),
		"der Tisch, - e":     nounParts("der", "Tisch"),
		"das Haus, “-er":     nounParts("das", "Haus"),
		"die Frau, -(e)n":    nounParts("die", "Frau"),
		"der Badeurlaub -e":  nounParts("der", "Badeurlaub"),
		"die Leute nur Pl.":  nounParts("die", "Leute"),
		"das Obst Sg.":       nounParts("das", "Obst"),
		// Conjugation tails.
		"gehen, er geht, ist gegangen":                 verbParts("gehen"),
		"kaufen, er kauft, hat gekauft":                verbParts("kaufen"),
		"sich freuen, er freut sich, hat sich gefreut": verbParts("sich freuen"),
		"ab·fahren, er fährt ab, ist abgefahren":       verbParts("abfahren"),
		// Bullets, numbers and translations.
		"1. der Zoo, -s":          nounParts("der", "Zoo"),
		"2) die Haltestelle, -n":  nounParts("die", "Haltestelle"),
		"a) das Ticket, -s":       nounParts("das", "Ticket"),
		"• der Fahrplan, ¨-e":     nounParts("der", "Fahrplan"),
		"- das Taxi, -s":          nounParts("das", "Taxi"),
		"□ an|kommen":             verbParts("ankommen"),
		"der Bahnhof – вокзал":    nounParts("der", "Bahnhof"),
		"das Gleis = путь":        nounParts("das", "Gleis"),
		"der Lehrer, - – учитель": nounParts("der", "Lehrer"),
		// Articles, verbs, phrases and single words.
		"der / die Angestellte, -n": nounParts("der/die", "Angestellte"),
		"die/der Verwandte, -n":     nounParts("der/die", "Verwandte"),
		"die Bus- und Bahnfahrt":    nounParts("die", "Bus- und Bahnfahrt"),
		"sich freuen":               verbParts("sich freuen"),
		"jdn. anrufen":              phraseParts("jdn. anrufen"),
		"warten auf + Akk.":         phraseParts("warten auf + Akk."),
		"pünktlich":                 otherParts("pünktlich"),
	} {
		t.Run(line, func(t *testing.T) { checkParsed(t, []string{line}, []entryParts{want}, nil) })
	}
}

func TestParseListEntries_JoinsWrappedLines(t *testing.T) {
	for name, c := range map[string]struct {
		lines []string
		want  []entryParts
	}{
		"hyphenated word": {
			[]string{"die Sehenswür-", "digkeit, -en"},
			[]entryParts{nounParts("die", "Sehenswürdigkeit")},
		},
		"hyphen before und": {
			[]string{"die Bus-", "und Bahnfahrt"},
			[]entryParts{nounParts("die", "Bus- und Bahnfahrt")},
		},
		"conjugation on the next line": {
			[]string{"ein|steigen,", "er steigt ein, ist eingestiegen"},
			[]entryParts{verbParts("einsteigen")},
		},
		"open parenthesis, whatever the case of its rest": {
			[]string{"das Gepäck (Sg., kein", "Plural)", "der Koffer, -"},
			[]entryParts{nounParts("das", "Gepäck"), nounParts("der", "Koffer")},
		},
		"parenthesis over three lines": {
			[]string{"die Karte, -n (Kann ich", "mit Karte", "zahlen?)", "der Koffer, -"},
			[]entryParts{nounParts("die", "Karte"), nounParts("der", "Koffer")},
		},
		"alternative on the next line": {
			[]string{"er ist Mechaniker", "/ von Beruf"},
			[]entryParts{phraseParts("er ist Mechaniker / von Beruf")},
		},
		"alternative right after the slash": {
			[]string{"der Arzt", "/die Ärztin"},
			[]entryParts{nounParts("der", "Arzt"), nounParts("die", "Ärztin")},
		},
		"separable verb broken at its mark": {
			[]string{"ein|", "steigen"},
			[]entryParts{verbParts("einsteigen")},
		},
	} {
		t.Run(name, func(t *testing.T) { checkParsed(t, c.lines, c.want, nil) })
	}
}

func TestParseListEntries_KeepsCompleteEntriesApart(t *testing.T) {
	for name, c := range map[string]struct {
		lines []string
		want  []entryParts
	}{
		"a verb after a complete verb": {
			[]string{"ein|steigen, er steigt ein, ist eingestiegen", "aus|steigen"},
			[]entryParts{verbParts("einsteigen"), verbParts("aussteigen")},
		},
		"a noun after a slash": {
			[]string{"der Arzt /", "die Ärztin"},
			[]entryParts{nounParts("der", "Arzt"), nounParts("die", "Ärztin")},
		},
		"a noun after a comma": {
			[]string{"der Bahnhof,", "das Gleis, -e"},
			[]entryParts{nounParts("der", "Bahnhof"), nounParts("das", "Gleis")},
		},
		"a parenthesis that never closes": {
			[]string{"das Gepäck (Sg.", "der Bahnhof, ¨-e", "die Karte, -n", "das Gleis, -e"},
			[]entryParts{nounParts("das", "Gepäck"), nounParts("der", "Bahnhof"), nounParts("die", "Karte"), nounParts("das", "Gleis")},
		},
	} {
		t.Run(name, func(t *testing.T) { checkParsed(t, c.lines, c.want, nil) })
	}
}

func TestParseListEntries_DedupesByWord(t *testing.T) {
	checkParsed(t,
		[]string{"Am Strand", "der Strand, ¨-e", "die Welle, -n", "Am Strand", "der Strand, ¨-e", "Strand, ¨-e", "strand", "Strand"},
		[]entryParts{nounParts("der", "Strand"), nounParts("die", "Welle")},
		// A capitalised word on its own is a heading, and a heading read twice is kept once.
		[]string{"Am Strand", "Strand"})
}

func TestParseListEntries_SkipsSentencesAndGarbage(t *testing.T) {
	checkParsed(t, []string{
		"Ich weiß, er kommt morgen.",
		"Wir fahren morgen mit dem Zug nach Berlin",
		"Wie geht es dir?",
		"3 kleine Äpfel",
		"-e",
		"a)",
		"~~ ;:",
		"— 12 —",
		"sich freuen",
	}, []entryParts{verbParts("sich freuen")}, nil)
}

func TestParseListEntries_Headings(t *testing.T) {
	checkParsed(t,
		[]string{"WORTSCHATZ", "Lektion 3", "Am Bahnhof:", "der Bahnhof, ¨-e", "Verkehrsmittel", "Freund, -e", "Teil 2: Unterwegs"},
		[]entryParts{nounParts("der", "Bahnhof"), otherParts("Freund")},
		[]string{"WORTSCHATZ", "Lektion 3", "Am Bahnhof", "Verkehrsmittel", "Teil 2: Unterwegs"})
}

func TestParseListEntries_SplitsNounPairs(t *testing.T) {
	for name, c := range map[string]struct {
		lines []string
		want  []entryParts
	}{
		"masculine and feminine": {
			[]string{"der Lehrer, - / die Lehrerin, -nen"},
			[]entryParts{nounParts("der", "Lehrer"), nounParts("die", "Lehrerin")},
		},
		"a slash in brackets is not the pair's": {
			[]string{"der Mechaniker, - / die Mechanikerin, -nen (Kfz-Mechaniker/in)"},
			[]entryParts{nounParts("der", "Mechaniker"), nounParts("die", "Mechanikerin")},
		},
		"the pair wrapped after the slash": {
			[]string{"der Fußgänger, - /", "die Fußgängerin, -nen"},
			[]entryParts{nounParts("der", "Fußgänger"), nounParts("die", "Fußgängerin")},
		},
		"the pair wrapped before the slash": {
			[]string{"der Fußgänger, -", "/ die Fußgängerin, -nen"},
			[]entryParts{nounParts("der", "Fußgänger"), nounParts("die", "Fußgängerin")},
		},
		"both articles are one noun": {
			[]string{"der / die Angestellte, -n"},
			[]entryParts{nounParts("der/die", "Angestellte")},
		},
		"a phrase with a slash is one phrase": {
			[]string{"er ist Mechaniker / von Beruf"},
			[]entryParts{phraseParts("er ist Mechaniker / von Beruf")},
		},
	} {
		t.Run(name, func(t *testing.T) { checkParsed(t, c.lines, c.want, nil) })
	}
}

// ocrListPage is a page of a textbook's word list as OCR reads it.
var ocrListPage = []string{
	"Wichtige Wörter",
	"der Badeurlaub, -e",
	"die Sehenswürdigkeit, -en",
	"ein|steigen, er steigt ein, ist eingestiegen",
	"die Karte, -n (Kann ich mit Karte zahlen?)",
	"das Gepäck (Sg.)",
	"der/die Bekannte, -n",
	"eine Ausbildung machen",
	"er ist Mechaniker /",
	"von Beruf",
	"der Bahnhof, ¨-e",
	"das Gleis, -e",
}

// ocrTextPage is running text as OCR reads it.
var ocrTextPage = []string{
	"Am Wochenende fahren wir mit dem Zug nach Hamburg.",
	"Der Zug fährt schon um acht Uhr vom Hauptbahnhof ab.",
	"Unsere Fahrkarten haben wir gestern im Internet gekauft.",
	"In Hamburg besuchen wir zuerst den Hafen und das Rathaus.",
	"Am Abend essen wir in einem kleinen Restaurant am Wasser.",
	"Am Sonntag fahren wir müde, aber glücklich nach Hause.",
	"Am Montag beginnt dann wieder die Arbeit im Büro.",
	"Meine Kollegen fragen sicher, wie die Reise war.",
}

// ocrEntries is the first n lines of a word list without headings.
func ocrEntries(n int) []string {
	return []string{
		"der Bahnhof, ¨-e", "das Gleis, -e", "die Karte, -n", "der Zug, ¨-e", "die Fahrkarte, -n",
		"ab|fahren, er fährt ab, ist abgefahren", "pünktlich", "eine Fahrkarte kaufen",
	}[:n]
}

func joinTexts(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestDecidePhotoPath_Fixtures(t *testing.T) {
	headings := []string{"Am Bahnhof", "Im Zug", "Lektion 3", "WORTSCHATZ", "Verkehrsmittel", "Im Hotel"}
	handwriting := []string{
		"Wlr fahm m0rgen", "nach Bcrlin unol", "lch hab clie", "Karten sch0n",
		"gekautt. Kcmmst", "clu mit? Gruß", "cleine L1sa", "~ ,. ll1 rn",
	}
	infographic := []string{
		"72 %", "Umsatz 2023", "+12 % zum Vorjahr", "Quelle: Statista", "▲ 3,4 Mio.", "€ 1.299",
		"Q1 Q2 Q3 Q4", "Anteil in %", "n = 1.024",
	}
	professions := []string{
		"Berufe", "der Arzt, ¨-e / die Ärztin, -nen", "der Lehrer, - / die Lehrerin, -nen",
		"der Koch, ¨-e / die Köchin, -nen", "der Bäcker, - / die Bäckerin, -nen",
		"der Mechaniker, - / die Mechanikerin, -nen", "der Verkäufer, - / die Verkäuferin, -nen",
		"der Kellner, - / die Kellnerin, -nen", "er ist Mechaniker /", "von Beruf",
	}
	for name, c := range map[string]struct {
		lines []string
		conf  float64
		want  photoPath
	}{
		"word list":                 {ocrListPage, 85, pathList},
		"word list of noun pairs":   {professions, 85, pathList},
		"word list read poorly":     {ocrListPage, 60, pathVision},
		"list with a few sentences": {joinTexts(ocrEntries(7), ocrTextPage[:4]), 85, pathList}, // 7 of 11 lines are entries
		// 6 of 11 lines are entries (under 60%); the sentences make it running text.
		"list with too many sentences":    {joinTexts(ocrEntries(6), ocrTextPage[:5]), 85, pathText},
		"running text":                    {ocrTextPage, 88, pathText},
		"running text read poorly":        {ocrTextPage, 70, pathVision},
		"three lines":                     {[]string{"der Bahnhof", "das Gleis", "die Karte"}, 95, pathVision},
		"handwriting":                     {handwriting, 35, pathVision},
		"infographic":                     {infographic, 80, pathVision},
		"headings are not list lines":     {joinTexts(headings[:4], ocrEntries(7)), 85, pathVision},
		"headings do not thin out a list": {joinTexts(headings, ocrEntries(8)), 85, pathList}, // 8 of 14 lines with them
	} {
		t.Run(name, func(t *testing.T) {
			if got := decidePhotoPath(ocrInput(c.conf, c.lines...)); got != c.want {
				t.Errorf("path %q, want %q", got, c.want)
			}
		})
	}
}

func TestStatsOf_WeighsLinesByTheirWords(t *testing.T) {
	st := statsOf([]domain.OCRLine{
		{Text: "der Bahnhof", Conf: 90},                  // 2 words
		{Text: "eine Ausbildung machen heute", Conf: 60}, // 4 words
		{Text: "— 12 —", Conf: 10},                       // no letter: not a line
		{Text: "•  die\u00a0Karte ", Conf: 80},           // 2 words once the bullet is gone
	})
	// (90×2 + 60×4 + 80×2) / 8; the mean of the lines would be 76.7.
	if st.Lines != 3 || math.Abs(st.MeanConf-72.5) > 1e-9 {
		t.Errorf("stats %+v, want 3 lines at 72.5", st)
	}
	if st := statsOf(nil); st != (ocrStats{}) {
		t.Errorf("no lines: %+v", st)
	}
}

func TestOCRText_CutsAtLineEndsCountingRunes(t *testing.T) {
	lines := ocrInput(90, "Über den Fluss", "— 7 —", "führt eine  Brücke.", "Dahinter liegt der Bahnhof.")
	for name, c := range map[string]struct {
		lines    []domain.OCRLine
		maxChars int
		want     string
	}{
		// 14 + 1 + 18 runes, 36 bytes.
		"two lines exactly":    {lines, 33, "Über den Fluss\nführt eine Brücke."},
		"one rune short":       {lines, 32, "Über den Fluss"},
		"all of it":            {lines, maxOCRTextChars, "Über den Fluss\nführt eine Brücke.\nDahinter liegt der Bahnhof."},
		"first line too long":  {ocrInput(90, "Größenänderung der Straße"), 5, "Größe"},
		"no room at all":       {lines, 0, ""},
		"nothing with letters": {ocrInput(90, "— 7 —", "12"), 100, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ocrText(c.lines, c.maxChars); got != c.want {
				t.Errorf("text %q, want %q", got, c.want)
			}
		})
	}
}
