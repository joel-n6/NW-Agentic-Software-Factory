"""Drive a credential-free Temporal delivery using the supervised gateway fixture."""

import base64
import hashlib
import json
import os
import re
from pathlib import Path
import stat
import subprocess
import time


def canonical(value):
    return json.dumps(value, separators=(",", ":")).encode()


def digest(value):
    return hashlib.sha256(value).hexdigest()


PUBLIC_FILE = "minutes.py"
PUBLIC_BASE = "import sys\n\nminutes = int(sys.stdin.read())\nprint(minutes // 60)\n"
PUBLIC_INSTRUCTIONS = ("Report whole hours rounded up for nonnegative minutes. "
                       "Read one nonnegative decimal integer from stdin and print the whole hours on one line.")
CLAMP_BASE = "def clamp_percent(value):\n    return value\n"
FUNDED_FILE = "signed_magnitude.py"
FUNDED_BASE = "import sys\n\nvalue = int(sys.stdin.read())\nprint(value)\n"
FUNDED_PROPOSAL = "import sys\n\nvalue = int(sys.stdin.read())\nprint(abs(value))\n"
FUNDED_INSTRUCTIONS = "Read one signed decimal integer from stdin and print its magnitude on one line."


def public_check_definition(*, funded=False, output_limit=False):
    # This definition stays with the independent verifier on the host.
    cases = ([(-125, 125), (-1, 1), (0, 0), (1, 1), (125, 125)] if funded else
             [(0, 0), (1, 1), (59, 1), (60, 1), (61, 2), (119, 2), (120, 2), (121, 3)])
    return {"schema_version": 2 if output_limit else 1, "file": FUNDED_FILE if funded else PUBLIC_FILE,
            "cases": [{"args": [], "stdin": f"{value}\n", "expected_stdout": f"{expected}\n", "expected_exit": 0}
                      for value, expected in cases]}


def public_task_input(*, funded=False, output_limit=False):
    preimage = FUNDED_BASE if funded else PUBLIC_BASE
    task = {"schema_version": 1, "file": FUNDED_FILE if funded else PUBLIC_FILE,
            "preimage_sha256": digest(preimage.encode()),
            "instructions": FUNDED_INSTRUCTIONS if funded else PUBLIC_INSTRUCTIONS,
            "check_sha256": digest(canonical(public_check_definition(funded=funded, output_limit=output_limit)))}
    return {"task": task, "preimage": preimage}


class DeliveryFixture:
    overflow_candidate = 'import sys\n\nsys.stdout.write("x" * 257)\n'

    def __init__(self, repo, work, cfg, port, save, run, *, public_task=False, output_limit=False,
                 review_source=False, object_format="sha1", provider_settings=False, owner_revision=False):
        if object_format not in ("sha1", "sha256"):
            raise ValueError("delivery fixture requires SHA-1 or SHA-256")
        self.repo = repo
        self.work, self.cfg, self.port, self.save, self.run = work, cfg, port, save, run
        self.object_format = object_format
        self.bin = work / "factory"
        self.daemons = []
        self.logs = []
        self.forensic = work / "forensic"
        self.environment = {name: os.environ[name] for name in ("HOME", "PATH")}
        self.decisions = []
        self.notes = {}
        self.clarification = None
        self.statuses = []
        self.output_limit = output_limit
        self.owner_revision = owner_revision
        self.check_review_source = review_source
        self.check_provider_settings = provider_settings
        self.funded = bool(cfg.get("funded_public_task_gateway"))
        self.public_task = public_task_input(funded=self.funded, output_limit=output_limit) if public_task else None
        self.file = self.public_task["task"]["file"] if self.public_task else "percent.py"
        self.baseline = self.public_task["preimage"] if self.public_task else CLAMP_BASE
        self.repair_note = ("Synthetic repair review: the initial CLI output disagreed with the expected hours."
                            if public_task else
                            "Synthetic repair review: the initial percent.py result returned 99 for an input above 100.")
        if output_limit:
            self.repair_note = "Synthetic repair review: candidate stdout exceeded the 256-byte limit."

    def invoke(self, command):
        return json.loads(self.run(self.bin, command, *self.args))

    def git(self, *args):
        environment = {"PATH": "/usr/bin:/bin", "HOME": str(self.work), "GIT_CONFIG_NOSYSTEM": "1",
                       "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_NO_REPLACE_OBJECTS": "1"}
        return self.run("git", "-c", "core.hooksPath=/dev/null", *args, env=environment)

    def start(self, **options):
        self.prepare(**options)
        return self.submit_prepared()

    def prepare(self, *, target_name="a", project_mode="shared", start_temporal=True, require_clarification=False):
        work, cfg, save, run = self.work, self.cfg, self.save, self.run
        for name in ("plans", "candidates"):
            (work / name).mkdir(mode=0o700)
        self.forensic.mkdir(mode=0o700)
        ver = {k: v for k, v in cfg.items() if k != "native_profile_sha256"}
        ver.update(reviewed_gateway=False, synthetic_gateway=False)
        ver.pop("public_task_gateway", None)
        ver.pop("funded_public_task_gateway", None)
        ver.pop("public_task_model", None)
        if self.public_task:
            ver["python_check"] = public_check_definition(funded=self.funded, output_limit=self.output_limit)
        ver_file = save(work / "verifier.json", ver)
        worker = work / "factory-worker"
        def target(doctor):
            identity = doctor["identity"]
            return {"runner_id": identity["runner_id"], "boot_id": identity["boot_id"],
                    "journal_id": doctor["journal_id"], "capacity_sha256": cfg["capacity_sha256"]}
        config = {"schema_version": 1, "candidate_root": str(work / "candidates"),
                            "plans_root": str(work / "plans"), "native_worker": cfg, "verifier_worker": ver,
                            "native_target": target(json.loads((work / "doctor.json").read_text())),
                            "verifier_target": target(json.loads(run(worker, "doctor", "--config", ver_file)))}
        self.endpoint = f"127.0.0.1:{self.port}"
        if start_temporal:
            logs = (self.forensic / "temporal.log").open("wb")
            self.logs = [logs]
            self.temporal = subprocess.Popen(["bash", str(self.repo / "scripts/start-temporal.sh"),
                                              str(work / "temporal"), str(self.port)], env=self.environment, stdout=logs, stderr=logs)
            self.daemons.append(self.temporal)
            for i in range(40):
                try:
                    run("temporal", "--address", self.endpoint, "operator", "namespace", "describe")
                    break
                except subprocess.CalledProcessError:
                    time.sleep(0.25)
            else:
                raise RuntimeError("disposable Temporal never started")
            run("temporal", "--address", self.endpoint, "operator", "namespace", "update", "--retention", "72h")
        fixtures = work / "targets"
        run(self.bin, "fixture", "--dir", fixtures, "--port", str(self.port),
            "--object-format", self.object_format, "--project-mode", project_mode)
        old = json.loads((fixtures / f"enrollment-{target_name}.json").read_text())
        target = Path(old["repository_path"])
        (target / self.file).write_text(self.baseline)
        (target / "check.py").write_text('print("candidate check: passed")\n')
        self.git("-C", target, "add", self.file, "check.py")
        self.git("-C", target, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "commit", "-qm", "Add the public single-file task" if self.public_task else "Add the public clamp task")
        base = self.git("-C", target, "rev-parse", "HEAD").decode().strip()
        self.target = target
        self.base = base
        peer_name = "b" if target_name == "a" else "a"
        peer = json.loads((fixtures / f"enrollment-{peer_name}.json").read_text())
        self.peer = Path(peer["repository_path"])
        self.peer_base = peer["base_revision"]
        scope = old["scope"]
        if self.check_provider_settings:
            self.settings = work / "provider-settings"
            self.settings.mkdir(mode=0o700)
            route = "openai-codex-synthetic"
            self.settings_input = {
                "schema_version": 1,
                "connections": [
                    {"id": "builder", "route_id": route, "enabled": False},
                    {"id": "peer", "route_id": route, "enabled": True},
                ],
                "repositories": [
                    {"scope": scope, "allowed": ["builder"], "selection": "builder"},
                    {"scope": peer["scope"], "allowed": ["peer"], "selection": "peer"},
                ],
            }
            self.settings_revision = self.save_provider_settings()
            config["provider_settings_root"] = str(self.settings)
        old["base_revision"] = base
        original = save(work / "ordinary-enrollment.json", old)
        config["source_enrollment"] = old
        if self.public_task:
            instructions = work / "public-instructions.txt"
            instructions.write_text(self.public_task["task"]["instructions"], encoding="utf-8")
            check = save(work / "python-check.json", ver["python_check"])
            config["public_task"] = json.loads(run(
                self.bin, "delivery", "prepare-task", "--enrollment", original,
                "--instructions", instructions, "--check", check))
            assert config["public_task"] == self.public_task["task"], "prepared task differs from fixture"
        self.config = save(work / "delivery.json", config)
        if self.public_task:
            task = self.public_task["task"]
            for field, value, reason in (
                ("file", "other.py", b"file verifier"),
                ("preimage_sha256", digest(b"unapproved preimage"), b"reviewed text digest"),
                ("check_sha256", digest(b"unapproved check"), b"independently reviewed check"),
            ):
                wrong = save(work / "wrong-public-task.json", {**config, "public_task": {**task, field: value}})
                refused = subprocess.run([work / "factoryd", "--enrollment", original, "--delivery-config", wrong,
                                          "--bind-delivery"], env=self.environment, capture_output=True, timeout=12)
                assert refused.returncode == 1 and not refused.stdout and reason in refused.stderr, refused.stderr
        foreign = save(work / "same-named-foreign.json", {**old, "repository_path": str(self.peer)})
        rejected = subprocess.run([work / "factoryd", "--enrollment", foreign, "--delivery-config", self.config,
                                   "--bind-delivery"], env=self.environment, capture_output=True, timeout=12)
        assert rejected.returncode == 1 and not rejected.stdout and b"reviewed enrollment" in rejected.stderr
        self.enrollment = work / "delivery-enrollment.json"
        self.enrollment.write_bytes(run(work / "factoryd", "--enrollment", original, "--delivery-config", self.config, "--bind-delivery"))
        m = json.loads((fixtures / f"manifest-{target_name}.json").read_text())
        m.update(scope=scope, base_revision=base, delay_seconds=0, deliver_candidate=True,
                 message=(self.public_task["task"]["instructions"] if self.public_task else
                          "Clamp integer percentages to the inclusive public range 0 to 100."))
        if require_clarification:
            m["require_clarification"] = True
        self.manifest = save(work / "manifest.json", m)
        self.receipt = work / "receipt.json"
        self.socket = work / "owner.sock"
        self.evidence = Path(old["evidence_root"])
        self.args = ("--manifest", self.manifest, "--enrollment", self.enrollment, "--receipt", self.receipt)
        run(self.bin, "enroll", "--enrollment", self.enrollment, "--receipt", self.receipt)

    def submit_prepared(self):
        self.start_poller()
        self.admitted = self.invoke("submit")
        assert self.invoke("submit")["run"] == self.admitted["run"]
        return self.await_status("WAITING_PLAN" if self.public_task else "RUNNING", "build", 1)

    def start_poller(self):
        index = len(self.daemons)
        log = (self.forensic / f"poller-{index}.log").open("wb")
        self.logs.append(log)
        self.poller = subprocess.Popen([str(self.work / "factoryd"), "--enrollment", str(self.enrollment),
                  "--delivery-config", str(self.config), "--operator-socket", str(self.socket),
                  "--operator-receipt", str(self.receipt)], env=self.environment, stdout=log, stderr=log)
        self.daemons.append(self.poller)
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline and self.poller.poll() is None:
            try:
                info = self.socket.stat()
                if stat.S_ISSOCK(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600 and info.st_uid == os.geteuid():
                    return
            except FileNotFoundError:
                pass
            time.sleep(0.05)
        raise RuntimeError("delivery poller did not create its private owner socket")

    def await_status(self, state, stage, attempt, seconds=50):
        end = time.monotonic() + seconds
        recent = None
        while time.monotonic() < end:
            try:
                recent = self.invoke("status")
                p = recent.get("delivery")
                if p and recent["state"] == state and p["call"]["stage"] == stage and p["call"]["attempt"] == attempt:
                    return p
            except subprocess.CalledProcessError:
                if self.poller.poll() is not None:
                    raise RuntimeError("delivery poller exited")
            time.sleep(0.2)
        raise RuntimeError(f"delivery did not reach {state}/{stage}/{attempt}: {recent}")

    def decide(self, p, action, *, note="", identity=None, expected_error=False, change_digest=False,
               wrong_candidate=False, foreign_receipt=None, expected_code=None):
        call, receipt = p["call"], p["receipt"]
        value = {"decision_id": identity or action, "action": action, "run": call["run"],
                 "request_sha256": call["request_sha256"], "candidate_revision": receipt["candidate_revision"],
                 "evidence_sha256": receipt["evidence_sha256"]}
        if self.check_review_source and not expected_error:
            # Exercise the operator's file directly. A retry must reuse its exact
            # submission after the original review window has closed.
            path = self.work / ("decision-" + action + ".json")
            if any(row["decision_id"] == value["decision_id"] and row["accepted"] for row in self.decisions):
                assert json.loads(path.read_bytes()) == {"decision": value, "findings": note}
            else:
                self.review_summary(p, "--decision-draft", path)
                draft = json.loads(path.read_bytes())
                assert path.stat().st_mode & 0o777 == 0o600
                assert draft == {"decision": {**value, "decision_id": "", "action": ""}, "findings": ""}
                draft["decision"].update(decision_id=value["decision_id"], action=action)
                draft["findings"] = note
                self.save(path, draft)
        if change_digest:
            value["findings_sha256"] = digest(b"an earlier version of these findings")
        if wrong_candidate:
            value["candidate_revision"] = self.base
        if foreign_receipt is not None:
            value["candidate_revision"] = foreign_receipt["candidate_revision"]
            value["evidence_sha256"] = foreign_receipt["evidence_sha256"]
        if self.check_review_source and not expected_error:
            review = path
        else:
            review = self.save(self.work / "operator-review.json", {"decision": value, "findings": note})
        args = ("operator", action, "--socket", self.socket, "--manifest", self.manifest,
                "--run-id", call["run"]["run_id"], "--review", review)
        try:
            self.run(self.bin, *args)
        except subprocess.CalledProcessError as error:
            assert expected_error, action
            code = expected_code or ("conflict" if foreign_receipt is not None else None)
            if code:
                assert json.loads(error.stderr.splitlines()[-1])["code"] == code, error.stderr
        else:
            assert not expected_error, action
        if not expected_error:
            self.notes[value["decision_id"]] = note
        self.decisions.append({"action": action, "decision_id": value["decision_id"],
                               "candidate": value["candidate_revision"], "accepted": not expected_error})

    def clarify(self, progress, *, review_source=None):
        question = progress["clarification_question"]
        identity = progress["clarification_question_sha256"]
        assert question["candidate_revision"] == progress["receipt"]["candidate_revision"]
        assert question["review_sha256"] == progress["receipt"]["evidence_sha256"]
        assert digest(canonical(question)) == identity
        call_args = ("--socket", self.socket, "--manifest", self.manifest, "--run-id", question["run"]["run_id"])
        actual = json.loads(self.run(self.bin, "operator", "status", *call_args))["delivery"]
        assert actual == progress
        self.decide(progress, "approve", expected_error=True, identity="unresolved-clarification",
                    note="Synthetic negative test: no handoff before clarification.")
        old = self.poller
        self.stop_poller()
        self.start_poller()
        assert old != self.poller and self.await_status("WAITING_CLARIFICATION", "review-input", question["attempt"]) == progress
        if review_source is not None:
            assert self.review_source(progress) == review_source, "review source changed on poller restart"
        if self.public_task:
            reply_id = "clarify-minutes"
            note = ("Synthetic owner clarification: round up partial hours and report zero hours for zero minutes. "
                    "Continue this exact read-only candidate.")
        else:
            reply_id = "clarify-clamp"
            note = "Synthetic owner clarification: 0 and 100 are inclusive; continue this exact read-only candidate."
        active = {"reply_id": reply_id, "action": "continue-current-candidate", "question_sha256": identity}
        def reply(value, text, expected, args=call_args):
            submission = self.save(self.work / "operator-clarification.json", {"reply": value, "notes": text})
            try:
                result = json.loads(self.run(self.bin, "operator", "clarify", *args, "--reply", submission))
            except subprocess.CalledProcessError as error:
                assert expected and json.loads(error.stderr)["code"] == expected, error.stderr
                return None
            assert not expected
            return result
        reply({**active, "question_sha256": "f" * 64}, note, "conflict")
        reply({**active, "action": "replace-approved-task"}, note, "invalid")
        reply(active, note, "conflict", (*call_args[:-1], "foreign-child"))
        advanced = reply(active, note, "")
        assert advanced["delivery"]["state"] == "WAITING_DECISION"
        accepted = advanced["delivery"]["clarifications"][0]
        assert accepted["question"] == question and accepted["reply"]["notes_sha256"] == digest(note.encode())
        assert accepted["owner_uid"] == os.geteuid() and "notes" not in accepted
        assert reply(active, note, "")["delivery"] == advanced["delivery"]
        reply(active, "Synthetic altered reply.", "conflict")
        reply({**active, "reply_id": "late-new-id"}, note, "conflict")
        self.clarification = (accepted, note, active)
        return advanced["delivery"]

    def stop_poller(self):
        self.poller.terminate()
        self.poller.wait(timeout=15)
        assert not self.socket.exists(), "poller did not remove its owner socket"

    def inspect_bundle(self, review, *, directory="independent"):
        artifact = review["bundle"]
        source = self.work / "candidates" / artifact["relative_path"]
        assert digest(source.read_bytes()) == artifact["sha256"] and source.stat().st_size == artifact["size"]
        object_format = self.git("-C", self.target, "rev-parse", "--show-object-format").decode().strip()
        if object_format != self.object_format:
            raise AssertionError("enrolled repository object format differs from the fixture")
        restore = self.work / directory
        self.git("init", "--bare", "--template=", f"--object-format={object_format}", str(restore))
        restored_format = self.git("-C", restore, "rev-parse", "--show-object-format").decode().strip()
        if restored_format != object_format:
            raise AssertionError("independent restore object format differs from the enrollment")
        actual = self.git("-C", restore, "bundle", "unbundle", source).decode().strip()
        revision = review["candidate_revision"]
        assert actual == revision + " HEAD"
        self.git("-C", restore, "fsck", "--strict", "--no-reflogs", revision)
        parents = self.git("-C", restore, "rev-list", "--parents", "-n", "1", revision).decode().strip()
        assert parents == revision + " " + self.base
        diff = self.git("-C", restore, "diff-tree", "--no-commit-id", "--name-only", "-r", self.base, revision)
        assert diff == (self.file + "\n").encode() and review["file"] == self.file
        assert digest(self.git("-C", restore, "show", revision + ":" + self.file)) == review["blob_sha256"]
        assert self.git("-C", restore, "rev-parse", revision + "^{tree}").decode().strip() == review["tree_object_id"]
        for repo, original in ((self.target, self.base), (self.peer, self.peer_base)):
            assert self.git("-C", repo, "rev-parse", "HEAD").decode().strip() == original
            assert self.git("-C", repo, "status", "--porcelain") == b""
        return restore

    def review_source(self, progress, *, evidence=None, run_id=None, rejected=()):
        receipt = progress["receipt"]
        args = ("operator", "review-source", "--socket", self.socket, "--manifest", self.manifest,
                "--run-id", run_id or progress["call"]["run"]["run_id"],
                "--evidence-sha256", evidence or receipt["evidence_sha256"])
        try:
            response = self.run(self.bin, *args)
        except subprocess.CalledProcessError as error:
            assert error.returncode == 1 and not error.stdout, error
            code = json.loads(error.stderr)["code"]
            assert code in rejected, (code, error.stderr)
            return code
        assert not rejected, "review source unexpectedly exposed the candidate"
        source = json.loads(response)
        assert source["review_input"] == receipt["review_input"]
        assert source["evidence_sha256"] == receipt["evidence_sha256"]
        assert source["request_sha256"] == self.admitted["request_digest"]
        assert source["run"] == self.admitted["run"] and source["scope"] == self.admitted["scope"]
        return source

    def review_observations(self, read_pool):
        run = self.admitted["run"]
        history = json.loads(self.run("temporal", "--address", self.endpoint, "workflow", "show",
                                      "--workflow-id", run["workflow_id"], "--run-id", run["run_id"],
                                      "--output", "json"))
        activities = [event for event in history["events"]
                      if event.get("eventType", "").lower().replace("_", "").endswith("activitytaskscheduled")]
        assert activities, "expected existing delivery activities"
        journal = {path.parent.name: digest(path.read_bytes())
                   for path in Path(self.cfg["state_root"]).glob("*/receipt.json")}
        assert journal, "expected existing supervised worker receipts"
        return self.invoke("status"), activities, read_pool(), journal

    def review_summary(self, progress, *options):
        run = progress["call"]["run"]
        report = json.loads(self.run(self.bin, "operator", "review-summary", "--socket", self.socket,
                                     "--manifest", self.manifest, "--run-id", run["run_id"], *options))
        assert report["run"] == run and report["scope"] == self.admitted["scope"]
        assert report["request_sha256"] == self.admitted["request_digest"]
        assert report["base_revision"] == self.base and report["attempt"] == progress["call"]["attempt"]
        assert report["candidate_revision"] == progress["receipt"]["candidate_revision"]
        return report

    def inspect_failed_summary(self, failed):
        report = self.review_summary(failed)
        first = report["checks"][0]
        assert first["status"] == "failed" and first["evidence_sha256"] == failed["receipt"]["evidence_sha256"]
        assert report["decision"] == "hold" and "unified_diff" not in report
        # The durable verdict applies to the stored commit after the
        # disposable checkout has moved and gained an unrelated local edit.
        proposals = [record for record in (self.work / "candidates").glob("*/proposal-result.json")
                     if json.loads(record.read_bytes())["candidate_revision"] == report["candidate_revision"]]
        assert len(proposals) == 1
        checkout = proposals[0].parent / "repo"
        self.git("-C", checkout, "checkout", "--detach", self.base)
        note = checkout / "fixture-local-note.txt"
        note.write_text("Retain this local edit during historical lookup.\n", encoding="utf-8")
        try:
            self.refuse_repair_preview(failed)
            assert self.review_summary(failed) == report
            assert note.read_text(encoding="utf-8") == "Retain this local edit during historical lookup.\n"
            assert self.git("-C", checkout, "rev-parse", "HEAD").decode().strip() == self.base
        finally:
            note.unlink()
            self.git("-C", checkout, "checkout", "--detach", report["candidate_revision"])
        # Remove only this disposable run's verifier receipt, then restore it.
        records = []
        for path in Path(self.cfg["state_root"]).glob("*/receipt.json"):
            ref = json.loads(path.read_bytes())["ref"]
            if ref["run"] == report["run"] and ref["step_id"] == "verifier":
                records.append(path)
        assert len(records) == 1
        path = records[0]
        held = path.with_name("held-verifier-receipt")
        path.rename(held)
        try:
            self.refuse_repair_preview(failed, "missing_lineage")
            unknown = self.review_summary(failed)["checks"][0]
            assert unknown["name"] == first["name"] and unknown["status"] == "unconfirmed"
        finally:
            held.rename(path)
        assert self.review_summary(failed) == report
        return {"repair_held_on_moved_checkout_and_missing_proof": True, "with_receipt": first["status"], "with_checkout_moved_and_dirty": first["status"],
                "without_receipt": unknown["status"], "verification_sha256": first["evidence_sha256"]}

    def inspect_pending_review_source(self, progress, failed):
        source = self.review_source(progress)
        review = progress["receipt"]["review_input"]
        restore = self.inspect_bundle(review, directory="review-source-objects")
        before = self.git("-C", restore, "show", self.base + ":" + self.file)
        after = self.git("-C", restore, "show", review["candidate_revision"] + ":" + self.file)
        assert before.decode() == source["before"] == PUBLIC_BASE
        assert after.decode() == source["after"] and after != before
        redacted = self.review_summary(progress)
        private = self.review_summary(progress, "--include-source")
        assert "unified_diff" not in redacted and redacted["diff"]["access"] == "review-source"
        exact_receipt = review["verification_sha256"]
        records = [path for path in Path(self.cfg["state_root"]).glob("*/receipt.json")
                   if digest(path.read_bytes().rstrip(b"\n")) == exact_receipt]
        assert len(records) == 1
        record = records[0]
        held_receipt = record.with_name("held-passing-receipt")
        retained = next(check for check in private["checks"] if check["name"] == "Retained verifier evidence")
        assert retained["status"] == "passed"
        record.rename(held_receipt)
        try:
            blocked = self.review_summary(progress, "--include-source")
            assert blocked["decision"] == "hold" and blocked["unified_diff_sha256"] == private["unified_diff_sha256"]
            unknown = next(check for check in blocked["checks"] if check["name"] == retained["name"])
            assert unknown["status"] == "unconfirmed" and unknown["evidence_sha256"] == exact_receipt
        finally:
            held_receipt.rename(record)
        assert self.review_summary(progress, "--include-source") == private
        proposals = [path for path in (self.work / "candidates").glob("*/proposal-result.json")
                     if digest(path.read_bytes().rstrip(b"\n")) == review["proposal_sha256"]]
        assert len(proposals) == 1
        proposal, intent = proposals[0], proposals[0].with_name("proposal-intent.json")
        saved = proposal.read_bytes()
        assert intent.read_bytes() == saved
        mismatched = json.loads(saved)
        mismatched["scope"]["schema_version"] += 1
        mismatched["scope_sha256"] = digest(canonical(mismatched["scope"]))
        for path in (proposal, intent):
            path.write_bytes(canonical(mismatched) + b"\n")
        try:
            blocked = self.review_summary(progress, "--include-source")
            assert blocked["decision"] == "hold" and blocked["unified_diff_sha256"] == private["unified_diff_sha256"]
            check = next(entry for entry in blocked["checks"] if entry["name"] == retained["name"])
            assert check["status"] == "unconfirmed"
        finally:
            for path in (proposal, intent):
                path.write_bytes(saved)
        assert self.review_summary(progress, "--include-source") == private
        patch = private["unified_diff"].encode()
        assert digest(patch) == private["unified_diff_sha256"]
        work = self.work / "reviewer-patch"
        work.mkdir(mode=0o700)
        (work / self.file).write_bytes(before)
        subprocess.run(["git", "-C", str(work), "apply", "--no-index", "-"], input=patch, check=True)
        assert (work / self.file).read_bytes() == after
        assert source["before_sha256"] == digest(before)
        assert review["blob_sha256"] == digest(after)
        stale = self.review_source(progress, evidence=failed["receipt"]["evidence_sha256"], rejected=("conflict",))
        parent_run_id = json.loads(self.receipt.read_bytes())["run_id"]
        assert parent_run_id != self.admitted["run"]["run_id"]
        foreign = self.review_source(progress, run_id=parent_run_id, rejected=("conflict",))

        bundle = self.work / "candidates" / review["bundle"]["relative_path"]
        original = bundle.read_bytes()
        retained = bundle.with_name("retained-review-bundle")
        bundle.rename(retained)
        try:
            missing = self.review_source(progress, rejected=("unknown",))
            with bundle.open("xb") as modified:
                modified.write(original[:-1] + bytes([original[-1] ^ 1]))
            corrupt = self.review_source(progress, rejected=("conflict", "unknown"))
        finally:
            bundle.unlink(missing_ok=True)
            retained.rename(bundle)
        assert self.review_source(progress) == source, "restoring original bundle changed the review source"
        return source, {"source_verified_from_independent_git": True, "before_sha256": digest(before),
                        "after_sha256": digest(after), "evidence_sha256": source["evidence_sha256"],
                        "stale_evidence": stale, "foreign_child": foreign, "missing_bundle": missing,
                        "damaged_bundle": corrupt, "recovered_original_bundle": True,
                        "diff_applies_to_exact_base": private["unified_diff_sha256"]}

    def verify_owner_records(self, attempts):
        records = {}
        for path in self.evidence.glob("*/review-*/evidence.json"):
            info = path.stat()
            assert stat.S_IMODE(info.st_mode) == 0o600 and info.st_uid == os.geteuid()
            record = json.loads(path.read_text())
            assert record["owner_uid"] == os.geteuid()
            assert record["scope"] == self.admitted["scope"] and record["epoch_id"] == self.admitted["epoch_id"]
            review = record["review"]
            decision = review["decision"]
            assert decision["run"] == self.admitted["run"] and decision["request_sha256"] == self.admitted["request_digest"]
            identity = decision["decision_id"]
            assert identity not in records and digest(review["findings"].encode()) == decision["findings_sha256"]
            records[identity] = review
        assert all(records[identity]["findings"] == note for identity, note in self.notes.items())
        assert set(self.notes) == ({"request-changes", "approve"} if attempts == 2 else {"approve"})
        assert {"missing-findings", "findings-changed"}.isdisjoint(records)
        notes = [r["findings"].encode() for r in records.values()]
        accepted = [records[identity]["decision"]["findings_sha256"].encode() for identity in self.notes]

        owner_files = list(self.evidence.glob("*/clarification-*/evidence.json"))
        if self.clarification is not None:
            clarification, note, _ = self.clarification
            assert len(owner_files) == 1
            info = owner_files[0].stat()
            assert info.st_uid == os.geteuid() and stat.S_IMODE(info.st_mode) == 0o600
            body = owner_files[0].read_bytes()
            record = json.loads(body)
            assert record["owner_uid"] == clarification["owner_uid"] and record["submission"]["notes"] == note
            assert digest(body) == clarification["record_sha256"] and record["question"] == clarification["question"]
            notes.append(note.encode())
            accepted.append(clarification["reply"]["notes_sha256"].encode())
        else:
            assert not owner_files
        run = self.admitted["run"]
        history = self.run("temporal", "--address", self.endpoint, "workflow", "show",
                           "--workflow-id", run["workflow_id"], "--run-id", run["run_id"], "--output", "json")
        payloads = [history]

        def pick_payloads(node):
            if isinstance(node, dict):
                for key, value in node.items():
                    if key == "data" and isinstance(value, str):
                        try:
                            payloads.append(base64.b64decode(value, validate=True))
                        except ValueError:
                            pass
                    else:
                        pick_payloads(value)
            if isinstance(node, list):
                for value in node:
                    pick_payloads(value)

        pick_payloads(json.loads(history))
        assert all(any(sha in value for value in payloads) for sha in accepted)
        assert all(not any(note in value for value in payloads) for note in notes)
        checked = 0
        for receipt_path in Path(self.cfg["state_root"]).glob("*/receipt.json"):
            receipt = json.loads(receipt_path.read_text())
            if receipt["ref"]["run"] != run:
                continue
            unit = receipt["unit_name"]
            assert re.fullmatch(r"factory-[a-f0-9]{64}\.service", unit)
            assert not receipt["lease_occupied"] and receipt["observation"]["stop_proof"]["unit_absent"]
            directory = f"/var/lib/factory-worker/{unit.removesuffix('.service')}"
            for name in ("intent", "stdout", "stderr"):
                contents = self.guest("head", "-c", "65536", f"{directory}/{name}")
                assert all(note not in contents for note in notes)
                assert all(sha not in contents for sha in accepted)
            checked += 1
        assert checked == 2 * attempts
        return {"owner_uid_matches": True, "distinct_accepted_records": len(self.notes),
                "notes_in_private_evidence": True, "workflow_records_only_findings_digests": True,
                "guest_records_exclude_review_notes_and_hashes": True, "stopped_worker_readbacks": checked}

    def inspect_retained_clarification(self, progress, report):
        expected = progress["clarifications"][-1]["record_sha256"]
        records = [path for path in self.evidence.glob("*/clarification-*/evidence.json")
                   if digest(path.read_bytes()) == expected]
        assert len(records) == 1
        record = records[0]
        held = record.with_name("held-clarification-record")
        record.rename(held)
        try:
            blocked = self.review_summary(progress, "--include-source")
            checks = {check["name"]: check["status"] for check in blocked["checks"]}
            assert checks["Owner clarification"] == "passed"
            assert checks["Retained clarification evidence"] == "unconfirmed"
            assert blocked["decision"] == "hold" and blocked["unified_diff_sha256"] == report["unified_diff_sha256"]
        finally:
            held.rename(record)
        assert self.review_summary(progress, "--include-source") == report

    def finish(self, p, pool):
        attempts = p["call"]["attempt"]
        self.inspect_bundle(p["receipt"]["review_input"])
        pending = self.review_summary(p, "--include-source") if self.public_task and self.check_review_source else None
        if pending is not None and p.get("clarifications"):
            self.inspect_retained_clarification(p, pending)
        self.decide(p, "approve", note=(f"Synthetic fixture review: the restored candidate changes only {self.file}, "
                                        "has the expected parent, and carries fresh passing isolated verification."))
        final = self.await_status("SUCCEEDED", "handoff", attempts)
        retry = self.invoke("submit")
        assert retry["state"] == "SUCCEEDED" and retry["delivery"] == final
        exported = self.invoke("evidence")
        assert exported["delivery"] == final and exported["run"] == self.admitted["run"]
        assert exported["delivery"]["receipt"]["review_input"] == p["receipt"]["review_input"]
        if self.clarification is not None:
            saved, note, action = self.clarification
            assert exported["delivery"]["clarifications"] == [saved]
            replay = self.save(self.work / "reply-after-handoff.json", {"reply": action, "notes": note})
            confirmed = json.loads(self.run(self.bin, "operator", "clarify", "--socket", self.socket, "--manifest", self.manifest,
                                            "--run-id", final["call"]["run"]["run_id"], "--reply", replay))
            assert confirmed["delivery"] == final and confirmed["delivery"]["clarifications"] == [saved]
        else:
            assert "clarifications" not in exported["delivery"]
        assert len(pool["reservations"]) == (1 if self.funded else 2)
        owner = self.verify_owner_records(attempts)
        result = {"admitted": self.admitted, "stages": self.statuses, "decisions": self.decisions, "handoff": exported,
                "review_authority": "authenticated-local-owner-simulated-by-fixture", "owner_evidence": owner, "independent_restore": True, "synthetic_reservations": attempts,
                "enrolled_source_unchanged": True, "unenrolled_peer_unchanged": True,
                "git_object_format": self.object_format}
        if self.public_task:
            if self.check_review_source:
                result["post_handoff_review_source"] = self.review_source(p, rejected=("conflict",))
                completed = self.review_summary(final, "--include-source")
                assert completed["decision"] == "local_handoff_recorded" and completed["diff"]["access"] == "retained-handoff"
                assert completed["unified_diff"] == pending["unified_diff"]
                assert completed["unified_diff_sha256"] == pending["unified_diff_sha256"]
                bundle = self.work / "candidates" / p["receipt"]["review_input"]["bundle"]["relative_path"]
                held = bundle.with_name("held-handoff-bundle")
                bundle.rename(held)
                try:
                    missing = self.review_summary(final)
                    assert missing["decision"] == "local_handoff_recorded" and missing["diff"]["access"] == "unavailable"
                    assert missing["checks"][0]["status"] == "unconfirmed"
                finally:
                    held.rename(bundle)
                assert self.review_summary(final, "--include-source") == completed
                result["completed_summary"] = {"diff_sha256": completed["unified_diff_sha256"],
                                               "without_bundle": missing["diff"]["access"]}
            review = p["receipt"]["review_input"]
            redacted = json.loads(self.run(self.bin, "operator", "export", "--socket", self.socket,
                                           "--manifest", self.manifest, "--run-id", retry["run"]["run_id"]))
            assert redacted == {
                "schema_version": 1, "scope": retry["scope"], "run": retry["run"], "kind": "delivery",
                "state": "SUCCEEDED", "base_revision": self.base, "evidence_sha256": retry["artifact"]["sha256"],
                "delivery": {"candidate_revision": review["candidate_revision"],
                             "recorded_verification_sha256": review["verification_sha256"],
                             "recorded_bundle_sha256": review["bundle"]["sha256"]},
            }
            result["redacted_owner_export"] = redacted
            checkpoint = self.save(self.work / "completed-delivery.json", retry)
            self.stop_poller()
            restored = json.loads(self.run(self.bin, "restore-check", *self.args, "--checkpoint", checkpoint,
                                           "--candidate-root", self.work / "candidates"))
            assert restored == retry
            result.update(cold_restore_check=True, public_task_sha256=final["call"]["task_sha256"])
        return result

    def close(self):
        for proc in reversed(self.daemons):
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=8)
        for file in self.logs:
            file.close()
        if hasattr(self, "socket"):
            assert not self.socket.exists(), "fixture left an operator socket"

    def bind_profile(self, profile, progress):
        call = progress["call"]
        repair = call["attempt"] == 2
        ref = {"scope": call["scope"], "run": call["run"], "step_id": "builder-repair" if repair else "builder",
               "attempt_id": "two" if repair else "one", "launch_id": "public-file" if self.public_task else "clamp"}
        config = json.loads((profile / "config.json").read_text())
        config["profile"]["launch"] = ref
        previous_subject = config["context"]["subject"]
        config["context"]["subject"] = ref["scope"]
        for pin in config["context"]["repositories"]:
            if pin["scope"] == previous_subject:
                pin["scope"] = ref["scope"]
        self.save(profile / "config.json", config)
        receipt = json.loads(self.run(self.bin, "profile", "--config", profile / "config.json",
                                     "--request", profile / "request.json", "--out", profile / "out"))
        return profile / "out" / receipt["directory"]

    def save_provider_settings(self, *extra):
        settings_file = self.save(self.work / "provider-settings-input.json", self.settings_input)
        snapshot = json.loads(self.run(self.bin, "settings", "save", "--settings", self.settings,
                                       "--input", settings_file, *extra))
        assert snapshot == json.loads(self.run(self.bin, "settings", "show", "--settings", self.settings))
        return snapshot["revision"]

    def repair_preview_args(self):
        return (self.bin, "delivery", "repair-preview", "--enrollment", self.enrollment,
                "--delivery-config", self.config, "--manifest", self.manifest,
                "--socket", self.socket, "--run-id", self.admitted["run"]["run_id"],
                "--evidence-sha256")

    def refuse_repair_preview(self, progress, expected_code="conflict"):
        try:
            self.run(*self.repair_preview_args(), progress["receipt"]["evidence_sha256"])
        except subprocess.CalledProcessError as error:
            assert json.loads(error.stderr.splitlines()[-1])["code"] == expected_code
        else:
            raise AssertionError("offered repair without current candidate and proof")

    def preview_repair(self, progress, read_pool):
        receipt = progress["receipt"]
        before = self.review_observations(read_pool)
        args = self.repair_preview_args()
        try:
            self.run(*args, digest(b"stale evidence"))
        except subprocess.CalledProcessError as error:
            assert json.loads(error.stderr.splitlines()[-1])["code"] == "conflict"
        else:
            raise AssertionError("stale repair preview accepted")
        preview = json.loads(self.run(*args, receipt["evidence_sha256"]))
        assert preview["candidate_revision"] == receipt["candidate_revision"]
        assert preview["instructions"] == self.public_task["task"]["instructions"]
        expected = ("The owner requested a revision of the previous candidate." if self.owner_revision
                    else "Verification rejected the previous candidate.")
        assert preview["builder_message"] == expected
        assert self.review_observations(read_pool) == before
        return preview

    def prepare_attempt(self, profile, *extra):
        args = (self.bin, "delivery", "prepare-attempt", "--enrollment", self.enrollment,
                "--delivery-config", self.config, "--manifest", self.manifest,
                "--socket", self.socket, "--run-id", self.admitted["run"]["run_id"],
                "--profile-template", profile / "config.json", "--context-request", profile / "request.json",
                "--profile-root", profile / "out", "--subject-bundle", profile / "project.bundle")
        if self.check_provider_settings and not self.settings_input["connections"][0]["enabled"]:
            assert not extra
            try:
                self.run(*args)
            except subprocess.CalledProcessError as error:
                assert json.loads(error.stderr.splitlines()[-1])["code"] == "conflict", error.stderr
                assert b"no enabled selected provider connection" in error.stderr, error.stderr
            else:
                raise AssertionError("disabled provider reached launch preparation")
            assert not any((self.work / "plans").iterdir())
            self.settings_input["connections"][0]["enabled"] = True
            previous_revision = self.settings_revision
            self.settings_revision = self.save_provider_settings("--revision", previous_revision)
            assert self.settings_revision != previous_revision
        result = json.loads(self.run(*args, *extra))
        if self.check_provider_settings:
            assert result["request"]["provider_selection"] == {
                "connection_id": "builder",
                "route_id": "openai-codex-synthetic",
                "revision": self.settings_revision,
            }
        return result

    def launch(self, profile, progress, prompt, request, grant, worker_config, ref_file):
        if self.public_task:
            if progress["call"]["attempt"] == 2:
                assert self.repair_preview["prompt_sha256"] == digest(prompt.encode())
                assert self.repair_preview["prior_sha256"] == request["public_task"]["repair"]["prior_sha256"]
            grant_file = self.save(profile / "grant.json", grant)
            bad_grant = self.save(profile / "wrong-grant.json", {**grant, "binding": {
                **grant["binding"], "request_sha256": digest(b"foreign request"),
            }})
            before = set((self.work / "plans").iterdir())
            try:
                self.prepare_attempt(profile, "--grant", bad_grant)
            except subprocess.CalledProcessError as error:
                assert json.loads(error.stderr.splitlines()[-1])["code"] == "conflict", error.stderr
            else:
                raise AssertionError("a changed grant installed an attempt plan")
            assert set((self.work / "plans").iterdir()) == before
            installed = self.prepare_attempt(profile, "--grant", grant_file)
            assert installed["plan_written"] and installed["request"] == request
        else:
            stage = {"schema_version": 1, "call": progress["call"], "prompt_sha256": digest(prompt.encode()),
                     "base_sha256": digest(self.baseline.encode()),
                     "input": {"profile_config": str(profile / "config.json"), "context_request": str(profile / "request.json"),
                               "profile_root": str(profile / "out"), "subject_bundle": str(profile / "project.bundle")},
                     "request": request, "grant": grant}
            name = digest(canonical(request["ref"])) + ".json"
            pending = self.save(self.work / "pending-owner-plan.json", stage)
            pending.rename(self.work / "plans" / name)
        deadline = time.monotonic() + 35
        while True:
            try:
                return json.loads(self.run(self.work / "factory-worker", "status",
                                           "--config", worker_config, "--ref", ref_file))
            except subprocess.CalledProcessError:
                if time.monotonic() >= deadline:
                    raise
                time.sleep(0.25)

    def check_foreign_verifier(self, other):
        request = None
        for path in Path(self.cfg["state_root"]).glob("*/intent.json"):
            launch = json.loads(path.read_text())["request"]
            if launch["ref"]["run"] == self.admitted["run"] and "verification" in launch:
                assert request is None
                request = self.save(self.work / "scoped-verifier-request.json", launch)
        assert request is not None
        args = (self.work / "factory-worker", "inspect", "--config", self.work / "verifier.json",
                "--request", request, "--candidate-root", self.work / "candidates", "--candidate-enrollment")
        permitted = json.loads(self.run(*args, self.enrollment))
        assert permitted["binding"]["launch"]["run"] == self.admitted["run"]
        try:
            self.run(*args, other.enrollment)
        except subprocess.CalledProcessError as error:
            assert json.loads(error.stderr.splitlines()[-1])["code"] == "conflict", error.stderr
        else:
            raise AssertionError("foreign candidate enrollment reused a passing verifier input")

    def task_for_attempt(self, progress):
        if self.public_task is None or progress["call"]["attempt"] == 1:
            return self.public_task
        stage = progress["call"]
        prior = self.first_builder["receipt"]["observation"]["native"]["provider_result"]
        raw = base64.b64decode(prior["artifact"], validate=True)
        assert digest(raw) == prior["artifact_sha256"]
        return {**self.public_task,
                "repair": {"reason": stage["repair_reason"], "candidate_revision": stage["candidate_revision"],
                           "evidence_sha256": stage["predecessor_sha256"], "prior_sha256": prior["artifact_sha256"],
                           "prior": raw.decode()}}

    def read_verifier(self, progress):
        call = progress["call"]
        attempt = call["attempt"]
        ref = {"scope": call["scope"], "run": call["run"],
               "step_id": "verifier" if attempt == 1 else "verifier-repair",
               "attempt_id": "one" if attempt == 1 else "two", "launch_id": "public-file"}
        ref_file = self.save(self.work / f"verifier-attempt-{attempt}-ref.json", ref)
        raw = self.run(self.work / "factory-worker", "status", "--config", self.work / "verifier.json", "--ref", ref_file)
        receipt = json.loads(raw)
        observation = receipt["observation"]
        output = observation["output"]
        proof = observation["verification"]
        assert receipt["ref"] == ref and receipt["state"] == "exited" and not receipt["lease_occupied"]
        assert observation["stop_proof"] == {"unit_absent": True, "cgroup_absent": True, "start_fenced": True}
        assert observation["exit_code"] == 0 and output["status"] == "captured" and not output["truncated"]
        assert 0 < output["stdout_bytes"] <= 4096
        assert receipt["authorization"]["request_sha256"] == receipt["request_digest"]
        assert proof["observed_sha256"] == output["stdout_sha256"]
        return receipt

    def confirm_output_limit(self, progress):
        run = progress["call"]["run"]
        result = progress["receipt"]
        args = ("operator", "status", "--socket", self.socket, "--manifest", self.manifest, "--run-id")
        details = json.loads(self.run(self.bin, *args, run["run_id"]))
        assert details["state"] == "WAITING_DECISION" and details["delivery"] == progress
        try:
            self.run(self.bin, *args, "foreign-child")
        except subprocess.CalledProcessError as error:
            assert json.loads(error.stderr)["code"] == "conflict", error.stderr
        else:
            raise AssertionError("the owner readback accepted another run ID")
        page = json.loads(self.run(self.bin, "operator", "list", "--socket", self.socket))
        assert page["scope"] == self.admitted["scope"] and len(page["items"]) == 1
        item = page["items"][0]
        assert item["run"] == run and item["candidate_revision"] == result["candidate_revision"]
        assert item["evidence_sha256"] == result["evidence_sha256"] and item["state"] == "waiting-for-review"
        assert item["reason"] == "candidate stdout exceeded the 256-byte limit"
        assert item["delivery_stage"] == "verify" and item["verification"] == "failed"
        assert item["build_attempt"] == 1 and item["further_builds"] == 1
        assert json.loads(self.run(self.bin, "operator", "list", "--socket", self.socket)) == page
        assert item["permitted_next_actions"] == ["request-changes", "cancel"]
        receipt = self.read_verifier(progress)
        proof = receipt["observation"]["verification"]
        assert result["failure_reason"] == proof["failure_reason"] == "stdout_limit"
        assert proof["verdict"] == "failed" and result["evidence_sha256"] == digest(canonical(receipt))
        candidate = self.first_builder["receipt"]["observation"]["native"]["provider_result"]
        assert base64.b64decode(candidate["artifact"], validate=True) == self.overflow_candidate.encode()
        return {"worker": receipt, "operator_work": item}

    def owner_revision_trial(self, builder, read_pool):
        self.first_builder = builder(self.start())
        first = self.await_status("WAITING_DECISION", "review-input", 1)
        assert first["receipt"]["outcome"] == "accepted"
        self.statuses.append(first)
        self.repair_preview = self.preview_repair(first, read_pool)
        self.decide(first, "request-changes", note="Private fixture note: simplify double negation.")
        second_builder = builder(self.await_status("WAITING_PLAN", "build", 2))
        second = self.await_status("WAITING_DECISION", "review-input", 2)
        assert second["receipt"]["outcome"] == "accepted"
        for key in ("candidate_revision", "verification_sha256"):
            assert first["receipt"]["review_input"][key] != second["receipt"]["review_input"][key]
        self.statuses.append(second)
        self.refuse_repair_preview(second)
        self.decide(second, "request-changes", expected_error=True, identity="third-build",
                    note="Synthetic negative test: the shared allowance is exhausted.")
        assert self.await_status("WAITING_DECISION", "review-input", 2) == second
        report = self.finish(second, read_pool())
        report["repair_preview"] = {"prompt_sha256": self.repair_preview["prompt_sha256"],
                                    "matches_dispatch": True, "stale_refused": True,
                                    "owner_revision": True, "third_build_refused": True}
        return [self.first_builder, second_builder], report

    def exercise(self, builder, read_pool, guest):
        self.guest = guest
        try:
            if self.owner_revision:
                return self.owner_revision_trial(builder, read_pool)
            if self.funded:
                pending = self.start()
                assert pending["state"] == "WAITING_PLAN"
                self.stop_poller()
                self.start_poller()
                assert self.await_status("WAITING_PLAN", "build", 1) == pending
                launch = builder(pending)
                review = self.await_status("WAITING_DECISION", "review-input", 1)
                assert review["receipt"]["outcome"] == "accepted"
                self.statuses.append(review)
                self.decide(review, "request-changes", expected_error=True,
                            note="This synthetic grant covers only the exact first proposal.")
                assert self.await_status("WAITING_DECISION", "review-input", 1) == review
                return [launch], self.finish(review, read_pool())
            results = [builder(self.start(require_clarification=True))]
            if self.public_task:
                self.first_builder = results[0]
            failed = self.await_status("WAITING_DECISION", "verify", 1)
            assert failed["receipt"]["outcome"] == "rejected"
            source_checks = {}
            if self.check_review_source:
                before = self.review_observations(read_pool)
                source_checks["failed_summary"] = self.inspect_failed_summary(failed)
                assert self.review_observations(read_pool) == before
                source_checks["failed_verifier"] = self.review_source(failed, rejected=("conflict",))
            self.statuses.append(failed)
            overflow = self.confirm_output_limit(failed) if self.output_limit else None
            expected_code = "conflict" if self.output_limit else None
            self.decide(failed, "approve", expected_error=True, identity="failed-verify", expected_code=expected_code,
                        note="Synthetic negative test: attempt approval after a failed verifier.")
            self.stop_poller()
            self.start_poller()
            assert self.await_status("WAITING_DECISION", "verify", 1) == failed
            if overflow:
                assert self.confirm_output_limit(failed) == overflow
            if self.public_task:
                self.repair_preview = self.preview_repair(failed, read_pool)
            self.decide(failed, "request-changes",
                        note=self.repair_note)
            results.append(builder(self.await_status("WAITING_PLAN" if self.public_task else "RUNNING", "build", 2)))
            pending = self.await_status("WAITING_CLARIFICATION", "review-input", 2)
            source = None
            if self.check_review_source:
                unchanged = self.review_observations(read_pool)
                source, proof = self.inspect_pending_review_source(pending, failed)
                assert self.review_observations(read_pool) == unchanged, "inspection changed pending delivery state"
                source_checks.update(proof)
                source_checks["clarification_wait"] = True
            review = self.clarify(pending, review_source=source)
            if source is not None:
                unchanged = self.review_observations(read_pool)
                assert self.review_source(review) == source
                assert self.review_source(review) == source, "repeated inspection changed the review source"
                assert self.review_observations(read_pool) == unchanged, "inspection changed reviewed delivery state"
                source_checks.update(decision_wait=True, same_after_poller_restart=True,
                                     exact_retry=True, activities_reservations_and_worker_receipts_unchanged=True)
            assert review["receipt"]["candidate_revision"] != failed["receipt"]["candidate_revision"]
            self.statuses.append(review)
            self.decide(failed, "request-changes",
                        note=self.repair_note)
            self.decide(failed, "approve", expected_error=True, identity="stale-candidate", expected_code=expected_code,
                        note="Synthetic negative test: replay an approval for the superseded candidate.")
            self.decide(review, "approve", expected_error=True, identity="missing-findings")
            self.decide(review, "approve", expected_error=True, identity="findings-changed",
                        note="Synthetic negative test: change the text after computing its digest.", change_digest=True)
            self.decide(review, "approve", expected_error=True, identity="foreign-candidate",
                        note="Synthetic negative test: approve an unrelated revision.", wrong_candidate=True)
            if overflow:
                self.decide(failed, "request-changes", expected_error=True, expected_code="conflict",
                            identity="stale-repair", note=self.repair_note)
                repaired = self.read_verifier(review)
                proof = repaired["observation"]["verification"]
                assert proof["verdict"] == "passed" and "failure_reason" not in proof
                assert review["receipt"]["review_input"]["verification_sha256"] == digest(canonical(repaired))
                assert repaired["request_digest"] != overflow["worker"]["request_digest"]
                overflow["repaired_worker"] = repaired
            report = self.finish(review, read_pool())
            if self.public_task:
                report["repair_preview"] = {"prompt_sha256": self.repair_preview["prompt_sha256"],
                                            "matches_dispatch": True, "stale_refused": True}
            if overflow:
                report["stdout_limit_repair"] = overflow
            if self.check_review_source:
                report["review_source"] = source_checks
            return results, report
        finally:
            self.close()


def exercise_pair(repo, work, config, port, save, run, builder, read_pool, guest, project_mode, postgres=None):
    # Two separately reviewed source enrollments and owner sockets share the
    # same real Temporal database, runner, capacity pool and gateway.
    sibling = work / "peer"
    sibling.mkdir(mode=0o700)
    for binary in ("factory", "factoryd", "factory-worker", "factory-spend-authz", "doctor.json"):
        (sibling / binary).symlink_to(work / binary)
    # Both launches measure the same reviewed gateway configuration bytes.
    for artifact in ("route.yaml", "issuer.pem", "gateway.log"):
        (sibling / artifact).symlink_to(work / artifact)
    primary = DeliveryFixture(repo, work, config, port, save, run)
    peer = DeliveryFixture(repo, sibling, config, port, save, run)
    primary.guest = peer.guest = guest
    try:
        if postgres is None:
            a = primary.start(project_mode=project_mode)
            b = peer.start(target_name="b", project_mode=project_mode, start_temporal=False)
        else:
            primary.prepare(project_mode=project_mode, start_temporal=False)
            peer.prepare(target_name="b", project_mode=project_mode, start_temporal=False)
            postgres.snapshot("before-paired-admissions")
            postgres.start_postgres()
            postgres.start_temporal()
            a, b = primary.submit_prepared(), peer.submit_prepared()
        scopes = [flow.admitted["scope"] for flow in (primary, peer)]
        assert scopes[0]["repository_id"] != scopes[1]["repository_id"]
        assert (scopes[0]["project_id"] == scopes[1]["project_id"]) == (project_mode == "shared")
        for key in ("task_id", "submission_id"):
            assert primary.admitted[key] == peer.admitted[key]
        assert primary.admitted["run"] != peer.admitted["run"]
        built_a = builder(primary, a)
        built_b = builder(peer, b, foreign_review=built_a["review"])
        assert built_b["foreign_effect_refused"]
        review_a = primary.await_status("WAITING_DECISION", "review-input", 1)
        review_b = peer.await_status("WAITING_DECISION", "review-input", 1)
        assert review_a["receipt"]["evidence_sha256"] != review_b["receipt"]["evidence_sha256"]
        path_a, path_b = (review["receipt"]["review_input"]["file"] for review in (review_a, review_b))
        assert path_a == path_b == "percent.py"
        for flow, own, other, foreign in ((primary, review_a, peer, review_b), (peer, review_b, primary, review_a)):
            flow.check_foreign_verifier(other)
            flow.decide(own, "approve", expected_error=True, identity="foreign-review",
                        note="Synthetic cross-repository check with the peer's actual verifier evidence.",
                        foreign_receipt=foreign["receipt"])
            assert flow.await_status("WAITING_DECISION", "review-input", 1) == own
        recovery = None
        if postgres is None:
            final_a = primary.finish(review_a, read_pool())
            final_b = peer.finish(review_b, read_pool())
        else:
            final_b = peer.finish(review_b, read_pool())
            recovery = postgres.recover_pending(primary, peer, read_pool)
            final_a = primary.finish(review_a, read_pool())
            recovery = postgres.confirm_pending(primary, peer, read_pool, recovery)
        final_a["foreign_verifier_refused"] = final_b["foreign_verifier_refused"] = True
        report = {"project_mode": project_mode, "enrollments": [final_a, final_b]}
        if recovery is not None:
            report["physical_pending_recovery"] = recovery
        return [built_a, built_b], report
    finally:
        peer.close()
        primary.close()
