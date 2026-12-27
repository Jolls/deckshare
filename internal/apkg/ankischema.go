package apkg

import (
	"strconv"
	"strings"
)

// Anki's SQLite shapes and constants. No behaviour beyond decoding the JSON/protobuf blobs.

// Schema-11 queries. col.models / col.decks are JSON objects keyed by id-as-string.
const (
	sqlSelectCol11 = "SELECT crt, models, decks FROM col LIMIT 1"
)

// Schema-18 queries. Ordered by integer id only -- never ORDER BY name (schema-18 name columns
// declare COLLATE unicase and the driver may not be able to register it).
const (
	sqlSelectNotetypes18 = "SELECT id, name, config FROM notetypes ORDER BY id"
	sqlSelectFields18    = "SELECT ntid, ord, name, config FROM fields ORDER BY ntid, ord"
	sqlSelectTemplates18 = "SELECT ntid, ord, name, config FROM templates ORDER BY ntid, ord"
	sqlSelectDecks18     = "SELECT id, name, common, kind FROM decks ORDER BY id"
)

// Shared by both schemas.
const (
	sqlSelectNotes  = "SELECT id, guid, mid, mod, tags, flds, csum FROM notes ORDER BY id"
	sqlSelectCards  = "SELECT id, nid, did, ord, type, queue, due, ivl, factor, reps, lapses, odue, odid, flags, data FROM cards ORDER BY id"
	sqlSelectRevlog = "SELECT id, cid, ease, ivl, lastIvl, factor, time, type FROM revlog ORDER BY id"
)

// ankiModel11 is one entry of col.models (schema 11), keyed by id-as-string in the JSON object.
// ID uses ankiIntOrString, not a plain int64: some Anki export versions (observed 2026-08-18,
// a 2020-vintage AnkiWeb shared deck) write the body's own "id" field as a quoted string rather
// than a number, which a strict int64 field rejects outright.
type ankiModel11 struct {
	ID    ankiIntOrString  `json:"id"`
	Name  string           `json:"name"`
	Type  int              `json:"type"` // 0 standard, 1 cloze
	Sortf int32            `json:"sortf"`
	CSS   string           `json:"css"`
	Flds  []ankiField11    `json:"flds"`
	Tmpls []ankiTemplate11 `json:"tmpls"`
}

// ankiIntOrString decodes a JSON number or a quoted numeric string into an int64, and always
// encodes back out as a number -- matching what real Anki writes.
type ankiIntOrString int64

func (n ankiIntOrString) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatInt(int64(n), 10)), nil
}

func (n *ankiIntOrString) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*n = ankiIntOrString(v)
	return nil
}

type ankiField11 struct {
	Name   string `json:"name"`
	Ord    int32  `json:"ord"`
	Sticky bool   `json:"sticky"`
	RTL    bool   `json:"rtl"`
	Font   string `json:"font"`
	Size   int32  `json:"size"`
}

type ankiTemplate11 struct {
	Name  string `json:"name"`
	Ord   int32  `json:"ord"`
	Qfmt  string `json:"qfmt"`
	Afmt  string `json:"afmt"`
	Bqfmt string `json:"bqfmt"`
	Bafmt string `json:"bafmt"`
}

// ankiDeck11 is one entry of col.decks (schema 11), keyed by id-as-string in the JSON object.
// ID uses ankiIntOrString for the same reason as ankiModel11.ID: the same exporter that quotes
// the model's own "id" field quotes the deck's too.
type ankiDeck11 struct {
	ID   ankiIntOrString `json:"id"`
	Name string          `json:"name"` // "::"-separated
	Desc string          `json:"desc"`
	Dyn  int             `json:"dyn"` // 1 = filtered
}

// Anki cards.queue values.
const (
	ankiQueueNew         = 0
	ankiQueueLearning    = 1
	ankiQueueReview      = 2
	ankiQueueDayLearning = 3
	ankiQueuePreview     = 4
	ankiQueueSuspended   = -1
	ankiQueueSchedBuried = -2
	ankiQueueUserBuried  = -3
)

// Anki cards.type values.
const (
	ankiTypeNew        = 0
	ankiTypeLearning   = 1
	ankiTypeReview     = 2
	ankiTypeRelearning = 3
)

const ankiFlagMask = 0x7

// ankiDefaultFactor is the SM-2 ease Anki assigns a fresh card (2.5 x 1000). Export writes it on
// every card unconditionally: DeckShare stores no SM-2 ease, and cards.factor is a column any reader
// of our output will parse. It is never derived from, and never maps back to, FSRS difficulty
// (apkg-format.md, and dbwrite_test.go's TestImport_NeverWritesFactor in the other direction).
const ankiDefaultFactor = 2500

// epochSecondsThreshold is apkg-format.md's heuristic for disambiguating a held card's `due`:
// a value at or above this magnitude is an epoch-seconds instant, not a day count since crt.
const epochSecondsThreshold = 1_000_000_000

// ankiCardData is cards.data, a JSON object carrying FSRS state. Pointers so "absent" and "zero"
// are distinguishable. An unparseable or unrecognised data is treated as absent, never an error.
type ankiCardData struct {
	Pos *int32   `json:"pos"`
	S   *float64 `json:"s"`
	D   *float64 `json:"d"`
	DR  *float64 `json:"dr"`
}

// Schema-18 protobuf field numbers, each read off the bytes of a real export: #61's
// mathematics-schema18.apkg and #346's fixture-schema18.apkg (tests/fixtures/apkg/README.md). See
// docs/apkg-format.md's schema-18 sections for the decode walkthrough.
const (
	ntConfigKindField      uint32 = 1 // 0 standard, 1 cloze
	ntConfigSortFieldField uint32 = 2
	ntConfigCSSField       uint32 = 3
	fieldConfigStickyField uint32 = 1
	fieldConfigRTLField    uint32 = 2
	fieldConfigFontField   uint32 = 3
	fieldConfigSizeField   uint32 = 4
	tmplConfigQFmtField    uint32 = 1
	tmplConfigAFmtField    uint32 = 2
	tmplConfigBQFmtField   uint32 = 3 // the browser-only question and answer
	tmplConfigBAFmtField   uint32 = 4
	deckKindNormalField    uint32 = 1 // oneof: a non-filtered deck's settings, {1: deck_config id, 4: description}
	deckKindFilteredField  uint32 = 2 // oneof: a filtered deck's
	deckNormalDescField    uint32 = 4 // inside deckKindNormalField's message
	mediaEntryField        uint32 = 1
	mediaEntryNameField    uint32 = 1
)
