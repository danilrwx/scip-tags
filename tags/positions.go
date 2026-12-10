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

package tags

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// DefinitionRange maps a half-open range of byte columns to a definition.
type DefinitionRange struct {
	Start, End int
	Hash       string
	Target     Position
}

// Positions reads the definition ranges for one document. In a bytewise
// sorted tags file, its contiguous range can be located with seeks.
func Positions(input io.ReaderAt, size int64, source string) (map[int][]DefinitionRange, error) {
	if !validDocumentPath(source) {
		return nil, errors.New("provide a relative source path")
	}

	positions := make(map[int][]DefinitionRange)
	collect := func(line []byte, prefix string) {
		if prefix != positionTagPrefix {
			return
		}

		entry, ok := parsePositionTag(line, prefix, nil)
		if ok && entry.source.Path == source {
			row := entry.source.Line
			positions[row] = append(positions[row], DefinitionRange{
				Start: entry.source.Column, End: entry.endColumn, Hash: entry.hash, Target: entry.target,
			})
		}
	}

	reader := bufio.NewReader(io.NewSectionReader(input, 0, size))

	for {
		line, err := reader.ReadSlice('\n')
		if err != nil || !bytes.HasPrefix(line, []byte("!_TAG_")) {
			return positions, scanTags(io.NewSectionReader(input, 0, size), collect)
		}

		if bytes.HasPrefix(line, []byte("!_TAG_FILE_SORTED\t1\t")) {
			break
		}
	}

	prefix := []byte(positionTagPrefix + source + ":")

	offset, err := seekTagPrefix(input, size, prefix)
	if err != nil {
		return nil, err
	}

	reader.Reset(io.NewSectionReader(input, offset, size-offset))
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)

	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.HasPrefix(line, prefix) {
			break
		}

		collect(line, positionTagPrefix)
	}

	return positions, scanner.Err()
}

func seekTagPrefix(input io.ReaderAt, size int64, prefix []byte) (int64, error) {
	reader := bufio.NewReader(nil)

	var block [4096]byte

	// lo and hi are starts of lines, with EOF acting as a line after all
	// tags. Find the start of the line containing the midpoint.
	lo, hi := int64(0), size
	for lo < hi {
		start := lo + (hi-lo)/2
		for start > lo {
			base := max(lo, start-int64(len(block)))
			chunk := block[:start-base]

			if _, err := input.ReadAt(chunk, base); err != nil {
				return 0, err
			}

			if newline := bytes.LastIndexByte(chunk, '\n'); newline >= 0 {
				start = base + int64(newline) + 1
				break
			}

			start = base
		}

		reader.Reset(io.NewSectionReader(input, start, hi-start))

		line, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}

		if bytes.Compare(line, prefix) < 0 {
			lo = start + int64(len(line))
		} else {
			hi = start
		}
	}

	return lo, nil
}
