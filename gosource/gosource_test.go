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

package gosource_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danilrwx/scip-tags/gosource"
)

// A module cache with a fork of kubevirt.io/api under another path, as a
// replace makes it, and a module whose path has capital letters.
func cache(t *testing.T) (*gosource.Cache, string) {
	t.Helper()

	root := t.TempDir()
	fork := filepath.Join(root, "fox.example.org/fork/kubevirt.git/staging/src/kubevirt.io/api@v1.6.2-v12n.135")
	write := func(path, text string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(fork, "go.mod"), "module kubevirt.io/api\n\ngo 1.22\n")
	write(filepath.Join(fork, "core/v1/types.go"), `package v1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type VirtualMachine struct {
	metav1.TypeMeta
	Spec VirtualMachineSpec
}

type VirtualMachineSpec struct{ Running *bool }

func (v *VirtualMachine) DeepCopy() *VirtualMachine { return v }

func New() VirtualMachine { return VirtualMachine{} }

const GroupName = "kubevirt.io"

type Getter interface {
	Get() VirtualMachine
}
`)
	write(filepath.Join(fork, "core/v1/types_test.go"), "package v1\n\nfunc New() {}\n")
	write(filepath.Join(root, "github.com/!burnt!sushi/toml@v1.4.0/decode.go"), "package toml\n\nfunc Decode() {}\n")

	return gosource.New(root), fork
}

func TestADependencysDefinitionIsFoundInItsSource(t *testing.T) {
	c, fork := cache(t)
	types := filepath.Join(fork, "core/v1/types.go")
	module := "scip-go gomod fox.example.org/fork/kubevirt.git/staging/src/kubevirt.io/api v1.6.2-v12n.135 `kubevirt.io/api/core/v1`/"

	for descriptor, want := range map[string]gosource.Location{
		"VirtualMachine#":             {Path: types, Line: 5, Column: 5},
		"VirtualMachine#Spec.":        {Path: types, Line: 7, Column: 1},
		"VirtualMachine#TypeMeta.":    {Path: types, Line: 6, Column: 8},
		"VirtualMachineSpec#Running.": {Path: types, Line: 10, Column: 32},
		"VirtualMachine#DeepCopy().":  {Path: types, Line: 12, Column: 25},
		"New().":                      {Path: types, Line: 14, Column: 5},
		"GroupName.":                  {Path: types, Line: 16, Column: 6},
		"Getter#Get().":               {Path: types, Line: 19, Column: 1},
	} {
		if got, ok := c.Find(module + descriptor); !ok || got != want {
			t.Errorf("%s: %+v, %v; want %+v", descriptor, got, ok, want)
		}
	}

	if got, ok := c.Find("scip-go gomod github.com/BurntSushi/toml v1.4.0 `github.com/BurntSushi/toml`/Decode()."); !ok || got.Line != 3 {
		t.Errorf("a path with capital letters: %+v, %v", got, ok)
	}

	for _, symbol := range []string{
		module + "Missing#",
		"scip-go gomod example.org/project . `example.org/project/pkg`/Thing#",
		"scip-go gomod example.org/absent v1.0.0 `example.org/absent`/Thing#",
		"scip-go gomod fox.example.org/fork/kubevirt.git/staging/src/kubevirt.io/api v1.6.2-v12n.135 `kubevirt.io/api/../../../../escape`/Thing#",
		"local 12",
		"scip-typescript npm left-pad 1.3.0 `index.ts`/leftPad().",
	} {
		if got, ok := c.Find(symbol); ok {
			t.Errorf("%s found at %+v", symbol, got)
		}
	}

	var none *gosource.Cache
	if _, ok := none.Find(module + "VirtualMachine#"); ok {
		t.Error("found without a cache")
	}

	if gosource.New(filepath.Join(t.TempDir(), "absent")) != nil {
		t.Error("a cache that is not there")
	}
}

func TestStandardLibraryDefinitionUsesProjectToolchain(t *testing.T) {
	cache := gosource.ForProject(t.TempDir())

	place, ok := cache.Find("scip-go gomod github.com/golang/go/src go1.26 context/Context#")
	if !ok || !strings.HasSuffix(filepath.ToSlash(place.Path), "/src/context/context.go") {
		t.Fatalf("context.Context resolved to %+v, %v", place, ok)
	}

	source, err := os.ReadFile(place.Path)
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(string(source), "\n")
	if place.Line < 1 || place.Line > len(lines) || !strings.HasPrefix(lines[place.Line-1], "type Context interface") {
		t.Fatalf("context.Context resolved to the wrong line: %+v", place)
	}
}
