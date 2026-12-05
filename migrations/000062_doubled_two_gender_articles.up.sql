-- One-time cleanup: a noun of two genders hit by both of the old bugs. Photo import put the
-- article before a word that already had it ("der/die" + "der/die Bekannte"), and saving then
-- split the word at every "/", so it was stored as "der / die der / die Bekannte" (or
-- "der / die die Bekannte", "der der / die Bekannte"); 000060 and 000061 do not match those.
-- First the first group of articles is kept, as 000060 keeps the first article ("der / die
-- Bekannte"); then its articles are joined, as 000061 does ("der/die Bekannte"). Only German cards,
-- only when a noun follows, starting with a capital letter. Idempotent: a fixed word no longer
-- matches. The card's context keeps the text as it was typed: it is not shown for a saved word.
UPDATE word_cards
SET word = regexp_replace(word,
    '^(([Dd]er|[Dd]ie|[Dd]as)(\s*/\s*([Dd]er|[Dd]ie|[Dd]as))*)(\s+([Dd]er|[Dd]ie|[Dd]as)(\s*/\s*([Dd]er|[Dd]ie|[Dd]as))*)+\s+(?=[A-ZÄÖÜ])', '\1 ')
WHERE language = 'de'
  AND word ~ '^(([Dd]er|[Dd]ie|[Dd]as)(\s*/\s*([Dd]er|[Dd]ie|[Dd]as))*)(\s+([Dd]er|[Dd]ie|[Dd]as)(\s*/\s*([Dd]er|[Dd]ie|[Dd]as))*)+\s+(?=[A-ZÄÖÜ])';

UPDATE word_cards
SET word = regexp_replace(word,
    '(^| / )([Dd]er|[Dd]ie|[Dd]as) / ([Dd]er|[Dd]ie|[Dd]as) (?=[A-ZÄÖÜ])', '\1\2/\3 ', 'g')
WHERE language = 'de'
  AND word ~ '(^| / )([Dd]er|[Dd]ie|[Dd]as) / ([Dd]er|[Dd]ie|[Dd]as) (?=[A-ZÄÖÜ])';
