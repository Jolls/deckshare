package http

import (
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
)

// deckTreeRow is one line of the decks list, which shows Anki's Parent::Child names as a tree (#230).
type deckTreeRow struct {
	Deck  *db.ListDecksForUserRow // nil for a heading: a parent that isn't on the user's list
	Label string                  // the last part of the name
	Depth int
}

// deckTree lays decks out as an indented tree, adding a heading for each missing parent. It relies on
// ListDecksForUser's order: one owner's decks together, a parent right before its children. Decks nest
// only under the same owner's, since names are unique per owner. Display only: nothing here affects
// what a deck's Study button serves.
func deckTree(decks []db.ListDecksForUserRow) []deckTreeRow {
	rows := make([]deckTreeRow, 0, len(decks))
	var path []string // the previous row's name, split
	var owner pgtype.UUID
	for i := range decks {
		d := &decks[i]
		parts := strings.Split(d.Name, "::")
		last := len(parts) - 1
		if slices.Contains(parts, "") {
			// A blank part has nothing to show, so the deck is listed flat. path stays: the decks after
			// it still belong to the parent before it.
			rows = append(rows, deckTreeRow{Deck: d, Label: d.Name})
			continue
		}
		if d.OwnerID != owner {
			path, owner = nil, d.OwnerID
		}
		shared := 0
		for shared < last && shared < len(path) && parts[shared] == path[shared] {
			shared++
		}
		for depth := shared; depth < last; depth++ {
			rows = append(rows, deckTreeRow{Label: parts[depth], Depth: depth})
		}
		rows = append(rows, deckTreeRow{Deck: d, Label: parts[last], Depth: last})
		path = parts
	}
	return rows
}
