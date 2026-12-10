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
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/danilrwx/scip-tags/gosource"
	"github.com/danilrwx/scip-tags/tags"
	"github.com/scip-code/scip/bindings/go/scip"
	"google.golang.org/protobuf/proto"
)

func readSCIP(path string) (*scip.Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	index := new(scip.Index)
	if err := proto.Unmarshal(data, index); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return index, nil
}

func scipRoot(index *scip.Index) (string, error) {
	root, err := url.Parse(index.GetMetadata().GetProjectRoot())
	if err != nil || root.Scheme != "file" || (root.Host != "" && root.Host != "localhost") ||
		root.User != nil || root.RawQuery != "" || root.Fragment != "" || !filepath.IsAbs(root.Path) {
		return "", fmt.Errorf("SCIP project root must be an absolute local file URL")
	}

	return filepath.Clean(root.Path), nil
}

// exportTags writes the tags of the indexes. Each index has a project root of
// its own, and a repository of several Go modules is indexed one module at a
// time: with root given, every index under it has its paths rewritten to start
// at root, so that one tags file covers them all. Without root, the indexes have
// to share theirs.
func exportTags(w io.Writer, root string, paths []string) error {
	return export(w, root, paths, "", false)
}

func export(w io.Writer, root string, paths []string, focus string, stock bool) error {
	var indexes []*scip.Index

	for _, path := range paths {
		index, err := readSCIP(path)
		if err != nil {
			return err
		}

		indexes = append(indexes, index)
	}

	if root == "" {
		for i, index := range indexes {
			project, err := scipRoot(index)
			if err != nil {
				return fmt.Errorf("%s: %w (or specify -root)", paths[i], err)
			}

			if root != "" && root != project {
				return fmt.Errorf("%s: SCIP project root differs from %s; give the root they share with -root", paths[i], root)
			}

			root = project
		}
	} else {
		absolute, err := filepath.Abs(root)
		if err != nil {
			return err
		}

		root = filepath.Clean(absolute)

		for i, index := range indexes {
			if err := rebase(index, root); err != nil {
				return fmt.Errorf("%s: %w", paths[i], err)
			}
		}
	}

	unify(indexes)

	tree, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()

	if stock {
		return tags.WriteCTags(w, tree.FS(), focus, indexes...)
	}

	// A use of what a dependency defines leads into its source in the module
	// cache, where Go keeps it already.
	cache := gosource.Default()
	elsewhere := func(symbol string) (string, int, int, bool) {
		place, ok := cache.Find(symbol)

		return place.Path, place.Line, place.Column, ok
	}

	return tags.WriteElsewhere(w, tree.FS(), elsewhere, indexes...)
}

// unify gives every module that one of the indexes defines one version in all of
// them. A module of the same repository is named by its commit where it is
// reached through go.work, and by "." where it is replaced by a local path;
// told apart, a use in one module would not lead to the definition in another.
func unify(indexes []*scip.Index) {
	if len(indexes) < 2 {
		return
	}

	defined := map[string]string{}

	for _, index := range indexes {
		for _, document := range index.GetDocuments() {
			for _, occurrence := range document.GetOccurrences() {
				if occurrence.GetSymbolRoles()&int32(scip.SymbolRole_Definition) == 0 {
					continue
				}

				if module, version, ok := symbolModule(occurrence.GetSymbol()); ok {
					if _, seen := defined[module]; !seen {
						defined[module] = version
					}
				}
			}
		}
	}

	rename := func(symbol string) string {
		module, version, ok := symbolModule(symbol)
		if !ok {
			return symbol
		}

		want, own := defined[module]
		if !own || want == version {
			return symbol
		}

		parts := strings.SplitN(symbol, " ", 5)
		parts[3] = want

		return strings.Join(parts, " ")
	}

	for _, index := range indexes {
		for _, document := range index.GetDocuments() {
			for _, occurrence := range document.GetOccurrences() {
				occurrence.Symbol = rename(occurrence.GetSymbol())
			}

			for _, info := range document.GetSymbols() {
				renameInfo(info, rename)
			}
		}

		for _, info := range index.GetExternalSymbols() {
			renameInfo(info, rename)
		}
	}
}

func renameInfo(info *scip.SymbolInformation, rename func(string) string) {
	info.Symbol = rename(info.GetSymbol())
	info.EnclosingSymbol = rename(info.GetEnclosingSymbol())

	for _, relation := range info.GetRelationships() {
		relation.Symbol = rename(relation.GetSymbol())
	}
}

// symbolModule is the package of a global symbol, "scheme manager name", and
// its version.
func symbolModule(symbol string) (module, version string, ok bool) {
	parts := strings.SplitN(symbol, " ", 5)
	if len(parts) != 5 || parts[0] == "local" {
		return "", "", false
	}

	return parts[0] + " " + parts[1] + " " + parts[2], parts[3], true
}

// rebase makes the paths of an index start at root, where the index's own
// project root is a directory under it. An index without a project root is
// taken to be at root already.
func rebase(index *scip.Index, root string) error {
	if index.GetMetadata().GetProjectRoot() == "" {
		return nil
	}

	project, err := scipRoot(index)
	if err != nil {
		return err
	}

	rel, err := filepath.Rel(root, project)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("SCIP project root %s is not under %s", project, root)
	}

	if rel == "." {
		return nil
	}

	prefix := filepath.ToSlash(rel) + "/"
	for _, document := range index.GetDocuments() {
		document.RelativePath = prefix + document.GetRelativePath()
	}

	return nil
}
