//go:build ignore

// Copyright 2026 Daniil Antoshin
// SPDX-License-Identifier: Apache-2.0

// Run from the Go module being benchmarked, with golang.org/x/tools available.
package main

import (
	"encoding/json"
	"flag"
	"go/types"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/tools/go/packages"
)

func main() {
	tests := flag.Bool("tests", false, "include test packages")
	allowErrors := flag.Bool("allow-errors", false, "skip packages with type-check errors")
	flag.Parse()
	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	root, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	pkgs, err := packages.Load(&packages.Config{
		Mode:  packages.LoadSyntax,
		Tests: *tests,
	}, patterns...)
	if err != nil {
		log.Fatal(err)
	}
	if packages.PrintErrors(pkgs) != 0 && !*allowErrors {
		os.Exit(1)
	}

	output := json.NewEncoder(os.Stdout)
	for _, pkg := range pkgs {
		if pkg.IllTyped {
			continue
		}
		for ident, obj := range pkg.TypesInfo.Uses {
			if _, isPackage := obj.(*types.PkgName); isPackage {
				continue
			}
			use := pkg.Fset.PositionFor(ident.Pos(), false)
			def := pkg.Fset.PositionFor(obj.Pos(), false)
			usePath := projectPath(root, use.Filename)
			defPath := projectPath(root, def.Filename)
			if usePath == "" || defPath == "" {
				continue
			}
			if err := output.Encode([]any{usePath, use.Line, use.Column, defPath, def.Line}); err != nil {
				log.Fatal(err)
			}
		}
	}
}

func projectPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}
