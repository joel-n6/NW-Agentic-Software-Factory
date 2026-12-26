import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {runInNewContext} from "node:vm";

test("checking a saved connection can retry after a busy probe without a write", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const statuses = [
    ["probe-busy", "Another check is running. Try again shortly."],
    ["keychain-readable", "Keychain credential readable"],
    ["broker-upgrade-required", "Older broker detected. Upgrade the broker before reconnecting."],
    ["broker-unreachable", "Local broker unavailable"],
    ["keychain-unavailable", "Keychain credential unavailable"],
    ["disabled", "Disabled"],
    ["future", "Unknown state"],
  ];
  const calls = [];
  const render = runInNewContext(source.slice(source.indexOf("function readinessControl("),
    source.indexOf("function releaseReviewControl(")) + "\nreadinessControl", {
    token: "fixture", URLSearchParams, formattedDate: () => "now",
    element: () => ({
      setAttribute() {}, append(...children) { this.children = children; },
      addEventListener(name, fn) { this[name] = fn; },
    }),
    fetch: async (url, options) => {
      calls.push([url, options.method ?? "GET"]);
      return {ok: true, json: async () => ({local_status: statuses[calls.length - 1][0]})};
    },
  });
  const [button, result] = render(Object.freeze({id: "saved"}), "rev", false).children;
  for (const [, message] of statuses) {
    const pending = button.click();
    assert.equal(button.disabled, true);
    await pending;
    assert.equal(button.disabled, false);
    assert.equal(result.textContent, message + " · now");
    assert.deepEqual(calls.at(-1), ["/api/providers/readiness?connection=saved&revision=rev", "GET"]);
  }
  assert.equal(calls.length, statuses.length);
});

test("ready PR ranks CI and reviews together without treating individual passes as authority", async () => {
  const src = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const row = (name, state = "check_succeeded") => ({state, expected: {name, app_id: "22"}});
  const report = {pull_number: "3", head_sha: "fixture", policy: "required", state: "reviews_passed",
    code: row("Code"), security: row("Security"), solo_policy: row("Policy"),
    ci: [row("check"), row("Go checks", "inconclusive"), row("Dependency review", "missing"),
      {...row("Model gateway fixture", "check_failed"), evidence: "https://github.com/fixture/example/runs/1"}]};
  const render = runInNewContext(src.slice(src.indexOf("function releaseReviewControl("),
    src.indexOf("function protectionGuidance(")) + "\nreleaseReviewControl", {
    token: "fixture", URLSearchParams,
    element: (tag, cls, textContent) => ({tag, textContent, children: [],
      setAttribute() {}, append(...items) { this.children.push(...items); },
      replaceChildren(...items) { this.children = items; },
      addEventListener(name, fn) { this[name] = fn; }}),
    fetch: async () => ({ok: true, json: async () => report}),
  });
  const [input, button, output] = render({scope: {}}, true).children;
  input.value = "3";
  await button.click();
  assert.equal(output.children[0].textContent, "4 of 7 checks passed");
  const rows = output.children.slice(3);
  assert.equal(rows.length, 7);
  assert.equal(rows[0].children[0].textContent, "Model gateway fixture · Failed");
  assert.equal(rows[0].children.at(-1).href, report.ci[3].evidence);
  assert.equal(rows[1].children[0].textContent, "Go checks · Skipped or neutral");
  assert.equal(rows[2].children[0].textContent, "Dependency review · Missing");
  report.ci.forEach(r => r.state = "check_succeeded");
  report.state = "hold";
  await button.click();
  assert.match(output.children[0].textContent, /Review evidence incomplete/);
  assert.doesNotMatch(output.children[0].textContent, /7 of 7/);
  delete report.ci;
  await button.click();
  assert.match(output.children[0].textContent, /CI requirements unconfirmed/);
  assert.equal(output.children.length, 6);
});

test("open PR shows each effective GitHub rule and clears stale evidence", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const report = {
    state: "hold", policy: "pinned_security_review_check_missing_or_conflicting",
    pull_number: "4", head_sha: "abc", code_required: true, security_required: false,
    code: {state: "check_succeeded", expected: {name: "Codex code review", app_id: "20"}},
    security: {state: "check_succeeded", expected: {name: "Codex Security", app_id: "20"}},
  };
  const render = runInNewContext(source.slice(source.indexOf("function releaseReviewControl("),
    source.indexOf("function mergeProtectionControl(")) + "\nreleaseReviewControl", {
    token: "fixture", URLSearchParams,
    element: (tag, style, text) => ({
      textContent: text, children: [], setAttribute() {}, append(...items) { this.children.push(...items); },
      replaceChildren(...items) { this.children = items; }, addEventListener(name, fn) { this[name] = fn; },
    }),
    fetch: async (url) => {
      assert.match(url, /revision=rev&pull=4$/);
      return {ok: true, json: async () => report};
    },
  });
  const [pull, button, output] = render({scope: {project_id: "p", repository_id: "r", source_id: "s"},
    settings_revision: "rev"}, true).children;
  pull.value = "4";
  await button.click();
  assert.equal(output.children[2].textContent, "Hold merge · Require the saved security review check from its pinned App.");
  assert.equal(output.children[3].children[2].textContent, "Required by GitHub");
  assert.equal(output.children[4].children[2].textContent, "GitHub requirement not confirmed");
  report.policy = "pinned_code_review_check_missing_or_conflicting";
  report.code_required = false;
  report.code.state = report.security.state = "missing";
  await button.click();
  assert.equal(output.children[2].textContent, "Hold merge · Require the saved code review check from its pinned App.");
  assert.equal(output.children[3].children[0].textContent, "Code review · Missing");
  assert.equal(output.children[4].children[0].textContent, "Security review · Missing");
  report.policy = "review_rules_unconfirmed";
  await button.click();
  assert.match(output.children[2].textContent, /Recheck the active GitHub rules/);
  report.policy = "required";
  report.code_required = report.security_required = true;
  await button.click();
  assert.equal(output.children[0].textContent, "Review evidence incomplete");
  pull.value = "5";
  pull.input();
  assert.equal(output.textContent, "");
});

test("funding defaults are suggestions, scopes stay independent and warnings include the threshold", () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const element = (tag, style, text) => ({
    tag, style, text, children: [], options: [], setAttribute(k, v) { this[k] = v; },
    append(...items) { this.children.push(...items); }, replaceChildren() { this.children = []; this.options = []; },
    add(option) { this.options.push(option); this.value = this.options[0].value; this.selectedOptions = [this.options[0]]; },
    addEventListener(name, fn) { this[name] = fn; },
  });
  const render = runInNewContext(source.slice(source.indexOf("function fundingPanel("),
    source.indexOf("function settingsTabs(")) + "\nfundingPanel", {
    element, structuredClone, settingsField: (label, input) => input,
    Option: class { constructor(text, value) { Object.assign(this, {text, value}); } },
  });
  const scope = {project_id: "demo", repository_id: "alpha", source_id: "local"};
  const draft = {repositories: [{scope}]};
  const {panel, policy} = render(draft, {budget_status: {
    installation: {month_micro_usd: 75000000, day_micro_usd: 1000}, lifetime_micro_usd: 150000000, reserved_micro_usd: 75000000,
  }});
  assert.equal(draft.budget, undefined);
  assert.deepEqual({...policy.installation}, {monthly_cents: 10000, daily_cents: 1500, task_cents: 300, repairs: 1, warning_percent: 75});
  const flatten = item => [item, ...item.children.flatMap(flatten)];
  const all = flatten(panel);
  assert.equal(all.filter(item => item.style === "funding-warning").length, 1);
  for (const add of all.filter(item => item.text === "Add limit")) add.onclick();
  assert.deepEqual(policy.repositories[0].scope, scope);
  const input = flatten(panel).find(item => item["aria-label"] === "OpenAI Per task ($)");
  input.validity = {valid: true};
  input.valueAsNumber = 1.23;
  input.input();
  assert.equal(policy.providers.openai.task_cents, 123);
  assert.equal(policy.installation.task_cents, 300);
  assert.equal(policy.repositories[0].limits.task_cents, 300);
});

test("human involvement presets edit only the selected scope and preview without saving", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const requests = [];
  const element = (tag, className, textContent) => ({
    tag, className, textContent, selectedIndex: 0, dataset: {}, children: [],
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren() { this.children = []; },
    setAttribute() {}, addEventListener(key, fn) { this[key] = fn; },
    querySelectorAll() { return this.children.map(row => row.children[2]); },
    querySelector(key) { return this.querySelectorAll().find(out => key.includes('"' + out.dataset.stage + '"')); },
  });
  const render = runInNewContext(source.slice(source.indexOf("function involvementPanel(")) + "\ninvolvementPanel", {
    element, settingsField: (_, input) => input, Option: function() {}, token: "fixture",
    fetch: async (url, options) => {
      requests.push({url, method: options.method, ...JSON.parse(options.body)});
      return {ok: true, json: async () => [0, 1].map(() => ({
        sample_pauses: ["merge"], sample_stop: "build",
        repair_pauses: ["spend", "repair", "spend"], repair_stop: "push",
        stages: [
          {stage: "merge", choice: "ask", source: "Repository"},
          {stage: "build", choice: "block", source: "Installation", preference_changed: true,
            preference: "automatic", constrained: true}
        ]
      }))};
    },
  });
  const repo = {scope: {project_id: "fixture", repository_id: "repo", source_id: "native"}};
  const {panel, draw} = render({repositories: [repo]}, "original");
  draw();
  const [, , scope, live, , presets] = panel.children;
  const summary = panel.children.find(node => node.className === "involvement-result");
  const sample = panel.children.find(node => node.className === "involvement-sample");
  const rows = panel.children.at(-1);
  assert.equal(rows.children.length, 15);
  assert.equal(live.hidden, true);
  const grant = {review: "ask", merge: "block", directory: "docs/guide", submitter: {login: "test"}, review_service: {principal: "reviewer"}};
  repo.release = {review_delegation: grant};
  presets.children[2].click();
  scope.selectedIndex = 1;
  scope.change();
  presets.children[1].click();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(summary.textContent, /1 ask/);
  assert.match(sample.textContent, /Merge → Blocked at Build/);
  const scenario = panel.children.find(node => node.className === "involvement-scenario");
  const beforeSwitch = requests.length;
  scenario.value = "repair";
  scenario.change();
  assert.match(sample.textContent, /Reserve funds → Retry or repair → Reserve repair funds → Blocked at Push branch/);
  assert.equal(requests.length, beforeSwitch);
  scenario.value = "first";
  scenario.change();
  assert.match(sample.textContent, /Merge → Blocked at Build/);
  const build = rows.querySelector('[data-stage="build"]');
  assert.match(build.textContent, /Inherit → Automatic/);
  assert.match(build.textContent, /Effective Block .*Limited by installation/);
  assert.equal(requests.at(-1).config.involvement_preview.merge, "automatic");
  assert.equal(repo.involvement_preview.merge, "ask");
  assert.equal(repo.involvement_preview.release, "block");
  assert.equal(repo.involvement_preview.push, "automatic");
  assert.equal(live.hidden, false);
  assert.equal(grant.review, "ask");
  const reviewChoice = live.children[3];
  reviewChoice.value = "automatic";
  reviewChoice.change();
  assert.equal(grant.review, "automatic");
  assert.equal(grant.merge, "block");
  presets.children[3].click();
  assert.equal(sample.textContent, "");
  scenario.value = "repair";
  scenario.change();
  assert.equal(sample.textContent, "");
  assert.equal(repo.involvement_preview, undefined);
  assert.ok(requests.every(r => r.method === "POST" && r.url === "/api/providers" &&
    r.revision === "original" && r.preview_involvement));
});

test("review inbox restores pending decisions once and refuses conflicting snapshots", () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const pending = {state: "waiting-for-input", task_id: "task", submission_id: "same",
    deadline: new Date(Date.now() + 3600000).toISOString(),
    question_sha256: "question", candidate_revision: "revision", run: {workflow_id: "wf", run_id: "child"}};
  const source = {id: 1, scope: {project_id: "project", repository_id: "repo", source_id: "source"}, runs: [pending]};
  const duplicate = structuredClone(source);
  duplicate.id = 2;
  const other = structuredClone(source);
  other.scope.project_id = "other";
  other.runs[0].state = "waiting-for-review";
  const session = {data: {sources: [source, duplicate, other]}};
  const notices = [];
  const nodes = {announcement: {replaceChildren(message) { notices.push(message); }}, "review-list": {append(item) {this.cards.push(item);}, replaceChildren(...cards) {this.cards = cards;}}, "review-count": {}};
  let inspected;
  function refresh(selected) {
    const render = runInNewContext(js.slice(js.indexOf("function decisionQueue("), js.indexOf("function renderSettings(")) +
      "\nrenderReviews", {session, byID: id => nodes[id], showDetail: item => {inspected = item;},
      repoContext: item => item.scope.repository_id, taskLabel: String, status: String, formattedDate: String,
      empty: title => title, element: (tag, cls, text) => ({text, children: [],
        append(...items) {this.children.push(...items);}, addEventListener(event, callback) {this[event] = callback;}})});
    render(selected.flatMap(source => source.runs.map(run => ({source, run}))), true, false);
    return nodes["review-list"].cards;
  }
  assert.deepEqual(refresh(session.data.sources).map(card => card.children[1].text), ["Inspect clarification", "Inspect candidate"]);
  assert.deepEqual(notices, []);
  duplicate.enrollment_id = "next";
  assert.equal(refresh(session.data.sources).length, 3);
  assert.deepEqual(notices, ["One new owner decision in the review queue."]);
  duplicate.error = "read unavailable";
  duplicate.runs = [];
  refresh([duplicate]);
  delete duplicate.error;
  duplicate.runs = structuredClone(source.runs);
  refresh([duplicate]);
  assert.equal(notices.length, 1);
  delete duplicate.enrollment_id;
  const [card] = refresh([duplicate]);
  card.children[1].click();
  assert.equal(inspected.source, duplicate);
  assert.equal(nodes["review-count"].textContent, 2);
  duplicate.runs[0].candidate_revision = "changed";
  assert.equal(refresh([source])[0].children.length, 1);
  assert.equal(notices.length, 1);
  duplicate.runs[0].state = "succeeded";
  assert.equal(refresh([duplicate])[0].children.length, 1);
  pending.state = "succeeded";
  assert.equal(refresh([source])[0].children[0], "No pending decisions");
  assert.equal(nodes["review-count"].textContent, 1);
  other.runs[0] = {...pending, state: "waiting-for-input", question_sha256: "", candidate_revision: ""};
  assert.equal(refresh([other])[0].children[1].text, "Inspect input");
  assert.equal(notices.length, 2);
  other.runs[0].question_sha256 = "new-question";
  refresh([other]);
  refresh([other]);
  assert.equal(notices.length, 3);
  const decision = other.runs[0];
  decision.question_sha256 = "later-question";
  for (const [deadline, label] of [["2000-01-01T00:00:00Z", "Decision window expired"],
      ["", "Decision deadline unconfirmed"], ["invalid", "Decision deadline unconfirmed"]]) {
    decision.deadline = deadline;
    const [held] = refresh([other]);
    assert.equal(notices.length, 3);
    assert.ok(held.children[0].children.at(-1).text.includes(label));
    assert.equal(held.children[1].text, "Inspect clarification");
  }
  decision.deadline = pending.deadline;
  refresh([other]);
  refresh([other]);
  assert.equal(notices.length, 4);
  delete session.notified;
  refresh([other]);
  assert.equal(notices.length, 4);
});

test("a pending detail loses action guidance on expiry, stale evidence or failed readback", () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const functions = js.slice(js.indexOf("function decisionQueue("), js.indexOf("function announceDecisions(")) +
    js.slice(js.indexOf("function watchDecision("), js.indexOf("function originalHandoff("));
  function opened(state = "waiting-for-review", deadline = "2026-01-01T00:01:00Z") {
    const run = {state, deadline, submission_id: "same", run: {workflow_id: "flow", run_id: "child"},
      candidate_revision: "candidate", evidence_sha256: "evidence", permitted_next_actions: ["cancel"]};
    const source = {id: 1, enrollment_id: "epoch-a", runs: [run]};
    const live = structuredClone(source);
    const session = {data: {sources: [live]}};
    const holds = [];
    const controller = new AbortController();
    const document = new EventTarget();
    let timer, now = Date.parse("2026-01-01T00:00:00Z");
    const watch = runInNewContext(functions + "\nwatchDecision", {
      session, document, Date: {now: () => now, parse: Date.parse},
      setTimeout(fn, ms) { timer = {fn, ms}; }, clearTimeout() { timer = null; },
    });
    watch(source, run, controller.signal, reason => holds.push(reason));
    return {session, live, holds, controller, document, timer: () => timer, advance(ms) { now += ms; }};
  }
  const detail = opened();
  detail.session.recheckDecision();
  assert.equal(detail.timer().ms, 60000);
  detail.advance(59999);
  detail.timer().fn();
  assert.equal(detail.timer().ms, 1);
  assert.deepEqual(detail.holds, []);
  detail.advance(1);
  detail.timer().fn();
  assert.deepEqual(detail.holds, ["Decision window expired"]);
  assert.equal(detail.timer(), null);
  assert.equal(detail.session.recheckDecision, null);
  const sleeping = opened("waiting-for-input");
  sleeping.advance(70000);
  sleeping.document.dispatchEvent(new Event("visibilitychange"));
  assert.deepEqual(sleeping.holds, ["Decision window expired"]);
  assert.deepEqual(opened("waiting-for-input", "").holds, ["Decision deadline unconfirmed"]);
  for (const change of [
    d => d.session.error = "offline",
    d => d.live.error = "incomplete",
    d => d.live.enrollment_id = "epoch-b",
    d => d.live.runs[0].evidence_sha256 = "new",
    d => d.live.runs[0].permitted_next_actions = [],
    d => d.live.runs[0].state = "handed-off",
    d => d.live.runs = [],
    d => d.session.data.sources.push({...d.live, id: 2, runs: [{...d.live.runs[0], state: "stopped"}]}),
  ]) {
    const d = opened();
    change(d);
    d.session.recheckDecision();
    assert.deepEqual(d.holds, ["Decision no longer confirmed"]);
    assert.equal(d.session.recheckDecision, null);
    assert.equal(d.timer(), null);
  }
  const closed = opened();
  closed.controller.abort();
  assert.equal(closed.timer(), null);
  assert.equal(closed.session.recheckDecision, null);
  assert.deepEqual(closed.holds, []);
});

test("review references disclose only a recorded digest", () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const reference = runInNewContext(source.slice(source.indexOf("function checkEvidenceReference("),
    source.indexOf("function matchesReviewSnapshot(")) + "\ncheckEvidenceReference", {
    element: (tag, style, text) => ({tag, text, append(...children) { this.children = children; }}),
  });
  for (const value of [undefined, null, "private finding", ["a".repeat(64)], "a".repeat(63), "g".repeat(64)]) {
    assert.equal(reference({evidence_sha256: value}), null);
  }
  const digest = "f".repeat(64);
  const result = reference({evidence_sha256: digest, findings: "private finding"});
  assert.equal(result.tag, "details");
  assert.equal(result.children[0].text, "Evidence digest");
  assert.equal(result.children[1].text, digest);
  assert.doesNotMatch(JSON.stringify(result), /private finding/);
});

test("candidate reports and diff reads stay on the selected evidence and decision", () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const matches = runInNewContext(source.slice(source.indexOf("function matchesReviewSnapshot("),
    source.indexOf("function candidateReview(")) + "\nmatchesReviewSnapshot");
  const run = {candidate_revision: "candidate", evidence_sha256: "a".repeat(64)};
  const report = {candidate_revision: "candidate", attempt: 1, decision: "awaiting_owner_review",
    diff: {access: "review-source", review_evidence_sha256: run.evidence_sha256, file: "test.py", bundle_sha256: "b".repeat(64)}};
  assert.ok(matches(run, report));
  assert.ok(matches(run, structuredClone(report), report));
  assert.ok(matches({}, {diff: {access: "unavailable"}, decision: "hold"}));
  assert.ok(!matches({...run, candidate_revision: "other"}, report));
  assert.ok(!matches({...run, evidence_sha256: undefined}, report));
  assert.ok(!matches({...run, evidence_sha256: "c".repeat(64)}, report));
  for (const change of [{attempt: 2}, {decision: "hold"}, {diff: {...report.diff, file: "other"}},
    {diff: {...report.diff, bundle_sha256: "c".repeat(64)}}, {diff: {...report.diff, access: "unavailable"}}]) {
    assert.ok(!matches(run, {...report, ...change}, report));
  }
  const retained = {...report, handoff_evidence_sha256: "d".repeat(64), diff: {...report.diff, access: "retained-handoff"}};
  assert.ok(!matches(run, retained));
  assert.ok(!matches({...run, artifact_sha256: "e".repeat(64)}, retained));
  const completed = {...run, artifact_sha256: retained.handoff_evidence_sha256};
  assert.ok(matches(completed, retained));
  assert.ok(!matches(completed, retained, report));
});

test("Open original run uses retained artifact and bundle before pinning the review digest", async () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const artifact = "a".repeat(64), bundle = "b".repeat(64), review = "c".repeat(64);
  const original = {run: {run_id: "original"}, artifact_sha256: artifact};
  let historical, open;
  const {matchesReviewSnapshot: matches, originalHandoff} = runInNewContext(
    js.slice(js.indexOf("function matchesReviewSnapshot("), js.indexOf("function candidateReview(")) +
    js.slice(js.indexOf("function originalHandoff("), js.indexOf("  return section;\n}", js.indexOf("function originalHandoff(")) + "  return section;\n}".length) +
    "\n({matchesReviewSnapshot, originalHandoff})", {
      session: {data: {evidence_requests: ["request"]}},
      element: () => ({append() {}, setAttribute() {}, addEventListener(_, fn) { open = fn; }}),
      readRunEvidence: async () => ({report: {kind: "delivery", delivery: {
        candidate_revision: "candidate", recorded_bundle_sha256: bundle}}}),
      showDetail: ({run}) => { historical = run; },
    });
  originalHandoff({original_handoff: original, request_sha256: "request"}, {}, new AbortController().signal);
  await open();
  assert.equal(historical.evidence_sha256, undefined);
  const retained = {candidate_revision: "candidate", handoff_evidence_sha256: artifact,
    diff: {access: "retained-handoff", bundle_sha256: bundle, review_evidence_sha256: review}};
  assert.ok(matches(historical, retained));
  assert.ok(matches(historical, structuredClone(retained), retained));
  assert.ok(!matches({...historical, artifact_sha256: bundle}, retained));
  assert.ok(!matches({...historical, original_bundle_sha256: undefined}, retained));
  for (const change of [{access: "review-source"}, {bundle_sha256: artifact}, {review_evidence_sha256: ""}]) {
    assert.ok(!matches(historical, {...retained, diff: {...retained.diff, ...change}}));
  }
  assert.ok(!matches(historical, {...retained, diff: {...retained.diff, review_evidence_sha256: bundle}}, retained));
});
