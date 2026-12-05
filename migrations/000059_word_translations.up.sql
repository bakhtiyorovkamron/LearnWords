-- The shared translation cache of the OCR-first photo reading (feature photo_ocr): a word as the
-- model corrected it (never the raw OCR text) and its translation into one native language, for
-- all users. word_key is the word in lower case without its article and plural note; hits counts
-- the photos that took the translation from here instead of the model. Not word_translations:
-- that name is taken by the per-card translations of migration 000018.
CREATE TABLE word_translation_cache (
  lang TEXT NOT NULL, native TEXT NOT NULL, word_key TEXT NOT NULL,
  word TEXT NOT NULL, article TEXT NULL, word_type TEXT NOT NULL, translation TEXT NOT NULL,
  hits INTEGER NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (lang, native, word_key));
