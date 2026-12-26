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

// exportMedia picks the files (filename -> sha256) that the exported notes and note types use. The deck
// can have refs to other decks' files, because an import gives every deck it touches a ref to every file
// in the package (importMedia). A name starting with "_" is always kept: that prefix marks a file used
// by templates, where a script or another file can refer to one in ways no scan finds. A file missing
// from the blob store is left out with a warning rather than failing the whole export.
func exportMedia(files map[string]string, noteTypes []IrNoteType, notes []IrNote, blobs *media.Store) ([]IrMedia, []string, error) {
	used := usedMediaNames(noteTypes, notes)
	latex := slices.ContainsFunc(notes, func(n IrNote) bool { return hasLatex(n.Fields...) }) ||
		slices.ContainsFunc(noteTypes, func(nt IrNoteType) bool {
			return slices.ContainsFunc(nt.Templates, func(t IrTemplate) bool {
				return hasLatex(t.Qfmt, t.Afmt, t.BrowserQfmt, t.BrowserAfmt)
			})
		})
	var out []IrMedia
	var warnings []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasPrefix(name, "_") && !used[name] && (!latex || !strings.HasPrefix(name, "latex-")) {
			continue
		}
		sha := files[name]
		f, err := blobs.Open(sha)
		if errors.Is(err, fs.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("media: %q (%s) is missing from the media store; left out", name, sha))
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("apkg: opening media file %q: %w", name, err)
		}
		closeQuietly(f)
		out = append(out, IrMedia{
			Index: strconv.Itoa(len(out)), Filename: name, SHA256: sha,
			Open: func() (io.ReadCloser, error) { return blobs.Open(sha) },
		})
	}
	return out, warnings, nil
}

// usedMediaNames is every name the notes, templates and stylesheets could be referring to a file by.
func usedMediaNames(noteTypes []IrNoteType, notes []IrNote) map[string]bool {
	used := map[string]bool{}
	add := func(names []string) {
		for _, n := range names {
			used[n] = true
		}
	}
	// Only a template that builds a name from a field (<img src="{{Image}}">) needs reading again for
	// each note; the rest have the same names whatever the note says.
	perNote := make(map[int64][]render.Template, len(noteTypes))
	fieldsOf := make(map[int64][]IrField, len(noteTypes))
	for _, nt := range noteTypes {
		add(render.MediaNamesIn(nt.CSS))
		for _, t := range nt.Templates {
			for _, side := range []string{t.Qfmt, t.Afmt, t.BrowserQfmt, t.BrowserAfmt} {
				names := render.MediaNamesIn(side)
				add(names)
				if slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "{{") }) {
					perNote[nt.AnkiID] = append(perNote[nt.AnkiID], render.Template{Qfmt: side})
				}
			}
		}
		fieldsOf[nt.AnkiID] = nt.Fields
	}
	for _, n := range notes {
		fields := make([]render.Field, len(n.Fields))
		for i, v := range n.Fields {
			fields[i].Value = v
			if defs := fieldsOf[n.NoteTypeAnkiID]; i < len(defs) {
				fields[i].Name = defs[i].Name
			}
		}
		add(render.MediaFilenames(fields, perNote[n.NoteTypeAnkiID]))
	}
	return used
}
