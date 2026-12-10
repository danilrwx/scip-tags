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
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const stateVersion = "go-v1"

type goUpdate struct {
	root, state, indexer string
	output               string
	env                  []string
	patterns             []string
	moduleRoots          []string
	indexKey, tagsKey    string
	fastKey              string
	workFile             string
	focus                string
	stock                bool
	stdlib               bool
	scratchPaths         []string
	configPaths          []string
	initialConfigKey     string
}

type goPackage struct {
	Dir, ImportPath, ForTest, BuildID string
	DepOnly                           bool
	Imports                           []string
	GoFiles, CgoFiles, TestGoFiles    []string
	XTestGoFiles, EmbedFiles          []string
	TestEmbedFiles, XTestEmbedFiles   []string
	CFiles, CXXFiles, MFiles, HFiles  []string
	FFiles, SFiles, SysoFiles         []string
	SwigFiles, SwigCXXFiles           []string
	Module                            *goModule
}

type goModule struct {
	Dir, Version string
	Replace      *goModule
}

type packageIndex struct {
	name, dir, moduleDir, key string
	incomplete                bool
}

type goPlan struct {
	packages   []packageIndex
	key        string
	fastLookup bool
}

func runUpdate(args []string) error {
	flags := flag.NewFlagSet("update", flag.ContinueOnError)

	root := flags.String("root", ".", "Go module or workspace to index")
	format := flags.String("format", "", "tags or ctags (defaults to ctags with -file)")

	file := flags.String("file", "", "Go file whose reachable workspace packages to index (absolute or relative to -root)")
	output := flags.String("output", "", "tags output path (default: tags under -root)")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if flags.NArg() != 0 {
		return errors.New("update: unexpected positional arguments")
	}

	if *format != "" && *format != "tags" && *format != "ctags" {
		return fmt.Errorf("unknown output format %q (use tags or ctags)", *format)
	}

	update, err := prepareGoUpdate(*root)
	if err != nil {
		return err
	}

	update.stock = *format == "ctags" || *format == "" && *file != ""
	if *file != "" {
		source := *file
		if !filepath.IsAbs(source) {
			source = filepath.Join(update.root, source)
		}

		source, err := filepath.EvalSymlinks(source)
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(update.root, source)
		if err != nil || !filepath.IsLocal(rel) || filepath.Ext(rel) != ".go" {
			return fmt.Errorf("provide a .go file inside %s", update.root)
		}

		update.focus = filepath.ToSlash(rel)
	}

	if update.stock || update.focus != "" {
		update.tagsKey = cacheKey(update.tagsKey, fmt.Sprint(update.stock), update.focus)
		if update.fastKey != "" {
			update.fastKey = update.cleanTreeKey()
		}
	}

	if *output != "" {
		update.output, err = filepath.Abs(*output)
		if err != nil {
			return err
		}
	}

	return update.run()
}

func prepareGoUpdate(root string) (*goUpdate, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}

	if driver := os.Getenv("GOPACKAGESDRIVER"); driver != "" && driver != "off" {
		return nil, errors.New("update requires the default Go packages driver")
	}

	indexer, err := exec.LookPath("scip-go")
	if err != nil {
		return nil, err
	}

	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}

		state = filepath.Join(home, ".local", "state")
	}

	if !filepath.IsAbs(state) {
		return nil, errors.New("XDG_STATE_HOME must be an absolute path")
	}

	update := &goUpdate{root: root, state: filepath.Join(state, "scip-tags", stateVersion), indexer: indexer}

	output, err := update.goOutput("env", "-json", "GOWORK", "GOMOD", "GOVERSION", "GOROOT", "GOMODCACHE",
		"GOFLAGS", "GOOS", "GOARCH", "GOEXPERIMENT", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64",
		"GOPPC64", "GORISCV64", "GOWASM", "CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS",
		"CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS", "PKG_CONFIG")
	if err != nil {
		return nil, err
	}

	var goEnv map[string]string
	if err := json.Unmarshal(output, &goEnv); err != nil {
		return nil, err
	}

	if strings.Contains(goEnv["GOFLAGS"], "-overlay") {
		return nil, errors.New("update requires Go source files on disk (GOFLAGS uses -overlay)")
	}

	stdlib, err := filepath.EvalSymlinks(filepath.Join(goEnv["GOROOT"], "src"))
	update.stdlib = err == nil && root == stdlib

	moduleDirs, err := update.moduleDirs(goEnv)
	if err != nil {
		return nil, err
	}

	update.moduleRoots = moduleDirs

	configPaths := make([]string, 0, len(moduleDirs)*2+3)
	if workFile := goEnv["GOWORK"]; workFile != "" && workFile != "off" {
		configPaths = append(configPaths, workFile, filepath.Join(filepath.Dir(workFile), "vendor", "modules.txt"))
	}

	for _, dir := range moduleDirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("module %q is outside the index root %q", dir, root)
		}

		pattern := "./..."
		if rel != "." {
			pattern = "./" + filepath.ToSlash(rel) + "/..."
		}

		update.patterns = append(update.patterns, pattern)
		configPaths = append(configPaths, filepath.Join(dir, "go.mod"), filepath.Join(dir, "go.sum"),
			filepath.Join(dir, "vendor", "modules.txt"))
	}

	// Carry the effective flags through to scip-go. Trim the checkout path
	// out of Go build IDs so identical packages share keys in worktrees.
	update.env = append(os.Environ(), "GOFLAGS="+goEnv["GOFLAGS"]+" -trimpath -buildvcs=false")
	if workFile := goEnv["GOWORK"]; workFile != "" {
		update.env = append(update.env, "GOWORK="+workFile)
	}

	configKey, err := update.configKey(configPaths)
	if err != nil {
		return nil, err
	}

	indexerKey, err := fileKey(indexer)
	if err != nil {
		return nil, err
	}

	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}

	converterKey, err := fileKey(executable)
	if err != nil {
		return nil, err
	}

	workFile := goEnv["GOWORK"]
	update.workFile = workFile

	delete(goEnv, "GOWORK")
	delete(goEnv, "GOMOD")

	environment, err := json.Marshal(goEnv)
	if err != nil {
		return nil, err
	}

	update.configPaths = configPaths
	update.initialConfigKey = configKey
	update.indexKey = cacheKey(configKey, indexerKey, string(environment))

	update.tagsKey = cacheKey(update.indexKey, converterKey)
	if goEnv["GOFLAGS"] == "" && (workFile == "" || workFile == "off" || workFile == filepath.Join(root, "go.work")) {
		update.fastKey = update.cleanTreeKey()
	}

	return update, nil
}

func (u *goUpdate) moduleDirs(goEnv map[string]string) ([]string, error) {
	if workFile := goEnv["GOWORK"]; workFile != "" && workFile != "off" {
		output, err := u.goOutput("work", "edit", "-json", workFile)
		if err != nil {
			return nil, err
		}

		var work struct{ Use []struct{ DiskPath string } }
		if err := json.Unmarshal(output, &work); err != nil {
			return nil, err
		}

		var dirs []string

		for _, use := range work.Use {
			dir := use.DiskPath
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(filepath.Dir(workFile), dir)
			}

			realDir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return nil, err
			}

			dirs = append(dirs, realDir)
		}

		if len(dirs) == 0 {
			return nil, errors.New("go.work has no Go modules")
		}

		slices.Sort(dirs)

		return slices.Compact(dirs), nil
	}

	if modFile := goEnv["GOMOD"]; modFile != "" && modFile != os.DevNull {
		return []string{filepath.Dir(modFile)}, nil
	}

	return nil, errors.New("update requires go.mod or go.work")
}

func (u *goUpdate) goOutput(args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir, cmd.Env = u.root, u.env

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w\n%s", args[0], err, stderr.Bytes())
	}

	return data, nil
}

func (u *goUpdate) configKey(paths []string) (string, error) {
	keys := make([]string, 0, len(paths)*2)
	for _, path := range paths {
		key, err := fileKey(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", err
		}

		rel, err := filepath.Rel(u.root, path)
		if err != nil {
			return "", err
		}

		keys = append(keys, filepath.ToSlash(rel), key)
	}

	return cacheKey(keys...), nil
}

func cacheKey(parts ...string) string {
	hash := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(hash, "%d:", len(part))
		_, _ = io.WriteString(hash, part)
	}

	return hex.EncodeToString(hash.Sum(nil))
}

func fileKey(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (u *goUpdate) cleanTreeKey() string {
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"--no-optional-locks"}, args...)...)
		cmd.Dir = u.root
		out, err := cmd.Output()

		return string(out), err
	}

	top, err := git("rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSuffix(top, "\n") != u.root {
		return ""
	}

	tree, err := git("rev-parse", "HEAD^{tree}")
	if err != nil {
		return ""
	}

	status, err := git("status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return ""
	}

	for _, line := range strings.Split(status, "\x00") {
		if line == "" || line == "?? tags" || line == "!! tags" {
			continue
		}

		if (strings.HasPrefix(line, "?? ") || strings.HasPrefix(line, "!! ")) &&
			slices.Contains(u.scratchPaths, line[3:]) {
			continue
		}

		return ""
	}

	return cacheKey(u.tagsKey, tree)
}

func (u *goUpdate) plan() (goPlan, error) {
	fields := "Dir,ImportPath,ForTest,BuildID,DepOnly,Imports,Module,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles," +
		"EmbedFiles,TestEmbedFiles,XTestEmbedFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SysoFiles,SwigFiles,SwigCXXFiles"

	request := []string{"list", "-e", "-deps", "-export", "-json=" + fields}
	if u.includeTests() {
		request = append(request, "-test")
	}

	patterns, err := u.scopePatterns()
	if err != nil {
		return goPlan{}, err
	}

	data, err := u.goOutput(append(request, patterns...)...)
	if err != nil {
		return goPlan{}, err
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	groups := map[string][]goPackage{}
	plan := goPlan{fastLookup: true}

	var buildKeys []string

	for {
		var pkg goPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return goPlan{}, err
		}
		// Generated test mains reside in Go's cache and have no source
		// document. The test package variants are still indexed below.
		if slices.Contains(pkg.Imports, "testing/internal/testdeps") {
			continue
		}

		plan.fastLookup = plan.fastLookup && u.canUseGitTree(pkg)

		key, err := pkg.buildKey()
		if err != nil {
			return goPlan{}, err
		}

		buildKeys = append(buildKeys, key)

		if pkg.DepOnly || pkg.Module == nil && !u.stdlib {
			continue
		}

		name := cmp.Or(pkg.ForTest, pkg.ImportPath)
		groups[name] = append(groups[name], pkg)
	}

	slices.Sort(buildKeys)
	// Without a build ID, use the whole build's input keys. This keeps
	// best-effort SCIP for incomplete generated code without treating a
	// failed package as unchanged after its dependencies are edited.
	incompleteKey := cacheKey(buildKeys...)

	for name, group := range groups {
		slices.SortFunc(group, func(a, b goPackage) int { return strings.Compare(a.ImportPath, b.ImportPath) })

		var base goPackage

		incomplete := false

		keys := []string{u.indexKey, name}
		for _, item := range group {
			if name == item.ImportPath {
				base = item
			}

			incomplete = incomplete || item.BuildID == ""
			keys = append(keys, item.ImportPath, item.BuildID)
		}

		if base.Dir == "" {
			return goPlan{}, fmt.Errorf("no base package for %s", name)
		}

		rel, err := filepath.Rel(u.root, base.Dir)
		if err != nil || !filepath.IsLocal(rel) {
			return goPlan{}, fmt.Errorf("package %s is outside the index root", name)
		}

		if incomplete {
			keys = append(keys, incompleteKey)
		}

		moduleDir := u.root
		if base.Module != nil {
			moduleDir = base.Module.Dir
		}

		plan.packages = append(plan.packages, packageIndex{name, base.Dir, moduleDir, cacheKey(append(keys, rel)...), incomplete})
	}

	if len(plan.packages) == 0 {
		return goPlan{}, errors.New("no Go packages to index")
	}

	slices.SortFunc(plan.packages, func(a, b packageIndex) int { return strings.Compare(a.name, b.name) })

	keys := []string{u.tagsKey}
	for _, pkg := range plan.packages {
		keys = append(keys, pkg.key)
	}

	plan.key = cacheKey(keys...)

	return plan, nil
}

func (u *goUpdate) includeTests() bool {
	return u.focus == "" || strings.HasSuffix(u.focus, "_test.go")
}

func (u *goUpdate) scopePatterns() ([]string, error) {
	if u.focus == "" {
		return u.patterns, nil
	}

	dir, file := filepath.Split(filepath.FromSlash(u.focus))

	packageDir := "./" + filepath.ToSlash(filepath.Clean(dir))
	if dir == "" {
		packageDir = "."
	}

	args := []string{"list", "-e", "-deps", "-json=Dir,ImportPath,ForTest,Imports,Module,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles"}
	if u.includeTests() {
		args = append(args, "-test")
	}

	data, err := u.goOutput(append(args, packageDir)...)
	if err != nil {
		return nil, err
	}

	decoder := json.NewDecoder(bytes.NewReader(data))

	var patterns []string

	found := false

	for {
		var pkg goPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}

		if pkg.ForTest != "" || slices.Contains(pkg.Imports, "testing/internal/testdeps") {
			continue
		}

		inSourceDir := pkg.Dir == filepath.Join(u.root, dir)
		isWorkspace := pkg.Module != nil && slices.Contains(u.moduleRoots, pkg.Module.Dir)

		if !isWorkspace && (!u.stdlib || !inSourceDir) {
			continue
		}

		patterns = append(patterns, pkg.ImportPath)
		if inSourceDir &&
			(slices.Contains(pkg.GoFiles, file) || slices.Contains(pkg.CgoFiles, file) ||
				slices.Contains(pkg.TestGoFiles, file) || slices.Contains(pkg.XTestGoFiles, file)) {
			found = true
		}
	}

	if !found {
		return nil, fmt.Errorf("%s is not part of an active Go workspace package", u.focus)
	}

	slices.Sort(patterns)

	return slices.Compact(patterns), nil
}

func (p goPackage) sourceFiles() []string {
	return slices.Concat(p.GoFiles, p.CgoFiles, p.TestGoFiles, p.XTestGoFiles, p.EmbedFiles,
		p.TestEmbedFiles, p.XTestEmbedFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles,
		p.SFiles, p.SysoFiles, p.SwigFiles, p.SwigCXXFiles)
}

func (p goPackage) buildKey() (string, error) {
	if p.BuildID != "" {
		return cacheKey(p.ImportPath, p.BuildID), nil
	}

	keys := []string{p.ImportPath}
	files := p.sourceFiles()
	slices.Sort(files)

	for _, file := range slices.Compact(files) {
		dir := filepath.Join(p.Dir, file)
		if filepath.IsAbs(file) {
			dir = file
			file = filepath.Base(file)
		}

		key, err := fileKey(dir)
		if err != nil {
			return "", err
		}

		keys = append(keys, file, key)
	}

	return cacheKey(keys...), nil
}

func (u *goUpdate) canUseGitTree(pkg goPackage) bool {
	if pkg.Module == nil {
		return true
	}

	if replacement := pkg.Module.Replace; replacement != nil && replacement.Version == "" {
		dir, err := filepath.EvalSymlinks(replacement.Dir)
		if err != nil || !withinRoot(u.root, dir) {
			return false
		}
	}

	if !withinRoot(u.root, pkg.Dir) {
		return true
	}

	dir, err := filepath.EvalSymlinks(pkg.Dir)
	if err != nil || !withinRoot(u.root, dir) {
		return false
	}

	for _, file := range pkg.sourceFiles() {
		path := file
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}

		real, err := filepath.EvalSymlinks(path)
		if err != nil || !withinRoot(u.root, real) {
			return false
		}
	}

	return true
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}
