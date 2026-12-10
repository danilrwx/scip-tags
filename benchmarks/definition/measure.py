# Copyright 2026 Daniil Antoshin
# SPDX-License-Identifier: Apache-2.0

import argparse
import json
import math
import os
import random
import statistics
import subprocess
import tempfile
import time
from pathlib import Path
from urllib.parse import unquote, urlsplit

HERE = Path(__file__).resolve().parent


def vim_jumps(root, queries, tags, plugin=""):
    with tempfile.TemporaryDirectory() as work:
        input_path = Path(work) / "input.json"
        output_path = Path(work) / "output.json"
        input_path.write_text(json.dumps(queries))
        env = dict(os.environ, BENCH_TAGS=tags, BENCH_PLUGIN=str(plugin),
                   BENCH_INPUT=str(input_path), BENCH_OUTPUT=str(output_path))
        try:
            subprocess.run(
                ["vim", "-Nu", "NONE", "-i", "NONE", "-n", "-es", "-V1", "-S", str(HERE / "jump.vim")],
                cwd=root, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, timeout=300, check=True,
            )
        except subprocess.CalledProcessError as error:
            raise SystemExit(error.stderr) from error
        return [(seconds, [tuple(target)] if target else [])
                for seconds, target in json.loads(output_path.read_text())]


class LSP:
    def __init__(self, process):
        self.process = process
        self.request_id = 0

    def send(self, **message):
        body = json.dumps(dict(message, jsonrpc="2.0")).encode()
        self.process.stdin.write(f"Content-Length: {len(body)}\r\n\r\n".encode() + body)
        self.process.stdin.flush()

    def receive(self):
        headers = {}
        while True:
            line = self.process.stdout.readline()
            if not line:
                raise RuntimeError(f"LSP process stopped (exit status {self.process.poll()})")
            if line == b"\r\n":
                break
            key, value = line.split(b":", 1)
            headers[key.lower()] = value.strip()
        return json.loads(self.process.stdout.read(int(headers[b"content-length"])))

    def request(self, method, params=None):
        self.request_id += 1
        self.send(id=self.request_id, method=method, params=params)
        while True:
            message = self.receive()
            if "id" not in message:
                continue
            if "method" in message:
                result = None
                if message["method"] == "workspace/configuration":
                    result = [None] * len(message["params"]["items"])
                self.send(id=message["id"], result=result)
                continue
            if message["id"] == self.request_id:
                if "error" in message:
                    raise RuntimeError(f"{method}: {message['error']}")
                return message.get("result")


def lsp_jumps(root, queries, command, language):
    with tempfile.TemporaryFile() as logs, subprocess.Popen(
        command, cwd=root, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=logs,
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
            lines = {}
            warmup = {}
            for query in queries:
                file = query[0]
                if file in lines:
                    continue
                warmup[file] = query
                document = root / file
                source = document.read_bytes()
                lines[file] = source.split(b"\n")
                client.send(method="textDocument/didOpen", params={"textDocument": {
                    "uri": document.as_uri(), "languageId": language, "version": 1,
                    "text": source.decode(),
                }})

            def jump(query):
                file, row, col = query[:3]
                prefix = lines[file][row - 1][:col - 1].decode()
                character = len(prefix.encode("utf-16-le")) // 2
                request = {
                    "textDocument": {"uri": (root / file).as_uri()},
                    "position": {"line": row - 1, "character": character},
                }
                start = time.perf_counter()
                response = client.request("textDocument/definition", request)
                elapsed = time.perf_counter() - start
                targets = []
                locations = response or []
                if isinstance(locations, dict):
                    locations = [locations]
                for item in locations:
                    uri = item.get("targetUri", item.get("uri"))
                    selection = item.get("targetSelectionRange", item.get("range"))
                    targets.append((unquote(urlsplit(uri).path), selection["start"]["line"] + 1))
                return elapsed, targets

            results = []
            for query in queries:
                if query[0] in warmup:
                    jump(warmup.pop(query[0]))
                results.append(jump(query))
            client.request("shutdown")
            client.send(method="exit")
            process.wait(timeout=10)
            return results
        except BaseException:
            process.kill()
            process.wait()
            logs.seek(0)
            print(logs.read().decode(errors="replace")[-8000:])
            raise


def godef_jumps(root, queries, command):
    line_offsets = {}
    results = []
    for file, line, col, _, _ in queries:
        if file not in line_offsets:
            offsets = [0]
            for source_line in (root / file).read_bytes().split(b"\n"):
                offsets.append(offsets[-1] + len(source_line) + 1)
            line_offsets[file] = offsets
        offset = line_offsets[file][line - 1] + col - 1
        start = time.perf_counter()
        completed = subprocess.run(
            [command, "-json", "-f", file, "-o", str(offset)],
            cwd=root, capture_output=True, timeout=30,
        )
        elapsed = time.perf_counter() - start
        targets = []
        if completed.returncode == 0:
            location = json.loads(completed.stdout)
            if location["filename"]:
                targets.append((str(root / location["filename"]), location["line"]))
        results.append((elapsed, targets))
    return results


def report(label, root, queries, results):
    if len(queries) != len(results):
        raise ValueError(f"{label}: expected {len(queries)} results, got {len(results)}")
    durations = sorted(seconds * 1000 for seconds, _ in results)
    correct = miss = 0
    for query, (_, targets) in zip(queries, results):
        expected = (str(root / query[3]), query[4])
        # Ctrl-] uses the first match. Apply the same rule to LSP responses.
        if not targets:
            miss += 1
        elif (str(Path(targets[0][0]).resolve()), targets[0][1]) == expected:
            correct += 1
    p50 = statistics.median(durations)
    p95 = durations[math.ceil(0.95 * len(durations)) - 1]
    total = len(queries)
    print(f"| {label} | {correct}/{total} ({correct / total:.2%}) | {total - correct - miss}"
          f" | {miss} | {p50:.3f} | {p95:.3f} |", flush=True)


def main():
    parser = argparse.ArgumentParser(description="Benchmark definition jumps and warm lookup latency.")
    parser.add_argument("root", type=Path)
    parser.add_argument("queries", type=Path, help="JSONL from go-queries.go or c-queries.py")
    parser.add_argument("server", choices=["gopls", "clangd"])
    parser.add_argument("--server-bin", help="Override the executable path for the selected server")
    parser.add_argument("--sample", type=int, help="Limit every mode to the same deterministic sample")
    parser.add_argument("--godef-bin", help="Also test one new godef process per Go query")
    args = parser.parse_args()
    if args.sample is not None and args.sample < 1:
        parser.error("--sample must be positive")
    if args.godef_bin and args.server != "gopls":
        parser.error("--godef-bin requires a Go project (gopls)")
    root = args.root.resolve()
    for name in ("tags", "ctags.bench"):
        if not (root / name).is_file():
            parser.error(f"missing {root / name}")
    queries = sorted({tuple(json.loads(line)) for line in args.queries.read_text().splitlines()})
    if not queries:
        parser.error("no queries")
    random.Random(0).shuffle(queries)
    if args.sample is not None:
        queries = queries[:args.sample]
    queries.sort(key=lambda query: query[0])
    print("| Mode | Correct | Wrong | Missing | p50, ms | p95, ms |", flush=True)
    print("| --- | ---: | ---: | ---: | ---: | ---: |", flush=True)
    report("Universal Ctags", root, queries, vim_jumps(root, queries, "ctags.bench"))
    report("SCIP name tags only", root, queries, vim_jumps(root, queries, "tags"))
    plugin = HERE.parent.parent / "vim" / "scip-tags.vim"
    report("scip-tags cached positions", root, queries, vim_jumps(root, queries, "tags", plugin))
    command = [args.server_bin or args.server]
    if args.server == "clangd":
        command += ["--log=error", "--clang-tidy=0"]
    report(args.server, root, queries, lsp_jumps(root, queries, command, "go" if args.server == "gopls" else "c"))
    if args.godef_bin:
        report("godef (process per jump)", root, queries, godef_jumps(root, queries, args.godef_bin))


if __name__ == "__main__":
    main()
