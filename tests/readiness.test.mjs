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
      return {ok: true, json: async () => [0, 1].map(() => ({stages: [
        {stage: "merge", choice: "ask", source: "Installation"}
      ]}))};
    },
  });
  const repo = {scope: {project_id: "fixture", repository_id: "repo", source_id: "native"}};
  const {panel, draw} = render({repositories: [repo]}, "original");
  draw();
  const [, , scope, live, , presets, summary, , rows] = panel.children;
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
  assert.equal(repo.involvement_preview, undefined);
  assert.ok(requests.every(r => r.method === "POST" && r.url === "/api/providers" &&
    r.revision === "original" && r.preview_involvement));
});
