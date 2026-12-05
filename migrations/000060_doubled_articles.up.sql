-- One-time cleanup: German words saved with their article twice ("das das Glück": photo import put
-- the article before a word the AI had already given with it) keep the first one. Only when a noun
-- follows, starting with a capital letter, so "der die das" (a card of the three articles) stays.
-- Idempotent: a fixed word no longer matches. The card's context keeps the same text as its card
-- (Add saves the word as both); a context with other text, a pasted text that may well start with
-- "Die die …", is never touched.
UPDATE contexts c
SET source_text = regexp_replace(c.source_text,
    '^([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as)(\s+([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as))+\s+(?=[A-ZÄÖÜ])', '\1 ')
WHERE c.language = 'de'
  AND c.source_text ~ '^([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as)(\s+([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as))+\s+(?=[A-ZÄÖÜ])'
  AND EXISTS (SELECT 1 FROM word_cards w WHERE w.context_id = c.id AND w.word = c.source_text);

UPDATE word_cards
SET word = regexp_replace(word,
    '^([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as)(\s+([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as))+\s+(?=[A-ZÄÖÜ])', '\1 ')
WHERE language = 'de'
  AND word ~ '^([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as)(\s+([Dd]er/die|[Dd]er|[Dd]ie|[Dd]as))+\s+(?=[A-ZÄÖÜ])';
