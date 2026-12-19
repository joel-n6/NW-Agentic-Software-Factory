import {test} from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {runInNewContext} from "node:vm";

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
