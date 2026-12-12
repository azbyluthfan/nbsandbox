# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""Checks that the documentation's links resolve. make docs-check; CI runs it.

- Every relative link and image in a tracked Markdown file (and llms.txt)
  points at a tracked file or folder, and its #anchor at a heading of the
  Markdown file it names (GitHub's anchors: lowercase, punctuation removed
  except - and _, spaces to -, repeats get -1, -2, ...).
- Every Markdown path under docs/ (with an optional #anchor) named in another
  tracked text file (Go, YAML, scripts, the web UI) exists, and so does its
  anchor.
- The docs are a tree: docs/README.md links to every page under docs/ once,
  each folder's README.md and llms.txt list its pages, and every page starts
  with its breadcrumb line back up to docs/README.md.

A path git ignores (a local planning note) is accepted: it isn't published.
Standard library only; reads the repository, writes nothing.

    python3 scripts/check-doc-links.py
"""

import os
import re
import subprocess
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))

FENCE = re.compile(r"^\s*(```|~~~)")
HEADING = re.compile(r"^(#{1,6})\s+(.*?)\s*#*\s*$")
HTML_ANCHOR = re.compile(r"<a\s+(?:id|name)=\"([^\"]+)\"")
CODE_SPAN = re.compile(r"(`+)(.+?)\1")
# [text](target) and ![alt](target); the text may hold one level of brackets.
INLINE_LINK = re.compile(r"!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\]\(\s*<?([^()\s<>]*(?:\([^()\s]*\)[^()\s<>]*)*)>?(?:\s+\"[^\"]*\")?\s*\)")
REF_DEF = re.compile(r"^\s{0,3}\[[^\]]+\]:\s*<?(\S+?)>?(?:\s+\"[^\"]*\")?\s*$")
DOC_PATH = re.compile(r"(?<![\w.-])(docs/[\w./-]*?\.md)(?![\w])(#[\w-]+)?")
SCHEME = re.compile(r"^[a-zA-Z][a-zA-Z0-9+.-]*:")


def git(*args):
    return subprocess.run(["git", *args], cwd=ROOT, check=True, capture_output=True, text=True).stdout


def slug(text):
    """GitHub's anchor for a heading's text."""
    text = re.sub(r"!?\[([^\]]*)\]\([^)]*\)", r"\1", text)  # links: their text
    text = re.sub(r"<[^>]+>", "", text)  # inline HTML
    text = text.replace("`", "").replace("*", "")
    text = text.strip().lower()
    text = re.sub(r"[^\w\- ]", "", text)
    return text.replace(" ", "-")


def lines_outside_fences(text):
    fence = None
    for n, line in enumerate(text.split("\n"), 1):
        m = FENCE.match(line)
        if m:
            if fence is None:
                fence = m.group(1)
            elif m.group(1) == fence:
                fence = None
            continue
        if fence is None:
            yield n, line


class Repo:
    def __init__(self):
        self.files = set(git("ls-files", "-z").split("\0")) - {""}
        self.dirs = set()
        for f in self.files:
            d = os.path.dirname(f)
            while d and d not in self.dirs:
                self.dirs.add(d)
                d = os.path.dirname(d)
        self.anchors = {}
        self.ignored = {}

    def is_ignored(self, path):
        if path not in self.ignored:
            r = subprocess.run(["git", "check-ignore", "-q", "--no-index", path], cwd=ROOT)
            self.ignored[path] = r.returncode == 0
        return self.ignored[path]

    def anchors_of(self, path):
        if path not in self.anchors:
            with open(os.path.join(ROOT, path), encoding="utf-8") as f:
                text = f.read()
            seen, found = {}, set()
            for _, line in lines_outside_fences(text):
                m = HEADING.match(line)
                if m:
                    s = slug(m.group(2))
                    if s in seen:
                        seen[s] += 1
                        found.add("%s-%d" % (s, seen[s]))
                    else:
                        seen[s] = 0
                        found.add(s)
                found.update(HTML_ANCHOR.findall(line))
            self.anchors[path] = found
        return self.anchors[path]

    def check(self, path, anchor):
        """An error message, or None if path (from the root) and anchor resolve."""
        path = path.rstrip("/")
        if path in ("", "."):
            return None
        if path.startswith("../") or path == "..":
            return "points outside the repository"
        if path not in self.files and path not in self.dirs:
            if self.is_ignored(path):
                return None
            return "no such file: " + path
        if anchor and path in self.files and path.endswith(".md"):
            if anchor.lower() not in self.anchors_of(path):
                return "no heading #%s in %s" % (anchor, path)
        return None


def markdown_links(text):
    for n, line in lines_outside_fences(text):
        m = REF_DEF.match(line)
        if m:
            yield n, m.group(1)
            continue
        line = CODE_SPAN.sub(lambda c: " " * len(c.group(0)), line)
        for m in INLINE_LINK.finditer(line):
            yield n, m.group(2)


def linked_pages(repo, index):
    """How many times index links to each tracked file (anchors ignored)."""
    counts = {}
    if index not in repo.files:
        return counts
    with open(os.path.join(ROOT, index), encoding="utf-8") as fh:
        text = fh.read()
    for _, target in markdown_links(text):
        path = target.partition("#")[0]
        if not path or SCHEME.match(path):
            continue
        p = os.path.normpath(os.path.join(os.path.dirname(index), path))
        counts[p] = counts.get(p, 0) + 1
    return counts


def check_tree(repo):
    """The docs are a tree: docs/README.md lists every page once, each
    folder's README.md lists its pages, llms.txt lists them too, and every
    page starts with its breadcrumb back up to docs/README.md."""
    errors = []
    pages = sorted(f for f in repo.files if f.startswith("docs/") and f.endswith(".md"))
    root = linked_pages(repo, "docs/README.md")
    llms = linked_pages(repo, "llms.txt")
    for f in pages:
        if f == "docs/README.md":
            continue
        with open(os.path.join(ROOT, f), encoding="utf-8") as fh:
            first = fh.readline()
        if not first.startswith("[Docs]("):
            errors.append("%s:1: doesn't start with its breadcrumb ([Docs](...) › ...)" % f)
        if os.path.basename(f) == "README.md":
            continue
        if root.get(f, 0) != 1:
            errors.append("%s: docs/README.md links to it %d times, not once" % (f, root.get(f, 0)))
        if not llms.get(f):
            errors.append("%s: not in llms.txt" % f)
        folder = os.path.dirname(f)
        if folder != "docs" and not linked_pages(repo, folder + "/README.md").get(f):
            errors.append("%s: not in %s/README.md" % (f, folder))
    return errors


def main():
    repo = Repo()
    errors = []
    checked = 0
    for f in sorted(repo.files):
        full = os.path.join(ROOT, f)
        if not os.path.isfile(full):
            continue
        try:
            with open(full, encoding="utf-8") as fh:
                text = fh.read()
        except (UnicodeDecodeError, OSError):
            continue  # binary
        if f.endswith(".md") or f == "llms.txt":
            for n, target in markdown_links(text):
                if not target or SCHEME.match(target) or target.startswith("/"):
                    continue
                path, _, anchor = target.partition("#")
                if path:
                    resolved = os.path.normpath(os.path.join(os.path.dirname(f), path))
                    if path.endswith("/"):
                        resolved += "/"
                else:
                    resolved = f
                checked += 1
                problem = repo.check(resolved if resolved != "." else "", anchor)
                if problem:
                    errors.append("%s:%d: (%s) %s" % (f, n, target, problem))
        else:
            for n, line in enumerate(text.split("\n"), 1):
                for m in DOC_PATH.finditer(line):
                    checked += 1
                    problem = repo.check(m.group(1), (m.group(2) or "")[1:])
                    if problem:
                        errors.append("%s:%d: (%s%s) %s" % (f, n, m.group(1), m.group(2) or "", problem))
    tree = check_tree(repo)
    for e in errors + tree:
        print(e)
    if tree:
        print("doc tree: %d problems (see CONTRIBUTING.md, Conventions)" % len(tree))
    if errors:
        print("doc links: %d broken of %d checked" % (len(errors), checked))
    if errors or tree:
        return 1
    print("doc links: ok (%d checked); doc tree: ok" % checked)
    return 0


if __name__ == "__main__":
    sys.exit(main())
