-- Folder games, step 2: pairs is gone, and der · die · das became falling words scored in points.
-- The old articles records were "17/20" (nouns right out of a total) and cannot be compared with
-- points, so they go too; "Build the word" (assemble) starts with no records.
DELETE FROM game_records WHERE game IN ('pairs', 'articles');
