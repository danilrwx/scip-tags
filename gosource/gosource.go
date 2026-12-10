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

// Package gosource finds where a Go symbol of a dependency is defined, in the
// source the Go module cache already has. An index of a project holds the uses
// of what its dependencies define, a field of a Kubernetes type, a function of
// a library, and not their definitions; without them a jump from such a use has
// nowhere to go, or goes to whatever else has the same name.
//
// Only symbols of scip-go are known, and only modules the cache has: a module
// of the project itself, named "." or by a commit, is in the index already.
package gosource

import (
	"bufio"
	"encoding/json"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/scip-code/scip/bindings/go/scip"
)

// Location is a place in a file: an absolute path, a line from 1 and a byte
// column from 0.
type Location struct {
	Path   string
	Line   int
	Column int
}

// Cache finds definitions in a Go module cache.
type Cache struct {
	root    string
	goBuild func() *build.Context

	mu       sync.Mutex
	packages map[string]map[string]Location // package directory → descriptors → place
}

// New is a Cache of the module cache at root; nil when there is none there.
func New(root string) *Cache {
	if root == "" {
		return nil
	}

	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil
	}

	return &Cache{root: root, packages: map[string]map[string]Location{}}
}

// Default looks up modules in the Go cache and the standard library for the
// current directory.
func Default() *Cache {
	return ForProject("")
}

// ForProject selects the standard library from the Go toolchain used by project.
func ForProject(project string) *Cache {
	cache := defaultModuleCache()
	cache.goBuild = sync.OnceValue(func() *build.Context {
		cmd := exec.Command("go", "env", "-json", "GOROOT", "GOOS", "GOARCH", "CGO_ENABLED")
		cmd.Dir = project

		data, err := cmd.Output()
		if err != nil {
			return nil
		}

		var env map[string]string
		if err := json.Unmarshal(data, &env); err != nil || env["GOROOT"] == "" {
			return nil
		}

		context := build.Default
		context.GOROOT, context.GOOS, context.GOARCH = env["GOROOT"], env["GOOS"], env["GOARCH"]
		context.CgoEnabled = env["CGO_ENABLED"] == "1"

		return &context
	})

	return cache
}

func defaultModuleCache() *Cache {
	dir := os.Getenv("GOMODCACHE")
	if dir == "" {
		if paths := filepath.SplitList(os.Getenv("GOPATH")); len(paths) > 0 && paths[0] != "" {
			dir = filepath.Join(paths[0], "pkg", "mod")
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "go", "pkg", "mod")
		}
	}

	if cache := New(dir); cache != nil {
		return cache
	}

	return &Cache{packages: map[string]map[string]Location{}}
}

// Find is where symbol is defined, if it is a symbol of scip-go of a module the
// cache has.
func (c *Cache) Find(symbol string) (Location, bool) {
	if c == nil || strings.HasPrefix(symbol, "local ") {
		return Location{}, false
	}

	parsed, err := scip.ParseSymbol(symbol)
	if err != nil || parsed.Scheme != "scip-go" || parsed.Package == nil || parsed.Package.Manager != "gomod" {
		return Location{}, false
	}

	module, version := parsed.Package.Name, parsed.Package.Version
	if module == "" || version == "" || version == "." || len(parsed.Descriptors) < 2 {
		return Location{}, false
	}

	descriptors := parsed.Descriptors
	if descriptors[0].Suffix != scip.Descriptor_Namespace {
		return Location{}, false
	}

	var dir string

	var buildContext *build.Context

	if module == "github.com/golang/go/src" {
		if c.goBuild == nil {
			return Location{}, false
		}

		buildContext = c.goBuild()
		if buildContext == nil || !filepath.IsLocal(filepath.FromSlash(descriptors[0].Name)) {
			return Location{}, false
		}

		dir = filepath.Join(buildContext.GOROOT, "src", filepath.FromSlash(descriptors[0].Name))
	} else {
		moduleDir := filepath.Join(c.root, escape(module)+"@"+escape(version))
		if c.root == "" || !inside(c.root, moduleDir) {
			return Location{}, false
		}

		var ok bool

		dir, ok = packageDir(moduleDir, module, descriptors[0].Name)
		if !ok {
			return Location{}, false
		}
	}

	key, ok := descriptorKey(descriptors[1:])
	if !ok {
		return Location{}, false
	}

	place, ok := c.definitions(dir, buildContext)[key]

	return place, ok
}

// descriptorKey is how a definition is named below: "T#" a type, "T#F." its
// field, "T#M()." its method, "F()." a function, "N." a variable or constant.
func descriptorKey(descriptors []*scip.Descriptor) (string, bool) {
	var key strings.Builder

	for _, d := range descriptors {
		switch d.Suffix {
		case scip.Descriptor_Type:
			key.WriteString(d.Name + "#")
		case scip.Descriptor_Term:
			key.WriteString(d.Name + ".")
		case scip.Descriptor_Method:
			key.WriteString(d.Name + "().")
		default:
			return "", false
		}
	}

	return key.String(), key.Len() > 0
}

// packageDir is the directory of the package with that import path in the
// module. The module may be a replacement under another path, as a fork is; its
// go.mod says what path its packages are imported by.
func packageDir(moduleDir, module, importPath string) (string, bool) {
	declared := module
	if line, ok := firstModuleLine(filepath.Join(moduleDir, "go.mod")); ok {
		declared = line
	}

	for _, prefix := range []string{declared, module} {
		rest, ok := strings.CutPrefix(importPath, prefix)
		if !ok || rest != "" && !strings.HasPrefix(rest, "/") {
			continue
		}

		dir := filepath.Join(moduleDir, filepath.FromSlash(strings.TrimPrefix(rest, "/")))
		if info, err := os.Stat(dir); err == nil && info.IsDir() && inside(moduleDir, dir) {
			return dir, true
		}
	}

	return "", false
}

func firstModuleLine(path string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()

	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(lines.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`), true
		}
	}

	return "", false
}

// definitions are the definitions of the package in dir, read once.
func (c *Cache) definitions(dir string, context *build.Context) map[string]Location {
	c.mu.Lock()
	defer c.mu.Unlock()

	if found, ok := c.packages[dir]; ok {
		return found
	}

	found := map[string]Location{}
	c.packages[dir] = found

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return found
	}

	fset := token.NewFileSet()

	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}

		if context != nil {
			matches, err := context.MatchFile(dir, filepath.Base(path))
			if err != nil || !matches {
				continue
			}
		}

		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		at := func(ident *ast.Ident) Location {
			position := fset.Position(ident.Pos())

			return Location{Path: path, Line: position.Line, Column: position.Column - 1}
		}
		add := func(key string, ident *ast.Ident) {
			if _, seen := found[key]; !seen {
				found[key] = at(ident)
			}
		}

		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil || len(decl.Recv.List) == 0 {
					add(decl.Name.Name+"().", decl.Name)
				} else if receiver := receiverName(decl.Recv.List[0].Type); receiver != "" {
					add(receiver+"#"+decl.Name.Name+"().", decl.Name)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						add(spec.Name.Name+"#", spec.Name)
						members(spec.Name.Name+"#", spec.Type, add)
					case *ast.ValueSpec:
						for _, name := range spec.Names {
							add(name.Name+".", name)
						}
					}
				}
			}
		}
	}

	return found
}

// members names the fields of a struct type and the methods of an interface.
func members(prefix string, expr ast.Expr, add func(string, *ast.Ident)) {
	switch t := expr.(type) {
	case *ast.StructType:
		for _, field := range t.Fields.List {
			if len(field.Names) == 0 {
				// An embedded field is named by its type.
				if name := embeddedName(field.Type); name != nil {
					add(prefix+name.Name+".", name)
				}

				continue
			}

			for _, name := range field.Names {
				add(prefix+name.Name+".", name)
			}
		}
	case *ast.InterfaceType:
		for _, method := range t.Methods.List {
			for _, name := range method.Names {
				add(prefix+name.Name+"().", name)
			}
		}
	}
}

func receiverName(expr ast.Expr) string {
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

func embeddedName(expr ast.Expr) *ast.Ident {
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.SelectorExpr:
			return t.Sel
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t
		default:
			return nil
		}
	}
}

// escape is how the module cache writes a path or a version: an upper-case
// letter as "!" and the letter in lower case.
func escape(s string) string {
	var out strings.Builder

	for _, r := range s {
		if unicode.IsUpper(r) {
			out.WriteByte('!')
			out.WriteRune(unicode.ToLower(r))
		} else {
			out.WriteRune(r)
		}
	}

	return out.String()
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
