<div align="center">

<img src="docs/img/logo.svg" width="96" alt="scip-tags">

# Jump to the right definition in Vim.

Even when two symbols have the same name. The indexer resolves them once;
Vim reads plain tags, without a running language server.

[![ci](https://github.com/danilrwx/scip-tags/actions/workflows/ci.yml/badge.svg)](https://github.com/danilrwx/scip-tags/actions/workflows/ci.yml)
[![go](https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![license](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)

[Quick start](#quick-start) · [Reuse an index](#reuse-an-index) · [Use from Go](#use-from-go) · [Tests and accuracy](#tests-and-accuracy)

</div>

`scip-tags` turns a [SCIP](https://github.com/scip-code/scip) index into a
ctags-compatible `tags` file. Point at `worker.Label()` and press `Ctrl-]` to jump
to `Worker.Label` even if `Manager.Label` exists in the same project. Press
`Ctrl-T` to go back.

The indexer resolves symbols when you build the index. Vim reads the resulting
tags locally, without a running language server.

## Quick start

Install the converter with Go 1.26 or later.

```sh
go install github.com/danilrwx/scip-tags/cmd/scip-tags@latest
```

From your project root, generate `index.scip` with your language's indexer, then
convert it. For a Go project, for example:

```sh
go install github.com/scip-code/scip-go/cmd/scip-go@latest
scip-go index
scip-tags > tags.tmp && mv tags.tmp tags
```

A repository of several Go modules, each with a `go.mod` of its own, is indexed
one module at a time and converted in one go from its root. Uses in one module
then lead to definitions in another, whatever version each module gives the
others:

```sh
for m in api images/controller; do (cd "$m" && scip-go index -o "$OLDPWD/$(echo "$m" | tr / _).scip"); done
scip-tags -root . -scip api.scip -scip images_controller.scip > tags.tmp && mv tags.tmp tags
```

A Go symbol a dependency defines, a field of a Kubernetes type, a function of a
library, leads into its source in the Go module cache, where `go` keeps it
already. Nothing is downloaded: a module the cache does not have is not followed.

Open Vim in the project. Use `:tag Name` to jump by name and `:tselect Name` to
list matching definitions. The converter works with any language that has a
SCIP producer, including
[C/C++](https://github.com/sourcegraph/scip-clang),
[JavaScript and TypeScript](https://github.com/sourcegraph/scip-typescript), and
[Java](https://github.com/scip-code/scip-java).

### Jump from the cursor in Vim

Clone this repository and add the plugin to your vimrc:

```vim
source /path/to/scip-tags/vim/scip-tags.vim
```

Put the cursor on a symbol and press Vim’s built-in `Ctrl-]`. The plugin uses
the file, line and column to look up the indexed definition. Use `g Ctrl-]` to
choose between multiple targets and `Ctrl-T` to return. Vim looks up ordinary
tags by name when there is no position tag at the cursor. Regenerate the tags
after editing indexed source lines.

The plugin uses Vim's `tagfunc`. If you already configured a tag function, Vim
continues to use it.

### Find references in Vim

Place the cursor on a definition or call and run `:ScipTagsReferences`. The
command searches the existing `tags` in the background and opens the matching
locations in quickfix. Use `:cnext` and `:cprev` to move between them. Results
cover the source tree represented by that `tags` file, including uses of
symbols defined in dependencies. Refresh older `tags` files to index those uses.

### Refresh from Vim

Set `g:scip_tags_update_command` in your vimrc and run `:ScipTagsUpdate` to build
or refresh the index in the background. Vim runs the command from the nearest
directory with a `tags` file, the Git root, or Vim's working directory, in that
order. Add the following setting for a Go project.

```vim
let g:scip_tags_update_command =
      \ 'tmp=$(mktemp -d ./.scip-tags.XXXXXXXX) && '
      \ . 'trap ''rm -rf "$tmp"'' 0 && '
      \ . 'scip-go index -o "$tmp/index.scip" && '
      \ . 'scip-tags -scip "$tmp/index.scip" > "$tmp/tags" && mv "$tmp/tags" tags'
```

Point the setting at your own script to use a different SCIP indexer or an
incremental build. Publish the new `tags` by renaming a temporary file in the
project directory after the indexer and converter succeed.

Automatic refresh starts off. To enable it, add
`let g:scip_tags_auto_update = 1` to your vimrc. Vim waits 1.5 seconds after the
last save and runs one job at a time per project in the current Vim instance.
You can also set
`b:scip_tags_update_command` or `b:scip_tags_auto_update` for individual buffers.

## Reuse an index

`scip-tags` reads `index.scip` by default. Repeat `-scip` to combine indexes
for the same source tree, and use `-root` if the tree is at a different path
than the one recorded in the index.

```sh
scip-tags -root . -scip go.scip -scip web.scip > tags.tmp && mv tags.tmp tags
```

## Use from Go

The [`tags`](tags) package exposes `Write(w, source, indexes...)`. Pass an
`io.Writer`, an `fs.FS` containing the matching source tree, and one or more
decoded `*scip.Index` values.

## Tests and accuracy

Run the regression suite with `go test ./...`. It checks that same-name methods
and file-local symbols keep their own definitions, forward declarations do not
replace definitions, and merging indexes preserves both versioned symbols and
document-scoped local IDs. Other cases cover UTF-8, UTF-16 and UTF-32 coordinates,
multiline ranges, and generated files outside the source root.

The reference matrix checks **12,420 cursor queries across 180 synthetic SCIP
fixtures**. It combines five language layouts, mixed position encodings,
duplicate indexes, same-name declarations, different dependency versions, and
saved, changed, or deleted source files. It also checks that a multiline
occurrence appears once and that two symbols can share a definition position
without sharing their references.

CI runs the regression suite, `go vet`, and golangci-lint, then builds the CLI for
Linux and OpenBSD/ARM. A separate headless Vim check exercised `Ctrl-]` on two
same-name Go methods, `Ctrl-T` back to the call site, and rejection of a changed
source line.

### Definition benchmark

We checked the tags emitted by `scip-tags` at known reference positions in
`golang.org/x/mod`, Lua, and libevent. Each count below is a correct file and
line. The ctags baseline uses Vim's first name match. The SCIP columns count
unambiguous destinations from the generated tags.

| Project | References | Universal Ctags | Language server | Stock SCIP → tags | Repaired SCIP → tags |
| --- | ---: | ---: | ---: | ---: | ---: |
| `golang.org/x/mod`, within the module | 2,205 | 1,265 | 2,205 (gopls) | 2,202 | — |
| Lua 5.4.9 | 2,656 | 1,267 | 2,644 (clangd) | 1,750 | 2,017 |
| libevent 2.1.13 | 2,900 | 1,512 | 2,894 (clangd) | 1,777 | 2,295 |

The C cases include same-name fields and macro arguments. The repaired column
uses C indexes with macro-argument positions corrected before conversion.
With the project-only Go index, zero of 200 additional references to definitions
outside the module resolved to the expected location. Coverage depends on the
definitions and occurrence positions supplied by the input indexes.
The benchmark was run separately from CI.

The same local fixtures also exercise reverse lookups from definitions. The
reader found 2,403 of 2,405 expected reference sites in `golang.org/x/mod`,
2,029 of 2,656 in Lua, and 2,332 of 2,900 in libevent. The C run used the
repaired indexes. The sampled results still include ambiguous SCIP symbols,
such as two file-local declarations of `progname` that share one SCIP identifier.

## License

[Apache 2.0](LICENSE)
