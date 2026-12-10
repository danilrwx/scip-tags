# Copyright 2026 Daniil Antoshin
# SPDX-License-Identifier: Apache-2.0

"""Emit expected definition jumps from libclang and a compilation database."""

import json
import os
from collections import defaultdict
from functools import cache
from pathlib import Path

from clang.cindex import Config, CursorKind, Index, TranslationUnit

if library := os.environ.get("LIBCLANG_FILE"):
    Config.set_library_file(library)

root = Path.cwd()
compdb = json.loads(Path("compile_commands.json").read_text())
index = Index.create()
reference_kinds = {
    CursorKind.DECL_REF_EXPR,
    CursorKind.MEMBER_REF_EXPR,
    CursorKind.TYPE_REF,
    CursorKind.MACRO_INSTANTIATION,
}


@cache
def relative_path(filename):
    path = Path(filename).resolve()
    if not path.is_relative_to(root):
        return None
    return path.relative_to(root).as_posix()


@cache
def source_lines(path):
    return (root / path).read_bytes().split(b"\n")


def position(cursor):
    location = cursor.location
    if location.file is not None and (path := relative_path(location.file.name)):
        return (path, location.line, location.column)
    return None


def is_spelled_at(site, spelling):
    path, line, col = site
    if not spelling:
        return False
    source = source_lines(path)[line - 1]
    token = spelling.encode()
    start = col - 1
    end = start + len(token)
    return source[start:end] == token and (
        end == len(source) or not chr(source[end]).isalnum() and source[end] != ord("_")
    )


definitions = defaultdict(set)
uses = defaultdict(set)
for entry in compdb:
    # The Lua database uses argument arrays with "-c" and an input file.
    source = Path(entry["directory"]) / entry["file"]
    args = entry["arguments"][1:-2]
    tu = index.parse(
        str(source), args=args + ["-working-directory=" + entry["directory"]],
        options=TranslationUnit.PARSE_DETAILED_PROCESSING_RECORD,
    )
    errors = [str(d) for d in tu.diagnostics if d.severity >= d.Error]
    if errors:
        raise SystemExit("\n".join(errors))
    pending = list(tu.cursor.get_children())
    while pending:
        cursor = pending.pop()
        site = position(cursor)
        if site is None:
            continue
        pending.extend(cursor.get_children())
        if cursor.kind in reference_kinds:
            ref = cursor.referenced
            if ref is None or not is_spelled_at(site, ref.spelling):
                continue
            if cursor.kind == CursorKind.MACRO_INSTANTIATION:
                target = position(ref)
                if target:
                    # Macro redefinitions can have the same USR.
                    definitions[target].add(target[:2])
                    uses[site].add(target)
            elif usr := ref.get_usr():
                uses[site].add(usr)
        elif cursor.kind.is_declaration() and cursor.is_definition():
            if usr := cursor.get_usr():
                definitions[usr].add(site[:2])

for site, symbols in sorted(uses.items()):
    targets = set().union(*(definitions[symbol] for symbol in symbols))
    if len(targets) == 1:
        print(json.dumps([*site, *next(iter(targets))]))
