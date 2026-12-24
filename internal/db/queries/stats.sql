-- The learner stats page (#261, docs/plans/261-learner-stats-page.md). Every query reads only the
-- caller's own user_card_state / review_log rows, restricted to decks the caller holds can_study
-- on -- no other user's data is reachable from here, so unlike progress.sql there is no
-- can_view_progress exception involved.

-- One row per (seen card) across the caller's can_study decks, for the Recall fold in Go. Same
-- columns as ListStudentCardStateForDeck (progress.sql), which Recall now must agree with.
-- name: ListStatsCardStateForUser :many
SELECT c.deck_id, ucs.stability, ucs.difficulty, ucs.state, ucs.last_review
FROM user_card_state ucs
JOIN cards c ON c.id = ucs.card_id
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(user_id)
                   AND da.can_view AND da.can_study
WHERE ucs.user_id = sqlc.arg(user_id)
  AND ucs.state <> 0
ORDER BY c.deck_id;

-- Pass rate 30d / Reviews 30d per deck: review-state answers only, the same predicates as the
-- reviewstats CTE in ListStudentProgressForDeck (progress.sql).
-- name: ListStatsReviewCountsForUser :many
SELECT c.deck_id,
       (count(*) FILTER (WHERE rl.rating > 1))::bigint AS pass_count,
       count(*)::bigint                                AS review_count
FROM review_log rl
JOIN cards c ON c.id = rl.card_id
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(user_id)
                   AND da.can_view AND da.can_study
WHERE rl.user_id = sqlc.arg(user_id)
  AND rl.state_before = 2
  AND rl.reviewed_at >= sqlc.arg(now)::timestamptz - make_interval(days => sqlc.arg(window_days)::int)
GROUP BY c.deck_id;

-- Overall per-day counts for the two charts, bucketed by the caller's own study day (users.timezone
-- and day_start_hour -- the same shift GetStudyDayWindow applies), from first_day onward. Days
-- with no reviews have no row; the handler zero-fills them.
-- name: ListStatsDailyReviewsForUser :many
SELECT ((rl.reviewed_at AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date AS day,
       count(*)::bigint                                AS review_count,
       (count(*) FILTER (WHERE rl.rating > 1))::bigint AS pass_count
FROM review_log rl
JOIN users u ON u.id = rl.user_id
JOIN cards c ON c.id = rl.card_id
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(user_id)
                   AND da.can_view AND da.can_study
WHERE rl.user_id = sqlc.arg(user_id)
  AND rl.state_before = 2
  AND ((rl.reviewed_at AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date >= sqlc.arg(first_day)::date
GROUP BY 1
ORDER BY 1;

-- The Cards table (#228): every card in the caller's can_study decks, counted exactly once.
-- Suspended wins over state. A never-answered card can still have a row (suspending, burying or
-- flagging it inserts one at state 0), so New is "no row or state 0", not "no row". A deck with no
-- cards has no row here; the handler fills in zeros.
-- name: ListStatsCardCountsForUser :many
SELECT c.deck_id,
       count(*) FILTER (WHERE NOT COALESCE(ucs.suspended, false) AND COALESCE(ucs.state, 0) = 0) AS new_count,
       count(*) FILTER (WHERE NOT COALESCE(ucs.suspended, false) AND ucs.state = 1)              AS learning_count,
       count(*) FILTER (WHERE NOT COALESCE(ucs.suspended, false) AND ucs.state = 2)              AS review_count,
       count(*) FILTER (WHERE NOT COALESCE(ucs.suspended, false) AND ucs.state = 3)              AS relearning_count,
       count(*) FILTER (WHERE COALESCE(ucs.suspended, false))                                    AS suspended_count
FROM cards c
JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(user_id)
                   AND da.can_view AND da.can_study
LEFT JOIN user_card_state ucs ON ucs.user_id = sqlc.arg(user_id) AND ucs.card_id = c.id
GROUP BY c.deck_id;

-- The Upcoming reviews chart (#228): already-answered cards by the study day they fall due, as an
-- offset from today's (0 = today, -1 = any earlier day). State 0 is excluded because its due is
-- only when the row was inserted, not a schedule.
--
-- Offsets, not dates, because buried_until is not the caller's local date: it is
-- (study_day_start + 24h)::date in the session timezone (user_card_state.sql), so it is only
-- comparable with study_day_start put through the same cast. A bury that is over is ignored, so
-- the card goes back to its due day. A card answered today counts from tomorrow at the earliest: the
-- queue never serves a card twice in one study day, however short its learning step (reviews.sql).
-- name: ListStatsDueForecastForUser :many
WITH offsets AS (
    SELECT ((ucs.due AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date
               - sqlc.arg(local_date)::date                                          AS due_offset,
           ucs.buried_until - (sqlc.arg(study_day_start)::timestamptz)::date         AS buried_offset,
           ucs.last_review >= sqlc.arg(study_day_start)::timestamptz                 AS answered_today
    FROM user_card_state ucs
    JOIN users u ON u.id = ucs.user_id
    JOIN cards c ON c.id = ucs.card_id
    JOIN deck_access da ON da.deck_id = c.deck_id AND da.user_id = sqlc.arg(user_id)
                       AND da.can_view AND da.can_study
    WHERE ucs.user_id = sqlc.arg(user_id)
      AND ucs.state <> 0
      AND NOT ucs.suspended
), days AS (
    SELECT GREATEST(due_offset,
                    CASE WHEN buried_offset > 0 THEN buried_offset ELSE -1 END,
                    CASE WHEN answered_today THEN 1 ELSE -1 END) AS day_offset
    FROM offsets
)
SELECT day_offset::int AS day_offset, count(*)::bigint AS due_count
FROM days
WHERE day_offset < sqlc.arg(window_days)::int
GROUP BY 1
ORDER BY 1;
