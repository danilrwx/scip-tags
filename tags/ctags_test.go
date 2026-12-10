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
	"bytes"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/scip-code/scip/bindings/go/scip"
)

func TestCTagsRanksHomonymsForStockVim(t *testing.T) {
	const definition = int32(scip.SymbolRole_Definition)

	const (
		worker  = "scip go test v1 Worker#Label()."
		manager = "scip go test v1 Manager#Label()."
	)

	index := &scip.Index{Documents: []*scip.Document{
		{RelativePath: "a.go", Occurrences: []*scip.Occurrence{{Range: []int32{0, 0, 5}, Symbol: worker, SymbolRoles: definition}}},
		{RelativePath: "b.go", Occurrences: []*scip.Occurrence{{Range: []int32{0, 0, 5}, Symbol: manager, SymbolRoles: definition}}},
		{RelativePath: "opening.go", Occurrences: []*scip.Occurrence{{Range: []int32{0, 0, 5}, Symbol: worker}}},
		{RelativePath: "elsewhere.go", Occurrences: []*scip.Occurrence{
			{Range: []int32{0, 0, 5}, Symbol: manager},
			{Range: []int32{1, 0, 5}, Symbol: manager},
		}},
	}}
	tree := fstest.MapFS{
		"a.go":         {Data: []byte("Label()\n")},
		"b.go":         {Data: []byte("Label()\n")},
		"opening.go":   {Data: []byte("Label()\n")},
		"elsewhere.go": {Data: []byte("Label()\nLabel()\n")},
	}

	for _, test := range []struct{ focus, first string }{{"", "b.go"}, {"opening.go", "a.go"}} {
		var out bytes.Buffer
		if err := WriteCTags(&out, tree, test.focus, index, index); err != nil {
			t.Fatal(err)
		}

		data := out.String()
		if strings.Count(data, "\nLabel\t") != 2 || strings.Contains(data, "__scip__:") {
			t.Fatalf("expected two named definitions only:\n%s", data)
		}

		first := strings.Index(data, "\nLabel\t")
		if !strings.HasPrefix(data[first:], "\nLabel\t"+test.first+"\t1;") {
			t.Fatalf("focus %q should rank %s first:\n%s", test.focus, test.first, data)
		}
	}
}
