package domain

// OCRLine is a line of text that OCR (tesseract, run on our own server) read off a photo. Conf is
// the mean confidence of its words, 0-100.
type OCRLine struct {
	Text string
	Conf float64
}

// PhotoEntry is an entry of a word list read off a photo, as the text model corrected and
// translated it. Raw is the entry exactly as it was sent to the model.
type PhotoEntry struct {
	Raw string `json:"raw"`
	PhotoWord
}

// WordTranslation is a row of the shared translation cache (word_translation_cache): a word as the
// model corrected it and its translation into one native language, shared by all users. Key is
// the word's dedupe key: the word in lower case without its article and plural note.
type WordTranslation struct {
	Key         string
	Word        string
	Article     *string
	WordType    string
	Translation string
}

// AIUsage is what a model call cost in tokens.
type AIUsage struct {
	InputTokens  int
	OutputTokens int
}

// Total is all the tokens of the call.
func (u AIUsage) Total() int { return u.InputTokens + u.OutputTokens }
