#!/usr/bin/env python3
"""Check the one reviewed workflow in two exact disposable Git trees."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess


WORKFLOW = "factory-fixture.yml"
TEMPLATE = Path(__file__).resolve().parents[1] / "examples" / "github-draft-fixture" / WORKFLOW


def git(repository, *args):
    environment = {
        "PATH": os.environ["PATH"],
        "LC_ALL": "C",
        "GIT_ALLOW_PROTOCOL": "",
        "GIT_CONFIG_GLOBAL": os.devnull,
        "GIT_CONFIG_NOSYSTEM": "1",
        "GIT_NO_LAZY_FETCH": "1",
        "GIT_OPTIONAL_LOCKS": "0",
        "GIT_TERMINAL_PROMPT": "0",
    }
    command = ["git", "--no-replace-objects", "-C", str(repository), *args]
    try:
        return subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              stderr=subprocess.DEVNULL, env=environment, timeout=8, check=True).stdout
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
        raise ValueError(f"Git {args[0]} could not verify the fixture objects") from error


def exact_commit(repository, revision):
    if not re.fullmatch(r"[0-9a-f]+", revision):
        raise ValueError("supply full lowercase Git commit IDs")
    resolved = git(repository, "rev-parse", "--verify", "--end-of-options", revision + "^{commit}")
    if resolved != revision.encode("ascii") + b"\n":
        raise ValueError("the supplied ID does not resolve to the exact commit")


def tree_entries(repository, treeish):
    records = git(repository, "ls-tree", "-z", treeish).split(b"\0")
    return [parse_entry(record) for record in records[:-1]]


def parse_entry(record):
    metadata, name = record.split(b"\t", 1)
    mode, kind, object_id = metadata.split(b" ")
    return name, mode, kind, object_id.decode("ascii")


def child_tree(repository, treeish, name):
    matching = [entry for entry in tree_entries(repository, treeish) if entry[0].lower() == name]
    if len(matching) != 1 or matching[0][:3] != (name, b"040000", b"tree"):
        raise ValueError(f"expected one Git tree named {name.decode('ascii')}")
    return matching[0][3]


def inspect_revision(repository, revision, expected):
    github_tree = child_tree(repository, revision, b".github")
    workflows_tree = child_tree(repository, github_tree, b"workflows")
    entries = tree_entries(repository, workflows_tree)
    if len(entries) != 1 or entries[0][:3] != (WORKFLOW.encode("ascii"), b"100644", b"blob"):
        raise ValueError("expected the sole fixture workflow as a regular nonexecutable file")
    blob = entries[0][3]
    if git(repository, "cat-file", "-s", blob) != f"{len(expected)}\n".encode("ascii") or (
        git(repository, "cat-file", "blob", blob) != expected
    ):
        raise ValueError("fixture workflow differs from the reviewed bytes")
    return git(repository, "rev-parse", "--verify", "--end-of-options", revision + "^{tree}").decode("ascii").strip()


def check(repository, base, head):
    if base == head:
        raise ValueError("fixture candidate must use a different commit")
    for revision in (base, head):
        exact_commit(repository, revision)
    git(repository, "merge-base", "--is-ancestor", base, head)
    expected = TEMPLATE.read_bytes()
    trees = {}
    for label, revision in (("base", base), ("head", head)):
        try:
            trees[label] = {"commit": revision, "tree": inspect_revision(repository, revision, expected)}
        except ValueError as error:
            raise ValueError(f"{label} tree: {error}") from error
    return {"state": "fixture_workflow_bytes_match", "base": trees["base"], "head": trees["head"],
            "workflow_path": f".github/workflows/{WORKFLOW}",
            "workflow_sha256": hashlib.sha256(expected).hexdigest()}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repository", type=Path, required=True, help="trusted local Git object store")
    parser.add_argument("--base", required=True, help="exact enrolled commit ID")
    parser.add_argument("--head", required=True, help="exact reviewed candidate commit ID")
    args = parser.parse_args()
    try:
        result = check(args.repository.resolve(strict=True), args.base, args.head)
    except (KeyError, OSError, ValueError) as error:
        parser.exit(1, f"fixture workflow inspection refused: {error}\n")
    print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
