-- +goose Up
-- #336: the daily star's points 3-5, one row per (user, study day) that earned at least one of
-- them. They depend on what was left to study at that moment, which review_log cannot
-- reconstruct, so the grade path records them as they are earned. Points 1-2 and the streak itself
-- are derived from review_log and have no column here. A point only ever goes false -> true
-- (UpsertStudyDayGoals, streak.sql).
CREATE TABLE study_day_goals (
    user_id            uuid    NOT NULL REFERENCES users (id) ON DELETE RESTRICT,  -- #51: §0.3
    study_day          date    NOT NULL,  -- the user's own local study day when it was earned
    deck_finished      boolean NOT NULL DEFAULT false,
    all_decks_finished boolean NOT NULL DEFAULT false,
    extra_studied      boolean NOT NULL DEFAULT false,

    PRIMARY KEY (user_id, study_day)
);

-- #336: a missed Saturday or Sunday neither breaks the streak nor uses a save.
ALTER TABLE users ADD COLUMN weekends_off boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE users DROP COLUMN weekends_off;
DROP TABLE study_day_goals;
