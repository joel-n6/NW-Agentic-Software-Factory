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
  let transform = rows => rows;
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
      const scopes = [undefined, ...requests.at(-1).config.repositories.map(r => r.scope)];
      return {ok: true, json: async () => transform(scopes.map(scope => ({
        scope,
        sample_pauses: ["merge"], sample_stop: "build",
        sample_budget: {ceiling_cents: 125, rule: "Repository / day"},
        sample_writes: ["push", "draft", "ready", "request_reviews", "review", "merge"], repair_writes: [],
        repair_pauses: ["spend", "repair", "spend"], repair_stop: "push",
        stages: [
          {stage: "merge", choice: "ask", source: "Repository"},
          {stage: "build", choice: "block", source: "Installation", preference_changed: true,
            preference: "automatic", constrained: true}
        ]
      })))};
    },
  });
  const repo = {scope: {project_id: "fixture", repository_id: "repo", source_id: "native"}};
  const peer = {...repo.scope, source_id: "peer"};
  const {panel, draw} = render({repositories: [repo, {scope: peer}]}, "original",
    {lifetime_micro_usd: 10000000, reserved_micro_usd: 1200001});
  const writes = panel.children.find(node => node.className === "involvement-writes");
  const funding = panel.children.find(node => node.className === "involvement-funding");
  draw();
  const [, signing, scope, live, , presets] = panel.children;
  const summary = panel.children.find(node => node.className === "involvement-result");
  const sample = panel.children.find(node => node.className === "involvement-sample");
  const rows = panel.children.at(-1);
  assert.equal(rows.children.length, 16);
  assert.equal(live.hidden, true);
  const grant = {review: "ask", merge: "block", directory: "docs/guide", submitter: {login: "test"}, review_service: {principal: "reviewer"}};
  assert.match(signing.textContent, /Select a repository/);
  scope.selectedIndex = 1;
  repo.release = {reviews: {solo_maintainer: true}};
  scope.change();
  assert.match(signing.textContent, /Solo requires your signature/);
  scope.selectedIndex = 2;
  scope.change();
  assert.match(signing.textContent, /No review service configured/);
  scope.selectedIndex = 0;
  scope.change();
  repo.release = {review_delegation: grant};
  presets.children[2].click();
  scope.selectedIndex = 1;
  scope.change();
  presets.children[1].click();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(summary.textContent, /1 ask/);
  assert.match(sample.textContent, /Merge → Blocked at Build/);
  const scenario = panel.children.find(node => node.className === "involvement-scenario");
  assert.match(writes.textContent, /Push branch → Open draft → Mark ready → Request Codex reviews → Publish review checks → Merge/);
  assert.ok(funding.textContent.includes("$1.25 · Repository / day"));
  assert.ok(funding.textContent.includes("$8.799999"));
  const beforeSwitch = requests.length;
  scenario.value = "repair";
  scenario.change();
  assert.match(sample.textContent, /Reserve funds → Retry or repair → Reserve repair funds → Blocked at Push branch/);
  assert.match(writes.textContent, /None$/);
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
  assert.equal(repo.involvement_preview.ready, "automatic");
  assert.equal(repo.involvement_preview.request_reviews, "automatic");
  assert.equal(grant.request_reviews, undefined);
  assert.equal(live.hidden, false);
  assert.equal(grant.review, "ask");
  const reviewChoice = live.children[3];
  reviewChoice.value = "automatic";
  reviewChoice.change();
  assert.equal(grant.review, "automatic");
  assert.equal(grant.merge, "block");
  assert.match(signing.textContent, /blocked by policy/);
  const mergeChoice = live.children[4];
  mergeChoice.value = "automatic";
  mergeChoice.change();
  assert.match(signing.textContent, /checked at run time/);
  mergeChoice.value = "ask";
  mergeChoice.change();
  assert.match(signing.textContent, /requires automatic/);
  mergeChoice.value = "block";
  mergeChoice.change();
  presets.children[3].click();
  assert.equal(funding.textContent, "");
  assert.equal(writes.textContent, "");
  assert.equal(sample.textContent, "");
  scenario.value = "repair";
  scenario.change();
  assert.equal(sample.textContent, "");
  assert.equal(repo.involvement_preview, undefined);
  // A second checkout can have the same project and repository IDs.
  transform = ([base, selected, other]) => [
    base, {...other, sample_budget: {ceiling_cents: 900, rule: "Peer"}}, selected,
  ];
  draw();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(funding.textContent, /\$1\.25/);
  for (const key of ["source_id", "project_id", "repository_id"]) {
    transform = ([base, selected]) => [base, {...selected, scope: {...repo.scope, [key]: "other"}}];
    draw();
    await new Promise(resolve => setImmediate(resolve));
    assert.match(summary.textContent, /scope/i);
    assert.equal(funding.textContent + writes.textContent + sample.textContent, "");
  }
  transform = ([base, selected]) => [base, selected, selected];
  draw();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(summary.textContent, /scope/i);
  assert.equal(funding.textContent + writes.textContent + sample.textContent, "");
  scope.selectedIndex = 0;
  transform = ([base, selected]) => [selected, selected];
  draw();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(summary.textContent, /scope/i);
  assert.equal(funding.textContent + writes.textContent + sample.textContent, "");
  transform = rows => rows;
  const offline = render({repositories: []}, "original");
  offline.draw();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(offline.panel.children.find(node => node.className === "involvement-funding").textContent,
    /Broker balance unavailable/);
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
    const render = runInNewContext(js.slice(js.indexOf("function attemptSpendFields("), js.indexOf("function showDetail(")) +
      js.slice(js.indexOf("function decisionQueue("), js.indexOf("function renderSettings(")) +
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

  // A second launch plan can have the same request and no candidate yet.
  const plan = {...meteredAttempt(), state: "waiting-for-input", task_id: "plan", submission_id: "launch",
    run: {workflow_id: "wf", run_id: "plan"}, delivery_stage: "build", build_attempt: 1,
    deadline: pending.deadline, request_sha256: "request"};
  other.runs = [plan];
  refresh([other]);
  plan.spend.observed_at = "2026-01-02T00:00:00Z";
  refresh([other]);
  assert.equal(notices.length, 5);
  plan.build_attempt = 2;
  plan.builder_launch_sha256 = "b".repeat(64);
  const retry = refresh([other])[0];
  assert.equal(notices.length, 6);
  const details = card => card.children[0].children.at(-1).text;
  assert.match(details(retry), /Build 2 · Reservation unknown/);
  assert.doesNotMatch(details(retry), /0.000025/);
  plan.spend.launch_sha256 = plan.builder_launch_sha256;
  assert.ok(details(refresh([other])[0]).includes("Build 2 · Reserved $0.000025"));
  plan.spend.reserved_micro_usd = 0;
  assert.ok(details(refresh([other])[0]).includes("Reserved $0.000000"));
  assert.equal(notices.length, 6);
  delete session.notified;
  refresh([other]);
  assert.equal(notices.length, 6);
});

function meteredAttempt() {
  const pin = "a".repeat(64);
  return {builder_launch_sha256: pin, spend: {launch_sha256: pin,
    observed_at: "2026-01-01T00:00:00.123456789Z", one_call_ceiling_micro_usd: 25,
    reserved_micro_usd: 25, remaining_micro_usd: 75}};
}

test("duplicate owner reads agree across observation times only", () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const queue = runInNewContext(js.slice(js.indexOf("function decisionQueue("),
    js.indexOf("function announceDecisions(")) + "\ndecisionQueue");
  const run = {...meteredAttempt(), state: "waiting-for-review", submission_id: "same",
    run: {workflow_id: "flow", run_id: "child"}};
  const later = structuredClone(run);
  later.spend.observed_at = "2026-01-01T00:00:01Z";
  const compare = other => queue([run, other].map((row, id) => ({
    source: {id, enrollment_id: "epoch"}, run: row,
  })));
  const [card] = compare(later);
  assert.equal(card.sources.length, 2);
  assert.equal(card.conflict, false);
  assert.equal(run.spend.observed_at, "2026-01-01T00:00:00.123456789Z");
  for (const change of [
    row => delete row.spend,
    row => delete row.spend.observed_at,
    row => row.spend.observed_at = "invalid",
    row => row.spend.launch_sha256 = "b".repeat(64),
    row => row.spend.remaining_micro_usd--,
    row => row.spend.reserved_micro_usd = 0,
    row => row.spend.one_call_ceiling_micro_usd++,
    row => row.deadline = "2026-01-01T00:00:03Z",
  ]) {
    const other = structuredClone(later);
    change(other);
    assert.equal(compare(other)[0].conflict, true);
  }
});

function pendingDetail(state = "waiting-for-review", deadline = "2026-01-01T00:01:00Z") {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const functions = js.slice(js.indexOf("function decisionQueue("), js.indexOf("function announceDecisions(")) +
    js.slice(js.indexOf("function watchDecision("), js.indexOf("function originalHandoff("));
  const run = {...meteredAttempt(), state, deadline, submission_id: "same", run: {workflow_id: "flow", run_id: "child"},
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
  const queue = runInNewContext(functions + "\ndecisionQueue");
  return {session, live, holds, controller, document, queued: () => queue([{source, run}]), timer: () => timer, advance(ms) { now += ms; }};
}

test("failed history reads withdraw only the affected connection’s decision guidance", async () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const code = js.slice(js.indexOf("async function loadHistory("), js.indexOf("function decisionQueue("));
  for (const scenario of ["changed", "offline", "replaced", "wrong-cursor", "other", "success"]) {
    const d = pendingDetail();
    const source = scenario === "other" ? {...structuredClone(d.live), id: 2, enrollment_id: "epoch-b"} : d.live;
    if (source !== d.live) d.session.data.sources.push(source);
    source.continuation = {after: "same", enrollment: "cursor"};
    const feedback = {};
    const load = runInNewContext(code + "\nloadHistory", {
      session: d.session, URLSearchParams, token: "example", repoContext: () => "example",
      selectedSources: () => [source], renderHistoryControls() {}, render: () => d.session.recheckDecision?.(),
      byID: id => id === "history-feedback" ? feedback : {hidden: true},
      async fetch() {
        if (scenario === "offline") throw new Error("private diagnostic");
        if (["changed", "other"].includes(scenario)) return {ok: false, status: 409, text: async () => "private diagnostic"};
        return {ok: true, json: async () => ({id: 1, enrollment_id: scenario === "replaced" ? "epoch-b" : "epoch-a",
          continuation: scenario === "wrong-cursor" ? {enrollment: "other"} : undefined, runs: [{submission_id: "two"}]})};
      },
    });
    await load(source);
    assert.deepEqual(d.holds, ["other", "success"].includes(scenario) ? [] : ["Decision no longer confirmed"], scenario);
    assert.equal(source.runs.length, scenario === "success" ? 2 : 1);
    assert.equal(source.continuation, undefined);
    assert.equal(Boolean(source.error), scenario !== "success");
    assert.doesNotMatch(feedback.textContent, /private diagnostic/);
    if (scenario !== "success") assert.match(feedback.textContent, /Refresh/);
    d.controller.abort();
  }
});

test("a pending detail loses action guidance on expiry, stale evidence or failed readback", () => {
  const detail = pendingDetail();
  detail.live.runs[0].spend.observed_at = "2026-01-01T00:00:01Z";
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
  const sleeping = pendingDetail("waiting-for-input");
  sleeping.advance(70000);
  sleeping.document.dispatchEvent(new Event("visibilitychange"));
  assert.deepEqual(sleeping.holds, ["Decision window expired"]);
  assert.deepEqual(pendingDetail("waiting-for-input", "").holds, ["Decision deadline unconfirmed"]);
  for (const change of [
    d => d.session.error = "offline",
    d => d.live.error = "incomplete",
    d => d.live.enrollment_id = "epoch-b",
    d => d.live.runs[0].evidence_sha256 = "new",
    d => d.live.runs[0].spend.remaining_micro_usd--,
    d => delete d.live.runs[0].spend,
    d => d.live.runs[0].deadline = "2026-01-01T00:02:00Z",
    d => d.live.runs[0].permitted_next_actions = [],
    d => d.live.runs[0].state = "handed-off",
    d => d.live.runs = [],
    d => d.session.data.sources.push({...d.live, id: 2, runs: [{...d.live.runs[0], state: "stopped"}]}),
  ]) {
    const d = pendingDetail();
    change(d);
    d.session.recheckDecision();
    assert.deepEqual(d.holds, ["Decision no longer confirmed"]);
    assert.equal(d.session.recheckDecision, null);
    assert.equal(d.timer(), null);
  }
  const closed = pendingDetail();
  closed.controller.abort();
  assert.equal(closed.timer(), null);
  assert.equal(closed.session.recheckDecision, null);
  assert.deepEqual(closed.holds, []);
});

test("cancellation guidance follows the live run without adding it to the review queue", () => {
  for (const state of ["queued", "running"]) {
    const d = pendingDetail(state);
    assert.equal(d.queued().length, 0);
    assert.deepEqual(d.holds, []);
    assert.equal(d.timer()?.ms, 60000);
    d.advance(60000);
    d.timer().fn();
    assert.deepEqual(d.holds, ["Cancellation window expired"]);
    assert.equal(d.session.recheckDecision, null);
    assert.deepEqual(pendingDetail(state, "").holds, ["Cancellation deadline unconfirmed"]);
    for (const change of [
      item => item.live.runs[0].state = "stopped",
      item => item.live.runs[0].permitted_next_actions = [],
      item => item.live.enrollment_id = "epoch-b",
      item => item.live.error = "offline",
      item => item.session.data.sources.push({...item.live, id: 2, runs: [{...item.live.runs[0], state: "stopping"}]}),
    ]) {
      const current = pendingDetail(state);
      change(current);
      current.session.recheckDecision();
      assert.deepEqual(current.holds, ["Cancellation no longer confirmed"]);
      assert.equal(current.timer(), null);
    }
  }
});

test("review references expose only recorded digests and verified settings", () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const reference = runInNewContext(source.slice(source.indexOf("function checkEvidenceReference("),
    source.indexOf("function matchesReviewSnapshot(")) + "\ncheckEvidenceReference", {
    element: (tag, style, text) => ({tag, text, children: [], append(...children) { this.children.push(...children); }}),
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
  const service = {status: "passed", evidence_sha256: digest, service_principal: "review-service", settings_revision: "a".repeat(64)};
  const attribution = reference(service);
  assert.equal(attribution.children[2].text, "Settings revision");
  assert.equal(attribution.children[3].text, service.settings_revision);
  for (const change of [{settings_revision: "private"}, {status: "unconfirmed"}, {service_principal: undefined}]) {
    assert.equal(reference({...service, ...change}).children.length, 2);
  }
});

test("owner activity counts only distinct verified receipts and never copies notes", () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const actions = runInNewContext(source.slice(source.indexOf("function recordedOwnerActions("),
    source.indexOf("function matchesReviewSnapshot(")) + "\nrecordedOwnerActions");
  const reply = {owner_action: "answer_clarification", status: "passed", evidence_sha256: "a".repeat(64), detail: "private"};
  const approval = {...reply, owner_action: "approve_handoff", evidence_sha256: "b".repeat(64)};
  assert.deepEqual([...actions([reply, approval])], ["Clarification answered", "Handoff approved"]);
  assert.equal(actions([reply, reply]).length, 0);
  const service = {...approval, service_principal: "review-service", settings_revision: "e".repeat(64)};
  assert.deepEqual([...actions([reply, service])], ["Clarification answered"]);
  for (const change of [{status:"pending"}, {status:"unconfirmed"}, {owner_action:"private"}, {evidence_sha256:"bad"}]) {
    assert.equal(actions([{...reply,...change}]).length, 0);
  }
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
  const owner = {name: "Owner clarification", status: "passed", evidence_sha256: "a".repeat(64),
    owner_action: "answer_clarification", required_for_local_handoff: true};
  const pinned = {...report, checks: [owner]};
  assert.ok(matches(run, structuredClone(pinned), pinned));
  assert.ok(!matches({...run, build_attempt: 2}, pinned));
  for (const change of [{status: "unconfirmed"}, {owner_action: undefined}, {service_principal: "changed"},
      {settings_revision: "b".repeat(64)}, {evidence_sha256: "c".repeat(64)}]) {
    assert.ok(!matches(run, {...pinned, checks: [{...owner,...change}]}, pinned));
  }
  assert.ok(!matches(run, report, pinned));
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

test("review queue can page a pending decision beyond the first 32 runs and return controls to Runs", async () => {
  const js = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const nodes = {};
  const byID = id => nodes[id] ??= {id, hidden: true, dataset: {}, focus() { this.focused = true; }, after(child) { child.afterID = id; },
    replaceChildren(...children) { this.children = children; }};
  const source = {id: 1, enrollment_id: "one", runs: Array.from({length: 32}, (_, i) => ({submission_id: String(i)})),
    continuation: {after: "31", enrollment: "bound"}};
  const session = {};
  const calls = [];
  const body = {};
  const view = runInNewContext(js.slice(js.indexOf("function setView("), js.indexOf('document.querySelectorAll("[data-view]")')) +
    js.slice(js.indexOf("function renderHistoryControls("), js.indexOf("function decisionSnapshot(")) +
    "\n({setView, renderHistoryControls, decisionQueue})", {
      byID, session, titles: {runs: "Runs", review: "Review"}, window: {scrollTo() {}},
      document: {querySelectorAll: () => [], querySelector: () => null, activeElement: body, body},
      maxHistoryRows: 256, selectedSources: () => [source], repoContext: () => "repo", token: "fixture", URLSearchParams,
      element: () => ({dataset: {}, addEventListener(_, f) { this.click = f; }}),
      render: () => view.renderHistoryControls([source]),
      async fetch(url) {
        calls.push(url);
        return {ok: true, json: async () => ({id: 1, enrollment_id: "one",
          runs: [{submission_id: "32", state: "waiting-for-review"}]})};
      },
    });
  view.renderHistoryControls([source]);
  view.setView("review");
  assert.equal(byID("history-more").afterID, "review-list");
  assert.equal(calls.length, 0);
  await byID("history-buttons").children[0].click();
  assert.deepEqual(calls, ["/api/work?source=1&after=31&enrollment=bound"]);
  assert.equal(view.decisionQueue(source.runs.map(run => ({source, run})))[0].run.submission_id, "32");
  assert.equal(byID("history-buttons").children.length, 0);
  assert.equal(byID("review-repo").focused, true);
  view.setView("runs");
  assert.equal(byID("history-more").afterID, "pagination");
});

test("startup notice is announced once and acknowledgment binds to its displayed revision", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const calls = [];
  const claims = [];
  const page = {hidden: true};
  const nodes = new Map();
  const announcements = [];
  const revisions = ["a".repeat(64), "b".repeat(64)];
  const notice = {id: "c".repeat(64), reason: "authority_unconfirmed", repository: "fixture-repo",
    revision: revisions[0], at: "2026-12-27T19:00:00Z", acknowledged: false, read_only: false};
  let body = {notice: null};
  let available = true;
  const makeControls = runInNewContext(source.slice(source.indexOf("function startupNoticeControl("),
    source.indexOf("const startupNotice = startupNoticeControl()")) + "\nstartupNoticeControl", {
    document: page, token: "fixture", AbortSignal, formattedDate: () => "December 27",
    byID(id) {
      if (!nodes.has(id)) nodes.set(id, {value: "", hidden: true, disabled: false,
        addEventListener(event, listener) { this[event] = listener; },
        set textContent(value) {
          this.value = value;
          if (id === "startup-notice-feedback") announcements.push(value);
        },
        get textContent() { return this.value; }});
      return nodes.get(id);
    },
    fetch: async (url, options) => {
      if (url === "/api/startup-notice/claim") {
        assert.equal(options.method, "POST");
        const key = JSON.parse(options.body);
        const announce = !claims.includes(key.id);
        claims.push(key.id);
        return {ok: true, json: async () => ({id: key.id, announce})};
      }
      calls.push({url, ...options});
      return {ok: available, json: async () => body};
    },
  });
  const {refresh} = makeControls();
  const panel = nodes.get("startup-notice");
  const ack = nodes.get("startup-notice-ack");
  await refresh();
  assert.equal(panel.hidden, true);
  body = {notice};
  await refresh();
  assert.equal(claims.length, 0);
  page.hidden = false;
  await refresh();
  await refresh();
  assert.deepEqual(claims, [notice.id]);
  assert.equal(panel.hidden, false);
  assert.match(nodes.get("startup-notice-context").textContent, /fixture-repo · Settings a{12} ·/);
  assert.equal(nodes.get("startup-notice-context").title, notice.revision);
  assert.equal(announcements.filter(text => text.includes("new unattended")).length, 1);
  assert.equal(calls.every(call => call.method === undefined), true);
  assert.equal(ack.disabled, false);

  available = false;
  await refresh();
  assert.equal(panel.hidden, false);
  assert.equal(ack.disabled, true);
  assert.match(announcements.at(-1), /Refresh before acknowledging/);
  await ack.click();
  assert.equal(calls.some(call => call.method === "POST"), false);
  available = true;
  body = {notice: {...notice, read_only: true}};
  await refresh();
  await refresh();
  assert.equal(ack.disabled, true);
  assert.match(announcements.at(-1), /Read-only/);
  await ack.click();
  assert.equal(calls.some(call => call.method === "POST"), false);
  body = {notice};
  await refresh();
  assert.equal(ack.disabled, false);
  body = {notice: {...notice, acknowledged: true, revision: revisions[1]}};
  await ack.click();
  assert.equal(ack.disabled, true);
  assert.match(announcements.at(-1), /Could not confirm acknowledgment/);
  const posted = calls.at(-1);
  assert.equal(posted.url, "/api/startup-notice");
  assert.equal(posted.method, "POST");
  assert.equal(posted.headers.Authorization, "Bearer fixture");
  assert.equal(posted.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(posted.body), {id: notice.id, revision: notice.revision, repository: notice.repository});

  body = {notice};
  await refresh();
  body = {notice: {...notice, acknowledged: true}};
  await ack.click();
  assert.equal(ack.disabled, true);
  assert.equal(ack.textContent, "Acknowledged");
  assert.equal(announcements.at(-1), "Startup notice acknowledged.");
  await ack.click();
  assert.equal(calls.filter(call => call.method === "POST").length, 2);

  body = {notice: {...notice, reason: "private diagnostic"}};
  await refresh();
  assert.match(announcements.at(-1), /Could not verify/);
  assert.doesNotMatch(nodes.get("startup-notice-reason").textContent, /private diagnostic/);
  const trial = {issue: "7", pull: "31", head: "d".repeat(40), base: "e".repeat(40),
    record: "f".repeat(64), policy: "0".repeat(64), evidence: "1".repeat(64), interventions: 2};
  const held = {...notice, id: "8".repeat(64), reason: "trial_uncertain", trial};
  body = {notice: held};
  await refresh();
  await refresh();
  assert.equal(announcements.filter(text => text.includes("publication needs")).length, 1);
  assert.match(nodes.get("notice-owner").textContent, /2 recorded operator actions/);
  assert.match(nodes.get("notice-revisions").textContent, /Head d{40}/);
  assert.match(nodes.get("notice-digests").textContent, /Policy 0{64}/);
  body = {notice: {...held, acknowledged: true, trial: {...trial, head: trial.base}}};
  await ack.click();
  assert.match(announcements.at(-1), /Could not confirm/);
  body = {notice: held};
  await refresh();
  body = {notice: {...held, acknowledged: true}};
  await ack.click();
  assert.equal(announcements.at(-1), "Publication notice acknowledged.");
  assert.deepEqual(claims, [notice.id, held.id]);
  body = {notice: held};
  await makeControls().refresh();
  assert.equal(announcements.filter(text => text.includes("publication needs")).length, 1);
  assert.equal(nodes.get("startup-notice-ack").disabled, false);

});

test("run controls hold on disconnect, cancel a terminal decision and submit the displayed version once", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const nodes = new Map();
  const node = id => {
    if (!nodes.has(id)) nodes.set(id, {addEventListener(_, fn) { this.click = fn; }});
    return nodes.get(id);
  };
  const actions = ["pause", "resume", "stop", "deny"].map(action => {
    const button = node(action);
    button.dataset = {action, runAction: action};
    return button;
  });
  node("run-control").querySelectorAll = () => actions;
  const view = {target: "a".repeat(64), sequence: 8, state: "paused", pending: true,
    expires: "2099-12-31T23:59:59Z", pull: {scope: {repository_id: "fixture"}, pull_number: "1", head_sha: "b".repeat(40)}};
  let now = Date.parse(view.expires) - 1000;
  let timer;
  let available = true;
  const posts = [];
  const panel = runInNewContext(source.slice(source.indexOf("function runControls("),
    source.indexOf("const activeRun = runControls()")) + "\nrunControls()", {
    Date: {parse: Date.parse, now: () => now},
    setTimeout(fn, delay) { timer = {fn, delay}; return timer; },
    clearTimeout(id) { if (id === timer) timer = undefined; },
    token: "fixture", AbortSignal, byID: node, formattedDate: () => "Later",
    crypto: {getRandomValues: bytes => bytes.fill(9)},
    fetch: async (_, options) => {
      if (options.method === "POST") {
        posts.push(JSON.parse(options.body));
        available = false;
      }
      return {ok: available, json: async () => ({...view})};
    },
  });
  await panel.refresh();
  assert.equal(node("resume").disabled, true);
  node("stop").click();
  node("cancel-run-action").click();
  assert.equal(posts.length, 0);
  view.pending = false;
  await panel.refresh();
  assert.equal(node("resume").disabled, false);
  now += 1000;
  node("resume").click(); // A background tab may delay the expiry timer.
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(posts.length, 0);
  assert.equal(node("resume").disabled, true);
  assert.match(node("run-control-state").textContent, /Run expired/);

  view.expires = new Date(now + 5000).toISOString();
  view.target = "c".repeat(64);
  await panel.refresh();
  assert.equal(timer.delay, 5000);
  now += 5000;
  timer.fn();
  assert.equal(node("resume").disabled, true);
  assert.equal(posts.length, 0);

  view.expires = new Date(now + 10000).toISOString();
  view.target = "d".repeat(64);
  await panel.refresh();
  node("resume").click();
  node("resume").click();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(posts, [{target: view.target, sequence: 8, action: "resume", request: "09".repeat(32)}]);
  assert.ok(actions.every(button => button.hidden));
  await panel.refresh();
  assert.equal(posts.length, 1);
});

test("publication report ranks failed and skipped checks, keeps the exact IDs and rejects a foreign link", async () => {
  const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
  const nodes = new Map();
  const element = (tag, cls, text) => ({tag, text, children: [],
    append(...items) { this.children.push(...items); },
    replaceChildren(...items) { this.children = items; }, addEventListener() {}});
  const byID = id => {
    if (!nodes.has(id)) nodes.set(id, element("div"));
    return nodes.get(id);
  };
  const repository = {owner: "fixture", name: "demo", id: "123"};
  const notice = {id: "a".repeat(64), revision: "b".repeat(64), reason: "trial_ci_hold", repository: "demo",
    acknowledged: false, read_only: false, at: "2026-12-27T19:00:00Z",
    trial: {issue: "5", pull: "7", base: "aa", head: "bb", record: "d".repeat(64), interventions: 0,
      ci_hold: {repository, outcomes: ["skipped", "", "failed", ""], checks: ["1", "", "9007199254740993", ""]}}};
  const panel = runInNewContext(source.slice(source.indexOf("function startupNoticeControl("),
    source.indexOf("const startupNotice = startupNoticeControl()")) + "\nstartupNoticeControl()", {
    document: {hidden: true}, token: "fixture", AbortSignal, byID, element, formattedDate: () => "Later",
    fetch: async () => ({ok: true, json: async () => structuredClone({notice})}),
  });
  await panel.refresh();
  const checks = byID("notice-links").children[1].children;
  assert.equal(checks.length, 7);
  assert.equal(checks[0].children[1].text, "Failed");
  assert.equal(checks[1].children[1].text, "Skipped");
  assert.equal(checks[0].children[0].href, "https://github.com/fixture/demo/pull/7/checks?check_run_id=9007199254740993");
  assert.equal(checks[2].children[1].text, "Unconfirmed");
  repository.name = "../other";
  await panel.refresh();
  assert.equal(byID("startup-notice-ack").disabled, true);
  assert.match(byID("startup-notice-feedback").textContent, /Could not verify/);
});
