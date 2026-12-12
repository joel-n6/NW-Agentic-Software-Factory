// Replays server reply orderings against the console's Claude file-check
// reminder. It runs the marked region of internal/dashboard/web/console.js
// with a minimal fake page, fetch and timers, and exits non-zero on failure.
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import vm from "node:vm";

const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
const begin = source.indexOf("// begin file-check reminder");
const end = source.indexOf("// end file-check reminder");
assert.ok(begin >= 0 && end > begin, "console.js has no marked file-check region");
const region = source.slice(begin, end);

class FakeNode {
  constructor(tag, className = "", text = "") {
    Object.assign(this, {tag, className, textContent: text, hidden: false, disabled: false, title: "", type: ""});
    this.dataset = {};
    this.children = [];
    this.parent = null;
    this.listeners = [];
  }
  setAttribute() {}
  append(...nodes) {
    for (const node of nodes) {
      node.parent = this;
      this.children.push(node);
    }
  }
  remove() {
    this.parent.children = this.parent.children.filter((node) => node !== this);
    this.parent = null;
  }
  addEventListener(type, listener) {
    this.listeners.push(listener);
  }
  click() {
    for (const listener of this.listeners) listener();
  }
  get isConnected() {
    let node = this;
    while (node.parent) node = node.parent;
    return node === page.body;
  }
}

// Requests wait until the test answers them, in any order.
const page = {body: null, requests: [], timers: []};
function reset() {
  page.body = new FakeNode("body");
  page.requests = [];
  page.timers = [];
}
function fakeFetch(url, options = {}) {
  return new Promise((resolve) => {
    page.requests.push({
      url, method: options.method || "GET", headers: options.headers || {},
      reply: (status, body) => resolve({ok: status >= 200 && status < 300, status, json: async () => body}),
    });
  });
}
const settle = () => new Promise((resolve) => setImmediate(resolve));
async function answer(request, status, body) {
  request.reply(status, body);
  for (let i = 0; i < 10; i++) await settle();
}
async function runTimers() {
  const due = page.timers.splice(0);
  for (const timer of due) timer();
  for (let i = 0; i < 10; i++) await settle();
}
const open = (method = "GET") => page.requests.filter((request) => request.method === method && !request.done);
function take(method = "GET") {
  const request = open(method)[0];
  assert.ok(request, "expected a " + method + " request");
  request.done = true;
  return request;
}

const context = vm.createContext({
  token: "test",
  fetch: fakeFetch,
  window: {setTimeout: (callback) => page.timers.push(callback)},
  document: {
    querySelectorAll: (selector) => {
      assert.equal(selector, ".sign-in-check");
      const found = [];
      const visit = (node) => {
        if (node.className.split(" ").includes("sign-in-check")) found.push(node);
        node.children.forEach(visit);
      };
      visit(page.body);
      return found;
    },
  },
  element: (tag, className, text) => new FakeNode(tag, className, text),
  signInView: null,
  signInAttempts: new Set(),
  lastFileCheck: null,
  fileCheckAcknowledged: 0,
});
vm.runInContext(region + "\nglobalThis.fileCheck = {credentialCheck, recheck: () => recheckFileCheck?.()};", context);
const {fileCheck} = context;
const account = {id: "claude", provider: "Claude"};

function draw() {
  reset();
  context.lastFileCheck = null;
  context.fileCheckAcknowledged = 0;
  const row = new FakeNode("fieldset");
  const check = fileCheck.credentialCheck(account);
  row.append(check);
  page.body.append(row);
  return check;
}
const button = (check) => check.children.find((node) => node.textContent === "I checked");

const tests = {
  async "a failed refresh stays visible until a newer success"() {
    const start = source.indexOf("let refreshes = 0;");
    const stop = source.indexOf("function drawAccounts(", start);
    assert.ok(start >= 0 && stop > start);
    const requests = [];
    const subscriptionError = {textContent: ""};
    let drawn;
    const refresh = vm.runInNewContext(source.slice(start, stop) + "\nrefreshSubscriptions", {
      subscriptionList: {querySelector: () => drawn},
      subscriptions: {isConnected: true}, subscriptionError, lastAccounts: null, token: "fixture",
      drawAccounts: (accounts) => { drawn = accounts; },
      fetch: () => new Promise(resolve => requests.push(resolve)),
    });
    const first = refresh();
    requests[0]({ok: true, json: async () => "initial"});
    await first;
    const older = refresh(), failed = refresh(), stalled = refresh();
    requests[2]({ok: false});
    await failed;
    assert.equal(drawn, "initial");
    assert.match(subscriptionError.textContent, /unavailable/);
    requests[1]({ok: true, json: async () => "intermediate"});
    await older;
    assert.equal(drawn, "intermediate");
    assert.match(subscriptionError.textContent, /unavailable/);
    const latest = refresh();
    requests[4]({ok: true, json: async () => "current"});
    await latest;
    assert.equal(subscriptionError.textContent, "");
    requests[3]({ok: false});
    await stalled;
    assert.equal(drawn, "current");
    assert.equal(subscriptionError.textContent, "");
  },

  // A read that started before the sign-in reports nothing pending; the
  // recheck asked for while it ran still shows the new sign-in's reminder.
  async "a recheck during a stale read is kept"() {
    const check = draw();
    await runTimers();
    const stale = take();
    fileCheck.recheck();
    await answer(stale, 200, {pending: false});
    assert.equal(check.hidden, true);
    await answer(take(), 200, {pending: true, attempt: "7", ended: false});
    assert.equal(check.hidden, false);
    assert.equal(check.dataset.attempt, "7");
    // One poll is scheduled, however many rechecks were asked for.
    fileCheck.recheck();
    await answer(take(), 200, {pending: true, attempt: "7", ended: false});
    assert.equal(page.timers.length, 1);
  },

  // An acknowledgement whose reply arrives after the row shows a newer
  // sign-in acknowledges only the attempt it sent.
  async "a late acknowledgement keeps a newer reminder"() {
    const check = draw();
    await runTimers();
    await answer(take(), 200, {pending: true, attempt: "7", ended: true});
    assert.equal(button(check).disabled, false);
    button(check).click();
    await settle();
    const acknowledgement = take("POST");
    assert.equal(acknowledgement.headers["X-Factory-Connect-Attempt"], "7");
    fileCheck.recheck();
    await answer(take(), 200, {pending: true, attempt: "8", ended: false});
    assert.equal(check.dataset.attempt, "8");
    await answer(acknowledgement, 204, null);
    assert.equal(check.hidden, false);
    assert.equal(check.dataset.attempt, "8");
    assert.equal(context.fileCheckAcknowledged, 7);
    // A later read still shows attempt 8.
    fileCheck.recheck();
    await answer(take(), 200, {pending: true, attempt: "8", ended: false});
    assert.equal(check.hidden, false);
  },

  // A read replying while an acknowledgement is in flight keeps I checked
  // disabled for that attempt, so it cannot be sent twice.
  async "a read during an acknowledgement keeps I checked disabled"() {
    const check = draw();
    await runTimers();
    await answer(take(), 200, {pending: true, attempt: "7", ended: true});
    button(check).click();
    await settle();
    const acknowledgement = take("POST");
    fileCheck.recheck();
    await answer(take(), 200, {pending: true, attempt: "7", ended: true});
    assert.equal(button(check).disabled, true);
    // A failed acknowledgement makes it available again.
    await answer(acknowledgement, 500, null);
    await answer(take(), 200, {pending: true, attempt: "7", ended: true});
    assert.equal(button(check).disabled, false);
  },

  // The acknowledged attempt's reminder is hidden on its row.
  async "an acknowledgement hides its own reminder"() {
    const check = draw();
    await runTimers();
    await answer(take(), 200, {pending: true, attempt: "7", ended: true});
    button(check).click();
    await settle();
    await answer(take("POST"), 204, null);
    assert.equal(check.hidden, true);
    assert.equal(context.fileCheckAcknowledged, 7);
  },
};

let failed = 0;
for (const [name, test] of Object.entries(tests)) {
  try {
    await test();
    console.log("ok   " + name);
  } catch (error) {
    failed++;
    console.log("FAIL " + name + "\n" + error.stack);
  }
}
process.exit(failed ? 1 : 0);
