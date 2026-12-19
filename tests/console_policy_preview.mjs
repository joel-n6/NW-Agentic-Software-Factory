import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import vm from "node:vm";

const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
const start = source.indexOf("function releasePolicyDiff(");
const end = source.indexOf("function drawProviderEditor(", start);
assert.ok(start >= 0 && end > start);
function element(tag, className, text = "") {
  return {
    tag, className, children: [], value: "", text,
    set textContent(value) { this.children = []; this.text = value; },
    append(...items) { this.children.push(...items); },
    replaceChildren(...items) { this.children = items; this.text = ""; },
    setAttribute() {},
    reportValidity: () => true,
    addEventListener(type, callback) { this[type] = callback; },
  };
}

let reply;
const context = vm.createContext({
  element, token: "fixture", settingsField: (_, control) => control,
  fetch(url, request) {
    assert.equal(url, "/api/providers");
    assert.equal(request.method, "POST");
    return new Promise(resolve => { reply = plan => resolve({ok: true, json: async () => plan}); });
  },
});
vm.runInContext(source.slice(start, end), context);
const form = element("form");
const panel = element("section");
const repositories = ["left", "right"].map(project_id => ({
  scope: {project_id, repository_id: "same", source_id: "github"},
  release: {branch: "main", policy_editor: {principal: "old"}, review_delegation: {merge: "ask"}},
}));
const draft = structuredClone({repositories});
const [left, right] = draft.repositories;
const signatures = context.policyApprovalPreview(form, panel, {revision: "r1", config: {repositories}}, draft);
const [button, output] = panel.children;
const row = (repo, message) => ({change: {scope: repo.scope}, principal: "old", message_base64: message});
const plan = [row(right, "right-1"), row(left, "left-1")];
left.release.policy_editor.principal = "new";
right.release.branch = "stable";
const late = button.click();
left.release.review_delegation.merge = "block";
form.change();
reply(plan);
await late;
assert.equal(signatures.length, 0);
assert.match(output.text, /Preview approvals again/);
async function preview(result) {
  const pending = button.click();
  reply(result);
  await pending;
}
await preview(plan);
const text = node => [node.text, ...node.children.map(text)].join(" ");
assert.match(text(output.children[0]), /branch · "main" → "stable"/);
assert.doesNotMatch(text(output.children[0]), /policy editor/);
assert.match(text(output.children[1]), /policy editor \/ principal · "old" → "new"/);
assert.match(text(output.children[1]), /review delegation \/ merge · "ask" → "block"/);
signatures[0].signature.value = "right signature";
signatures[1].signature.value = "left signature";
left.selection = "other";
form.input();
assert.equal(signatures.length, 2);
delete left.release;
form.input();
assert.equal(signatures.length, 0);
await preview([row(left, "left-2"), row(right, "right-1")]);
assert.equal(signatures[0].signature.value, "");
assert.equal(signatures[1].signature.value, "right signature");
assert.match(text(output.children[0]), /branch · "main" → unset/);
right.release.branch = "other";
form.submit();
assert.equal(signatures.length, 0);
await preview([]);
assert.match(output.text, /No signature/);
left.release = repositories[0].release;
form.change();
assert.match(output.text, /Preview approvals again/);
