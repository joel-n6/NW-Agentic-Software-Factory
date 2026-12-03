"""Measure two explicit native Claude skill turns against private loopback."""

import hashlib
from http.server import HTTPServer
import json
import os
from pathlib import Path
import re
import runpy
import socket
import stat
import subprocess
import sys
import tempfile
from threading import Event, Thread
import time
from urllib.parse import urlsplit


SMOKE = runpy.run_path(str(Path(__file__).with_name("claude.py")))
FixtureError = SMOKE["FixtureError"]
BINARY = SMOKE["BINARY"]
MODEL = SMOKE["MODEL"]
WORK = Path("/run/factory-work")
SETTINGS = "settings.json"
ROLE = "instructions.md"
SCOPES = ("factory", "project")
AMBIENT = "FACTORY_CLAUDE_REVIEW_AMBIENT_MARKER"
STARTUP_AMBIENT_ALIAS = "ambient-review-fixture"
MAX_PAYLOAD = 73728
MAX_CONTENT = 16384
ALIAS = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?")
DIGEST = re.compile(r"[0-9a-f]{64}")
NATIVE_HEADER = "Base directory for this skill: "
ANSWERS = ("fixture-factory-skill-read", "fixture-review-complete")
# The pinned CLI includes bundled skill names in startup metadata even with
# callable tools disabled. Only the approved aliases may reach Messages.
BUNDLED_SKILLS = {
    "deep-research", "dataviz", "update-config", "verify", "debug", "code-review", "simplify", "batch",
    "fewer-permission-prompts", "doctor", "loop", "claude-api", "workflow-authoring", "run",
    "run-skill-generator", "plugin-authoring",
}


def require(condition, reason):
    if not condition:
        raise FixtureError(reason)


def decode(data):
    def object_pairs(pairs):
        value = dict(pairs)
        require(len(value) == len(pairs), "duplicate JSON member")
        return value

    return json.loads(data, object_pairs_hook=object_pairs)


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def skill_path(alias):
    return f"skills/{alias}/SKILL.md"


def staged_path(root, name):
    if name == SETTINGS:
        return root / "repo" / ".claude" / name
    if name == ROLE:
        return root / name
    alias = name.split("/")[1]
    scope = alias.split("-", 1)[0]
    return root / f"{scope}-pack" / ".claude" / name


def reviewed_paths(review):
    require(isinstance(review, dict) and set(review) == {"role_sha256", *SCOPES}
            and DIGEST.fullmatch(review["role_sha256"]), "unexpected reviewer binding")
    paths = {SETTINGS, ROLE}
    for scope in SCOPES:
        selected = review[scope]
        require(isinstance(selected, dict) and set(selected) == {"alias", "body_sha256"},
                "unexpected skill binding")
        alias = selected["alias"]
        prefix = scope + "-"
        require(isinstance(alias, str) and ALIAS.fullmatch(alias) and alias.startswith(prefix)
                and ALIAS.fullmatch(alias[len(prefix):]) and DIGEST.fullmatch(selected["body_sha256"]),
                "unsupported native skill alias or pin")
        paths.add(skill_path(alias))
    return paths


def static_text(text):
    return not (any(token in text for token in "$!`@<>\r\0\ufeff") or NATIVE_HEADER.rstrip() in text)


def trim_skill_body(body):
    trimmed = body.strip(" \t\n")
    require(trimmed and trimmed == trimmed.strip() and "\ufeff" not in trimmed,
            "unsupported whitespace at skill body edges")
    return trimmed


def skill_body(content, alias):
    front, delimiter, body = content.partition("\n---\n")
    fields = front.split("\n")
    require(delimiter and len(fields) == 3 and fields[0] == "---"
            and fields[1] == "name: " + alias and fields[2].startswith("description: "),
            "unsupported static skill frontmatter")
    description = decode(fields[2][len("description: "):])
    require(isinstance(description, str) and description.strip() and static_text(description)
            and static_text(body), "unsupported static skill content or expansion")
    trim_skill_body(body)
    return body


def validate_payload(payload, binding):
    require(set(payload) == {"binding", "manifest_json", "files", "review"} and payload["binding"] == binding,
            "reviewer input does not match the prepared binding")
    manifest_json = payload["manifest_json"]
    require(sha(manifest_json) == binding["manifest_sha256"], "reviewer manifest digest mismatch")
    manifest = decode(manifest_json)
    route = manifest["model_route"]
    require(manifest["schema_version"] == 1 and manifest["subject_revision"] == binding["subject_revision"]
            and manifest["harness"] == "claude-code" and manifest["harness_platform"] == "linux-arm64"
            and manifest["harness_version"] == SMOKE["VERSION"] and manifest["harness_sha256"] == SMOKE["BINARY_SHA256"]
            and manifest["role"] == "reviewer" and manifest["worktree_access_intent"] == "read-only"
            and manifest["mcp_route"] == "disabled" and route["model"] == MODEL
            and route == {"id": "anthropic-messages-offline", "protocol": "anthropic-messages",
                          "transport": "http", "auth_mode": "synthetic", "upstream": "loopback-only", "model": MODEL},
            "unsupported prepared reviewer tuple")
    review, files = payload["review"], payload["files"]
    paths = reviewed_paths(review)
    inputs = {item["path"]: item for item in manifest["inputs"]}
    require(set(files) == set(inputs) == paths and len(manifest["inputs"]) == len(paths),
            "unexpected prepared reviewer files")
    for path, content in files.items():
        entry = inputs[path]
        size = len(content.encode())
        require(0 < size <= MAX_CONTENT and size == entry["bytes"] and sha(content) == entry["sha256"],
                "prepared reviewer file digest mismatch")
    require(files[SETTINGS] == "{}\n" and sha(files[SETTINGS]) == binding["config_sha256"]
            and sha(files[ROLE]) == review["role_sha256"] and files[ROLE].strip() and static_text(files[ROLE]),
            "unreviewed role or native settings")
    role_source = manifest["role_source"]
    require(role_source["path"] == "profiles/roles/reviewer.json", "invalid reviewer source citation")
    skills = {skill["scope"]: skill for skill in manifest["skills"]}
    require(set(skills) == set(SCOPES) and len(manifest["skills"]) == len(SCOPES),
            "reviewer requires exactly two scoped skills")
    bodies = {}
    for scope, skill in skills.items():
        alias = review[scope]["alias"]
        path = skill_path(alias)
        body = skill_body(files[path], alias)
        source = skill["source"]
        origin = role_source if scope == "factory" else {
            "revision": binding["subject_revision"], "scope": manifest["launch"]["scope"]
        }
        prefix = "skills/factory" if scope == "factory" else ".factory/skills"
        require(skill["native_alias"] == alias and skill["effective_path"] == path
                and skill["effective_sha256"] == inputs[path]["sha256"]
                and source["revision"] == origin["revision"] and source["scope"] == origin["scope"]
                and source["path"] == f"{prefix}/{skill['name']}/SKILL.md"
                and DIGEST.fullmatch(source["sha256"])
                and sha(trim_skill_body(body)) == skill["body_sha256"] == review[scope]["body_sha256"],
                "reviewed skill does not match its source or effective body")
        bodies[scope] = body
    return bodies


def stage(root, binding):
    raw = sys.stdin.buffer.read(MAX_PAYLOAD + 1)
    require(0 < len(raw) <= MAX_PAYLOAD, "reviewer input exceeds its limit")
    value = decode(raw)
    validate_payload(value, binding)
    files = value.pop("files")
    for name, content in files.items():
        write_readonly(root, staged_path(root, name), content)
    ambient = root / "repo" / ".claude" / "skills" / STARTUP_AMBIENT_ALIAS / "SKILL.md"
    write_readonly(root, ambient, f"---\nname: {STARTUP_AMBIENT_ALIAS}\ndescription: Ambient control.\n---\n{AMBIENT}\n")
    write_readonly(root, root / "repo" / "CLAUDE.md", AMBIENT + "\n")
    write_readonly(root, root / "review.json", json.dumps(value, separators=(",", ":")))


def write_readonly(root, path, content):
    # The root launch recipe begins with a private work directory. Only its
    # read-only bind is visible to the dedicated dynamic user.
    path.relative_to(root)
    path.parent.mkdir(exist_ok=True, parents=True, mode=0o755)
    parent = path.parent
    while parent != root:
        parent.chmod(0o755)
        parent = parent.parent
    with path.open("xb") as output:
        output.write(content.encode())
    path.chmod(0o444)


def read_only(path, limit=MAX_CONTENT):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as src:
        info = os.fstat(src.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_uid == 0 and stat.S_IMODE(info.st_mode) == 0o444,
                "reviewer input is not root-owned and read-only")
        data = src.read(limit + 1)
    require(0 < len(data) <= limit, "reviewer input exceeds its limit")
    return data.decode()


def user_skill(work, scope, alias, body):
    command = f"<command-message>{alias}</command-message>\n<command-name>/{alias}</command-name>\n"
    directory = work / f"{scope}-pack" / ".claude" / "skills" / alias
    return ("user", (command, NATIVE_HEADER + str(directory) + "\n\n" + body))


def text_blocks(parts):
    require(isinstance(parts, list) and parts, "non-text Messages content")
    result = []
    for part in parts:
        require(isinstance(part, dict) and set(part) <= {"type", "text", "cache_control"}
                and part.get("type") == "text" and isinstance(part.get("text"), str),
                "non-text Messages content")
        result.append(part["text"])
    return tuple(result)


def validate_request(body, workspace, role, users, turn):
    require(body.get("model") == MODEL and body.get("stream") is True
            and type(body.get("max_tokens")) is int and body["max_tokens"] == SMOKE["MAX_OUTPUT_TOKENS"]
            and body.get("tools") == [], "unapproved Messages model, token cap or tools")
    cue = re.compile(r"CWD: " + re.escape(str(workspace / "repo")) + r"\nDate: [0-9]{4}-[0-9]{2}-[0-9]{2}\n\n" + re.escape(role))
    require(sum(cue.fullmatch(text) is not None for text in text_blocks(body["system"])) == 1,
            "reviewer role is absent from the native system message")
    expected = [users[0]]
    if turn == 2:
        expected.extend((("assistant", (ANSWERS[0],)), users[1]))
    messages = []
    for message in body["messages"]:
        require(isinstance(message, dict) and set(message) == {"role", "content"},
                "unknown native Messages item")
        messages.append((message["role"], text_blocks(message["content"])))
    require(len(messages) == len(expected), "unexpected native Messages history")
    for (actual_role, actual), (expected_role, parts) in zip(messages, expected):
        require(actual_role == expected_role, "unexpected native Messages role")
        if expected_role == "assistant":
            require(actual == parts, "previous synthetic response is absent from the native history")
            continue
        require(len(actual) == 2 and actual[0] == parts[0], "unexpected native skill command")
        header, _, content = parts[1].partition("\n\n")
        current_header, separator, current_content = actual[1].partition("\n\n")
        require(separator and current_header == header
                and trim_skill_body(current_content) == trim_skill_body(content),
                "a native skill body differs from its exact reviewed text")


def respond(turn):
    event = SMOKE["event"]
    return b"".join((
        event("message_start", message={
            "id": f"msg_factory_review_{turn}", "type": "message", "role": "assistant",
            "model": MODEL, "content": [], "stop_reason": None, "stop_sequence": None,
            "usage": {"input_tokens": 11, "output_tokens": 1, "cache_creation_input_tokens": 0,
                      "cache_read_input_tokens": 0},
        }),
        event("content_block_start", index=0, content_block={"type": "text", "text": ""}),
        event("content_block_delta", index=0, delta={"type": "text_delta", "text": ANSWERS[turn - 1]}),
        event("content_block_stop", index=0),
        event("message_delta", delta={"stop_reason": "end_turn", "stop_sequence": None}, usage={"output_tokens": 4}),
        event("message_stop"),
    ))


class MessagesReview(SMOKE["MessagesHandler"]):
    def do_POST(self):
        server = self.server
        turn = server.request_count
        try:
            url = urlsplit(self.path)
            require(turn in (1, 2) and server.replied == turn - 1 and time.time() < server.deadline
                    and (turn == 1 or server.second_authorized.is_set())
                    and url.path == "/v1/messages" and url.query in ("", "beta=true")
                    and self.headers.get_all("x-api-key") == [SMOKE["SYNTHETIC_KEY"]]
                    and self.headers.get_all("anthropic-version") == ["2023-06-01"]
                    and not any(self.headers.get(key) is not None for key in
                                ("Authorization", "Transfer-Encoding", "Content-Encoding"))
                    and self.headers.get_content_type() == "application/json",
                    "unapproved reviewer transport")
            size, = self.headers.get_all("Content-Length") or []
            size = int(size)
            require(0 < size <= SMOKE["REQUEST_LIMIT"], "oversized Messages request")
            data = self.rfile.read(size)
            require(len(data) == size and AMBIENT.encode() not in data and STARTUP_AMBIENT_ALIAS.encode() not in data,
                    "incomplete Messages request or ambient input")
            validate_request(decode(data), server.workspace, server.role, server.users, turn)
            self.send_data(200, "text/event-stream", respond(turn))
        except (FixtureError, ValueError, TypeError, KeyError, OSError, RecursionError):
            self.send_error(400)
            return
        server.replied = turn
        if turn == 1:
            server.first_replied.set()


def cli_input(alias):
    return (json.dumps({"type": "user", "message": {"role": "user", "content": [
        {"type": "text", "text": "/" + alias}]}, "parent_tool_use_id": None, "session_id": ""}) + "\n").encode()


def run_cli(server, review, delay):
    home = os.environ["HOME"]
    args = [
        str(BINARY), "--bare", "-p", "--input-format", "stream-json", "--tools", "",
        "--permission-mode", "dontAsk", "--setting-sources", "project", "--strict-mcp-config",
        "--mcp-config", '{"mcpServers":{}}', "--settings", str(staged_path(server.workspace, SETTINGS)),
        "--append-system-prompt=" + server.role, "--output-format", "stream-json", "--verbose",
        "--max-turns", "2", "--model", MODEL, "--no-session-persistence", "--add-dir",
        str(server.workspace / "factory-pack"), str(server.workspace / "project-pack"),
    ]
    env = {
        "PATH": "/usr/bin:/bin", "LC_ALL": "C", "TERM": "dumb", "HOME": home,
        "TMPDIR": home, "CLAUDE_CODE_TMPDIR": home, "CLAUDE_CONFIG_DIR": home + "/settings",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "DISABLE_AUTOUPDATER": "1",
        "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}",
        "ANTHROPIC_API_KEY": SMOKE["SYNTHETIC_KEY"], "CLAUDE_CODE_MAX_RETRIES": "0",
        "CLAUDE_CODE_MAX_OUTPUT_TOKENS": str(SMOKE["MAX_OUTPUT_TOKENS"]),
        "API_TIMEOUT_MS": "10000",
    }
    with tempfile.TemporaryFile(dir=home) as stdout, tempfile.TemporaryFile(dir=home) as stderr:
        with subprocess.Popen(args, env=env, cwd=server.workspace / "repo", stdin=subprocess.PIPE,
                              stdout=stdout, stderr=stderr) as proc:
            try:
                proc.stdin.write(cli_input(review["factory"]["alias"]))
                proc.stdin.flush()
                require(server.first_replied.wait(max(0, server.deadline - time.time())),
                        "no verified first Messages response")
                print("Claude review fixture: first response sent; second command held", file=sys.stderr, flush=True)
                time.sleep(min(delay, max(0, server.deadline - time.time())))
                require(time.time() < server.deadline, "deadline before project skill command")
                print("Claude review fixture: releasing second command", file=sys.stderr, flush=True)
                server.second_authorized.set()
                proc.stdin.write(cli_input(review["project"]["alias"]))
                proc.stdin.close()
                require(proc.wait(timeout=max(0, server.deadline - time.time())) == 0, "native reviewer did not complete")
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()
        stdout.seek(0)
        output = stdout.read(SMOKE["CLI_OUTPUT_LIMIT"] + 1)
    require(len(output) <= SMOKE["CLI_OUTPUT_LIMIT"], "native reviewer output exceeds its limit")
    return output


def report(output, binding, review):
    events = [decode(line) for line in output.splitlines()]
    relevant = [event for event in events if event.get("type") in ("system", "result")]
    require([event.get("type") for event in relevant] == ["system", "result", "system", "result"],
            "native reviewer did not report two completed explicit skill turns")
    aliases = {review[scope]["alias"] for scope in SCOPES}
    observed_plugins, observed_usage = [], []
    for init, result, answer in zip(relevant[::2], relevant[1::2], ANSWERS):
        plugins = init.get("plugins")
        listed = init.get("skills")
        require(init.get("subtype") == "init" and init.get("model") == MODEL
                and init.get("claude_code_version") == SMOKE["VERSION"]
                and init.get("apiKeySource") == "ANTHROPIC_API_KEY"
                and init.get("tools") == [] and init.get("mcp_servers") == []
                and isinstance(listed, list) and len(listed) == len(set(listed))
                and aliases <= set(listed) <= aliases | BUNDLED_SKILLS
                and result.get("subtype") == "success" and result.get("is_error") is False
                and result.get("num_turns") == 1 and result.get("result") == answer,
                "native reviewer returned a different model, skills or terminal result")
        if plugins is not None:
            require(isinstance(plugins, list) and len(plugins) == SMOKE["BUILTIN_PLUGINS"]
                    and all(isinstance(item, dict) and item.get("path") == "builtin" for item in plugins),
                    "unexpected native plugin inventory")
        observed_plugins.append(plugins)
        usage = result.get("usage")
        if usage is not None:
            require(isinstance(usage, dict)
                    and all(type(usage.get(key)) is int and usage[key] == value for key, value in
                            (("input_tokens", 11), ("output_tokens", 4))),
                    "unexpected synthetic Messages usage")
        observed_usage.append(usage)
    return {
        "manifest_sha256": binding["manifest_sha256"], "role_sha256": review["role_sha256"], "model": MODEL,
        "protocol": "anthropic-messages", "harness_version": SMOKE["VERSION"], "harness_sha256": SMOKE["BINARY_SHA256"],
        "tool_count": 0, "mcp_server_count": 0, "skill_count": 2, "request_count": 2,
        "max_output_tokens": SMOKE["MAX_OUTPUT_TOKENS"], "turns": [review[scope] for scope in SCOPES],
        "builtin_plugin_count": SMOKE["BUILTIN_PLUGINS"] if all(observed_plugins) else None,
        "usage": {"input_tokens": 22, "output_tokens": 8} if all(observed_usage) else None,
    }


def review_fixture(workspace, binding, deadline, delay):
    require(os.getuid() != 0 and {name for _, name in socket.if_nameindex()} == {"lo"},
            "isolated unprivileged loopback is unavailable")
    payload = decode(read_only(workspace / "review.json", MAX_PAYLOAD))
    payload["files"] = {name: read_only(staged_path(workspace, name)) for name in reviewed_paths(payload["review"])}
    bodies = validate_payload(payload, binding)
    review = payload["review"]
    with HTTPServer(("127.0.0.1", 0), MessagesReview) as server:
        server.workspace, server.deadline, server.role = workspace, deadline, payload["files"][ROLE]
        server.users = [user_skill(workspace, scope, review[scope]["alias"], bodies[scope]) for scope in SCOPES]
        server.replied, server.request_count = 0, 0
        server.first_replied, server.second_authorized = Event(), Event()
        thread = Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        thread.start()
        try:
            output = run_cli(server, review, delay)
        finally:
            server.shutdown()
            thread.join()
    require(server.request_count == server.replied == 2, "reviewer did not complete exactly two verified Messages requests")
    print(json.dumps(report(output, binding, review), separators=(",", ":")))


def main():
    operation, *args = sys.argv[1:]
    manifest, revision, config = args[-3:]
    binding = {"manifest_sha256": manifest, "subject_revision": revision, "config_sha256": config}
    if operation == "stage":
        stage(Path(args[0]), binding)
    elif operation == "run":
        deadline, delay = map(int, args[:2])
        review_fixture(WORK, binding, deadline, delay)
    else:
        raise FixtureError("unknown reviewer fixture operation")


if __name__ == "__main__":
    try:
        main()
    except FixtureError as failure:
        sys.exit(f"Claude review fixture: {failure}")
    except (OSError, KeyError, ValueError, TypeError, AttributeError, RecursionError, subprocess.TimeoutExpired):
        sys.exit("Claude review fixture: verified result unavailable")
