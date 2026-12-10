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
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPositionsReadsOneFileFromSortedAndUnsortedTags(t *testing.T) {
	dependency := filepath.ToSlash(filepath.Join(t.TempDir(), "dependency.go"))
	before := strings.Repeat("A", 33<<10) + "\tfile.go\t1;\"\n"
	first := fmt.Sprintf("__scip__:a.go:1:2\t%s\t3;\"\tcolumn:4\tend:8\tsourcehash:123456abcdef\tsymbol:1\n", dependency)
	sibling := "__scip__:a.go:stream:1:2\ta.go\t99;\"\tcolumn:1\tend:8\tsourcehash:123456abcdef\tsymbol:2\n"
	last := "__scip__:z.go:2:5\ta.go\t9;\"\tcolumn:1\tend:8\tsourcehash:123456abcdef\tsymbol:3"
	want := map[int][]DefinitionRange{1: {{Start: 2, End: 8, Hash: "123456abcdef", Target: Position{dependency, 3, 4}}}}

	for name, input := range map[string]string{
		"sorted":   "!_TAG_FILE_SORTED\t1\t//\n" + before + first + sibling + last,
		"unsorted": "!_TAG_FILE_SORTED\t0\t//\n" + before + sibling + first + last,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Positions(strings.NewReader(input), int64(len(input)), "a.go")
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("positions = %#v, %v; want %#v", got, err, want)
			}

			got, err = Positions(strings.NewReader(input), int64(len(input)), "z.go")
			if err != nil || len(got[2]) != 1 || got[2][0].Target.Line != 9 {
				t.Fatalf("position on the last line = %#v, %v", got, err)
			}

			got, err = Positions(strings.NewReader(input), int64(len(input)), "none.go")
			if err != nil || len(got) != 0 {
				t.Fatalf("missing source = %#v, %v", got, err)
			}
		})
	}
}
