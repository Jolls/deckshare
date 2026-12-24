-- The daily streak and star (#336). Every query reads or writes only the caller's own rows.

-- Every distinct study day the user answered a card on, oldest first. Reads review_log alone, with
-- no join to cards or deck_access: these are the caller's own rows, and losing access to a deck or
-- deleting it must not erase the days it was studied on.
--
-- A skip scan, not SELECT DISTINCT: GET /decks runs this on every load, so it does one index probe
-- per study day (review_log_user_id_reviewed_at_idx) instead of reading the whole history. Each
-- probe starts 3 hours before the next day's rollover and re-checks the bucket, because a
-- daylight-saving change can put the rollover itself on an ambiguous local time. 1900-01-01 is the
-- seed, earlier than any review.
-- name: ListStudyDaysForUser :many
WITH RECURSIVE u AS (
    SELECT users.id, users.timezone AS tz, make_interval(hours => users.day_start_hour::int) AS h
    FROM users
    WHERE users.id = sqlc.arg(user_id)
), days AS (
    SELECT date '1900-01-01' AS day
    UNION ALL
    SELECT n.day
    FROM days d
    CROSS JOIN u
    CROSS JOIN LATERAL (
        SELECT ((rl.reviewed_at AT TIME ZONE u.tz) - u.h)::date AS day
        FROM review_log rl
        WHERE rl.user_id = u.id
          AND rl.reviewed_at >= (((d.day + 1)::timestamp + u.h) AT TIME ZONE u.tz) - interval '3 hours'
          AND ((rl.reviewed_at AT TIME ZONE u.tz) - u.h)::date > d.day
        ORDER BY rl.reviewed_at
        LIMIT 1
    ) n
)
SELECT days.day::date AS day
FROM days
WHERE days.day > date '1900-01-01'
ORDER BY days.day;

-- Study days from first_day on with at least one never-seen card answered here (star point 2).
-- anki_id IS NULL: imported days fill point 1 only. The reviewed_at bound is a loose one for the
-- index; the bucket comparison is the exact one.
-- name: ListNewCardDaysForUser :many
SELECT DISTINCT ((rl.reviewed_at AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date AS day
FROM users u
JOIN review_log rl ON rl.user_id = u.id
WHERE u.id = sqlc.arg(user_id)
  AND rl.state_before = 0
  AND rl.anki_id IS NULL
  AND rl.reviewed_at >= (sqlc.arg(first_day)::date::timestamp AT TIME ZONE u.timezone) - interval '1 day'
  AND ((rl.reviewed_at AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date >= sqlc.arg(first_day)::date;

-- name: ListStudyDayGoalsForUser :many
SELECT * FROM study_day_goals
WHERE user_id = sqlc.arg(user_id) AND study_day >= sqlc.arg(first_day)::date;

-- name: GetStudyDayGoals :one
SELECT * FROM study_day_goals
WHERE user_id = sqlc.arg(user_id) AND study_day = sqlc.arg(study_day);

-- The decks a goal check covers: those event_ids (one batch's applied grades) belong to, and deck_id
-- (the deck a card was just buried or suspended in) if it is set. Either way only a deck with an
-- answer inside the current study day -- a late grade for an earlier day must not earn today's
-- points. used_allowance is whether any of event_ids consumed the daily limit (never-seen or review-state, the same markers as
-- CountNewIntroducedToday/CountReviewedToday): a requeued Again/Hard card carries 1 or 3 and never
-- does.
-- name: ListDecksGradedToday :many
SELECT d.id AS deck_id, d.preset,
       COALESCE(bool_or(rl.state_before IN (0, 2) AND rl.id = ANY(sqlc.arg(event_ids)::uuid[])), false)::boolean AS used_allowance
FROM review_log rl
JOIN cards c        ON c.id = rl.card_id
JOIN decks d        ON d.id = c.deck_id
JOIN deck_access da ON da.deck_id = d.id AND da.user_id = sqlc.arg(user_id)
                   AND da.can_view AND da.can_study
WHERE rl.user_id = sqlc.arg(user_id)
  AND (rl.id = ANY(sqlc.arg(event_ids)::uuid[]) OR d.id = sqlc.narg(deck_id)::uuid)
  AND rl.reviewed_at >= sqlc.arg(study_day_start)::timestamptz
  AND rl.reviewed_at <  sqlc.arg(study_day_end)::timestamptz
GROUP BY d.id;

-- OR-merge: an earned point stays earned, and two concurrent batches each keep the other's.
-- name: UpsertStudyDayGoals :exec
INSERT INTO study_day_goals AS g (user_id, study_day, deck_finished, all_decks_finished, extra_studied)
VALUES (sqlc.arg(user_id), sqlc.arg(study_day), sqlc.arg(deck_finished), sqlc.arg(all_decks_finished),
        sqlc.arg(extra_studied))
ON CONFLICT (user_id, study_day) DO UPDATE
SET deck_finished      = g.deck_finished OR EXCLUDED.deck_finished,
    all_decks_finished = g.all_decks_finished OR EXCLUDED.all_decks_finished,
    extra_studied      = g.extra_studied OR EXCLUDED.extra_studied;
