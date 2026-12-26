package apkg

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Jolls/deckshare/internal/media"
	"github.com/Jolls/deckshare/internal/render"
)

// latexRe matches the markup Anki renders to image files named "latex-" and a hash. A note never says which
// of them is its own, so a deck with any LaTeX keeps them all.
var latexRe = regexp.MustCompile(`(?i)\[(?:latex|\$\$?)\]`)

func hasLatex(texts ...string) bool { return slices.ContainsFunc(texts, latexRe.MatchString) }

// addMedia fills col.Media with the files the exported notes and note types use. files is each deck's
// media_refs: deck Anki id -> filename -> sha256. A deck can have refs to other decks' files, because an
// import gives every deck it touches a ref to every file in the package (importMedia). A name starting
// with "_" is always kept: that prefix marks a file used by templates, where a script or another file can
// refer to one in ways no scan finds. A file missing from the blob store is left out with a warning
// rather than failing the whole export.
//
// Names are per deck here but shared by the whole package, so where two decks hold different files under
// one name the later deck's is renamed, and renameMedia changes the references to it.
func addMedia(col *IrCollection, files map[int64]map[string]string, blobs *media.Store) error {
	types := make(map[int64]typeMedia, len(col.NoteTypes))
	for _, nt := range col.NoteTypes {
		types[nt.AnkiID] = readTypeMedia(nt)
	}
	notes := make(map[int64]IrNote, len(col.Notes))
	for _, n := range col.Notes {
		notes[n.AnkiID] = n
	}
	decksOf := make(map[int64][]int64, len(col.Notes)) // note -> the decks its cards are in
	notesIn := make(map[int64][]IrNote, len(col.Decks))
	for _, c := range col.Cards {
		if !slices.Contains(decksOf[c.NoteAnkiID], c.DeckAnkiID) {
			decksOf[c.NoteAnkiID] = append(decksOf[c.NoteAnkiID], c.DeckAnkiID)
			notesIn[c.DeckAnkiID] = append(notesIn[c.DeckAnkiID], notes[c.NoteAnkiID])
		}
	}

	shaOf := map[string]string{}                                  // name in the package -> sha256
	suffixes := make(map[int64]map[string]string, len(col.Decks)) // deck -> filename -> what was added to it
	renamed := false
	for _, d := range col.Decks {
		used := map[string]bool{}
		latex := false
		typeRead := map[int64]bool{}
		for _, n := range notesIn[d.AnkiID] {
			t := types[n.NoteTypeAnkiID]
			if !typeRead[n.NoteTypeAnkiID] {
				typeRead[n.NoteTypeAnkiID] = true
				maps.Copy(used, t.names)
				latex = latex || t.latex
			}
			t.addNote(used, n)
			latex = latex || hasLatex(n.Fields...)
		}
		suffixes[d.AnkiID] = map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(files[d.AnkiID])) {
			if !strings.HasPrefix(name, "_") && !used[name] && (!latex || !strings.HasPrefix(name, "latex-")) {
				continue
			}
			sha := files[d.AnkiID][name]
			i := slices.IndexFunc(nameSuffixes(sha), func(s string) bool {
				got, taken := shaOf[render.AddNameSuffix(name, s)]
				return !taken || got == sha
			})
			if i < 0 {
				return &MediaClashError{Name: name}
			}
			suffix := nameSuffixes(sha)[i]
			suffixes[d.AnkiID][name] = suffix
			renamed = renamed || suffix != ""
			packed := render.AddNameSuffix(name, suffix)
			if _, dup := shaOf[packed]; dup {
				continue
			}
			// Before a missing file is left out: its references need a name that isn't another file's.
			shaOf[packed] = sha

			f, err := blobs.Open(sha)
			if errors.Is(err, fs.ErrNotExist) {
				col.Warnings = append(col.Warnings, fmt.Sprintf("media: %q (%s) is missing from the media store; left out", name, sha))
				continue
			}
			if err != nil {
				return fmt.Errorf("apkg: opening media file %q: %w", name, err)
			}
			closeQuietly(f)
			col.Media = append(col.Media, IrMedia{
				Index: strconv.Itoa(len(col.Media)), Filename: packed, SHA256: sha,
				Open: func() (io.ReadCloser, error) { return blobs.Open(sha) },
			})
		}
	}
	if !renamed {
		return nil
	}
	return renameMedia(col, types, decksOf, suffixes)
}

// nameSuffixes is what to try adding to a file's name, in order. They come from its contents, so the same
// decks always export the same names.
func nameSuffixes(sha string) []string { return []string{"", "-" + sha[:8], "-" + sha} }

// renameMedia changes the references to every file addMedia renamed. A note type used from decks that need
// different names is split into one copy for each. What can't be done by renaming is a MediaClashError: a
// note whose cards are in two decks that disagree about a file it uses, or a template that builds a name
// from pieces (<img src="big_{{Image}}">).
func renameMedia(col *IrCollection, types map[int64]typeMedia, decksOf map[int64][]int64, suffixes map[int64]map[string]string) error {
	typeIndex := make(map[int64]int, len(col.NoteTypes))
	for i, nt := range col.NoteTypes {
		typeIndex[nt.AnkiID] = i
	}
	hasRenames := make(map[int64]bool, len(suffixes)) // deck -> whether any of its files was renamed
	for deck, bySuffix := range suffixes {
		for _, s := range bySuffix {
			hasRenames[deck] = hasRenames[deck] || s != ""
		}
	}

	// Each note's suffixes, and which copy of its note type it needs. A copy is identified by the
	// suffixes it applies; "" is the unchanged original. A note with nothing to rename has no suffixes.
	noteSuffixes := make([]map[string]string, len(col.Notes))
	noteCopy := make([]string, len(col.Notes))
	copies := make([]map[string]map[string]string, len(col.NoteTypes))
	for i, n := range col.Notes {
		t := typeIndex[n.NoteTypeAnkiID]
		forType := map[string]string{}
		if decks := decksOf[n.AnkiID]; slices.ContainsFunc(decks, func(d int64) bool { return hasRenames[d] }) {
			var err error
			if noteSuffixes[i], err = suffixesFor(types[n.NoteTypeAnkiID].used(n), decks, suffixes); err != nil {
				return err
			}
			var key strings.Builder
			for _, name := range slices.Sorted(maps.Keys(noteSuffixes[i])) {
				if types[n.NoteTypeAnkiID].names[name] {
					forType[name] = noteSuffixes[i][name]
					key.WriteString(name + "\x00" + forType[name] + "\x00")
				}
			}
			noteCopy[i] = key.String()
		}
		if copies[t] == nil {
			copies[t] = map[string]map[string]string{}
		}
		copies[t][noteCopy[i]] = forType
	}

	// The first copy, which is the original if any note still uses it, keeps the note type's id.
	usedIDs := make(map[int64]bool, len(col.NoteTypes))
	for _, nt := range col.NoteTypes {
		usedIDs[nt.AnkiID] = true
	}
	var noteTypes []IrNoteType
	var copyMedia []typeMedia // of each of noteTypes
	copyIndex := make([]map[string]int, len(col.NoteTypes))
	for t, nt := range col.NoteTypes {
		copyIndex[t] = map[string]int{}
		for i, key := range slices.Sorted(maps.Keys(copies[t])) {
			c := nt
			for i > 0 && usedIDs[c.AnkiID] {
				c.AnkiID++
			}
			usedIDs[c.AnkiID] = true
			suffix := lookup(copies[t][key])
			c.CSS = render.RenameMediaRefs(nt.CSS, suffix)
			c.Templates = slices.Clone(nt.Templates)
			for j := range c.Templates {
				tm := &c.Templates[j]
				for _, side := range []*string{&tm.Qfmt, &tm.Afmt, &tm.BrowserQfmt, &tm.BrowserAfmt} {
					*side = render.RenameMediaRefs(*side, suffix)
				}
			}
			copyIndex[t][key] = len(noteTypes)
			noteTypes = append(noteTypes, c)
			copyMedia = append(copyMedia, readTypeMedia(c))
		}
	}

	for i := range col.Notes {
		n := &col.Notes[i]
		c := copyIndex[typeIndex[n.NoteTypeAnkiID]][noteCopy[i]]
		n.NoteTypeAnkiID = noteTypes[c].AnkiID
		if len(noteSuffixes[i]) == 0 {
			continue
		}
		suffix := lookup(noteSuffixes[i])
		for j, v := range n.Fields {
			n.Fields[j] = render.RenameMediaRefs(v, suffix)
		}
		if stillNamed(copyMedia[c].used(*n), noteSuffixes[i]) == "" {
			continue
		}
		// A template can put a whole field in a reference: <img src="{{Image}}">.
		for j, v := range n.Fields {
			n.Fields[j] = render.RenameMediaRef(v, suffix)
		}
		if left := stillNamed(copyMedia[c].used(*n), noteSuffixes[i]); left != "" {
			return &MediaClashError{Name: left}
		}
	}
	col.NoteTypes = noteTypes
	return nil
}

// suffixesFor is what to add to each of the used files that was renamed in decks, the decks a note is in.
func suffixesFor(used map[string]bool, decks []int64, suffixes map[int64]map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		first := true
		for _, deck := range decks {
			suffix, ok := suffixes[deck][name]
			if !ok {
				continue
			}
			if !first && out[name] != suffix {
				return nil, &MediaClashError{Name: name}
			}
			first = false
			if suffix != "" {
				out[name] = suffix
			}
		}
	}
	return out, nil
}

func lookup(suffixes map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		s, ok := suffixes[name]
		return s, ok
	}
}

// stillNamed returns a file whose rename has not reached every reference in used, or "".
func stillNamed(used map[string]bool, suffixes map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(suffixes)) {
		if used[name] || !used[render.AddNameSuffix(name, suffixes[name])] {
			return name
		}
	}
	return ""
}

// typeMedia is what a note type could be referring to files by: the names in its templates and stylesheet,
// and the templates that build a name from a field (<img src="{{Image}}">), which have to be read again for
// each note. Finding them once per note type matters, since a deck can have tens of thousands of notes.
type typeMedia struct {
	names   map[string]bool
	perNote []render.Template
	fields  []IrField
	latex   bool
}

func readTypeMedia(nt IrNoteType) typeMedia {
	t := typeMedia{names: map[string]bool{}, fields: nt.Fields}
	for _, name := range render.MediaNamesIn(nt.CSS) {
		t.names[name] = true
	}
	for _, tmpl := range nt.Templates {
		for _, side := range []string{tmpl.Qfmt, tmpl.Afmt, tmpl.BrowserQfmt, tmpl.BrowserAfmt} {
			t.latex = t.latex || hasLatex(side)
			names := render.MediaNamesIn(side)
			for _, name := range names {
				t.names[name] = true
			}
			if slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "{{") }) {
				t.perNote = append(t.perNote, render.Template{Qfmt: side})
			}
		}
	}
	return t
}

// addNote adds the names that n, a note of this type, brings with it to used.
func (t typeMedia) addNote(used map[string]bool, n IrNote) {
	fields := make([]render.Field, len(n.Fields))
	for i, v := range n.Fields {
		fields[i].Value = v
		if i < len(t.fields) {
			fields[i].Name = t.fields[i].Name
		}
	}
	for _, name := range render.MediaFilenames(fields, t.perNote) {
		used[name] = true
	}
}

// used is every name n and its note type could be referring to a file by.
func (t typeMedia) used(n IrNote) map[string]bool {
	used := maps.Clone(t.names)
	t.addNote(used, n)
	return used
}
