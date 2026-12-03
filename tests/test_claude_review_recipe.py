"""Verify the review fixture's sealed inputs and per-turn Messages evidence."""

import copy
import json
from pathlib import Path
import runpy
import unittest


RECIPE = Path(__file__).resolve().parents[1] / "internal/adapters/lima/claude_review.py"
REVIEW = runpy.run_path(str(RECIPE))
FAILURE = REVIEW["FixtureError"]
BODY = "Review the fixed public fixture without tools.\n"
ROLE = "Review the exact candidate. Leave the checkout unchanged."
ALIASES = {"factory": "factory-review", "project": "project-review"}
WORK = Path("/run/factory-work")
PIN = "a" * 64


def skill(scope):
    return {"alias": ALIASES[scope], "body_sha256": REVIEW["sha"](REVIEW["trim_skill_body"](BODY))}


def reviewed():
    return {"role_sha256": REVIEW["sha"](ROLE),
            **{scope: skill(scope) for scope in REVIEW["SCOPES"]}}


def request(users, turn):
    def message(spec):
        role, body = spec
        return {"role": role, "content": [{"type": "text", "text": text} for text in body]}
    history = [users[0]] if turn == 1 else [users[0], ("assistant", (REVIEW["ANSWERS"][0],)), users[1]]
    return {
        "model": REVIEW["MODEL"], "stream": True, "max_tokens": 256, "tools": [],
        "messages": [message(spec) for spec in history],
        "system": [{"type": "text", "text": "Pinned native fixture."},
                   {"type": "text", "text": f"CWD: {WORK}/repo\nDate: 2026-12-03\n\n{ROLE}"}],
    }


def prepared():
    reviewed_input = reviewed()
    project_scope, factory_scope = {"repository_id": "project"}, {"repository_id": "factory"}
    files = {"settings.json": "{}\n", "instructions.md": ROLE}
    manifest = {
        "schema_version": 1, "subject_revision": PIN, "harness": "claude-code",
        "harness_platform": "linux-arm64", "harness_version": REVIEW["SMOKE"]["VERSION"],
        "harness_sha256": REVIEW["SMOKE"]["BINARY_SHA256"], "role": "reviewer",
        "worktree_access_intent": "read-only", "mcp_route": "disabled", "launch": {"scope": project_scope},
        "role_source": {"revision": PIN, "scope": factory_scope, "path": "profiles/roles/reviewer.json"},
        "model_route": {"id": "anthropic-messages-offline", "protocol": "anthropic-messages", "transport": "http",
                        "auth_mode": "synthetic", "upstream": "loopback-only", "model": REVIEW["MODEL"]},
        "skills": [],
    }
    for scope, source_scope, prefix in (("factory", factory_scope, "skills/factory"),
                                        ("project", project_scope, ".factory/skills")):
        alias = ALIASES[scope]
        path = REVIEW["skill_path"](alias)
        files[path] = f'---\nname: {alias}\ndescription: "Static fixture."\n---\n' + BODY
        manifest["skills"].append({
            "scope": scope, "native_alias": alias, "name": "review", "effective_path": path,
            "effective_sha256": REVIEW["sha"](files[path]), "body_sha256": reviewed_input[scope]["body_sha256"],
            "source": {"scope": source_scope, "revision": PIN, "sha256": PIN, "path": f"{prefix}/review/SKILL.md"},
        })
    manifest["inputs"] = [{"path": key, "sha256": REVIEW["sha"](content), "bytes": len(content.encode())}
                          for key, content in files.items()]
    manifest_json = json.dumps(manifest, separators=(",", ":"))
    binding = {"manifest_sha256": REVIEW["sha"](manifest_json), "subject_revision": PIN,
               "config_sha256": REVIEW["sha"](files["settings.json"])}
    return {"binding": binding, "manifest_json": manifest_json, "review": reviewed_input, "files": files}


def init_and_results():
    events = []
    for answer in REVIEW["ANSWERS"]:
        events.append({"type": "system", "subtype": "init", "model": REVIEW["MODEL"],
                       "claude_code_version": REVIEW["SMOKE"]["VERSION"], "apiKeySource": "ANTHROPIC_API_KEY",
                       "tools": [], "mcp_servers": [], "skills": [*ALIASES.values(), "code-review"],
                       "plugins": [{"path": "builtin"} for _ in range(3)]})
        events.append({"type": "result", "subtype": "success", "is_error": False, "num_turns": 1,
                       "result": answer, "usage": {"input_tokens": 11, "output_tokens": 4}})
    return events


class ClaudeReviewRecipeTest(unittest.TestCase):
    def setUp(self):
        self.users = [REVIEW["user_skill"](WORK, scope, alias, BODY) for scope, alias in ALIASES.items()]

    def verify(self, wire, turn):
        return REVIEW["validate_request"](wire, WORK, ROLE, self.users, turn)

    def receipt(self, events):
        raw = "\n".join(json.dumps(event) for event in events).encode()
        return REVIEW["report"](raw, {"manifest_sha256": PIN}, reviewed())

    def test_exact_turn_specific_command_and_path_distinguish_identical_bodies(self):
        self.verify(request(self.users, 1), 1)
        self.verify(request(self.users, 2), 2)
        second = request(self.users, 2)
        second["messages"][-1] = copy.deepcopy(second["messages"][0])
        with self.assertRaises(FAILURE):
            self.verify(second, 2)
        second = request(self.users, 2)
        previous = second["messages"][0]["content"][1]["text"]
        _, _, body = previous.partition("\n\n")
        second["messages"][-1]["content"][1]["text"] += "Unexpected body extension.\n" + body
        with self.assertRaises(FAILURE):
            self.verify(second, 2)

    def test_role_must_match_whole_native_block_and_tools_remain_empty(self):
        wrong_role = request(self.users, 1)
        wrong_role["system"][1]["text"] += "\nExtra instruction"
        with self.assertRaises(FAILURE):
            self.verify(wrong_role, 1)
        tools = request(self.users, 1)
        tools["tools"] = [{"name": "Skill"}]
        with self.assertRaises(FAILURE):
            self.verify(tools, 1)

    def test_complete_manifest_input_binding_and_no_mutable_additions(self):
        payload = prepared()
        self.assertEqual(REVIEW["validate_payload"](payload, payload["binding"]),
                         {"factory": BODY, "project": BODY})
        payload["manifest_json"] += " "
        with self.assertRaises(FAILURE):
            REVIEW["validate_payload"](payload, payload["binding"])
        payload = prepared()
        payload["files"]["skills/factory-review/SKILL.md"] += "changed"
        with self.assertRaises(FAILURE):
            REVIEW["validate_payload"](payload, payload["binding"])
        payload = prepared()
        payload["files"]["repo/CLAUDE.md"] = "ambient"
        with self.assertRaises(FAILURE):
            REVIEW["validate_payload"](payload, payload["binding"])

    def test_unapproved_skill_expansions_cannot_be_opened(self):
        name, body = ALIASES["factory"], REVIEW["skill_body"]
        header = f'---\nname: {name}\ndescription: "Static fixture."\n---\n'
        for extra in ("$ARGUMENTS", "!`echo hello`", "@unreviewed.md", "Base directory for this skill:", "<target>", "\r"):
            with self.subTest(extra=extra), self.assertRaises(FAILURE):
                body(header + BODY + extra, name)

    def test_trusted_scope_slug_accepts_interior_hyphen_runs(self):
        binding = reviewed()
        binding["factory"]["alias"] = "factory-change--discipline"
        paths = REVIEW["reviewed_paths"](binding)
        self.assertIn("skills/factory-change--discipline/SKILL.md", paths)
        for alias in ("factory--leading", "factory-change--discipline-"):
            with self.subTest(alias=alias), self.assertRaises(FAILURE):
                binding["factory"]["alias"] = alias
                REVIEW["reviewed_paths"](binding)

    def test_only_supported_ascii_skill_edges_are_normalized(self):
        trim = REVIEW["trim_skill_body"]
        self.assertEqual(trim(" \t\nKeep interior\u00a0Unicode.\n "), "Keep interior\u00a0Unicode.")
        for text in ("\u00a0Body\n", " Body\u2003", " Body\ufeff", " \t\n"):
            with self.subTest(text=text), self.assertRaises(FAILURE):
                trim(text)
        actual = request(self.users, 1)
        actual["messages"][0]["content"][1]["text"] += "\u00a0"
        with self.assertRaises(FAILURE):
            self.verify(actual, 1)

    def test_two_native_turn_receipts_and_missing_usage(self):
        events = init_and_results()
        result = self.receipt(events)
        self.assertEqual(result["turns"], [skill("factory"), skill("project")])
        self.assertEqual(result["builtin_plugin_count"], 3)
        self.assertEqual(result["usage"], {"input_tokens": 22, "output_tokens": 8})
        self.assertEqual(result["skill_count"], 2)
        del events[0]["plugins"]
        del events[-1]["usage"]
        result = self.receipt(events)
        self.assertIsNone(result["usage"])
        self.assertIsNone(result["builtin_plugin_count"])

    def test_ambient_native_inventory_and_missing_turn_fail_closed(self):
        events = init_and_results()
        events[2]["skills"].append("ambient-review")
        with self.assertRaises(FAILURE):
            self.receipt(events)
        with self.assertRaises(FAILURE):
            self.receipt(init_and_results()[:2])
