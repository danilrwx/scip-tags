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
	"cmp"
	"slices"

	"github.com/scip-code/scip/bindings/go/scip"
)

func rankCTags(entries map[tag]struct{}, sources map[string][]string, indexes []*scip.Index, focus string) []tag {
	type namedLocation struct {
		name string
		location
	}

	type vote struct {
		source location
		target namedLocation
	}

	counts := make(map[string]int)
	result := make([]tag, 0, len(entries))

	for entry := range entries {
		counts[entry.name]++
		result = append(result, entry)
	}

	candidates := make(map[namedLocation]bool)

	for _, entry := range result {
		if counts[entry.name] > 1 {
			candidates[namedLocation{entry.name, entry.location}] = true
		}
	}

	total := make(map[namedLocation]int)
	focused := make(map[namedLocation]int)
	seen := make(map[vote]bool)

	if len(candidates) != 0 {
		visitSCIPSpans(sources, indexes, false, func(path string, row int, text string, span occurrenceSpan, _ string, flags int) {
			if flags != 0 || len(span.Targets) != 1 {
				return
			}

			target := namedLocation{text[span.Start:span.End], span.Targets[0]}
			use := vote{location{path, row, span.Start}, target}

			if !candidates[target] || seen[use] {
				return
			}

			seen[use] = true
			total[target]++

			if path == focus {
				focused[target]++
			}
		})
	}

	// Vim uses its current-file and static-tag priorities first. Within
	// each priority, the file order decides which equal name wins.
	slices.SortFunc(result, func(a, b tag) int {
		left, right := namedLocation{a.name, a.location}, namedLocation{b.name, b.location}

		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(focused[right], focused[left]),
			cmp.Compare(total[right], total[left]), cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column), cmp.Compare(localField(a), localField(b)))
	})

	return result
}
