-- +goose Up
-- #223: nothing hides a card from study any more, so a card suspended or buried today becomes active.
-- Dropping suspended also drops the partial index on it, which is rebuilt over every card.
ALTER TABLE user_card_state
    DROP COLUMN suspended,
    DROP COLUMN buried_until;

CREATE INDEX user_card_state_user_id_due_idx ON user_card_state (user_id, due);

-- +goose Down
DROP INDEX user_card_state_user_id_due_idx;

ALTER TABLE user_card_state
    ADD COLUMN suspended    boolean NOT NULL DEFAULT false,
    ADD COLUMN buried_until date;

CREATE INDEX user_card_state_user_id_due_idx
    ON user_card_state (user_id, due) WHERE NOT suspended;
