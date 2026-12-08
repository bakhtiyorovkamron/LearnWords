-- The admin's Telegram alert that the AI does not work (out of credit, a wrong or forbidden key) is
-- sent at most once an hour, also across restarts: the last one sent, per kind of alert.
CREATE TABLE ai_alerts (
    kind    TEXT        PRIMARY KEY, -- 'ai_unavailable'
    sent_at TIMESTAMPTZ NOT NULL
);

-- Every 15 minutes the cards of the last 7 days still without an example (the AI was unavailable
-- when they were saved) get one: this finds them without reading the whole table.
CREATE INDEX word_cards_without_example ON word_cards (created_at) WHERE example_sentence = '';
