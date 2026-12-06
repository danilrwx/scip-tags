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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scip-code/scip/bindings/go/scip"
	"google.golang.org/protobuf/proto"
)

// module writes a Go file and an index of one definition in it, the way a
// module of a larger repository is indexed: with its own directory for the
// project root.
func module(t *testing.T, repo, dir, name string) string {
	t.Helper()

	src := filepath.Join(repo, dir)
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(src, "a.go"), []byte("package a\n\nfunc "+name+"() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	symbol := "scip-go gomod example.org/" + dir + " v1 `example.org/" + dir + "`/" + name + "()."
	index := &scip.Index{
		Metadata: &scip.Metadata{ProjectRoot: "file://" + src},
		Documents: []*scip.Document{{
			RelativePath: "a.go",
			Language:     "go",
			Occurrences:  []*scip.Occurrence{{Range: []int32{2, 5, 5 + int32(len(name))}, Symbol: symbol, SymbolRoles: int32(scip.SymbolRole_Definition)}},
			Symbols:      []*scip.SymbolInformation{{Symbol: symbol}},
		}},
	}

	data, err := proto.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), strings.ReplaceAll(dir, "/", "_")+".scip")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestModulesOfOneRepositoryMakeOneTagsFile(t *testing.T) {
	repo := t.TempDir()
	api := module(t, repo, "api", "Version")
	cli := module(t, repo, "src/cli", "Run")

	var out bytes.Buffer
	if err := exportTags(&out, repo, []string{api, cli}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"Version\tapi/a.go\t3;\"", "Run\tsrc/cli/a.go\t3;\""} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}

	// Without the root they share, two roots are refused and say how to go on.
	if err := exportTags(&bytes.Buffer{}, "", []string{api, cli}); err == nil || !strings.Contains(err.Error(), "-root") {
		t.Errorf("two roots without -root: %v", err)
	}

	// A root that is not above the index is refused.
	if err := exportTags(&bytes.Buffer{}, filepath.Join(repo, "api"), []string{cli}); err == nil || !strings.Contains(err.Error(), "is not under") {
		t.Errorf("a root beside the index: %v", err)
	}
}

// A module of the repository is named by its commit by those that reach it
// through go.work and by "." by one that replaces it with a local path. The
// tags of both lead to the one definition.
func TestAModuleUsedUnderAnotherVersionLeadsToItsDefinition(t *testing.T) {
	definition := "scip-go gomod example.org/api 2df9a4745da0 `example.org/api`/Version()."
	elsewhere := "scip-go gomod example.org/api . `example.org/api`/Version()."
	foreign := "scip-go gomod k8s.io/api v0.34.2 `k8s.io/api/core/v1`/Pod#"

	api := &scip.Index{Documents: []*scip.Document{{
		RelativePath: "a.go",
		Occurrences:  []*scip.Occurrence{{Range: []int32{2, 5, 12}, Symbol: definition, SymbolRoles: int32(scip.SymbolRole_Definition)}},
	}}}
	user := &scip.Index{Documents: []*scip.Document{{
		RelativePath: "b.go",
		Occurrences: []*scip.Occurrence{
			{Range: []int32{4, 2, 9}, Symbol: elsewhere},
			{Range: []int32{5, 2, 5}, Symbol: foreign},
			{Range: []int32{6, 2, 3}, Symbol: "local 7"},
		},
		Symbols: []*scip.SymbolInformation{{Symbol: elsewhere, Relationships: []*scip.Relationship{{Symbol: elsewhere}}}},
	}}}

	unify([]*scip.Index{api, user})

	got := user.Documents[0]
	if got.Occurrences[0].Symbol != definition || got.Symbols[0].Symbol != definition || got.Symbols[0].Relationships[0].Symbol != definition {
		t.Errorf("not unified: %q", got.Occurrences[0].Symbol)
	}

	// A module none of the indexes defines keeps its version, and a local symbol is left as it is.
	if got.Occurrences[1].Symbol != foreign || got.Occurrences[2].Symbol != "local 7" {
		t.Errorf("touched: %q %q", got.Occurrences[1].Symbol, got.Occurrences[2].Symbol)
	}
}
