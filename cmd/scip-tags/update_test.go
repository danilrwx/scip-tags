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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCachedGoIndexAcrossWorktrees(t *testing.T) {
	for _, name := range []string{"git", "scip-go"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is required for worktree integration", name)
		}
	}

	dir := t.TempDir()
	root := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")

	write := func(path, contents string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}
	git := func(args ...string) {
		t.Helper()

		cmd := exec.Command("git", args...)

		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	update := func(path string) *goUpdate {
		t.Helper()

		u, err := prepareGoUpdate(path)
		if err != nil {
			t.Fatal(err)
		}

		if err := u.run(); err != nil {
			t.Fatal(err)
		}

		return u
	}

	write(filepath.Join(root, "go.mod"), "module worktree.test/fixture\n\ngo 1.26.0\n")
	write(filepath.Join(root, "go.work"), "go 1.26.0\n\nuse .\n")
	write(filepath.Join(root, "a", "a.go"), "package a\nfunc Value() int { return 7 }\n")
	write(filepath.Join(root, "b", "b.go"), "package b\nimport \"worktree.test/fixture/a\"\nvar Public = a.Value()\n")
	write(filepath.Join(root, "b", "b_test.go"), "package b\nimport \"testing\"\nfunc TestPublic(t *testing.T) {}\n")
	write(filepath.Join(root, "c", "c.go"), "package c\nvar Independent = 1\n")
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "-qm", "initial")
	git("worktree", "add", "--detach", "-q", second)

	base := update(root)
	original := read(filepath.Join(root, "tags"))

	peer, err := prepareGoUpdate(second)
	if err != nil {
		t.Fatal(err)
	}

	ready, err := peer.readyTags()
	if err != nil || ready == "" || peer.fastKey != base.fastKey {
		t.Fatalf("identical tree has no shared ready tags: %q, %v", ready, err)
	}

	peer.indexer = filepath.Join(dir, "missing-indexer")
	if err := peer.run(); err != nil {
		t.Fatal(err)
	}

	if got := read(filepath.Join(second, "tags")); got != original {
		t.Fatal("worktree did not receive the shared tags")
	}

	write(filepath.Join(second, "tags"), "vim's local copy\n")
	write(filepath.Join(second, "a", "a.go"), "package a\n\nfunc Value() int { return 7 }\n")
	changed := update(second)

	changedTags := read(filepath.Join(second, "tags"))
	if !strings.Contains(changedTags, "Value\ta/a.go\t3;") ||
		!strings.Contains(changedTags, "__scip__:b/b.go:3:16\ta/a.go\t3;") {
		t.Fatalf("changed definition and its use should jump to line 3:\n%s", changedTags)
	}

	if read(ready) != original || read(filepath.Join(root, "tags")) != original {
		t.Fatal("an update in the second worktree changed the original tags")
	}

	if files, err := filepath.Glob(filepath.Join(second, ".scip-tags-*.work*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary workspace files leaked: %v, %v", files, err)
	}

	before, err := base.plan()
	if err != nil {
		t.Fatal(err)
	}

	after, err := changed.plan()
	if err != nil {
		t.Fatal(err)
	}

	if len(after.packages) != 3 || len(before.packages) != 3 ||
		before.packages[2].name != "worktree.test/fixture/c" || before.packages[2].key != after.packages[2].key {
		t.Fatalf("unrelated package lost its shared cache key: %v, %v", before.packages, after.packages)
	}

	write(filepath.Join(second, "c", "c.go"), "package c\nvar Independent = 2\n")

	failing, err := prepareGoUpdate(second)
	if err != nil {
		t.Fatal(err)
	}

	failing.indexer = filepath.Join(dir, "missing-indexer")
	if err := failing.run(); err == nil {
		t.Fatal("indexing with a missing executable succeeded")
	}

	if read(filepath.Join(second, "tags")) != changedTags {
		t.Fatal("an indexing failure replaced the active tags")
	}

	if err := runUpdate([]string{"-root", second, "-file", "b/b.go"}); err != nil {
		t.Fatal(err)
	}

	scoped := read(filepath.Join(second, "tags"))
	if !strings.Contains(scoped, "Value\ta/a.go\t3;") || !strings.Contains(scoped, "Public\tb/b.go\t3;") ||
		strings.Contains(scoped, "Independent\t") || strings.Contains(scoped, "TestPublic\t") || strings.Contains(scoped, "__scip__:") {
		t.Fatalf("focused update should emit only named tags for the reachable packages:\n%s", scoped)
	}

	navigation := filepath.Join(dir, "navigation.tags")
	if err := runUpdate([]string{"-root", second, "-file", "b/b.go", "-format", "tags", "-output", navigation}); err != nil {
		t.Fatal(err)
	}

	if index := read(navigation); !strings.Contains(index, "__scip__:b/b.go:3:16\ta/a.go\t3;") {
		t.Fatalf("navigation index lacks the expected definition: %s", index)
	}

	if read(filepath.Join(second, "tags")) != scoped {
		t.Fatal("separate output replaced the worktree tags")
	}
}
