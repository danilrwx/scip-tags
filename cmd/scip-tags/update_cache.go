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
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/scip-code/scip/bindings/go/scip"
	"google.golang.org/protobuf/proto"
)

func (u *goUpdate) run() error {
	tagsFile := u.output
	if tagsFile == "" {
		tagsFile = filepath.Join(u.root, "tags")
	}

	if u.fastKey != "" {
		ready, err := u.readyTags()
		if err != nil {
			return err
		}

		if ready != "" && u.cleanTreeKey() == u.fastKey {
			fmt.Fprintln(os.Stderr, "scip-tags: reused tags for this Git tree")
			return copyTags(ready, tagsFile)
		}
	}

	restoreWorkspace, err := u.isolateWorkspace()
	if err != nil {
		return err
	}
	defer restoreWorkspace()

	plan, err := u.plan()
	if err != nil {
		return err
	}

	rendered := filepath.Join(u.state, "tags", plan.key)
	if exists, err := cachedFile(rendered); err != nil {
		return err
	} else if exists {
		fmt.Fprintln(os.Stderr, "scip-tags: reused tags for these Go packages")
		return u.publish(plan, rendered, tagsFile)
	}

	for _, dir := range []string{"packages", "tags"} {
		if err := os.MkdirAll(filepath.Join(u.state, dir), 0o700); err != nil {
			return err
		}
	}

	staging, err := os.MkdirTemp(u.state, ".update-")
	if err != nil {
		return err
	}

	defer func() { _ = os.RemoveAll(staging) }()

	missing := map[string][]packageIndex{}
	paths := make([]string, 0, len(plan.packages))

	count, incomplete := 0, 0
	for _, pkg := range plan.packages {
		if pkg.incomplete {
			incomplete++
		}

		path := u.packagePath(pkg)
		switch exists, err := cachedFile(path); {
		case err != nil:
			return err
		case exists:
			count++
		default:
			missing[pkg.moduleDir] = append(missing[pkg.moduleDir], pkg)
			path = filepath.Join(staging, pkg.key)
		}

		paths = append(paths, path)
	}

	fmt.Fprintf(os.Stderr, "scip-tags: reused %d/%d Go package indexes\n", count, len(plan.packages))

	if incomplete > 0 {
		fmt.Fprintf(os.Stderr, "scip-tags: indexing available sources for %d packages without Go build IDs\n", incomplete)
	}

	for moduleDir, packages := range missing {
		for batch := range slices.Chunk(packages, 256) {
			if err := u.indexBatch(moduleDir, staging, batch); err != nil {
				return err
			}
		}
	}

	tmpTags := filepath.Join(staging, "tags")
	if err := writeAtomic(tmpTags, func(w io.Writer) error {
		return export(w, u.root, paths, u.focus, u.stock)
	}); err != nil {
		return err
	}

	if err := u.validate(plan); err != nil {
		return err
	}

	for _, packages := range missing {
		for _, pkg := range packages {
			if err := os.Rename(filepath.Join(staging, pkg.key), u.packagePath(pkg)); err != nil {
				return err
			}
		}
	}
	// Keep compact stock results for reopening the same edited file.
	// With the positional format, publish dirty results from staging.
	if !u.stock && (!plan.fastLookup || u.fastKey == "" || u.cleanTreeKey() != u.fastKey) {
		return copyTags(tmpTags, tagsFile)
	}

	if err := os.Rename(tmpTags, rendered); err != nil {
		return err
	}

	return u.publish(plan, rendered, tagsFile)
}

// Go may add checksums to go.work.sum during package loading. Keeping a
// temporary workspace file beside the original preserves relative paths and
// leaves the checkout clean for a later worktree to use the ready tags.
func (u *goUpdate) isolateWorkspace() (func(), error) {
	if u.workFile == "" || u.workFile == "off" {
		return func() {}, nil
	}

	scratch, err := os.CreateTemp(filepath.Dir(u.workFile), ".scip-tags-*.work")
	if err != nil {
		return nil, err
	}

	path := scratch.Name()
	if err := scratch.Close(); err != nil {
		_ = os.Remove(path)
		return nil, err
	}

	originalEnv := u.env

	restore := func() {
		_ = os.Remove(path)
		_ = os.Remove(path + ".sum")
		u.env = originalEnv
		u.scratchPaths = nil
	}
	if err := copyTags(u.workFile, path); err != nil {
		restore()
		return nil, err
	}

	if err := copyTags(u.workFile+".sum", path+".sum"); err != nil && !errors.Is(err, os.ErrNotExist) {
		restore()
		return nil, err
	}

	for _, file := range []string{path, path + ".sum"} {
		if rel, err := filepath.Rel(u.root, file); err == nil && filepath.IsLocal(rel) {
			u.scratchPaths = append(u.scratchPaths, filepath.ToSlash(rel))
		}
	}

	u.env = append(u.env, "GOWORK="+path)

	return restore, nil
}

func (u *goUpdate) readyTags() (string, error) {
	record, err := os.ReadFile(filepath.Join(u.state, "trees", u.fastKey))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	if len(record) != 64 {
		return "", nil
	}

	if _, err := hex.DecodeString(string(record)); err != nil {
		return "", fmt.Errorf("invalid tags cache key: %w", err)
	}

	path := filepath.Join(u.state, "tags", string(record))

	exists, err := cachedFile(path)
	if !exists {
		return "", err
	}

	return path, nil
}

func (u *goUpdate) validate(previous goPlan) error {
	config, err := u.configKey(u.configPaths)
	if err != nil {
		return err
	}

	if config != u.initialConfigKey {
		return errors.New("module configuration changed during indexing")
	}

	current, err := u.plan()
	if err != nil {
		return err
	}

	if current.key != previous.key {
		return errors.New("source files changed during indexing")
	}

	return nil
}

func (u *goUpdate) publish(plan goPlan, source, tagsFile string) error {
	if plan.fastLookup && u.fastKey != "" && u.cleanTreeKey() == u.fastKey {
		dir := filepath.Join(u.state, "trees")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}

		if err := writeAtomic(filepath.Join(dir, u.fastKey), func(w io.Writer) error {
			_, err := io.WriteString(w, plan.key)
			return err
		}); err != nil {
			return err
		}
	}

	return copyTags(source, tagsFile)
}

func (u *goUpdate) packagePath(pkg packageIndex) string {
	return filepath.Join(u.state, "packages", pkg.key+".scip")
}

func (u *goUpdate) indexBatch(moduleDir, staging string, packages []packageIndex) error {
	indexPath := filepath.Join(staging, "batch.scip")

	args := []string{"index", "--quiet", "--skip-implementations", "--module-version=.", "--repository-remote=.", "-o", indexPath}
	if !u.includeTests() {
		args = append(args, "--skip-tests")
	}

	byDir := make(map[string]*scip.Index, len(packages))
	for _, pkg := range packages {
		args = append(args, pkg.name)
		byDir[pkg.dir] = new(scip.Index)
	}

	cmd := exec.Command(u.indexer, args...)
	cmd.Dir, cmd.Env = moduleDir, u.env

	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("index %s: %w", moduleDir, err)
	}

	index, err := readSCIP(indexPath)
	if err != nil {
		return err
	}

	project, err := scipRoot(index)
	if err != nil {
		return err
	}

	if err := rebase(index, u.root); err != nil {
		return err
	}

	for _, doc := range index.Documents {
		path := doc.RelativePath
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			continue
		}

		dir := filepath.Dir(filepath.Join(u.root, filepath.FromSlash(path)))

		out := byDir[dir]
		if out == nil {
			if !strings.HasPrefix(dir+string(filepath.Separator), project+string(filepath.Separator)) {
				continue
			}

			return fmt.Errorf("scip-go indexed unexpected document %q", path)
		}

		out.Documents = append(out.Documents, doc)
	}
	// The tag converter reads document occurrences and uses relative paths.
	// Keep symbol information attached to each document for later consumers.
	for _, pkg := range packages {
		shard := byDir[pkg.dir]
		if len(shard.Documents) == 0 && !pkg.incomplete {
			return fmt.Errorf("scip-go produced no documents for %s", pkg.name)
		}

		data, err := proto.Marshal(shard)
		if err != nil {
			return err
		}

		if err := os.WriteFile(filepath.Join(staging, pkg.key), data, 0o600); err != nil {
			return err
		}
	}

	return os.Remove(indexPath)
}

func cachedFile(path string) (bool, error) {
	file, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if !file.Mode().IsRegular() {
		return false, fmt.Errorf("cache entry %s is not a regular file", path)
	}

	return true, nil
}

func copyTags(source, dest string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	return writeAtomic(dest, func(w io.Writer) error {
		_, err := io.Copy(w, in)
		return err
	})
}

func writeAtomic(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".scip-tags-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	writeErr := write(tmp)

	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}
