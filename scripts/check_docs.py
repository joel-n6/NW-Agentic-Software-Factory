"""Check local links and the public backlog without extra dependencies."""

import json
import re
from datetime import date
from pathlib import Path
from urllib.parse import unquote, urlsplit


ROOT = Path(__file__).resolve().parents[1]
DOCS = ROOT / "docs"
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})(.*)$")
INLINE_CODE = re.compile(r"(`+)[^`]*?\1")
LINK = re.compile(r"(?<!\\)\[[^\]\n]+\]\(\s*(<[^>\n]+>|[^\s)]+)")
REFERENCE = re.compile(r"^ {0,3}\[[^\]\n]+\]:\s*(<[^>\n]+>|\S+)")
PHASE = re.compile(r"^### Phase (\d+) — ")
PLAN_ISSUE = re.compile(r"^- \*\*(F\d{2,}) — ")
ADR_FILE = re.compile(r"(\d{4})-[a-z0-9-]+\.md")
ADR_SECTIONS = ("Context", "Decision", "Alternatives", "Consequences", "Evidence and revisit conditions")


def markdown_lines(path):
    """Yield original line numbers and prose outside fenced examples."""
    fence = None
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        marker = FENCE.match(line)
        if marker:
            token, suffix = marker.groups()
            if fence is None:
                fence = token
            elif token[0] == fence[0] and len(token) >= len(fence) and not suffix.strip():
                fence = None
            continue
        if fence is None:
            yield number, line


def check_links(errors):
    paths = [*ROOT.glob("*.md"), *DOCS.rglob("*.md"), *(ROOT / ".github").rglob("*.md")]
    for path in sorted(paths):
        for number, line in markdown_lines(path):
            prose = INLINE_CODE.sub("", line)
            matches = [*LINK.finditer(prose), *REFERENCE.finditer(prose)]
            for match in matches:
                raw = match[1].removeprefix("<").removesuffix(">")
                try:
                    url = urlsplit(raw)
                    if url.scheme or url.netloc or not url.path or url.path.startswith("/"):
                        continue
                    target = (path.parent / unquote(url.path)).resolve()
                    target.relative_to(ROOT)
                    if target.exists():
                        continue
                except ValueError:
                    pass
                errors.append(f"{path.relative_to(ROOT)}:{number}: invalid local link {raw!r}")


def by_key(records, key_pattern, label):
    index = {}
    for record in records:
        key = record["key"]
        if not re.fullmatch(key_pattern, key) or key in index:
            raise ValueError(f"invalid or duplicate {label} key {key!r}")
        index[key] = record
    return index


def prerequisite_sets(index, label, allow_alternatives=False):
    """Validate graph edges, including each possible issue prerequisite."""
    visited = {}
    active = []

    def visit(key):
        if key in active:
            raise ValueError(f"{label} dependency cycle: {' -> '.join([*active, key])}")
        if key in visited:
            return visited[key]
        active.append(key)
        parents = index[key]["dependsOn"]
        if not isinstance(parents, list) or len(set(parents)) != len(parents):
            raise ValueError(f"invalid dependencies for {key}: {parents!r}")
        if allow_alternatives and "requiresOneOf" in index[key]:
            choices = index[key]["requiresOneOf"]
            if (not isinstance(choices, list) or len(choices) < 2
                    or any(not isinstance(choice, str) for choice in choices)
                    or len(set(choices)) != len(choices) or not set(parents).isdisjoint(choices)):
                raise ValueError(f"invalid prerequisite alternatives for {key}: {choices!r}")
            # Each listed option must be usable, so check every edge for cycles.
            parents = parents + choices
        all_parents = set(parents)
        for parent in parents:
            if parent not in index:
                raise ValueError(f"{key} depends on unknown {label} {parent}")
            all_parents.update(visit(parent))
        active.pop()
        visited[key] = all_parents
        return all_parents

    for key in index:
        visit(key)
    return visited


def check_backlog():
    backlog = json.loads((DOCS / "backlog.json").read_text(encoding="utf-8"))
    if backlog["schemaVersion"] != 1:
        raise ValueError("unsupported backlog schema version")
    milestones = by_key(backlog["milestones"], r"M[1-9]\d*", "milestone")
    issues = by_key(backlog["issues"], r"F\d{2,}", "issue")
    for key, milestone in milestones.items():
        for field in ("title", "acceptance"):
            if not isinstance(milestone.get(field), str) or not milestone[field].strip():
                raise ValueError(f"{key} requires nonempty {field}")
    for key, issue in issues.items():
        if issue.get("priority", "normal") not in ("high", "normal", "low"):
            raise ValueError(f"{key} has invalid priority")
        for field in ("title", "scope"):
            if not isinstance(issue.get(field), str) or not issue[field].strip():
                raise ValueError(f"{key} requires nonempty {field}")
        criteria = issue.get("acceptance")
        if not isinstance(criteria, list) or not criteria or any(not isinstance(item, str) or not item.strip() for item in criteria):
            raise ValueError(f"{key} requires nonempty acceptance criteria")
        expected = issue["scope"] + "\n\nAcceptance criteria\n\n" + "\n".join("- " + item for item in criteria)
        if issue.get("description") != expected:
            raise ValueError(f"{key} import description differs from scope and acceptance")
    earlier_milestones = prerequisite_sets(milestones, "milestone")
    prerequisite_sets(issues, "issue", allow_alternatives=True)

    plan = {}
    phase_acceptance = {}
    phase = None
    for _, line in markdown_lines(DOCS / "implementation-plan.md"):
        if heading := PHASE.match(line):
            phase = f"M{heading[1]}"
            if phase in plan:
                raise ValueError(f"duplicate phase {phase} in implementation plan")
            plan[phase] = []
        if match := PLAN_ISSUE.match(line):
            if phase is None:
                raise ValueError(f"{match[1]} occurs before the first plan phase")
            plan[phase].append(match[1])
        if line.startswith("**Accept:** "):
            if phase is None or phase in phase_acceptance:
                raise ValueError("phase acceptance must occur once per phase")
            phase_acceptance[phase] = line.removeprefix("**Accept:** ")

    if list(plan) != list(milestones):
        raise ValueError("plan phases and ordered backlog milestones differ")
    listed = []
    for key, milestone in milestones.items():
        if phase_acceptance.get(key) != milestone["acceptance"]:
            raise ValueError(f"plan and backlog acceptance differ for {key}")
        if milestone["issueKeys"] != plan[key]:
            raise ValueError(f"plan and backlog list different issues for {key}")
        for issue_key in plan[key]:
            if issues[issue_key]["milestone"] != key:
                raise ValueError(f"wrong milestone for {issue_key}")
            allowed = earlier_milestones[key] | {key}
            issue = issues[issue_key]
            for parent in issue["dependsOn"] + issue.get("requiresOneOf", []):
                if issues[parent]["milestone"] not in allowed:
                    raise ValueError(f"{issue_key} depends on {parent} outside its milestone prerequisites")
        listed.extend(plan[key])
    if len(set(listed)) != len(listed) or set(listed) != set(issues):
        raise ValueError("every backlog issue must appear in exactly one plan phase")
    return len(issues), len(milestones)


def check_adrs():
    directory = DOCS / "adr"
    index = (directory / "README.md").read_text(encoding="utf-8")
    records = {}
    for path in sorted(directory.glob("*.md")):
        if path.name in {"README.md", "template.md"}:
            continue
        match = ADR_FILE.fullmatch(path.name)
        if not match or match[1] in records:
            raise ValueError(f"invalid or duplicate ADR identity: {path.name}")
        identity = match[1]
        content = path.read_text(encoding="utf-8")
        if not content.startswith(f"# ADR-{identity}: "):
            raise ValueError(f"ADR title and filename differ: {path.name}")
        metadata = {}
        for field in ("Status", "Date", "Decision authority"):
            values = re.findall(rf"^{field}: (.+)$", content, re.MULTILINE)
            if len(values) != 1:
                raise ValueError(f"{path.name} requires exactly one {field}")
            metadata[field] = values[0]
        if metadata["Status"] not in {"Proposed", "Accepted", "Rejected", "Superseded"}:
            raise ValueError(f"invalid ADR status: {path.name}")
        date.fromisoformat(metadata["Date"])
        for section in ADR_SECTIONS:
            if f"\n## {section}\n" not in content:
                raise ValueError(f"{path.name} missing section: {section}")
        records[identity] = (path.name, metadata["Status"])
    indexed = re.findall(r"^\| \[(\d{4})\]\(([^)]+)\) \| (\w+) \|", index, re.MULTILINE)
    if len(indexed) != len(records) or {key: (name, status) for key, name, status in indexed} != records:
        raise ValueError("ADR index must list every record exactly once with matching filename and status")
    if not records:
        raise ValueError("ADR index contains no decisions")
    return len(records)


def main():
    errors = []
    check_links(errors)
    try:
        issue_count, milestone_count = check_backlog()
    except (KeyError, TypeError, ValueError) as error:
        errors.append(f"docs/backlog.json: {error}")
    try:
        adr_count = check_adrs()
    except (OSError, ValueError) as error:
        errors.append(f"docs/adr: {error}")
    if errors:
        print("\n".join(errors))
        return 1
    print(f"Local links, {adr_count} ADRs, and backlog valid: {issue_count} issues across {milestone_count} milestones.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
