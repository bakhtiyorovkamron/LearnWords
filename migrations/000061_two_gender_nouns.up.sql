-- One-time cleanup: a noun of two genders saved as "der/die Bekannte" was split as if "der" and
-- "die Bekannte" were two spellings and stored as "der / die Bekannte" (and in training read as
-- the word "der"). The articles are joined again, also inside variants ("der / die Bekannte /
-- der / die Verwandte" → "der/die Bekannte / der/die Verwandte"). Only when a noun follows,
-- starting with a capital letter. Idempotent: a joined word no longer matches.
UPDATE word_cards
SET word = regexp_replace(word,
    '(^| / )([Dd]er|[Dd]ie|[Dd]as) / ([Dd]er|[Dd]ie|[Dd]as) (?=[A-ZÄÖÜ])', '\1\2/\3 ', 'g')
WHERE language = 'de'
  AND word ~ '(^| / )([Dd]er|[Dd]ie|[Dd]as) / ([Dd]er|[Dd]ie|[Dd]as) (?=[A-ZÄÖÜ])';
