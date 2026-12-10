// Copyright 2026 Daniil Antoshin
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package tags converts SCIP indexes to ctags-compatible tags.
package tags

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/scip-code/scip/bindings/go/scip"
)

type tag struct {
	name string
	location
	local      bool
	end        int
	hash       string
	symbolID   int
	flags      int
	unresolved bool
}

// Write emits sorted, ctags-compatible definitions and position tags. The
// source tree must match the indexes and is used to resolve document paths.
// Elsewhere finds where a symbol that none of the indexes defines is defined:
// an absolute path, a line from 1 and a byte column from 0. It answers false for
// a symbol it does not know.
type Elsewhere func(symbol string) (path string, line, column int, ok bool)

func Write(w io.Writer, tree fs.FS, indexes ...*scip.Index) error {
	return WriteElsewhere(w, tree, nil, indexes...)
}

// WriteElsewhere is Write, with a use of a symbol defined outside the indexes,
// in a dependency, leading to where elsewhere says it is.
func WriteElsewhere(w io.Writer, tree fs.FS, elsewhere Elsewhere, indexes ...*scip.Index) error {
	return write(w, tree, elsewhere, false, "", indexes)
}

// WriteCTags emits only named definitions for Vim's built-in tag lookup.
// If focus is set, references from that relative source path rank first.
func WriteCTags(w io.Writer, tree fs.FS, focus string, indexes ...*scip.Index) error {
	return write(w, tree, nil, true, focus, indexes)
}

func write(w io.Writer, tree fs.FS, elsewhere Elsewhere, stock bool, focus string, indexes []*scip.Index) error {
	entries := make(map[tag]struct{})
	sources := make(map[string][]string)

	for _, index := range indexes {
		for _, doc := range index.GetDocuments() {
			path := doc.GetRelativePath()
			// Some indexers include generated files outside the project root.
			if path == ".." || strings.HasPrefix(path, "../") {
				continue
			}

			if !validDocumentPath(path) {
				return fmt.Errorf("unsupported SCIP document path %q", path)
			}

			lines := sources[path]
			if lines == nil {
				data, err := fs.ReadFile(tree, path)
				if err != nil {
					return fmt.Errorf("read SCIP document %q: %w", path, err)
				}

				if !utf8.Valid(data) {
					return fmt.Errorf("%s: source is not UTF-8", path)
				}

				lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
				sources[path] = lines
			}

			for _, occ := range doc.GetOccurrences() {
				if !isDefinition(occ) {
					continue
				}

				source, ok := occ.SourceRange()
				if !ok {
					continue
				}

				start, startOK := byteOffset(lines, source.Start, doc.GetPositionEncoding())

				end, endOK := byteOffset(lines, source.End, doc.GetPositionEncoding())
				if !startOK || !endOK || source.End.Line < source.Start.Line {
					continue
				}

				name := ""

				if source.End.Line == source.Start.Line {
					if end <= start {
						continue
					}

					name = strings.TrimSpace(lines[source.Start.Line][start:end])
				} else if symbol, err := scip.ParseSymbol(occ.GetSymbol()); err == nil && len(symbol.Descriptors) > 0 {
					name = symbol.Descriptors[len(symbol.Descriptors)-1].Name
				}

				if name == "" || strings.ContainsRune(name, '\\') || strings.ContainsFunc(name, unicode.IsControl) {
					continue
				}

				entries[tag{
					name: name, location: location{path, int(source.Start.Line) + 1, start},
					local: strings.HasPrefix(occ.GetSymbol(), "local "),
				}] = struct{}{}
			}
		}
	}

	if len(entries) == 0 {
		return fmt.Errorf("no definitions in SCIP documents")
	}

	if stock {
		return writeTagFile(w, rankCTags(entries, sources, indexes, focus), true)
	}

	var (
		lastPath, lineHash string
		lastLine           int
	)

	symbolIDs := make(map[string]int)

	type found struct {
		place location
		ok    bool
	}

	outside := make(map[string]found)
	findOutside := func(symbol string) (location, bool) {
		if elsewhere == nil || symbol == "" || strings.HasPrefix(symbol, "local ") || strings.Contains(symbol, "\x00") {
			return location{}, false
		}

		if known, ok := outside[symbol]; ok {
			return known.place, known.ok
		}

		path, line, column, ok := elsewhere(symbol)
		ok = ok && filepath.IsAbs(path) && !strings.ContainsFunc(path, func(r rune) bool { return r == '\t' || unicode.IsControl(r) })
		outside[symbol] = found{location{path, line, column}, ok}

		return location{path, line, column}, ok
	}

	visitSCIPSpans(sources, indexes, true, func(path string, line int, text string, span occurrenceSpan, symbol string, flags int) {
		id := symbolIDs[symbol]
		if id == 0 {
			id = len(symbolIDs) + 1
			symbolIDs[symbol] = id
		}

		if path != lastPath || line != lastLine {
			lastPath, lastLine, lineHash = path, line, sourceHash(text)
		}

		entry := tag{end: span.End + 1, hash: lineHash, symbolID: id, flags: flags}
		if len(span.Targets) == 0 {
			if place, ok := findOutside(symbol); ok {
				span.Targets = []location{place}
			}
		}

		if len(span.Targets) == 0 {
			entry.name = fmt.Sprintf("%s%s:%d:%d", referenceTagPrefix, path, line, span.Start+1)
			entry.location = location{path, line, span.Start}
			entry.unresolved = true
			entries[entry] = struct{}{}

			return
		}

		entry.name = fmt.Sprintf("%s%s:%d:%d", positionTagPrefix, path, line, span.Start+1)
		for _, target := range span.Targets {
			entry.location = target
			entries[entry] = struct{}{}
		}
	})

	tags := make([]tag, 0, len(entries))
	for entry := range entries {
		tags = append(tags, entry)
	}

	slices.SortFunc(tags, func(a, b tag) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(a.end, b.end),
			cmp.Compare(a.symbolID, b.symbolID),
			cmp.Compare(a.flags, b.flags),
			cmp.Compare(localField(a), localField(b)))
	})

	return writeTagFile(w, tags, false)
}

func writeTagFile(w io.Writer, tags []tag, stock bool) error {
	out := bufio.NewWriter(w)
	fmt.Fprintln(out, "!_TAG_FILE_FORMAT\t2\t/extended format/")
	fmt.Fprintln(out, "!_TAG_FILE_SORTED\t1\t/bytewise sorted/")
	fmt.Fprintln(out, "!_TAG_PROGRAM_NAME\tscip-tags\t//")
	// Editors can distinguish replacements with the same size and timestamp.
	if !stock {
		fmt.Fprintf(out, "!_TAG_SCIP_GENERATION\t%s\t//\n", rand.Text())
	}

	for _, entry := range tags {
		if stock {
			fmt.Fprintf(out, "%s\t%s\t%d;\"%s\n", entry.name, entry.Path, entry.Line, localField(entry))
			continue
		}

		if entry.unresolved {
			fmt.Fprintf(out, "%s\t%s\t%d;\"\tsymbol:%d", entry.name, entry.Path, entry.Line, entry.symbolID)
		} else {
			fmt.Fprintf(out, "%s\t%s\t%d;\"\tcolumn:%d%s", entry.name, entry.Path, entry.Line, entry.Column+1, localField(entry))
		}

		if entry.end > 0 {
			fmt.Fprintf(out, "\tend:%d\tsourcehash:%s", entry.end, entry.hash)

			if !entry.unresolved {
				fmt.Fprintf(out, "\tsymbol:%d", entry.symbolID)
			}

			if entry.flags != 0 {
				fmt.Fprintf(out, "\tflags:%d", entry.flags)
			}
		}

		fmt.Fprintln(out)
	}

	return out.Flush()
}

func validDocumentPath(path string) bool {
	return fs.ValidPath(path) && path != "." && !strings.ContainsRune(path, '\\') &&
		!strings.ContainsFunc(path, unicode.IsControl)
}

func sourceHash(text string) string {
	hash := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", hash[:6])
}

func localField(entry tag) string {
	if entry.local {
		return "\tfile:"
	}

	return ""
}
