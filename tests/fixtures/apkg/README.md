# `.apkg` fixtures

Real exports from multiple Anki versions, used by the round-trip tests in CLAUDE.md §10.3.
Collect these early — per CLAUDE.md §10, they are the hardest test asset to produce later and
the format is where the unknown-unknowns live.

For each fixture, record here:

- **File name**
- **Anki version** that produced it (and OS, if it might matter)
- **Collection schema** — 11 (note types/decks as JSON blobs in `col`) or 18+ (real tables)
- **What it exercises** — e.g. cloze notes, media, non-ASCII filenames, FSRS data present,
  multiple note types, empty decks

| File | Anki version | Schema | Exercises |
|---|---|---|---|
| `mathematics-schema18.apkg` | recent Anki, modern zstd container (`meta` version 3) — exact version unconfirmed | 18 | Real notetypes/fields/templates/decks tables; a Basic-family note type plus a real Cloze note with content; 13 media files; the media protobuf list. Closes [#61](https://github.com/Jolls/deckshare/issues/61) for kind/css/qfmt/afmt/font/size/media/deck-kind. |
| `fixture-schema11.apkg` | 26.11 (official Python package, Windows), "Support older Anki versions", with scheduling | 11 | Everything in the list below, in the legacy container (JSON media index, nothing compressed). |
| `fixture-schema18.apkg` | same, modern format, with scheduling | 18 | The same collection in the modern container. |
| `fixture-schema18-no-scheduling.apkg` | same, modern format, without scheduling | 18 | No FSRS data, no history, no flags; the filtered deck arrives as an ordinary one. |
| `fixture-schema18.colpkg` | same, whole-collection export | 18 | `.colpkg`, including Anki's unused stock note types. |

The four `fixture-*` files ([#346](https://github.com/Jolls/deckshare/issues/346)) are one self-made
collection: a two-template note type with a right-to-left field, a sticky field, a non-default font,
the second field as sort field and browser-only templates; a cloze note type with a hint, a repeated
number, media and MathJax; `café.png`, `画像.png` and a sound; a deck description; nested tags; real
FSRS reviews (learning, review, lapse, a manual "set due date"); two suspended cards, one of them
reviewed; a buried card; two flagged cards; and a filtered deck holding two cards.
`internal/apkg/fixture_test.go` reads and round-trips all four. The script that made them isn't kept:
it uses Anki's AGPL package, which stays out of this repo (CLAUDE.md §2.8).

### Inspected but not committed

A real widely-distributed community geography deck (v53, exported ~2025-04) was read end to end
on 2026-08-07 to verify the format. **It is not in the repo and must not be**: it is
third-party deck content under its own licence, which is precisely the open question in
architecture.md §12. Findings are recorded in words in
[`docs/apkg-format.md`](../../../docs/apkg-format.md) under "What the one real export
confirmed", and the two real-world traps it exposed are now covered by synthetic regression
tests (`buildDowngradeStubPackage()`).

The committed fixtures are all self-made collections, so unlike the geography deck they carry no
third-party licensing question.

---

## Synthetic fixtures

The superseded TypeScript reader had a `synthetic.ts` that built packages to the description in
[`docs/apkg-format.md`](../../../docs/apkg-format.md) — schema 11 and schema 18 variants of the
same logical collection, plus adversarial cases (out-of-`ord`-order field/template arrays, a
filtered-deck card with `due`/`odue` far enough apart that reading the wrong column can't pass by
coincidence). It was removed with the rest of that implementation (architecture.md §1).

**Rebuild its equivalent in Go, as test-helper code inside [#58](https://github.com/Jolls/deckshare/issues/58)
(`.apkg` import), not as a standalone script producing committed binaries.** A synthetic fixture
is only as trustworthy as the spec it's built from; the real exports above are what test the format.
Synthetic ones are for the adversarial cases no real export will conveniently contain (malformed `ord`
arrays, `due`/`odue` far enough apart to catch a column mix-up), which is why they're parameterizable
Go code rather than a handful of static files. See `docs/apkg-format.md`'s
Fixtures section for what made the TS-era fixtures worth having and the two properties worth
keeping adversarial.

Correct `docs/apkg-format.md` in place wherever a new real export disagrees with it.
