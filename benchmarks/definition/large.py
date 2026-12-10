# Copyright 2026 Daniil Antoshin
# SPDX-License-Identifier: Apache-2.0

"""Compare stock Vim with a language server across many source files."""

import argparse
import hashlib
import itertools
import json
import math
import os
import random
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import unquote, urlsplit

from measure import HERE, LSP


def sample_queries(path, per_file):
    sites = {}
    with path.open() as stream:
        for record in stream:
            file, row, col, target, target_line = json.loads(record)
            site = (file, row, col)
            expected = (target, target_line)
            if sites.setdefault(site, expected) != expected:
                sites[site] = None

    rng = random.Random(0)
    queries = []
    for _, group in itertools.groupby(sorted(sites), key=lambda site: site[0]):
        group = [(*site, *sites[site]) for site in group if sites[site] is not None]
        rng.shuffle(group)
        queries.extend(group[:per_file])
    return queries


def vim_jumps(root, queries, source_tags, memory=None):
    tags = root / "tags"
    # The benchmark needs a disposable project so that Vim uses its stock
    # tag search path and every backend runs against the same source tree.
    with tempfile.TemporaryDirectory() as work:
        input_path = Path(work) / "input.json"
        output_path = Path(work) / "output.json"
        input_path.write_text(json.dumps(queries))
        env = dict(os.environ, BENCH_INPUT=str(input_path), BENCH_OUTPUT=str(output_path))
        with tags.open("xb") as destination:
            try:
                with source_tags.open("rb") as source:
                    shutil.copyfileobj(source, destination)
                destination.flush()
                process = subprocess.run(
                    ["vim", "-Nu", "NONE", "-i", "NONE", "-n", "-es", "-S", str(HERE / "stock.vim")],
                    cwd=root, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE,
                    text=True, timeout=300,
                )
                if process.returncode:
                    raise RuntimeError(process.stderr[-4000:] or f"Vim exited with {process.returncode}")
                result = json.loads(output_path.read_text())
                if memory is not None and result["peak_rss_kib"]:
                    memory.append(result["peak_rss_kib"])
                return result["jumps"], 0
            finally:
                tags.unlink()


def lsp_jumps(root, queries, command, language, memory=None):
    env = os.environ.copy()
    if language == "go":
        goroot = subprocess.check_output(["go", "env", "GOROOT"], cwd=root, text=True).strip()
        env["PATH"] = str(Path(goroot) / "bin") + os.pathsep + env.get("PATH", "")

    with tempfile.TemporaryFile() as logs, subprocess.Popen(
        command, cwd=root, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=logs,
    ) as process:
        client = LSP(process)
        try:
            client.request("initialize", {
                "processId": os.getpid(),
                "rootUri": root.as_uri(),
                "capabilities": {
                    "general": {"positionEncodings": ["utf-16"]},
                    "textDocument": {"definition": {"linkSupport": True}},
                },
            })
            client.send(method="initialized", params={})
            results = []
            errors = 0
            first_error = ""
            groups = itertools.groupby(queries, key=lambda query: query[0])
            for number, (file, group) in enumerate(groups, 1):
                if number % 250 == 0:
                    print(f"{Path(command[0]).name}: processing source file {number}", file=sys.stderr, flush=True)
                document = root / file
                uri = document.as_uri()
                source = document.read_bytes()
                lines = source.split(b"\n")
                client.send(method="textDocument/didOpen", params={"textDocument": {
                    "uri": uri, "languageId": language, "version": 1, "text": source.decode(),
                }})
                for _, row, col, _, _ in group:
                    prefix = lines[row - 1][:col - 1].decode()
                    request = {
                        "textDocument": {"uri": uri},
                        "position": {"line": row - 1, "character": len(prefix.encode("utf-16-le")) // 2},
                    }
                    start = time.perf_counter()
                    try:
                        response = client.request("textDocument/definition", request)
                    except RuntimeError as err:
                        if not str(err).startswith("textDocument/definition:"):
                            raise
                        errors += 1
                        first_error = first_error or str(err)
                        response = None
                    elapsed = time.perf_counter() - start
                    locations = response or []
                    if isinstance(locations, dict):
                        locations = [locations]
                    first = []
                    if locations:
                        item = locations[0]
                        dest_uri = item.get("targetUri", item.get("uri"))
                        selection = item.get("targetSelectionRange", item.get("range"))
                        first = [unquote(urlsplit(dest_uri).path), selection["start"]["line"] + 1]
                    results.append((elapsed, first))
                client.send(method="textDocument/didClose", params={"textDocument": {"uri": uri}})
            if memory is not None:
                status = Path(f"/proc/{process.pid}/status").read_text()
                memory.extend(int(line.split()[1]) for line in status.splitlines() if line.startswith("VmHWM:"))
            client.request("shutdown")
            client.send(method="exit")
            process.wait(timeout=10)
            if errors == len(queries):
                raise RuntimeError(f"all definition requests failed: {first_error}")
            return results, errors
        except BaseException:
            if process.poll() is None:
                process.kill()
            process.wait()
            logs.seek(0)
            print(logs.read().decode(errors="replace")[-8000:])
            raise


def summarize(root, queries, results, errors):
    first, repeat = [], []
    source = None
    correct = missing = 0
    if len(queries) != len(results):
        raise ValueError(f"{len(queries)} queries, {len(results)} results")
    for query, (seconds, target) in zip(queries, results):
        elapsed = seconds * 1000
        if query[0] == source:
            repeat.append(elapsed)
        else:
            source = query[0]
            first.append(elapsed)
        if not target:
            missing += 1
        elif (str(Path(target[0]).resolve()), target[1]) == (str(root / query[3]), query[4]):
            correct += 1

    def latency(times):
        if not times:
            return [None, None]
        return [statistics.median(times), sorted(times)[math.ceil(len(times) * .95) - 1]]

    return dict(correct=correct, missing=missing, wrong=len(queries)-correct-missing,
                queries=len(queries), files=len(first), first_ms=latency(first),
                repeat_ms=latency(repeat), rpc_errors=errors)


def measure_batches(root, queries, mode, backend, batch_files, checkpoints):
    results = []
    memory = []
    errors = 0
    files = [list(group) for _, group in itertools.groupby(queries, key=lambda query: query[0])]
    for start in range(0, len(files), batch_files):
        batch = list(itertools.chain.from_iterable(files[start:start + batch_files]))
        checkpoint = None
        if checkpoints is not None:
            data = json.dumps([str(root), mode, batch]).encode()
            checkpoint = checkpoints / (hashlib.sha256(data).hexdigest() + ".json")
        if checkpoint is not None and checkpoint.exists():
            saved = json.loads(checkpoint.read_text())
        else:
            peak = []
            jumps, count = backend(batch, peak)
            saved = {"jumps": jumps, "errors": count, "peak": peak}
            if checkpoint is not None:
                partial = checkpoint.with_suffix(".partial")
                partial.write_text(json.dumps(saved))
                partial.replace(checkpoint)
        results.extend(saved["jumps"])
        errors += saved["errors"]
        memory.extend(saved["peak"])
        print(f"{mode}: {min(start + batch_files, len(files))}/{len(files)} files", file=sys.stderr, flush=True)

    return {"mode": mode, **summarize(root, queries, results, errors),
            "peak_rss_mib": max(memory) / 1024 if memory else None, "batch_files": batch_files}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("oracle", type=Path)
    parser.add_argument("language", choices=["go", "c"])
    parser.add_argument("--tags", action="append", default=[], metavar="LABEL=FILE")
    parser.add_argument("--server-bin")
    parser.add_argument("--per-file", type=int, default=8)
    parser.add_argument("--batch-files", type=int, default=150)
    parser.add_argument("--checkpoints", type=Path)
    args = parser.parse_args()
    if args.per_file < 1 or args.batch_files < 1:
        parser.error("--per-file and --batch-files must be positive")
    if args.checkpoints is not None:
        args.checkpoints.mkdir(parents=True, exist_ok=True)
    root = args.root.resolve()
    queries = sample_queries(args.oracle, args.per_file)
    if not queries:
        parser.error("no unambiguous queries")
    print(json.dumps({"project": str(root), "files": len({q[0] for q in queries}), "queries": len(queries)}), flush=True)
    for entry in args.tags:
        label, path = entry.split("=", 1)
        result = measure_batches(root, queries, label, lambda batch, peak: vim_jumps(root, batch, Path(path), peak),
                                 args.batch_files, args.checkpoints)
        print(json.dumps(result), flush=True)
    if args.server_bin:
        server = "gopls" if args.language == "go" else "clangd"
        command = [args.server_bin]
        if server == "clangd":
            command += ["--log=error", "--clang-tidy=0", "-j=2"]
        result = measure_batches(root, queries, server,
                                 lambda batch, peak: lsp_jumps(root, batch, command, args.language, peak),
                                 args.batch_files, args.checkpoints)
        print(json.dumps(result), flush=True)


if __name__ == "__main__":
    main()
