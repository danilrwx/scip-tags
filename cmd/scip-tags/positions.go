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

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"

	"github.com/danilrwx/scip-tags/tags"
)

func runPositions(args []string) error {
	flags := flag.NewFlagSet("positions", flag.ContinueOnError)
	path := flags.String("tags", "tags", "tags file to read")
	sourceRoot := flags.String("root", "", "source root (default: directory containing the tags file)")
	source := flags.String("file", "", "source file relative to the source root")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if flags.NArg() != 0 {
		return errors.New("positions: unexpected positional arguments")
	}

	abs, err := filepath.Abs(*path)
	if err != nil {
		return err
	}

	input, err := os.Open(abs)
	if err != nil {
		return err
	}

	defer func() { _ = input.Close() }()

	info, err := input.Stat()
	if err != nil {
		return err
	}

	ranges, err := tags.Positions(input, info.Size(), *source)
	if err != nil {
		return err
	}

	lines := make(map[int][][6]any, len(ranges))

	root := filepath.Dir(abs)
	if *sourceRoot != "" {
		root, err = filepath.Abs(*sourceRoot)
		if err != nil {
			return err
		}
	}

	for row, entries := range ranges {
		for _, entry := range entries {
			target := entry.Target
			if !filepath.IsAbs(target.Path) {
				target.Path = filepath.Join(root, target.Path)
			}

			lines[row] = append(lines[row], [6]any{entry.Start, entry.End, entry.Hash, target.Path, target.Line, target.Column})
		}
	}

	return json.NewEncoder(os.Stdout).Encode(lines)
}
