-- +goose Up
-- #349: AI import used to store a tag of several words with its spaces, which the note form, bulk tag
-- actions, tag filter and .apkg export all read as separate tags. Rewrites those tags the way AI
-- import now stores them (joinTagWords): words joined with an underscore, blanks and repeats dropped,
-- order kept. The characters listed after \s are the ones it misses that Go's strings.Fields splits on:
-- U+0085 and the non-breaking spaces.
UPDATE notes n
SET tags = ARRAY(
    SELECT joined.tag
    FROM (SELECT replace(btrim(regexp_replace(t.tag, '[\s\u0085\u00a0\u2007\u202f]+', ' ', 'g')), ' ', '_') AS tag, t.pos
          FROM unnest(n.tags) WITH ORDINALITY AS t(tag, pos)) AS joined
    WHERE joined.tag <> ''
    GROUP BY joined.tag
    ORDER BY min(joined.pos)
)
WHERE EXISTS (SELECT 1 FROM unnest(n.tags) AS t(tag) WHERE t.tag ~ '[\s\u0085\u00a0\u2007\u202f]');

-- +goose Down
-- Irreversible by design: a joined tag can't be told apart from one typed with an underscore.
SELECT 1;
