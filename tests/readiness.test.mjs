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
  assert.match(output.children[2].textContent, /Hold merge/);
  assert.equal(output.children[3].children[2].textContent, "Required by GitHub");
  assert.equal(output.children[4].children[2].textContent, "GitHub requirement not confirmed");
  pull.value = "5";
  pull.input();
  assert.equal(output.textContent, "");
});
