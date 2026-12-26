package apkg

import (
	"errors"
	"strconv"
)

var (
	ErrNotAPackage       = errors.New("apkg: not a zip archive")
	ErrNoCollection      = errors.New("apkg: no collection member in package")
	ErrTooManyMembers    = errors.New("apkg: archive member count exceeds limit")
	ErrMemberTooLarge    = errors.New("apkg: archive member exceeds per-member size limit")
	ErrArchiveTooLarge   = errors.New("apkg: archive exceeds total decompressed size limit")
	ErrBadZstdFrame      = errors.New("apkg: malformed zstd frame header")
	ErrUnknownSchema     = errors.New("apkg: collection matches neither schema 11 nor schema 18")
	ErrCorruptCollection = errors.New("apkg: collection is missing a required table or column")
	ErrMediaIndex        = errors.New("apkg: malformed media index")
	ErrSchema18Config    = errors.New("apkg: schema-18 config blob did not decode to a usable value")
	ErrNoteTypeMismatch  = errors.New("apkg: existing note type has a different field count")
)

// MediaClashError means two exported decks hold different files under Name, and something refers to it
// in a way a rename can't follow, so writing the package would show the wrong file.
type MediaClashError struct{ Name string }

func (e *MediaClashError) Error() string {
	return "apkg: decks hold different files named " + strconv.Quote(e.Name) + " and a reference to it can't be renamed"
}
