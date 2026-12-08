#!/usr/bin/env python3
# Copyright 2026 Zyvor · https://zyvor.dev
# SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0
"""check_docs.py -- relative links, anchors and Helm --set keys in the Markdown docs.

- every relative link in a tracked *.md file points at a file that exists;
- every #anchor on such a link matches a heading of the target;
- a page under docs/ does not link relatively to a file outside docs/, which
  would be broken on the docs site;
- every key passed to --set / `kaironctl config set` for this chart exists in
  charts/kairon/values.yaml.
"""
import re
import subprocess
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
DOCS = ROOT / "docs"
FENCE = re.compile(r"^\s*(```|~~~)")
LINK = re.compile(r"\]\(\s*<?([^)<>\s]+)>?(?:\s+\"[^\"]*\")?\s*\)")
SET = re.compile(r"(?:--set(?:-string)?[ =]|kaironctl config (?:set|unset|get) )['\"]?([A-Za-z][A-Za-z0-9_.\[\]\\-]*)")
# --set arguments of other products' charts.
FOREIGN = re.compile(r"\b(netra|kavach|veyron|cilium|prometheus|grafana|cert-manager)/|\./(zyvor-netra|helm/kavach)|helm/(netra|kavach)")


def tracked():
    out = subprocess.run(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "*.md"],
        cwd=ROOT, capture_output=True, text=True, check=True,
    ).stdout.splitlines()
    return [ROOT / p for p in out if (ROOT / p).is_file() and "node_modules" not in p]


def prose(text):
    """(line number, line) outside fenced code blocks."""
    fenced = False
    for number, line in enumerate(text.splitlines(), 1):
        if FENCE.match(line):
            fenced = not fenced
        elif not fenced:
            yield number, line


def slug(heading):
    heading = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", heading)
    heading = heading.replace("`", "").replace("*", "").strip().lower()
    return re.sub(r"[^\w\- ]", "", heading).replace(" ", "-")


def anchors(path, cache={}):
    if path not in cache:
        seen, found = {}, set()
        text = path.read_text(encoding="utf-8")
        for _, line in prose(text):
            m = re.match(r"#{1,6}\s+(.*?)\s*#*\s*$", line)
            if m:
                s = slug(m[1])
                found.add(f"{s}-{seen[s]}" if s in seen else s)
                seen[s] = seen.get(s, 0) + 1
        found.update(re.findall(r"""<a\s+(?:name|id)=["']([^"']+)""", text))
        cache[path] = found
    return cache[path]


def check_links(path, errors):
    rel = path.relative_to(ROOT)
    for number, line in prose(path.read_text(encoding="utf-8")):
        for target in LINK.findall(re.sub(r"`[^`]*`", "``", line)):
            if re.match(r"[a-z][a-z0-9+.-]*:", target):
                continue
            file_part, _, anchor = target.partition("#")
            dest = (path.parent / file_part).resolve() if file_part else path
            where = f"{rel}:{number}: {target}"
            if not dest.exists():
                errors.append(f"{where}: no such file")
                continue
            if path.is_relative_to(DOCS) and path.name != "README.md" and not dest.is_relative_to(DOCS):
                errors.append(f"{where}: leaves docs/; use a full GitHub URL")
            if anchor and dest.suffix == ".md" and anchor not in anchors(dest):
                errors.append(f"{where}: no such heading")


def known(values, key):
    node = values
    for part in re.split(r"(?<!\\)\.", key):
        name = part.split("[")[0].replace("\\", "")
        if not isinstance(node, dict) or not node:
            return True  # free-form map, list or scalar parent
        if name not in node:
            return False
        node = node[name]
        if "[" in part:
            return True
    return True


def check_set_keys(path, values, errors):
    text = re.sub(r"\\\n\s*", " ", path.read_text(encoding="utf-8"))
    for line in text.splitlines():
        if FOREIGN.search(line):
            continue
        for key in SET.findall(line):
            key = key.rstrip(".")
            # A bare word is a placeholder (KEY=VALUE), not a chart value.
            if "." in key and not known(values, key):
                errors.append(f"{path.relative_to(ROOT)}: unknown Helm value {key}")


def main():
    values = yaml.safe_load((ROOT / "charts" / "kairon" / "values.yaml").read_text())
    errors = []
    files = tracked()
    for path in files:
        check_links(path, errors)
        # Release notes describe past charts.
        if path.name != "RELEASE_NOTES.md":
            check_set_keys(path, values, errors)
    for e in errors:
        print(e, file=sys.stderr)
    print(f"checked {len(files)} Markdown files: {len(errors)} problem(s)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
