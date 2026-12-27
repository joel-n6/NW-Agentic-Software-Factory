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
  const [, , scope, live, , presets] = panel.children;
  const summary = panel.children.find(node => node.className === "involvement-result");
  const sample = panel.children.find(node => node.className === "involvement-sample");
  const rows = panel.children.at(-1);
  assert.equal(rows.children.length, 16);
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
