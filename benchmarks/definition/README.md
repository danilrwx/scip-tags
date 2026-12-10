# Definition benchmark

The benchmark scores the first destination by file and line. Each backend gets
the same cursor positions, shuffled within each source file. Go expectations come
from `go/types` via `go/packages`. C expectations come from libclang and the
same compilation database used for indexing. The C set covers direct
identifier references, member and type references, and macro invocations with
one in-project definition. The Go set covers references in non-test packages to
definitions inside the module.

Each Vim mode runs in a fresh Vim process. Universal Ctags and the SCIP
name-only mode use the built-in `Ctrl-]`. The plugin mode opens the same SCIP
`tags` file and uses Vim's built-in `Ctrl-]` with the plugin loaded. The language servers run
over LSP and use `textDocument/definition`.

Vim and LSP modes warm up with one query before timing each file. Vim preloads
the queried source files and expected targets, then times `Ctrl-]`. The LSP
client times the local request and response, including JSON transport. These
measurements exclude indexing, editor or server startup, and file opening
before warmup. The `godef` measurement includes starting and waiting for a
fresh process per query. All percentiles include wrong and missing results.

The recorded run used Linux ARM64, Vim 9.1, Universal Ctags 5.9.0, Go 1.26.0,
and `scip-tags` at commit `933e956`. The Lua SCIP index was generated with
the x86-64 build of `scip-clang` under QEMU. The actual lookup measurements
ran natively.

## Results

### Cached position lookups in Vim

The cached-position implementation keeps a position index in each buffer. The first jump
loads it with the `scip-tags positions` command, which seeks to the relevant
entries in the sorted `tags` file. The first-jump columns time one query per
source file, including the cost of loading its position index.

| Project | Correct | Warm p50 / p95, ms | First-jump p50 / p95, ms |
| --- | ---: | ---: | ---: |
| `golang.org/x/mod` | 9037/9038 (99.99%) | 0.092 / 0.193 | 4.226 / 6.623 |
| Lua 5.4.8 | 22893/27841 (82.23%) | 0.102 / 0.208 | 4.368 / 11.087 |

### Built-in Vim navigation with a cached `tagfunc`

The native `Ctrl-]` path reached the same file, line, and column as the
previous plugin mapping for all 37,135 queries across these three runs.

| Project | Warm p50 with mapping, ms | Warm p50 with `tagfunc`, ms |
| --- | ---: | ---: |
| `golang.org/x/mod` | 0.088 | 0.070 |
| Lua 5.4.8 | 0.099 | 0.091 |
| Deckhouse Virtualization, 32 files | 0.097 | 0.081 |

### Focused Go index preparation

For 32 initial files in Deckhouse Virtualization, the mean time from starting
the focused updater to opening Vim with the tags ready was 0.222 s with ready
tags in the shared cache, 1.096 s when reusing cached SCIP packages, and 1.644 s
with an empty scip-tags cache and a warm Go build cache. All 32 first jumps
matched the expected definition. The benchmark ran the updater before
starting Vim. The plugin starts it in the background.

### Measurements with the earlier `tagfunc` implementation

#### Go · golang.org/x/mod v0.33.0

| Mode | Correct | Wrong | Missing | p50, ms | p95, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Universal Ctags | 2458/9038 (27.20%) | 2896 | 3684 | 0.036 | 0.248 |
| SCIP name tags only | 4220/9038 (46.69%) | 4818 | 0 | 0.050 | 0.335 |
| scip-tags with tagfunc | 9037/9038 (99.99%) | 1 | 0 | 1.555 | 3.625 |
| gopls | 9038/9038 (100.00%) | 0 | 0 | 0.145 | 0.192 |

#### C · Lua 5.4.8

| Mode | Correct | Wrong | Missing | p50, ms | p95, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Universal Ctags | 4580/27841 (16.45%) | 6582 | 16679 | 0.026 | 0.244 |
| SCIP name tags only | 14347/27841 (51.53%) | 13482 | 12 | 0.085 | 1.046 |
| scip-tags with tagfunc | 22893/27841 (82.23%) | 4948 | 0 | 2.030 | 4.304 |
| clangd | 27777/27841 (99.77%) | 63 | 1 | 0.101 | 0.229 |

The Lua run repeated for `clangd` measured 0.099 ms at p50 and 0.234 ms at p95
with the same 27,777 correct results.

#### Go CLI comparison on 512 positions

All modes used the same deterministic sample from the Go corpus. The CLI
was `godef` 1.2.0.

| Mode | Correct | Wrong | Missing | p50, ms | p95, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Universal Ctags | 144/512 (28.12%) | 162 | 206 | 0.046 | 0.298 |
| SCIP name tags only | 233/512 (45.51%) | 279 | 0 | 0.056 | 0.512 |
| scip-tags with tagfunc | 512/512 (100.00%) | 0 | 0 | 1.913 | 4.197 |
| gopls | 512/512 (100.00%) | 0 | 0 | 0.163 | 0.311 |
| godef (process per jump) | 512/512 (100.00%) | 0 | 0 | 35.348 | 105.960 |

In a separate Vim profile of 512 sampled queries per project, the
`taglist()` call in the plugin took 92.5% of the `tagfunc` time on Go
and 92.1% on Lua. These profiles include the warmup queries.

## Large corpus benchmark in stock Vim

`large.py` chooses up to a fixed number of unambiguous references per file
from the compiler oracle. The editor runs with `vim -Nu NONE -i NONE` and
its default tags search path. The language server receives one open
document at a time. First-lookup latency starts after opening the source
file. Vim includes the jump to the destination buffer and LSP includes
the request and response. Correctness requires the first destination's
file and line to match the oracle.

The runner restarts the backend between batches of files. Its JSON
summary includes the maximum backend RSS across batches on Linux. Use
a checkpoint directory for a single source snapshot, sample, and tool
configuration so a rerun can reuse completed batches. Run one language
server at a time on memory-constrained machines.

```sh
GOMAXPROCS=2 GOMEMLIMIT=1800MiB python3 benchmarks/definition/large.py \
    "$project" "$oracle_jsonl" go --per-file 8 --batch-files 128 \
    --checkpoints "$checkpoint_dir" \
    --tags "SCIP ranked=$ranked_tags" --server-bin "$gopls"
```

For Go workspaces, give `go-queries.go` one package pattern per workspace
module. Use `-tests` for test packages and `-allow-errors` to skip packages
that the Go type checker reports as ill-typed. For C, use `c-queries.py`
with the same compilation database as the SCIP indexer and clangd.

### Results across 6,783 files

The run selected 40,727 queries from Deckhouse Virtualization
(`bd0ffbae9`), KubeVirt (`53769009aa`), and FFmpeg 7.1.1. The Go oracle
included tests and skipped packages with type-check errors. The KubeVirt
sample includes 3,787 queries into vendored source. The named indexes
omit vendored definitions. FFmpeg used 1,945 configured translation
units and also sampled references in their headers.

| Dataset | Files | Queries | Universal Ctags | Original SCIP names | Ranked SCIP names | LSP |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Deckhouse Virtualization | 2,177 | 16,465 | 34.56% (5,690) | 67.28% (11,078) | 75.09% (12,363) | 100.00% (16,465) |
| KubeVirt | 1,876 | 13,767 | 24.10% (3,318) | 44.90% (6,182) | 52.63% (7,246) | 100.00% (13,767) |
| FFmpeg 7.1.1 | 2,730 | 10,495 | 14.18% (1,488) | 57.30% (6,014) | 66.26% (6,954) | 97.25% (10,206) |

| Dataset | Backend | First p50 / p95, ms | Repeat p50 / p95, ms | Peak RSS, MiB |
| --- | --- | ---: | ---: | ---: |
| Deckhouse Virtualization | ranked SCIP names | 0.209 / 17.621 | 0.205 / 17.932 | — |
| Deckhouse Virtualization | gopls | 37.445 / 122.678 | 0.130 / 2.332 | 2,135 |
| KubeVirt | ranked SCIP names | 0.157 / 8.215 | 0.149 / 16.886 | — |
| KubeVirt | gopls | 20.223 / 184.382 | 0.145 / 6.105 | 3,370 |
| FFmpeg 7.1.1 | ranked SCIP names | 0.124 / 9.567 | 0.124 / 9.586 | 12 |
| FFmpeg 7.1.1 | clangd | 34.541 / 54.383 | 0.107 / 0.186 | 636 |

The measured language servers were gopls 0.21.1 and clangd 19.1.7.
They ran one at a time in tmux after an out-of-memory failure during
parallel runs. gopls used `GOMAXPROCS=2`, a soft Go memory target of
1,800 MiB, and batches of 128 files. clangd used two workers and batches
of 160 files. RSS describes the backend process. Go's earlier stock Vim
runs did not collect RSS. The FFmpeg ranked run used batches of 200.

### Focused startup on 32 Deckhouse files

A separate sample selected one non-test file from each of 32 directories
and reused its eight queries across all modes. `scip-tags update -file`
used the Go import closure of the selected package and prioritized
references from the opening file. The gopls row comes from the same
queries in the large run above.

| Mode | Correct | First p50 / p95, ms | Repeat p50 / p95, ms |
| --- | ---: | ---: | ---: |
| ranked SCIP focused | 207 / 256 | 0.119 / 1.045 | 0.073 / 0.583 |
| ranked SCIP whole workspace | 196 / 256 | 0.250 / 17.508 | 0.178 / 17.822 |
| gopls | 256 / 256 | 37.707 / 96.538 | 0.130 / 1.642 |

The focused tags file was 452 KiB at the median. Preparing tags took
1.05 s at the median on the first measured run with the shared package
cache available, and 0.22 s on the repeat. A separate two-hop test in
Deckhouse ran 100 rounds of `Ctrl-]` and `Ctrl-T` in stock Vim. All
200 forward jumps reached the expected file, at 0.067 ms p50 and
0.075 ms p95.

## Reproduce

Run from the root of `scip-tags` with Go, Vim, Python ≥ 3.9, and Universal
Ctags on PATH. Use a disposable directory for each target project.

```sh
repo=$PWD
work=$(mktemp -d)
go build -o "$work/scip-tags" ./cmd/scip-tags
export PATH="$work:$PATH"
```

### Go

Install `scip-go` 0.2.10 and `gopls` 0.21.1 on PATH.

```sh
go mod download golang.org/x/mod@v0.33.0
cp -R "$(go env GOMODCACHE)/golang.org/x/mod@v0.33.0" "$work/xmod"
chmod -R u+w "$work/xmod"
(
    cd "$work/xmod"
    scip-go index --repository-remote=go.googlesource.com/mod --module-version=v0.33.0
    "$work/scip-tags" > tags
    ctags --options=NONE --languages=Go -R -f ctags.bench .
    go run -mod=mod "$repo/benchmarks/definition/go-queries.go" > "$work/go.jsonl"
)
python3 "$repo/benchmarks/definition/measure.py" "$work/xmod" "$work/go.jsonl" gopls
```

To compare the `godef` CLI and persistent `gopls` on the same 512 positions,
run the same benchmark with a deterministic sample.

```sh
GOBIN="$work" go install github.com/rogpeppe/godef@v1.2.0
python3 "$repo/benchmarks/definition/measure.py" "$work/xmod" "$work/go.jsonl" gopls \
    --sample 512 --godef-bin "$work/godef"
```

### C

Install `scip-clang` 0.4.3, `clangd` 19.1.7, `clang` 19.1.7 and the matching
libclang Python bindings. Set `LIBCLANG_FILE` to the library path if the
bindings cannot locate it. Use a Linux host with the native C development
headers installed. The compilation database below uses the host's target
and applies the same compiler arguments to every Lua translation unit.

```sh
curl -fsSL https://www.lua.org/ftp/lua-5.4.8.tar.gz | tar -xz -C "$work"
(
    cd "$work/lua-5.4.8"
    python3 - <<'PY'
import json
import shutil
import subprocess
from pathlib import Path

clang = shutil.which("clang")
resource = subprocess.check_output([clang, "-print-resource-dir"], text=True).strip()
target = subprocess.check_output([clang, "-dumpmachine"], text=True).strip().replace("-unknown-", "-")
commands = [
    dict(directory=str(Path.cwd()), file=str(path), arguments=[
        clang, "--target=" + target, "-resource-dir", resource, "-std=gnu99",
        "-DLUA_USE_LINUX", "-c", str(path),
    ])
    for path in sorted(Path("src").glob("*.c"))
]
Path("compile_commands.json").write_text(json.dumps(commands) + "\n")
PY
    scip-clang -j 4 --show-compiler-diagnostics
    "$work/scip-tags" > tags
    ctags --options=NONE --languages=C -R -f ctags.bench src
    python3 "$repo/benchmarks/definition/c-queries.py" > "$work/c.jsonl"
)
python3 "$repo/benchmarks/definition/measure.py" "$work/lua-5.4.8" "$work/c.jsonl" clangd
```
