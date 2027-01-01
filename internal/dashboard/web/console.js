"use strict";

const icons = {
  grid: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
  layers: '<path d="m12 3 9 5-9 5-9-5 9-5Zm-9 9 9 5 9-5M3 16l9 5 9-5"/>',
  checklist: '<rect x="5" y="4" width="14" height="17" rx="2"/><path d="M9 4V2h6v2M9 12l2 2 4-4"/>',
  settings: '<circle cx="12" cy="12" r="3"/><path d="M12 2v3m0 14v3M2 12h3m14 0h3M5 5l2 2m10 10 2 2M5 19l2-2M17 7l2-2"/><circle cx="12" cy="12" r="8"/>',
  lock: '<rect x="5" y="10" width="14" height="11" rx="2"/><path d="M8 10V7a4 4 0 1 1 8 0v3m-4 5v2"/>',
  refresh: '<path d="M20 11a8 8 0 1 0-2 6m2-12v6h-6"/>',
  arrow: '<path d="M4 12h15m-6-6 6 6-6 6"/>',
  next: '<path d="m9 5 7 7-7 7"/>',
  search: '<circle cx="10.5" cy="10.5" r="5.5"/><path d="m15 15 5 5"/>',
  pulse: '<path d="M2 12h5l3-7 4 14 3-7h5"/>',
  check: '<path d="m5 12 4 4 10-10"/>',
  alert: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5m0 4h.01"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l4 2"/>',
  close: '<path d="m6 6 12 12M6 18 18 6"/>',
  link: '<path d="m10 13 4-4m-6 6-2 2a3 3 0 0 1-4-4l4-4a3 3 0 0 1 4 0m4 0 2-2a3 3 0 0 1 4 4l-4 4a3 3 0 0 1-4 0"/>',
};

const byID = (id) => document.getElementById(id);
const element = (tag, className, text) => {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text != null) node.textContent = text;
  return node;
};
const drawIcon = (node, name) => {
  node.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + icons[name] + '</svg>';
};
const icon = (name, className) => {
  const node = element("span", className);
  node.dataset.icon = name;
  drawIcon(node, name);
  return node;
};
document.querySelectorAll("[data-icon]").forEach((node) => drawIcon(node, node.dataset.icon));

let token = null;
// Discard any bearer stored by an earlier console build.
window.sessionStorage.removeItem("factory-console-session");
const dateFormat = new Intl.DateTimeFormat(undefined, {dateStyle: "medium", timeStyle: "short"});
const titles = {overview: "Overview", runs: "Runs", review: "Review queue", settings: "Settings"};
const statuses = {
  "queued": ["Queued", ""], "running": ["Running", "blue"], "stopping": ["Stopping", "amber"],
  "waiting-for-input": ["Needs input", "amber"], "waiting-for-review": ["Needs review", "amber"],
  "waiting-for-checks": ["Verifying", "blue"], "quarantined": ["Unconfirmed", "red"],
  "failed": ["Failed", "red"], "stopped": ["Stopped", ""], "succeeded": ["Succeeded", "green"],
  "handed-off": ["Handed off", "green"],
};
const activeStates = new Set(["queued", "running", "waiting-for-checks", "stopping"]);
const attentionStates = ["quarantined", "failed", "waiting-for-input", "waiting-for-review"];
const finishedStates = new Set(["succeeded", "handed-off"]);
const session = {data: null, refreshed: null, error: "", busy: false, repository: "", page: 0,
  historyLoading: false, historyExpanded: false};
const pageSize = 10;
const maxHistoryRows = 256;
const repositorySelectors = ["overview-repo", "repo-filter", "review-repo"];

function status(runState) {
  const [label, tone] = Object.hasOwn(statuses, runState) ? statuses[runState] : ["Unconfirmed", "red"];
  return element("span", "badge " + tone, label);
}
function formattedDate(value) {
  return value ? dateFormat.format(new Date(value)) : "—";
}
function timeAgo(value) {
  const count = Math.max(0, Math.floor((Date.now() - new Date(value).getTime()) / 60000));
  if (count < 1) return "Just now";
  if (count < 60) return count + "m ago";
  if (count < 1440) return Math.floor(count / 60) + "h ago";
  return Math.floor(count / 1440) + "d ago";
}
function taskLabel(id) {
  const label = id.replaceAll("-", " ");
  return label.charAt(0).toUpperCase() + label.slice(1);
}
function repoLabel(source) {
  return source.scope?.repository_id || "Connection " + source.id;
}
function repoContext(source) {
  const label = repoLabel(source);
  const matching = session.data?.sources.filter((candidate) => repoLabel(candidate) === label);
  if (matching?.length > 1 && source.scope) {
    const scope = source.scope;
    const duplicateProject = matching.filter((candidate) => candidate.scope?.project_id === scope.project_id).length > 1;
    return [scope.project_id, label, ...(duplicateProject ? [scope.source_id] : [])].join(" / ");
  }
  return label;
}
function selectedSources() {
  return (session.data?.sources || []).filter((source) => !session.repository || String(source.id) === session.repository);
}
function collectedRuns() {
  return selectedSources().flatMap((source) =>
    source.runs.map((run) => ({run, source})))
    .sort((a, b) => Date.parse(b.run.issued_at) - Date.parse(a.run.issued_at) ||
      a.source.id - b.source.id || a.run.submission_id.localeCompare(b.run.submission_id));
}
function empty(title, message) {
  const node = element("div", "empty");
  node.append(element("strong", "", title), element("span", "", message));
  return node;
}
function setView(name) {
  if (!Object.hasOwn(titles, name)) return;
  if (name === "settings" && !byID("provider-settings").dataset.loaded) refreshProviders();
  // Returning to Settings re-reads only the subscription rows, keeping any
  // unsaved edits, so a sign-in made in a terminal shows up.
  else if (name === "settings" && byID("settings").hidden && signInView) void signInView.refresh();
  // Share the bounded history reader and its status across both views.
  if (name === "review") byID("review-list").after(byID("history-more"));
  if (name === "runs") byID("pagination").after(byID("history-more"));
  for (const key of Object.keys(titles)) byID(key).hidden = key !== name;
  document.querySelectorAll(".nav button").forEach((button) => {
    if (button.dataset.view === name) button.setAttribute("aria-current", "page");
    else button.removeAttribute("aria-current");
  });
  byID("breadcrumb").textContent = titles[name];
  document.title = titles[name] + " | Factory Console";
  byID("main").focus();
  window.scrollTo(0, 0);
}
document.querySelectorAll("[data-view]").forEach((button) =>
  button.addEventListener("click", () => setView(button.dataset.view)));
// Coming back to the console from a terminal does the same while Settings is shown.
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible" && !byID("settings").hidden && signInView) void signInView.refresh();
});

function metric(label, value, symbol, tone) {
  const card = element("div", "metric");
  const heading = element("div", "metric-label");
  heading.append(icon(symbol, "metric-icon " + tone), element("span", "", label));
  card.append(heading, element("div", "metric-value", value));
  return card;
}
function renderMetrics(items, ready) {
  const metricCount = (predicate) => ready ? items.filter(({run}) => predicate(run.state)).length : "—";
  byID("metrics").replaceChildren(
    metric("Active", metricCount((state) => activeStates.has(state)), "pulse", ""),
    metric("Needs review", metricCount((state) => state === "waiting-for-review"), "checklist", "warning"),
    metric("Completed", metricCount((state) => finishedStates.has(state)), "check", "success"),
    metric("Failed or unconfirmed", metricCount((state) => state === "failed" || state === "quarantined"), "alert", "danger"),
  );
}

function table(items, recent = false) {
  const wrap = element("div", "table-scroll");
  const grid = element("table");
  grid.setAttribute("aria-label", recent ? "Recent runs" : "Run history");
  const header = grid.createTHead().insertRow();
  const headings = recent ? ["Task", "Status", "Submitted"] : ["Task", "Repository", "Status", "Submitted"];
  for (const text of headings) {
    const cell = element("th", "", text);
    cell.scope = "col";
    header.append(cell);
  }
  const body = grid.createTBody();
  for (const item of items) {
    const {run, source} = item;
    const row = body.insertRow();
    const task = row.insertCell();
    const open = element("button", "task-button", taskLabel(run.task_id));
    open.type = "button";
    open.addEventListener("click", () => showDetail(item));
    task.append(open, element("span", "subtle", recent ? repoContext(source) : run.submission_id));
    if (!recent) row.insertCell().textContent = repoContext(source);
    row.insertCell().append(status(run.state));
    const date = element("time", "time", timeAgo(run.issued_at));
    date.dateTime = run.issued_at;
    date.title = formattedDate(run.issued_at);
    row.insertCell().append(date);
  }
  wrap.append(grid);
  return wrap;
}

function renderOverview(items, ready) {
  renderMetrics(items, ready);
  byID("recent").replaceChildren(items.length ? table(items.slice(0, 6), true) :
    empty(ready ? "No submissions yet" : "No run readback", ready ? "Admitted work will appear here." : "Connect a repository or open a demo session."));
  const attention = items.filter(({run}) => attentionStates.includes(run.state)).sort((a, b) =>
    attentionStates.indexOf(a.run.state) - attentionStates.indexOf(b.run.state));
  const list = element("div", "attention-list");
  for (const item of attention.slice(0, 5)) {
    const trigger = element("button", "attention-item");
    trigger.type = "button";
    const description = element("span");
    description.append(element("strong", "", taskLabel(item.run.task_id)),
      element("span", "subtle", statuses[item.run.state][0] + " · " + repoContext(item.source)));
    trigger.append(icon(item.run.state === "waiting-for-review" ? "checklist" : "alert"), description, icon("next"));
    trigger.addEventListener("click", () => showDetail(item));
    list.append(trigger);
  }
  byID("attention").replaceChildren(attention.length ? list :
    empty(ready ? "No attention items" : "Waiting for data", ready ? "The loaded runs have no outstanding attention items." : "Review and input requests appear here after readback."));
}

function updateRepositorySelectors(sources) {
  const selected = sources.find((source) => String(source.id) === session.repository);
  for (const id of repositorySelectors) {
    const select = byID(id);
    select.replaceChildren(new Option("All repositories", ""));
    for (const source of sources) {
      if (source.scope) select.add(new Option(repoContext(source), source.id));
      else if (source === selected) select.add(new Option("Connection " + source.id + " · unavailable", source.id));
    }
    select.value = session.repository;
  }
  byID("overview-scope").textContent = selected
    ? "Showing run activity for " + repoContext(selected) + "."
    : "Run activity across connected repositories.";
}
for (const id of repositorySelectors) {
  byID(id).addEventListener("change", (event) => {
    session.repository = event.target.value;
    session.page = 0;
    render();
  });
}
for (const [value, [label]] of Object.entries(statuses)) byID("state-filter").add(new Option(label, value));
for (const id of ["run-search", "state-filter"]) {
  byID(id).addEventListener(id === "run-search" ? "input" : "change", () => {
    session.page = 0;
    renderRuns(collectedRuns());
  });
}
function renderRuns(items) {
  const query = byID("run-search").value.trim().toLowerCase();
  const selectedState = byID("state-filter").value;
  const filtered = items.filter(({run, source}) => {
    return (!selectedState || run.state === selectedState) &&
      [run.task_id, taskLabel(run.task_id), repoContext(source), run.submission_id, run.run?.run_id]
        .some((value) => value?.toLowerCase().includes(query));
  });
  session.page = Math.max(0, Math.min(session.page, Math.ceil(filtered.length / pageSize) - 1));
  const first = session.page * pageSize;
  byID("runs-table").replaceChildren(filtered.length ? table(filtered.slice(first, first + pageSize)) :
    empty(items.length ? "No matching runs" : "No runs to show", items.length ? "Try clearing the search or filters." : "Run history appears after a repository reports admitted work."));
  const pagination = byID("pagination");
  pagination.hidden = filtered.length <= pageSize;
  const buttons = element("div");
  for (const [label, delta] of [["Previous", -1], ["Next", 1]]) {
    const button = element("button", "button secondary", label);
    button.type = "button";
    button.disabled = delta < 0 ? first === 0 : first + pageSize >= filtered.length;
    button.addEventListener("click", () => { session.page += delta; renderRuns(items); });
    buttons.append(button);
  }
  pagination.replaceChildren(element("span", "", (first + 1) + "–" + Math.min(first + pageSize, filtered.length) + " of " + filtered.length + " loaded"), buttons);
}

function renderHistoryControls(sources) {
  const continuations = sources.filter((source) => source.continuation);
  const feedback = byID("history-feedback");
  const buttons = continuations.filter((source) => source.runs.length < maxHistoryRows).map((source) => {
    const button = element("button", "button secondary", "Load more for " + repoContext(source));
    button.type = "button";
    button.dataset.historySource = source.id;
    button.disabled = session.historyLoading || session.busy;
    button.addEventListener("click", () => loadHistory(source));
    return button;
  });
  byID("history-buttons").replaceChildren(...buttons);
  byID("history-more").hidden = !buttons.length && !feedback.textContent;
}

async function loadHistory(source) {
  if (session.historyLoading || session.busy || !source.continuation) return;
  session.historyLoading = true;
  byID("refresh").disabled = true;
  const feedback = byID("history-feedback");
  feedback.textContent = "Reading more runs for " + repoContext(source) + "…";
  renderHistoryControls(selectedSources());
  const cursor = source.continuation;
  try {
    const query = new URLSearchParams({source: source.id, after: cursor.after, enrollment: cursor.enrollment});
    const response = await fetch("/api/work?" + query, {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
    if (!response.ok) throw new Error();
    const page = await response.json();
    if (page.error || !Array.isArray(page.runs) || page.id !== source.id || page.enrollment_id !== source.enrollment_id || ["project_id", "repository_id", "source_id"].some(key => page.scope?.[key] !== source.scope?.[key]) ||
        (page.continuation && page.continuation.enrollment !== cursor.enrollment)) {
      throw new Error();
    }
    source.runs.push(...page.runs);
    source.continuation = page.continuation;
    session.historyExpanded = true;
    feedback.textContent = page.runs.length ? "Loaded " + page.runs.length + " more runs for " + repoContext(source) + "."
      : "No more runs for " + repoContext(source) + ".";
  } catch {
    // A rejected cursor can mean the socket now serves another enrollment.
    // Keep the old records inspectable, but require a full read before reuse.
    source.continuation = undefined;
    source.error = "Run history unconfirmed. Refresh the run list.";
    feedback.textContent = source.error;
  } finally {
    session.historyLoading = false;
    byID("refresh").disabled = false;
    render();
    const reviewing = !byID("review").hidden;
    if ((reviewing || !byID("runs").hidden) && document.activeElement === document.body) {
      (document.querySelector('[data-history-source="' + source.id + '"]') || byID(reviewing ? "review-repo" : "run-search")).focus();
    }
  }
}

// Rebuild the inbox from the operator's durable records on each refresh.
// Repeated socket views must agree before we offer a decision for inspection.
function decisionQueue(items) {
  return groupedRuns(items).filter(entry => entry.pending);
}

function groupedRuns(items) {
  const groups = new Map();
  for (const {source, run} of items) {
    const scope = source.scope;
    const key = JSON.stringify([source.enrollment_id, scope?.project_id, scope?.repository_id, scope?.source_id,
      run.submission_id, run.run?.workflow_id, run.run?.run_id]);
    const pending = run.state === "waiting-for-review" || run.state === "waiting-for-input";
    const previous = groups.get(key);
    if (!previous) {
      groups.set(key, {key, sources: [source], run, pending, conflict: false});
    } else {
      previous.sources.push(source);
      previous.pending ||= pending;
      previous.conflict ||= decisionSnapshot(previous.run) !== decisionSnapshot(run);
    }
  }
  return [...groups.values()];
}

// A broker read stamps a new observation time even when its values are
// unchanged. Compare every other field and keep the original time for display.
function decisionSnapshot(run) {
  const spend = run.spend;
  if (!/^[a-f0-9]{64}$/.test(run.builder_launch_sha256) || spend?.launch_sha256 !== run.builder_launch_sha256 ||
      typeof spend.observed_at !== "string" || !Number.isFinite(Date.parse(spend.observed_at))) {
    return JSON.stringify(run);
  }
  return JSON.stringify([{...run, spend: {...spend, observed_at: undefined}}]);
}

function decisionHold(run, now, action = "Decision") {
  const deadline = Date.parse(run.deadline);
  if (!Number.isFinite(deadline)) return action + " deadline unconfirmed";
  return deadline <= now ? action + " window expired" : "";
}

// The queue itself is the durable notification. Seed silently on reconnect
// and announce arrivals once per console session, even across partial reads.
function announceDecisions(all, now) {
  if (!session.data || session.error) return;
  const initial = !session.notified;
  session.notified ??= new Set();
  let arrivals = 0;
  for (const {key, run, conflict, sources} of all) {
    if (conflict || sources.every(source => source.error) || decisionHold(run, now)) continue;
    const decision = JSON.stringify([key, run.state, run.build_attempt, run.request_sha256, run.candidate_revision,
      run.evidence_sha256, run.question_sha256]);
    if (session.notified.has(decision)) continue;
    session.notified.add(decision);
    arrivals++;
  }
  if (initial || !arrivals) return;
  const message = arrivals === 1 ? "One new owner decision" : arrivals + " new owner decisions";
  byID("announcement").replaceChildren(message + " in the review queue.");
}

function renderReviews(items, ready, incomplete) {
  const all = decisionQueue((session.data?.sources || []).flatMap(source =>
    source.runs.map(run => ({source, run}))));
  const now = Date.now();
  announceDecisions(all, now);
  const selected = new Set(items.map(item => item.source));
  const queue = all.map(entry => ({...entry, source: entry.sources.find(source => selected.has(source))}))
    .filter(entry => entry.source)
    .sort((a, b) => Date.parse(b.run.issued_at) - Date.parse(a.run.issued_at));
  const total = all.length;
  byID("review-count").hidden = !total;
  byID("review-count").textContent = total;
  byID("review-list").replaceChildren(...queue.map((item) => {
    const card = element("article", "card review-row");
    const summary = element("div");
    if (item.conflict) {
      summary.append(element("h2", "", "Conflicting run records"),
        element("span", "subtle", repoContext(item.source) + " · " + item.run.submission_id),
        element("p", "", "Refresh the repository connections before acting on this run."));
      card.append(summary);
      return card;
    }
    const {run} = item;
    summary.append(status(item.run.state), element("h2", "", taskLabel(item.run.task_id)),
      element("span", "subtle", repoContext(item.source) + " · " + item.run.submission_id),
      element("p", "", item.run.reason));
    const kind = run.state === "waiting-for-review" ? "candidate" :
      run.question_sha256 ? "clarification" : "input";
    const revision = run.candidate_revision || run.request_sha256;
    const details = ["Owner", revision && (run.candidate_revision ? "Candidate " : "Request ") + revision.slice(0, 12)];
    if (run.delivery_stage && Number.isInteger(run.build_attempt)) {
      details.push("Build " + run.build_attempt);
      const amount = dollars(attemptObservation(run)?.reserved_micro_usd);
      details.push(amount === "Unknown" ? "Reservation unknown" : "Reserved " + amount);
    }
    if (item.source.enrollment_id) details.push("Enrollment " + item.source.enrollment_id.slice(0, 12));
    details.push(decisionHold(run, now) || "Deadline " + formattedDate(run.deadline));
    summary.append(element("p", "", details.filter(Boolean).join(" · ")));
    const button = element("button", "button secondary", "Inspect " + kind);
    button.type = "button";
    button.addEventListener("click", () => showDetail(item));
    card.append(summary, button);
    return card;
  }));
  if (!queue.length) {
    const card = element("div", "card");
    card.append(ready && !incomplete
      ? empty("No pending decisions", "This scope has no reported requests for input or review.")
      : empty("No decisions in the available readback", "Load more history when available. Refresh to check the first batch again."));
    byID("review-list").append(card);
  }
}
function renderSettings() {
  const sources = session.data?.sources || [];
  byID("sources").replaceChildren(...sources.map((source) => {
    const row = element("div", "source-row");
    const description = element("div");
    description.append(element("strong", "", repoLabel(source)),
      element("span", "subtle", source.error || (source.scope.project_id + " / " + source.scope.source_id)));
    const state = element("span", "badge " + (source.error ? "amber" : "green"),
      source.error ? "Incomplete" : session.data.mode === "demo" ? "Sample" : "Connected");
    row.append(description, state);
    return row;
  }));
  if (!sources.length) byID("sources").append(element("p", "", "No operator connection has reported data."));
  byID("last-refresh").textContent = session.refreshed ? "Last readback " + formattedDate(session.refreshed) : "Waiting for first readback";
}

function settingsField(label, control) {
  const field = element("label", "provider-field");
  control.setAttribute("aria-label", label);
  field.append(element("span", "", label), control);
  return field;
}

function readinessControl(connection, revision, checkOnLoad) {
  const control = element("div", "provider-buttons");
  const button = element("button", "button secondary", "Check saved connection");
  button.type = "button";
  const result = element("span", "subtle");
  result.setAttribute("role", "status");
  async function check() {
    button.disabled = true;
    result.textContent = "Checking locally…";
    try {
      const query = new URLSearchParams({connection: connection.id, revision});
      const response = await fetch("/api/providers/readiness?" + query, {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
      if (!response.ok) throw new Error(response.status === 409 ? "Settings changed. Reload and retry." : "Readiness check unavailable.");
      const report = await response.json();
      const messages = {
        "disabled": "Disabled",
        "fixture-no-credential": "No credential needed for this fixture",
        "keychain-readable": "Keychain credential readable",
        "keychain-unavailable": "Keychain credential unavailable",
        "broker-upgrade-required": "Older broker detected. Upgrade the broker before reconnecting.",
        "probe-busy": "Another check is running. Try again shortly.",
        "broker-unreachable": "Local broker unavailable",
      };
      result.textContent = (Object.hasOwn(messages, report.local_status) ? messages[report.local_status] : "Unknown state") + " · " + formattedDate(report.checked_at);
    } catch (error) {
      result.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  }
  button.addEventListener("click", check);
  control.append(button, result);
  if (checkOnLoad && connection.enabled && connection.credential_ref === "macos-broker:openai") void check();
  return control;
}

function releaseReviewControl(proposal, open = false) {
  const group = element("div", "provider-repositories");
  const button = element("button", "button secondary", "Check pull request reviews");
  button.type = "button";
  const pull = element("input", "");
  if (open) {
    pull.placeholder = "Ready PR number";
    pull.setAttribute("aria-label", "Ready PR number");
    pull.inputMode = "numeric";
    group.append(pull);
  }
  const output = element("div", "provider-repositories");
  output.setAttribute("aria-live", "polite");
  button.addEventListener("click", async () => {
    if (open && !/^[1-9][0-9]*$/.test(pull.value)) {
      output.textContent = "Enter a PR number.";
      return;
    }
    button.disabled = pull.disabled = true;
    output.textContent = "Reading code review and security review…";
    const query = new URLSearchParams({
      project: proposal.scope.project_id, repository: proposal.scope.repository_id,
      source: proposal.scope.source_id, revision: proposal.settings_revision,
    });
    if (open) query.set("pull", pull.value);
    try {
      const response = await fetch("/api/releases/reviews?" + query, {
        headers: {Authorization: "Bearer " + token}, cache: "no-store",
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "Reviews could not be read.");
      const report = await response.json();
      if (open ? report.pull_number !== pull.value :
          report.integration_sha !== proposal.revision || report.head_sha !== proposal.pull_head ||
          report.pull_id !== proposal.pull_id) throw new Error("The review report describes a different proposal. Reload Settings.");
      const states = {check_succeeded: "Passed", check_failed: "Failed", pending: "Pending",
        missing: "Missing", inconclusive: "Skipped or neutral", unconfirmed: "Unconfirmed",
        ambiguous: "Multiple runs", timed_out: "Timed out", action_required: "Action required"};
      const reviewRows = [["Code review", report.code, report.code_required],
        ["Security review", report.security, report.security_required]];
      if (report.solo_policy) reviewRows.push(["Factory Review Policy", report.solo_policy, report.policy === "required"]);
      let summary = report.state === "reviews_passed"
        ? (report.solo_policy ? "All three review checks passed" : "Both review checks passed")
        : "Review evidence incomplete";
      if (open && report.solo_policy && report.ci?.length === 4) {
        for (const result of report.ci) reviewRows.push([result.expected.name, result, true]);
        const passed = reviewRows.filter(([, result]) => result.state === "check_succeeded").length;
        summary = passed + " of 7 checks passed";
        if (report.state !== "reviews_passed") summary = "Review evidence incomplete · " + passed + " individual passes";
      } else if (open && report.solo_policy) {
        summary += " · CI requirements unconfirmed";
      }
      output.replaceChildren(
        element("strong", "", summary),
        element("p", "", "Reviewed PR head " + report.head_sha),
      );
      if (open) output.append(element("p", "", report.policy === "required" ? "GitHub requires both reviews on an up-to-date branch and resolved conversations."
          : "Hold merge · " + protectionGuidance(report.policy || "unconfirmed")));
      const rank = ([, result]) => {
        if (["check_failed", "timed_out", "action_required"].includes(result.state)) return 0;
        if (result.state === "inconclusive") return 1;
        return result.state === "check_succeeded" ? 3 : 2;
      };
      reviewRows.sort((a, b) => rank(a) - rank(b));
      for (const [label, result, required] of reviewRows) {
        const row = element("div", "release-preview");
        row.append(element("strong", "", label + " · " + (states[result.state] || "Unconfirmed")),
          element("p", "", result.expected.name + " · GitHub App " + result.expected.app_id));
        if (open) row.append(element("p", "", required ? "Required by GitHub" : "GitHub requirement not confirmed"));
        if (result.check?.completed_at) row.append(element("p", "", "Completed " + formattedDate(result.check.completed_at)));
        if (result.evidence) {
          const link = element("a", "", "View check on GitHub");
          link.href = result.evidence;
          link.target = "_blank";
          link.rel = "noreferrer";
          row.append(link);
        }
        output.append(row);
      }
    } catch (error) {
      output.textContent = error.message;
    } finally {
      button.disabled = pull.disabled = false;
    }
  });
  pull.addEventListener("input", () => { output.textContent = ""; });
  group.append(button, output);
  return group;
}

function protectionGuidance(reason) {
  const reasons = {
    unconfirmed: "Recheck the pull request and its branch rules.",
    solo_rules_unconfirmed: "Check the three strict review pins and the Solo branch rules.",
    pinned_review_policy_missing_or_conflicting: "Require Factory Review Policy from the configured Review App.",
    solo_universal_approval_conflict: "The branch requires a second human for maintainer PRs. Check the review profile.",
    review_rules_unconfirmed: "Recheck the active GitHub rules for the base branch.",
    rule_provenance_unconfirmed: "Verify which GitHub rulesets apply to the base branch.",
    pull_request_rule_incomplete: "Verify the pull request requirements on the base branch.",
    required_check_rule_incomplete: "Verify the required check names and Apps on the base branch.",
    required_approval_missing: "GitHub must require at least one approving review.",
    last_push_approval_missing: "Require someone other than the last pusher to approve.",
    stale_review_dismissal_missing: "Dismiss stale approvals after a new push.",
    review_thread_resolution_missing: "Require review conversations to be resolved.",
    up_to_date_checks_missing: "Require the branch to be up to date with its base.",
    branch_deletion_rule_missing: "Block deletion of the integration branch.",
    force_push_rule_missing: "Block force pushes to the integration branch.",
    pull_request_rule_missing: "Require a pull request before merging.",
    review_check_producers_not_configured: "Save the exact code and security review producer identities.",
    pinned_code_review_check_missing_or_conflicting: "Require the saved code review check from its pinned App.",
    pinned_security_review_check_missing_or_conflicting: "Require the saved security review check from its pinned App.",
    configured_merge_method_disallowed: "GitHub must allow the saved merge method.",
    protected_branch_changed_during_readback: "The branch or its rules changed during readback. Check again.",
  };
  return Object.hasOwn(reasons, reason) ? reasons[reason] : "GitHub protection could not be confirmed (" + reason + ").";
}

function mergeProtectionControl(scope, revision) {
  const group = element("div", "release-preview");
  const button = element("button", "button secondary", "Check saved merge protection");
  button.type = "button";
  const output = element("div", "evidence-feedback");
  output.setAttribute("role", "status");
  button.addEventListener("click", async () => {
    button.disabled = true;
    output.textContent = "Reading active GitHub branch rules…";
    try {
      const query = new URLSearchParams({project: scope.project_id, repository: scope.repository_id,
        source: scope.source_id, revision});
      const response = await fetch("/api/releases/merge-protection?" + query, {
        headers: {Authorization: "Bearer " + token}, cache: "no-store",
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "Merge protection could not be read.");
      const report = await response.json();
      output.replaceChildren(element("strong", "", report.state === "rules_observed" ?
        "Required public rules observed" : "Merge protection needs attention"));
      output.append(element("p", "", report.repository.owner + "/" + report.repository.name + " · " + report.branch));
      if (report.reasons.length) {
        const list = element("ul", "protection-findings");
        for (const reason of report.reasons) {
          list.append(element("li", "", protectionGuidance(reason)));
        }
        output.append(list);
      }
      output.append(element("p", "", "The repository owner still needs to verify bypass permissions and independent reviewer access."));
    } catch (error) {
      output.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
  group.append(button, output);
  return group;
}

function releaseGitHubEditor(policy) {
  function toggle(label, checked) {
    const input = Object.assign(element("input"), {type: "checkbox", checked});
    const control = element("label", "switch-row");
    control.append(element("span", "", label), input);
    return {input, control};
  }

  function text(value, maxLength, options = {}) {
    return Object.assign(element("input"), {value: value || "", required: true, maxLength, spellcheck: false}, options);
  }

  function numericID(value) {
    return text(value, 20, {inputMode: "numeric", pattern: "[1-9][0-9]{0,19}"});
  }

  const control = element("fieldset", "provider-connection");
  const enabled = toggle("Pin a public GitHub repository", Boolean(policy.github));
  const owner = text(policy.github?.owner, 39);
  const name = text(policy.github?.name, 100);
  const repositoryID = numericID(policy.github?.id);
  const repository = element("fieldset", "release-fields");
  repository.append(settingsField("GitHub owner", owner), settingsField("GitHub repository name", name),
    settingsField("Repository ID", repositoryID));

  const attachReviews = toggle("Pin code and security review checks", Boolean(policy.reviews));
  const checks = element("fieldset", "release-fields");
  const codeName = text(policy.reviews?.code.name, 128);
  const codeApp = numericID(policy.reviews?.code.app_id);
  const securityName = text(policy.reviews?.security.name, 128);
  const securityApp = numericID(policy.reviews?.security.app_id);
  checks.append(settingsField("Code review check name", codeName), settingsField("Code review App ID", codeApp),
    settingsField("Security review check name", securityName), settingsField("Security review App ID", securityApp));
  const review = element("fieldset", "provider-connection");
  review.append(element("legend", "", "Review producers"), attachReviews.control, checks);
  const pinReviewer = toggle("Pin the independent reviewer", Boolean(policy.independent_reviewer));
  const reviewerLogin = text(policy.independent_reviewer?.login, 39);
  const reviewerID = numericID(policy.independent_reviewer?.id);
  const identity = element("fieldset", "release-fields");
  identity.append(settingsField("Independent reviewer GitHub login", reviewerLogin),
    settingsField("Independent reviewer account ID", reviewerID));
  const humanReview = element("fieldset", "provider-connection");
  humanReview.append(element("legend", "", "Independent human review"), pinReviewer.control, identity);
  const solo = toggle("Solo maintainer", Boolean(policy.reviews?.solo_maintainer));
  const profile = element("fieldset", "provider-connection");
  profile.append(element("legend", "", "Review profile"), solo.control,
    element("p", "", "Requires both Codex checks and Factory Review Policy. Pin the maintainer as reviewer and configure a local signer. Your own PRs require a separate AI acceptance review. Other PRs require your GitHub approval."));
  const strict = toggle("Hold my PRs on high-risk paths", Boolean(policy.solo_hold_paths?.length));
  const paths = Object.assign(element("textarea"), {
    rows: 3, required: true, spellcheck: false, placeholder: ".github/workflows",
    value: (policy.solo_hold_paths || []).join("\n")
  });
  const pathsField = settingsField("High-risk files or directories · one per line", paths);
  const strictHelp = element("p", "", "A match blocks Solo acceptance on your own PRs. Other authors still need your approval. Use exact repository paths without wildcards or trailing slashes.");
  profile.append(strict.control, pathsField, strictHelp);
  repository.append(review, humanReview, profile);
  control.append(element("legend", "", "GitHub source"), enabled.control, repository);
  return {
    control,
    read() {
      repository.disabled = repository.hidden = !enabled.input.checked;
      checks.disabled = checks.hidden = !attachReviews.input.checked;
      identity.disabled = identity.hidden = !pinReviewer.input.checked;
      solo.input.disabled = !attachReviews.input.checked;
      strict.input.disabled = strict.control.hidden = solo.input.disabled || !solo.input.checked;
      paths.disabled = pathsField.hidden = strictHelp.hidden = strict.input.disabled || !strict.input.checked;
      if (!enabled.input.checked) return {};
      const source = {github: {owner: owner.value, name: name.value, id: repositoryID.value}};
      if (attachReviews.input.checked) {
        source.reviews = {code: {name: codeName.value, app_id: codeApp.value},
          security: {name: securityName.value, app_id: securityApp.value}};
        if (solo.input.checked) source.reviews.solo_maintainer = true;
        if (!paths.disabled) source.solo_hold_paths = paths.value.split("\n").filter(line => line !== "");
      }
      if (pinReviewer.input.checked) {
        source.independent_reviewer = {login: reviewerLogin.value, id: reviewerID.value};
      }
      return source;
    },
  };
}

function releaseEditor(repository, calendar, readback, revision) {
  const scope = repository.scope;
  const outer = element("fieldset", "provider-connection");
  outer.append(element("legend", "", [scope.project_id, scope.repository_id, scope.source_id].join(" / ")));
  const policy = repository.release || {branch: "main", strategy: "squash", pilot_windows: 0};
  const schedule = policy.schedule || {every_weeks: 1, first_date: "", cutoff: "17:00", time_zone: "UTC"};

  function input(type, value, options = {}) {
    return Object.assign(element("input"), {type, value, required: true}, options);
  }

  const enabled = input("checkbox", "", {checked: Boolean(repository.release), required: false});
  const enabledLabel = element("label", "switch-row");
  enabledLabel.append(element("span", "", "Set release preferences"), enabled);
  const fields = element("fieldset", "release-fields");
  const branch = input("text", policy.branch, {maxLength: 128});
  const strategy = element("select");
  for (const [label, value] of [["Squash merge", "squash"], ["Merge commit", "merge"], ["Rebase merge", "rebase"]]) {
    strategy.add(new Option(label, value));
  }
  strategy.value = policy.strategy;
  const mode = element("select");
  mode.add(new Option("Manual cuts", "manual"));
  mode.add(new Option("Scheduled previews", "scheduled"));
  mode.value = policy.schedule ? "scheduled" : "manual";
  const pilot = input("number", policy.pilot_windows, {min: 0, max: 12});
  const scheduleFields = element("fieldset", "release-fields");
  const cadence = input("number", schedule.every_weeks, {min: 1, max: 4});
  const first = input("date", schedule.first_date, {min: "2000-01-01", max: "9999-12-31"});
  const cutoff = input("time", schedule.cutoff);
  const zone = input("text", schedule.time_zone, {maxLength: 64, placeholder: "America/Los_Angeles"});
  scheduleFields.append(settingsField("Repeat every (weeks)", cadence), settingsField("First cutoff date", first),
    settingsField("Local cutoff time", cutoff), settingsField("Time zone (IANA or UTC)", zone));
  const preview = element("p", "release-preview");
  fields.append(settingsField("Integration branch", branch), settingsField("Integration strategy", strategy),
    settingsField("Preview cuts", mode), settingsField("Pilot windows (0 turns it off)", pilot), scheduleFields, preview);
  const githubSource = releaseGitHubEditor(policy);
  const policyEditor = releaseAuthorityEditor("Policy changes", "Assign a policy editor", "Policy editor", policy.policy_editor);
  const localReviewer = releaseAuthorityEditor("Local review dispositions", "Assign a local review signer", "Local review signer", policy.local_reviews);
  const candidateSelector = releaseAuthorityEditor("Candidate selection", "Assign a candidate selector", "Selector", policy.candidate_selector);
  const releasePublisher = releaseAuthorityEditor("Release publication", "Assign a release publisher", "Publisher", policy.release_publisher);
  fields.append(githubSource.control, policyEditor.control, localReviewer.control, candidateSelector.control, releasePublisher.control);
  outer.append(enabledLabel, fields);
  if (policy.github) outer.append(mergeProtectionControl(scope, revision));
  if (policy.github && policy.reviews) outer.append(releaseReviewControl({scope, settings_revision: revision}, true));
  if (calendar?.mode === "scheduled") {
    const saved = element("div", "release-preview");
    const formatWindow = (window) => {
      let date = window.cutoff;
      try {
        date = new Intl.DateTimeFormat(undefined, {
          dateStyle: "medium", timeStyle: "short", timeZone: calendar.time_zone,
        }).format(new Date(window.cutoff));
      } catch {
        // The server's exact cutoff is usable even if browser tzdata differs.
      }
      return "#" + window.number + " · " + date + " " + calendar.time_zone + (window.pilot ? " · Pilot" : "");
    };
    if (calendar.latest) saved.append(element("p", "", "Latest saved cutoff " + formatWindow(calendar.latest)));
    if (calendar.next) saved.append(element("p", "", "Next saved cutoff " + formatWindow(calendar.next)));
    outer.append(saved);
  } else if (calendar?.mode === "unconfirmed") {
    outer.append(element("p", "release-preview", "The saved release cutoff could not be calculated."));
  }
  if (readback?.proposal) {
    const proposal = readback.proposal;
    const card = element("div", "release-preview");
    const source = element("a", "", "PR #" + proposal.pull_number);
    source.href = "https://github.com/" + encodeURIComponent(proposal.repository.owner) + "/" +
      encodeURIComponent(proposal.repository.name) + "/pull/" + encodeURIComponent(proposal.pull_number);
    source.target = "_blank";
    source.rel = "noreferrer";
    let status = "Release source awaiting review";
    if (readback.state === "earlier_settings") status = "Proposal saved under earlier settings";
    else if (readback.selection_state === "selected") status = "Selected by " + readback.selected_by;
    else if (readback.selection_state === "unconfirmed") status = "Candidate selection could not be verified";
    card.append(element("p", "", status), element("code", "", proposal.revision), document.createTextNode(" · "), source);
    if (readback.selection_state === "selected" && proposal.branch === "main") card.append(releaseBuildControl(proposal));
    if (readback.approved_tag) {
      const publication = element("div", "release-preview");
      publication.append(element("strong", "", "Preview publication authorized"),
        element("p", "", readback.approved_tag + " · " + readback.approved_publisher),
        releasePublicationControl(proposal, readback.approved_tag));
      card.append(publication);
    } else if (readback.publication_state === "unconfirmed") {
      card.append(element("p", "", "The saved publication approval could not be verified."));
    }
    if (readback.state === "retained" && policy.reviews) card.append(releaseReviewControl(proposal));
    if (readback.local_review && readback.local_review.pull_head === proposal.pull_head) {
      const local = readback.local_review;
      const results = element("div", "release-preview");
      const decision = (value) => value === "accepted" ? "Accepted" : "Changes required";
      results.append(element("strong", "", "Signed local reviews"),
        element("p", "", "Code review · " + decision(local.code)),
        element("p", "", "Security review · " + decision(local.security)),
        element("p", "", "Signed by " + local.principal + " · " + formattedDate(local.reviewed_at)));
      if (local.state === "earlier_settings") {
        results.append(element("p", "", "Recorded under earlier repository settings."));
      }
      if (local.state === "recorded_after_merge") {
        results.append(element("p", "", "Recorded after this PR merged."));
      }
      card.append(results);
    } else if (readback.local_review_state === "unconfirmed") {
      card.append(element("p", "", "The retained local review could not be verified."));
    } else if (policy.local_reviews) {
      card.append(element("p", "", "No signed local reviews retained for this PR head."));
    } else if (!policy.reviews) {
      card.append(element("p", "", "Review sources have not been configured for this repository."));
    }
    outer.append(card);
  } else if (readback?.state === "unconfirmed") {
    outer.append(element("p", "release-preview", "The retained release proposal could not be read."));
  }

  function update() {
    fields.disabled = fields.hidden = !enabled.checked;
    const scheduled = mode.value === "scheduled";
    scheduleFields.disabled = scheduleFields.hidden = !scheduled;
    if (!enabled.checked) {
      delete repository.release;
      return;
    }
    repository.release = {branch: branch.value, strategy: strategy.value, pilot_windows: pilot.valueAsNumber};
    if (policy.review_delegation) repository.release.review_delegation = policy.review_delegation;
    const source = githubSource.read();
    Object.assign(repository.release, source);
    const editor = policyEditor.read(true);
    const reviewer = localReviewer.read(Boolean(source.github));
    const selector = candidateSelector.read(Boolean(source.reviews));
    const publisher = releasePublisher.read(Boolean(selector));
    if (editor) repository.release.policy_editor = editor;
    if (reviewer) repository.release.local_reviews = reviewer;
    if (selector) repository.release.candidate_selector = selector;
    if (publisher) repository.release.release_publisher = publisher;
    const windows = pilot.valueAsNumber === 1 ? "release window." : "release windows.";
    const pilotText = pilot.valueAsNumber > 0 ? "Pilot for " + pilot.value + " " + windows : "Pilot off.";
    if (scheduled) {
      repository.release.schedule = {
        every_weeks: cadence.valueAsNumber, first_date: first.value, cutoff: cutoff.value, time_zone: zone.value,
      };
    }
    const timing = !scheduled ? "Manual preview cuts." : !first.value || !cutoff.value || !zone.value || !cadence.value ?
      "Complete the schedule to preview the cutoff." :
      "First cutoff " + first.value + " at " + cutoff.value + " " + zone.value +
      ". Repeats every " + cadence.value + (cadence.valueAsNumber === 1 ? " week." : " weeks.");
    preview.textContent = timing + " " + pilotText;
  }

  outer.addEventListener("input", update);
  outer.addEventListener("change", update);
  update();
  return outer;
}

function releasePublicationControl(proposal, tag) {
  const group = element("div", "provider-repositories");
  const button = element("button", "button secondary", "Check published release");
  button.type = "button";
  const output = element("div", "provider-repositories");
  output.setAttribute("role", "status");
  button.addEventListener("click", async () => {
    button.disabled = true;
    output.textContent = "Checking the GitHub release…";
    const query = new URLSearchParams({project: proposal.scope.project_id, repository: proposal.scope.repository_id,
      source: proposal.scope.source_id, revision: proposal.settings_revision});
    try {
      const response = await fetch("/api/releases/publication?" + query, {
        headers: {Authorization: "Bearer " + token}, cache: "no-store",
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "Publication could not be confirmed.");
      const report = await response.json();
      if (report.tag !== tag || report.revision !== proposal.revision || report.repository.id !== proposal.repository.id) {
        throw new Error("The readback describes a different release.");
      }
      const holds = {
        public_release_unavailable: "GitHub has no public release for this tag.",
        preview_identity_unconfirmed: "GitHub did not confirm a prerelease published after the approval.",
        release_notes_differ: "The published notes differ from the approval.",
        release_tag_points_to_different_commit: "The public tag points to a different commit.",
        release_asset_set_differs: "The published file list differs from the approved release.",
        release_asset_digest_unconfirmed: "The published file digests do not match the approval.",
      };
      if (report.state !== "publication_observed") {
        output.textContent = holds[report.reason] || "GitHub publication could not be confirmed.";
        return;
      }
      const link = element("a", "", "View published preview on GitHub");
      link.href = report.url;
      link.target = "_blank";
      link.rel = "noreferrer";
      output.replaceChildren(element("p", "", "The public preview matches the signed approval."), link);
    } catch (error) {
      output.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
  group.append(button, output);
  return group;
}

function releaseAuthorityEditor(title, description, label, saved) {
  const control = element("fieldset", "provider-connection");
  const enabled = Object.assign(element("input"), {type: "checkbox", checked: Boolean(saved)});
  const checkbox = element("label", "switch-row");
  checkbox.append(element("span", "", description), enabled);
  const principal = Object.assign(element("input"), {value: saved?.principal || "", required: true, maxLength: 63, spellcheck: false});
  const key = Object.assign(element("input"), {
    value: saved?.public_key || "", required: true, maxLength: 44, minLength: 44, autocomplete: "off", spellcheck: false,
  });
  const details = element("fieldset", "release-fields provider-connection");
  details.append(settingsField(label + " principal", principal), settingsField(label + " Ed25519 public key (Base64)", key));
  control.append(element("legend", "", title), checkbox, details);
  return {
    control,
    read(available) {
      control.hidden = control.disabled = !available;
      details.hidden = details.disabled = !enabled.checked;
      if (available && enabled.checked) return {principal: principal.value.trim(), public_key: key.value.trim()};
    },
  };
}

function releaseBuildControl(proposal) {
  const group = element("fieldset", "provider-connection");
  group.append(element("legend", "", "Candidate build"));
  const run = Object.assign(element("input"), {inputMode: "numeric", maxLength: 20});
  const attempt = Object.assign(element("input"), {inputMode: "numeric", maxLength: 20, value: "1"});
  const button = element("button", "button secondary", "Check build attempt");
  button.type = "button";
  const output = element("div", "provider-repositories");
  output.setAttribute("role", "status");
  const invalidate = () => output.replaceChildren();
  run.addEventListener("input", invalidate);
  attempt.addEventListener("input", invalidate);
  button.addEventListener("click", async () => {
    const runID = run.value.trim(), attemptID = attempt.value.trim();
    if (![runID, attemptID].every((n) => /^[1-9]\d{0,19}$/.test(n))) {
      output.textContent = "Enter the numeric run ID and attempt number from GitHub Actions.";
      return;
    }
    button.disabled = run.readOnly = attempt.readOnly = true;
    output.textContent = "Reading the selected build attempt…";
    const query = new URLSearchParams({project: proposal.scope.project_id, repository: proposal.scope.repository_id,
      source: proposal.scope.source_id, revision: proposal.settings_revision, run: runID, attempt: attemptID});
    try {
      const response = await fetch("/api/releases/build?" + query, {
        headers: {Authorization: "Bearer " + token}, cache: "no-store",
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "The build could not be read.");
      const report = await response.json();
      if (report.revision !== proposal.revision || report.run_id !== runID || report.attempt !== attemptID) {
        throw new Error("The build report describes a different candidate or attempt.");
      }
      const holds = {
        candidate_run_incomplete: "The workflow attempt is still in progress.",
        candidate_run_identity_unconfirmed: "The workflow attempt could not be attributed to this selection.",
        candidate_run_success_unconfirmed: "GitHub has not confirmed a successful candidate build.",
        candidate_artifact_not_unique: "GitHub did not report one matching artifact.",
        candidate_artifact_unavailable: "The candidate artifact is no longer available.",
      };
      output.replaceChildren(element("p", "", report.state === "artifact_observed"
        ? "Matching build artifact found. Verify its attestations before use."
        : holds[report.reason] || "Build evidence is unconfirmed."));
      if (report.artifact_name) output.append(element("p", "", report.artifact_name + " · ID " + report.artifact_id));
      if (report.run_url) {
        const link = element("a", "", "View attempt on GitHub");
        link.href = report.run_url;
        link.target = "_blank";
        link.rel = "noreferrer";
        output.append(link);
      }
    } catch (error) {
      output.textContent = error.message;
    } finally {
      button.disabled = run.readOnly = attempt.readOnly = false;
    }
  });
  group.append(settingsField("Actions run ID", run), settingsField("Attempt number", attempt), button, output);
  return group;
}

// Sign-ins in progress, by provider. They belong to the page, not to one
// Settings view: saving or reloading Settings rebuilds the editor, and the
// rebuilt view follows the same attempts and shows their outcome.
const signInAttempts = new Set();
// Replacement confirmations the server issued, by provider. They outlive a
// redraw of the list, so another provider finishing does not discard one.
const pendingConfirmations = new Map();
// The latest sign-in message for each provider, shown on its own row, so one
// provider finishing does not hide another's outcome, and a redraw keeps it.
// Each names the attempt it describes ("" if unknown) and whether it is that
// attempt's outcome, so the server's record can replace an older message or
// a placeholder written when the console could not be reached.
const signInOutcomes = new Map();
// The latest attempt this page has seen for each provider. A rejected start
// is recorded against it, so only a later attempt replaces that message.
const seenAttempts = new Map();
// The latest attempt this page has seen end, for each provider. A delayed
// reply that still calls it pending does not reopen it.
const endedAttempts = new Map();
// The last subscription status read, so a rebuilt Settings view can still
// draw its rows if its first read fails.
let lastAccounts = null;
// The last Claude file check read, so a rebuilt view whose first read fails
// still shows a pending reminder. It is acknowledged only after the server
// confirms again that the sign-in ended.
let lastFileCheck = null;
// The latest attempt whose file check was acknowledged, so a reply still
// calling it pending cannot restore the reminder, while a later attempt's
// reminder is kept.
let fileCheckAcknowledged = 0;
let signInView = null;

// begin file-check reminder: tests/console_file_check.mjs runs this region.
// Reads the Claude row's file check again, so a sign-in started or ended
// shows its reminder without waiting on a status refresh, which may be slow
// or failing.
let recheckFileCheck = null;
// The attempts whose acknowledgement is in flight. They belong to the page,
// not to one row: **I checked** stays disabled for them through a later read
// or a redraw, so one acknowledgement cannot be sent twice.
const acknowledgingFileChecks = new Set();
// Bounds each file-check request and its reply, so a stalled one cannot hold
// back a queued recheck or leave **I checked** disabled.
const fileCheckTimeout = 10000;
const claudeFallback = "If Claude Code cannot write to the Keychain, it can save its tokens unencrypted in .credentials.json. " +
  "After signing in, check that ~/.claude/.credentials.json, or the file under CLAUDE_CONFIG_DIR, does not exist.";
// The server keeps a file check for each Claude sign-in it started, so the
// reminder survives a reload or a lost reply. It can be acknowledged only
// once the server reports the sign-in ended; a stop the console could not
// confirm is not an end.
function credentialCheck(account) {
  const check = element("div", "sign-in-check");
  check.setAttribute("role", "status");
  check.hidden = true;
  const note = element("p", "sign-in-warning");
  const done = element("button", "button secondary", "I checked");
  done.type = "button";
  done.disabled = true;
  check.append(note, done);
  let attempt = "";
  let sawRunning = false;
  // One read runs at a time, and one poll is scheduled at most, so a
  // recheck never starts a second polling loop. A recheck asked for while a
  // read runs is kept and run once that read settles: the read may have
  // started before the sign-in and report nothing pending.
  let reading = false;
  let queued = false;
  let timer = 0;
  recheckFileCheck = () => void read();
  // The last check this page read, shown with **I checked** disabled
  // until a reply for this row confirms the sign-in ended.
  function showCached() {
    if (!check.hidden || !lastFileCheck?.pending || Number(lastFileCheck.attempt) <= fileCheckAcknowledged) return;
    check.dataset.attempt = lastFileCheck.attempt;
    check.hidden = false;
    done.disabled = true;
    done.title = "Available once the console confirms the sign-in ended";
    note.textContent = "A " + account.provider + " sign-in was started. " + claudeFallback.split(". ")[1];
  }
  async function read() {
    if (!check.isConnected) return;
    if (reading) {
      queued = true;
      return;
    }
    reading = true;
    let again = false;
    try {
      again = await readOnce();
    } finally {
      reading = false;
    }
    if (!check.isConnected) return;
    if (queued) {
      queued = false;
      void read();
    } else if (again && !timer) {
      timer = window.setTimeout(() => {
        timer = 0;
        void read();
      }, 3000);
    }
  }
  // Reads the check once and reports whether to poll again.
  async function readOnce() {
    // Show a known reminder at once, so a slow or stalled read cannot
    // hide it.
    showCached();
    let state = null;
    try {
      const response = await fetch("/api/providers/sign-in-file-check", {headers: {Authorization: "Bearer " + token}, cache: "no-store",
        signal: AbortSignal.timeout(fileCheckTimeout)});
      if (response.ok) state = await response.json();
    } catch {
      // Ask again below.
    }
    // A row replaced while its request ran, or a reply requested before
    // an acknowledgement, must not overwrite a fresher cached check.
    if (!check.isConnected) return false;
    if (state?.pending && Number(state.attempt) <= fileCheckAcknowledged) state = {pending: false};
    if (state) lastFileCheck = state;
    if (state && !state.pending) {
      check.hidden = true;
      return false;
    }
    if (!state) showCached();
    if (state) {
      attempt = state.attempt;
      check.dataset.attempt = attempt;
      check.hidden = false;
      done.disabled = !state.ended || acknowledgingFileChecks.has(state.attempt);
      done.title = state.ended ? "" : "Available when the sign-in ends";
      note.textContent = "A " + account.provider + " sign-in was started. " + claudeFallback.split(". ")[1] +
        (state.ended ? "" : " Check once the sign-in ends.");
      if (state.ended) {
        // A page that was not following the sign-in, for example after a
        // reload, shows its outcome once it ends. One whose end the page has
        // already recorded was reported with its own status refresh.
        if (sawRunning && signInView && !signInAttempts.has(account.id) &&
          Number(state.attempt) > Number(endedAttempts.get(account.id) ?? 0)) void signInView.refresh();
        return false;
      }
      sawRunning = true;
    }
    return true;
  }
  done.addEventListener("click", async () => {
    done.disabled = true;
    // The reply acknowledges only the attempt sent: a recheck may show a
    // newer sign-in's reminder on this row while the request runs.
    const submitted = attempt;
    acknowledgingFileChecks.add(submitted);
    let acknowledged = false;
    try {
      const response = await fetch("/api/providers/sign-in-file-check", {method: "POST", cache: "no-store",
        signal: AbortSignal.timeout(fileCheckTimeout),
        headers: {Authorization: "Bearer " + token, "X-Factory-Connect-Attempt": submitted}});
      if (response.status === 204) {
        acknowledged = true;
        fileCheckAcknowledged = Math.max(fileCheckAcknowledged, Number(submitted));
        if (lastFileCheck?.attempt === submitted) lastFileCheck = null;
        // This row, and any row drawn while this request ran, may show the
        // same reminder.
        for (const shown of document.querySelectorAll(".sign-in-check")) {
          if (shown.dataset.attempt === submitted) shown.hidden = true;
        }
      }
    } catch {
      // Read again below.
    } finally {
      acknowledgingFileChecks.delete(submitted);
    }
    // The row may have been redrawn while this request ran, so the current
    // row reads again and makes **I checked** available.
    if (!acknowledged) recheckFileCheck();
  });
  // Start once the row holding this reminder is on the page.
  window.setTimeout(read, 0);
  return check;
}
// end file-check reminder

function fundingPanel(draft, view) {
  const panel = element("section", "funding");
  const report = view.budget_status;
  const money = (micro) => new Intl.NumberFormat("en-US", {
    style: "currency", currency: "USD", maximumFractionDigits: 6,
  }).format(micro / 1e6);
  const defaults = {monthly_cents: 10000, daily_cents: 1500, task_cents: 300, repairs: 1, warning_percent: 75};
  const policy = draft.budget ?? {installation: defaults, providers: {}, repositories: []};
  const status = element("strong", "funding-status", view.budget_active ? "Applied" :
    draft.budget ? "Saved · awaiting broker" : "Suggested limits");
  const title = element("div", "funding-heading");
  title.append(element("h3", "", "Funding & budget"), status);
  const note = element("p", "", "Limits apply to metered API reservations. Saving cannot add funds or authorize a run.");
  const protection = element("p", "funding-protection", "Hard stop on  ·  Automatic increases off  ·  UTC calendar periods");
  panel.append(title, note, protection);
  const total = element("div", "funding-total");
  total.append(element("span", "", "Broker lifetime budget"),
    element("strong", "", report ? money(report.lifetime_micro_usd) : "Unavailable"),
    element("span", "", report ? money(report.reserved_micro_usd) + " reserved" : "Reload after connecting a funded, compatible broker."));
  panel.append(total);
  const fields = [
    ["monthly_cents", "Monthly ($)", 1000000], ["daily_cents", "Daily ($)", 1000000],
    ["task_cents", "Per task ($)", 1000000], ["repairs", "Repairs", 1], ["warning_percent", "Warn at (%)", 100],
  ];
  function editor(name, limits, usage, remove) {
    const box = element("fieldset", "funding-box");
    box.append(element("legend", "", name));
    const row = element("div", "funding-inputs");
    const meters = element("div", "funding-meters");
    function refresh() {
      meters.replaceChildren();
      if (!usage) return;
      for (const [label, used, cap] of [["Month", usage.month_micro_usd, limits.monthly_cents], ["Day", usage.day_micro_usd, limits.daily_cents]]) {
        const ceiling = cap * 10000;
        const warning = used >= ceiling * limits.warning_percent / 100;
        const line = element("div", warning ? "funding-warning" : "");
        const state = !ceiling ? "Paused" : used >= ceiling ? "Limit reached" : warning ? "Warning" : label;
        const meter = element("progress");
        meter.max = ceiling || 1;
        meter.value = ceiling ? Math.min(used, ceiling) : 1;
        meter.setAttribute("aria-label", name + " " + label);
        line.append(element("span", "", label + " · " + money(used) + " reserved" + (warning ? " · " + state : "")), meter);
        meters.append(line);
      }
    }
    for (const [key, label, max] of fields) {
      const input = element("input");
      input.type = "number";
      input.required = true;
      input.min = key === "warning_percent" ? "1" : "0";
      input.max = String(max);
      const usd = key.endsWith("_cents");
      input.step = usd ? "0.01" : "1";
      input.value = usd ? (limits[key] / 100).toFixed(2) : String(limits[key]);
      input.addEventListener("input", () => {
        if (!input.validity.valid) return;
        limits[key] = Math.round(input.valueAsNumber * (usd ? 100 : 1));
        refresh();
      });
      const field = settingsField(label, input);
      input.setAttribute("aria-label", name + " " + label);
      row.append(field);
    }
    box.append(row, meters);
    refresh();
    if (remove) {
      const reset = element("button", "button secondary", "Remove limit");
      reset.type = "button";
      reset.onclick = () => { remove(); box.remove(); };
      box.append(reset);
    }
    return box;
  }
  panel.append(editor("Installation ceiling", policy.installation, report?.installation),
    element("p", "", "The lowest applicable limit wins. Set a dollar limit to zero to pause spending. Repairs are also subject to the workflow’s attempt limit."));
  function picker(label, options, selected, create, clear, usage) {
    const container = element("div", "funding-picker");
    const select = element("select");
    const add = element("button", "button secondary", "Add limit");
    add.type = "button";
    const rows = element("div", "funding-rows");
    function choices() {
      select.replaceChildren();
      for (const [id, name] of options) if (!selected(id)) select.add(new Option(name, id));
      select.disabled = add.disabled = !select.options.length;
      if (select.disabled) select.add(new Option(options.length ? "All limits added" : "No repositories configured", ""));
    }
    function draw(id, name, limits) {
      rows.append(editor(name, limits, usage(id), () => { clear(id); choices(); }));
    }
    add.onclick = () => {
      const id = select.value;
      const limits = structuredClone(policy.installation);
      create(id, limits);
      draw(id, select.selectedOptions[0].text, limits);
      choices();
    };
    choices();
    for (const [id, name] of options) if (selected(id)) draw(id, name, selected(id));
    container.append(settingsField(label, select), add);
    panel.append(container, rows);
  }
  picker("Provider", [["openai","OpenAI"],["anthropic","Anthropic"],["google","Google"],["xai","xAI"],["cursor","Cursor"]],
    id => policy.providers[id], (id, limits) => { policy.providers[id] = limits; },
    id => { delete policy.providers[id]; }, id => id === "openai" ? report?.installation : null);
  panel.append(element("p", "", "Only OpenAI API usage is metered today. Other providers can be planned here. Subscription usage is excluded."));
  const key = scope => [scope.project_id, scope.repository_id, scope.source_id].join(" / ");
  const repos = draft.repositories.map(({scope}) => [key(scope), key(scope)]);
  picker("Repository", repos, id => policy.repositories.find(r => key(r.scope) === id)?.limits,
    (id, limits) => policy.repositories.push({scope: draft.repositories.find(r => key(r.scope) === id).scope, limits}),
    id => { policy.repositories = policy.repositories.filter(r => key(r.scope) !== id); },
    id => report?.repositories?.find(r => key(r.scope) === id)?.usage);
  return {panel, policy};
}

function settingsTabs(target, form, sections, onSelect) {
  const tabs = element("div", "settings-tabs");
  tabs.setAttribute("role", "tablist");
  tabs.setAttribute("aria-label", "Factory settings");
  function show(index) {
    target.dataset.tab = String(index);
    onSelect(index);
    sections.forEach(([, section], i) => {
      section.hidden = index !== i;
      tabs.children[i].setAttribute("aria-selected", String(index === i));
      tabs.children[i].tabIndex = index === i ? 0 : -1;
    });
  }
  sections.forEach(([label, section], i) => {
    const tab = element("button", "", label);
    tab.type = "button";
    tab.id = "settings-tab-" + i;
    section.id = "settings-pane-" + i;
    tab.setAttribute("role", "tab");
    tab.setAttribute("aria-controls", section.id);
    section.setAttribute("role", "tabpanel");
    section.setAttribute("aria-labelledby", tab.id);
    tab.onclick = () => show(i);
    tab.onkeydown = event => {
      const next = {ArrowRight: i+1, ArrowLeft: i-1, Home: 0, End: sections.length-1}[event.key];
      if (typeof next !== "number") return;
      event.preventDefault();
      tabs.children[(next+sections.length)%sections.length].click();
      tabs.children[Number(target.dataset.tab)].focus();
    };
    tabs.append(tab);
  });
  form.addEventListener("invalid", event => {
    const index = sections.findIndex(([, section]) => section.contains(event.target));
    if (index >= 0 && event.target === form.querySelector(":invalid:not(fieldset)")) show(index);
  }, true);
  form.append(tabs, ...sections.map(([, section]) => section));
  show(Number(target.dataset.tab || 0));
}

// Compare only release policy fields. Provider credentials and unrelated settings
// are never part of this view. Render values as text, including explicit removal.
function releasePolicyDiff(before, after, path = "") {
  if (before === after) return [];
  if ([before, after].some(value => value && typeof value === "object")) {
    const fields = new Set([...Object.keys(before ?? {}), ...Object.keys(after ?? {})]);
    return [...fields].flatMap(field => releasePolicyDiff(before?.[field], after?.[field],
      path ? path + " / " + field : field));
  }
  const display = value => value === undefined ? "unset" : JSON.stringify(value);
  return [path.replaceAll("_", " ") + " · " + display(before) + " → " + display(after)];
}

function policyApprovalPreview(form, releases, settings, draft) {
  const policySignatures = [];
  if (settings.config.repositories.some((repository) => repository.release?.policy_editor)) {
    const previewPolicy = element("button", "button secondary", "Preview policy approvals");
    previewPolicy.type = "button";
    const approvals = element("div", "provider-repositories");
    approvals.setAttribute("aria-live", "polite");
    const key = scope => JSON.stringify([scope.project_id, scope.repository_id, scope.source_id]);
    const saved = new Map(settings.config.repositories.filter(repo => repo.release?.policy_editor)
      .map(repo => [key(repo.scope), repo.release]));
    const policies = () => JSON.stringify(draft.repositories.filter(repo => saved.has(key(repo.scope)))
      .map(repo => [key(repo.scope), repo.release]));
    // Restore an input only if the server returns the identical scoped message.
    const retained = new Map();
    function remember() {
      for (const {scope, signature, message} of policySignatures) {
        retained.set(key(scope), {value: signature.value, message});
      }
      policySignatures.length = 0;
    }
    let snapshot;
    function invalidate() {
      if (snapshot === undefined || snapshot === policies()) return;
      snapshot = undefined;
      remember();
      approvals.textContent = "Release policy changed. Preview approvals again.";
    }
    // Delegation controls on Human involvement edit the same release policy.
    form.addEventListener("input", invalidate);
    form.addEventListener("change", invalidate);
    form.addEventListener("submit", invalidate);
    previewPolicy.addEventListener("click", async () => {
      if (!form.reportValidity()) return;
      snapshot = policies();
      previewPolicy.disabled = true;
      approvals.textContent = "Checking the draft against saved policies…";
      remember();
      try {
        const response = await fetch("/api/providers", {
          method: "POST", headers: {Authorization: "Bearer " + token, "Content-Type": "application/json"},
          body: JSON.stringify({revision: settings.revision, config: draft}),
        });
        if (!response.ok) throw new Error((await response.text()).trim());
        const plan = await response.json();
        invalidate();
        if (snapshot === undefined) return;
        approvals.replaceChildren();
        if (!plan.length) approvals.textContent = "No signature is required for this draft.";
        for (const {change, principal, message_base64} of plan) {
          const item = element("fieldset", "provider-connection");
          const scope = change.scope;
          item.append(element("legend", "", [scope.project_id, scope.repository_id, scope.source_id].join(" / ")),
            element("p", "", "Signature required from " + principal + ". Preview again if you edit the draft."));
          const after = draft.repositories.find(repo => key(repo.scope) === key(scope))?.release;
          const changes = element("ul", "release-preview");
          for (const line of releasePolicyDiff(saved.get(key(scope)), after)) {
            changes.append(element("li", "", line));
          }
          item.append(changes);
          const message = element("textarea");
          message.readOnly = true;
          message.rows = 3;
          message.value = message_base64;
          const signature = element("input");
          signature.type = "text";
          signature.maxLength = 88;
          signature.autocomplete = "off";
          signature.spellcheck = false;
          const previous = retained.get(key(scope));
          if (previous && previous.message === message_base64) signature.value = previous.value;
          policySignatures.push({scope, signature, message: message_base64});
          item.append(settingsField("Message to sign (Base64)", message), settingsField("Signature (Base64)", signature));
          approvals.append(item);
        }
        retained.clear();
      } catch (error) {
        policySignatures.length = 0;
        if (snapshot !== undefined) approvals.textContent = error.message || "The policy draft could not be previewed.";
      } finally {
        previewPolicy.disabled = false;
      }
    });
    releases.append(previewPolicy, approvals);
  }
  return policySignatures;
}

function drawProviderEditor(target, view) {
  const {configured, settings, routes, connect_openai: canConnect, release_calendars: calendars = [], release_proposals: proposals = []} = view;
  if (!configured) {
    target.replaceChildren(element("p", "", "Start the console with an owner settings directory to edit factory settings."));
    return;
  }
  const draft = structuredClone(settings.config);
  const form = element("form", "provider-form");
  form.autocomplete = "off";
  const list = element("div", "provider-list");
  const update = element("p", "provider-message");
  update.setAttribute("role", "status");
  const add = element("button", "button secondary", "Add connection");
  add.type = "button";
  const save = element("button", "button primary", "Save settings");
  save.type = "submit";
  const reload = element("button", "button secondary", "Reload");
  reload.type = "button";
  reload.addEventListener("click", refreshProviders);
  add.addEventListener("click", () => {
    draft.connections.push({id: "", route_id: routes[0].id, enabled: true});
    renderConnections();
    [...list.querySelectorAll("input[required]")].at(-1)?.focus();
  });

  const openAIRoute = routes.find((route) => route.credential_ref === "macos-broker:openai");
  // Each button opens the broker's own macOS prompt. The key, if any, is
  // typed there; the page sends no body and reads back only an outcome.
  const openAIButtons = [];
  async function openAIPrompt(endpoint, messages, onDone) {
    for (const button of openAIButtons) button.disabled = true;
    const headers = {Authorization: "Bearer " + token};
    try {
      const response = await fetch(endpoint, {method: "POST", headers, cache: "no-store"});
      if (!response.ok) {
        update.textContent = response.status === 409 ? "The macOS prompt is already open." : "Could not open the macOS prompt.";
        return;
      }
      update.textContent = "Finish in the macOS prompt.";
      const attempt = response.headers.get("X-Factory-Connect-Attempt");
      if (!/^\d+$/.test(attempt ?? "")) throw new Error();
      headers["X-Factory-Connect-Attempt"] = attempt;
      const deadline = Date.now() + 240000;
      let state = "pending";
      while (state === "pending" && Date.now() < deadline && update.isConnected) {
        await new Promise((resolve) => window.setTimeout(resolve, 1000));
        if (!update.isConnected) return;
        const current = await fetch(endpoint, {headers, cache: "no-store"});
        if (!current.ok) throw new Error();
        ({state} = await current.json());
      }
      if (state === messages.done) {
        onDone();
        return;
      }
      update.textContent = {
        canceled: messages.canceled,
        unconfirmed: messages.unconfirmed,
        failed: messages.failed,
        pending: "The macOS prompt is still open.",
      }[state] || "Could not verify the OpenAI connection.";
    } catch {
      update.textContent = "Could not open the macOS prompt.";
    } finally {
      for (const button of openAIButtons) button.disabled = false;
    }
  }
  function openAIButton(label, endpoint, messages, onDone) {
    const button = element("button", "button secondary", label);
    button.type = "button";
    button.addEventListener("click", () => void openAIPrompt(endpoint, messages, onDone));
    openAIButtons.push(button);
    return button;
  }
  const keyReadable = () => {
    if (!draft.connections.some((item) => item.route_id === openAIRoute.id)) {
      const used = new Set(draft.connections.map((item) => item.id));
      let id = "openai";
      for (let suffix = 2; used.has(id); suffix++) id = "openai-" + suffix;
      draft.connections.push({id, route_id: openAIRoute.id, credential_ref: openAIRoute.credential_ref, enabled: true});
      renderConnections();
      update.textContent = "Keychain credential readable. Save settings to add the connection.";
    } else {
      update.textContent = "Keychain credential readable.";
    }
  };
  const connect = openAIButton("Connect OpenAI", "/api/providers/connect-openai", {
    done: "ready",
    canceled: "Connection canceled.",
    unconfirmed: "Saved in Keychain. Broker access is unconfirmed.",
    failed: "OpenAI key was not saved.",
  }, keyReadable);
  const replaceKey = openAIButton("Replace OpenAI key", "/api/providers/replace-openai", {
    done: "ready",
    canceled: "Replacement canceled. The saved key is unchanged.",
    unconfirmed: "The new key is saved, but broker access is unconfirmed.",
    failed: "OpenAI key was not replaced. The old key may already be removed; check the saved connection.",
  }, keyReadable);
  const removeKey = openAIButton("Remove OpenAI key", "/api/providers/remove-openai", {
    done: "removed",
    canceled: "Removal canceled. The saved key is unchanged.",
    unconfirmed: "The prompt finished, but the broker still reads a key or cannot be reached.",
    failed: "OpenAI key was not removed.",
  }, () => {
    update.textContent = "OpenAI key removed from Keychain. Saved connections stay and report the key unavailable until you connect one.";
  });

  const subscriptions = element("section", "provider-list");
  const subscriptionList = element("div", "provider-list");
  // A failed status refresh is reported here, leaving the rows and their
  // sign-in messages in place.
  const subscriptionError = element("p", "sign-in-message");
  subscriptionError.setAttribute("role", "status");
  subscriptions.append(element("h3", "", "Subscription sign-in"),
    element("p", "", "Sign in with each vendor’s own harness. Tokens stay in the vendor’s credential store. The factory records no credential, and these sign-ins are not yet qualified for factory runs."),
    subscriptionList, subscriptionError);
  const subscriptionStatus = {
    "signed-in": "Signed in with a subscription",
    "signed-in-with-credential-file": "Signed in with a subscription, and the harness’s profile also holds a credential file the console does not read",
    "signed-out": "Signed out",
    "signed-in-other-store": "Signed in with a subscription in the harness’s own credential store, not the store this console uses",
    "unread-credential-file": "Signed out of the store this console uses, but the harness’s profile still holds a credential file the console does not read",
    "other-credential": "Signed in with a different credential, such as an API key",
    "other-credential-with-credential-file": "Signed in with a different credential, such as an API key, and the harness’s profile also holds a credential file the console does not read",
    "unconfirmed": "Sign-in state could not be read. The harness may be failing to start",
    "not-installed": "Harness not installed for this account",
    "app-managed": "Sign-in is managed inside the application and cannot be read here",
    "stop-unconfirmed": "An earlier harness could not be confirmed stopped. Restart the console before signing in",
  };
  // Refreshes can overlap. A reply draws unless a later one already has, so
  // an older reply cannot redraw a status the page has read again, and a
  // later read that fails or stalls cannot discard an earlier one's status.
  let refreshes = 0;
  let drawnRefresh = 0;
  // The latest read that failed: an earlier reply drawn after it is shown as
  // the last status read, so the failure stays visible.
  let failedRefresh = 0;
  async function refreshSubscriptions() {
    const refresh = ++refreshes;
    if (!subscriptionList.querySelector("fieldset") && lastAccounts) {
      // A Settings view rebuilt by a save or reload has no rows yet: draw
      // the last status read while this read runs, so sign-in messages and
      // the Claude file reminder stay visible even if it is slow or stalls.
      drawAccounts(lastAccounts);
      subscriptionError.textContent = "Reading subscription status. The rows show the last status read.";
    }
    try {
      const response = await fetch("/api/providers/subscriptions", {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
      if (!response.ok) throw new Error();
      const accounts = await response.json();
      if (!subscriptions.isConnected || refresh <= drawnRefresh) return;
      drawnRefresh = refresh;
      lastAccounts = accounts;
      drawAccounts(accounts);
      subscriptionError.textContent = failedRefresh > refresh
        ? "Subscription status is unavailable. The rows show the last status read." : "";
    } catch {
      if (!subscriptions.isConnected) return;
      failedRefresh = Math.max(failedRefresh, refresh);
      // A failure newer than the drawn status is shown even while a later
      // read is still running or stalled; only a newer read that succeeds
      // clears it.
      if (refresh <= drawnRefresh) return;
      if (subscriptionList.querySelector("fieldset")) {
        // The rows drawn stay, with a note, until a read succeeds.
        subscriptionError.textContent = "Subscription status is unavailable. The rows show the last status read.";
      } else {
        subscriptionError.textContent = "Subscription status is unavailable.";
      }
    }
  }
  function drawAccounts(accounts) {
    subscriptionList.replaceChildren();
    signInControls.clear();
    for (const account of accounts) {
      const row = element("fieldset", "provider-connection");
      row.append(element("legend", "", account.provider),
        element("p", "", subscriptionStatus[account.status] || subscriptionStatus.unconfirmed),
        element("p", "subtle", account.harness + " · " + account.store));
      if (account.status !== "not-installed" && account.sign_in) {
        // Claude Code can fall back to a plaintext file when a Keychain
        // write fails (an accepted exception in ADR-0022), so say so first.
        if (account.id === "claude") row.append(element("p", "subtle", claudeFallback));
        row.append(signInControl(account));
      }
      else if (account.status !== "not-installed") {
        row.append(element("p", "subtle", "Sign in with " + account.harness + " directly. The console does not start this sign-in on this platform, because the harness may store its tokens unencrypted."));
      }
      // A file check the server keeps for an earlier Claude sign-in stays
      // on the row whatever the harness's state now, even if it was removed:
      // removing Claude Code does not remove its credential file.
      if (account.id === "claude") row.insertBefore(credentialCheck(account), row.querySelector(".sign-in-control"));
      // The outcome line is drawn whatever the harness's state now, so a
      // sign-in's outcome stays visible after the harness is removed.
      const outcome = element("p", "sign-in-message", signInOutcomes.get(account.id)?.text || "");
      outcome.setAttribute("role", "status");
      outcome.dataset.signInOutcome = account.id;
      row.append(outcome);
      subscriptionList.append(row);
      if (!signInAttempts.has(account.id)) void resumeSignIn(account);
    }
  }


  // The Codex command names the keyring store the console reads, not Codex's default store.
  const statusCommand = {claude: "claude auth status", codex: "codex -c 'cli_auth_credentials_store=\"keyring\"' login status"};
  // Re-enables each provider's current button once its sign-in ends, even
  // when the status refresh that would redraw it fails.
  const signInControls = new Map();
  signInView = {
    refresh: refreshSubscriptions,
    recheckFile: () => recheckFileCheck?.(),
    enable: (id) => signInControls.get(id)?.(),
    following: (id) => signInControls.get(id)?.(true),
    outcome: (id) => subscriptionList.isConnected
      ? [...subscriptionList.querySelectorAll("[data-sign-in-outcome]")].find((line) => line.dataset.signInOutcome === id)
      : null,
  };
  // Records a provider's sign-in message and shows it on that provider's row
  // in the Settings view on screen now, which may have been rebuilt.
  // refusal, if set, is the refused start this message reports, kept apart
  // from the text so later messages can show it again.
  function report(id, text, refresh = false, attempt = "", final = false, refusal = "") {
    // A refusal carried by a later message was caused by its attempt.
    signInOutcomes.set(id, {text, attempt, final, refused: Boolean(refusal), refusal, caused: Boolean(refusal)});
    const current = signInView;
    if (!current) return;
    const line = current.outcome(id);
    if (line) line.textContent = text;
    if (refresh) void current.refresh();
  }
  function earlierRefusal(refusal) {
    return "Your earlier request was refused (" + refusal.replace(/\.$/, "") + ").";
  }
  function outcomeText(account, state) {
    return ({
      ready: account.provider + " subscription sign-in confirmed.",
      opened: account.harness + " is open. Sign in there.",
      unconfirmed: account.harness + " finished, but a subscription sign-in was not confirmed.",
      expired: "The " + account.provider + " sign-in timed out.",
      pending: "The " + account.provider + " sign-in is still open.",
      "harness-error": account.harness + " stopped with an error before sign-in and cannot report its status. Run `" +
        (statusCommand[account.id] || account.harness) + "` in a terminal to see the cause.",
      "stop-unconfirmed": "The console could not confirm that " + account.harness +
        " stopped. Restart the console before signing in to " + account.provider + " again.",
    }[state] || "The " + account.provider + " sign-in did not complete.");
  }
  // A Claude sign-in leaves a file check on the server: read it on the row
  // now rather than only after a status refresh redraws the row.
  function recheckFile(account) {
    if (account.id === "claude") signInView?.recheckFile();
  }
  // Polls a started attempt until it ends and reports its outcome on the
  // provider's row. The caller has added the provider to signInAttempts.
  // refusal, if set, is shown before each message about this attempt.
  async function followSignIn(account, attempt, refusal = "") {
    const prefix = refusal ? refusal + " " : "";
    const headers = {Authorization: "Bearer " + token, "X-Factory-Connect-Attempt": attempt};
    try {
      const deadline = Date.now() + 320000;
      let state = "pending";
      while (state === "pending" && Date.now() < deadline) {
        await new Promise((resolve) => window.setTimeout(resolve, 1000));
        const current = await fetch("/api/providers/sign-in/" + account.id, {headers, cache: "no-store"});
        if (!current.ok) throw new Error();
        ({state} = await current.json());
      }
      signInAttempts.delete(account.id);
      if (state !== "pending" && Number(attempt) > Number(endedAttempts.get(account.id) ?? 0)) endedAttempts.set(account.id, attempt);
      signInView?.enable(account.id);
      recheckFile(account);
      // Once the attempt has ended, the refusal is reported as past.
      report(account.id, (state !== "pending" && refusal ? earlierRefusal(refusal) + " " : prefix) + outcomeText(account, state),
        true, attempt, state !== "pending", refusal);
      if (refusal && state !== "pending") signInOutcomes.get(account.id).withOutcome = true;
    } catch {
      signInAttempts.delete(account.id);
      signInView?.enable(account.id);
      report(account.id, prefix + "Could not follow the " + account.provider + " sign-in.", true, attempt, false, refusal);
      // Read the attempt itself too, in case the status refresh fails.
      void resumeSignIn(account);
    }
  }
  // The console's latest attempt for a provider, or null if it cannot be
  // read. Attempt numbers only grow, so a reply older than one this page has
  // already seen is discarded: readbacks can overlap and arrive out of order.
  async function latestSignIn(account) {
    try {
      const response = await fetch("/api/providers/sign-in/" + account.id, {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
      if (!response.ok) return null;
      const latest = await response.json();
      if (!/^\d+$/.test(latest.attempt ?? "")) return null;
      if (Number(latest.attempt) < Number(seenAttempts.get(account.id) ?? 0)) return null;
      if (latest.state === "pending" && Number(latest.attempt) <= Number(endedAttempts.get(account.id) ?? 0)) return null;
      seenAttempts.set(account.id, latest.attempt);
      if (latest.state !== "pending") endedAttempts.set(account.id, latest.attempt);
      return latest;
    } catch {
      return null;
    }
  }
  // A page that is not following a provider's latest attempt, for example
  // after a reload, asks the server for it: it follows one still open, and
  // shows the outcome of one that ended unless the row already shows it.
  async function resumeSignIn(account) {
    const latest = await latestSignIn(account);
    if (!latest || signInAttempts.has(account.id)) return;
    // An attempt found already ended, for example one another tab ran, may
    // have left a file check: read it now, not only after a status refresh.
    if (latest.state !== "pending") recheckFile(account);
    const shown = signInOutcomes.get(account.id);
    const covered = shown?.final && Number(shown.attempt || 0) >= Number(latest.attempt);
    // A row showing this attempt's outcome keeps it, even if an older
    // readback still said pending. A refused start does not hide an
    // attempt still open, which is the usual cause of the refusal.
    if (shown?.refused && !shown.withOutcome && latest.state !== "pending" && shown.attempt === latest.attempt) {
      // The attempt behind a refusal has ended, for example one another tab
      // was running: show its outcome after the refusal.
      report(account.id, earlierRefusal(shown.refusal) + " Last sign-in from this console: " + outcomeText(account, latest.state),
        true, latest.attempt, true, shown.refusal);
      signInOutcomes.get(account.id).withOutcome = true;
      return;
    }
    if (covered && (latest.state !== "pending" || !shown.refused || shown.attempt !== latest.attempt)) return;
    // A refusal this attempt did not cause, for example another console
    // holding the profile, stays shown: a delayed reply still calling the
    // attempt open does not replace it.
    if (shown?.refused && shown.withOutcome && shown.attempt === latest.attempt) return;
    if (latest.state === "pending") {
      // A refusal caused by this attempt stays in front of its messages.
      const refusal = shown?.refused && !shown.withOutcome && shown.attempt === latest.attempt ? shown.refusal : "";
      signInAttempts.add(account.id);
      signInView?.following(account.id);
      recheckFile(account);
      report(account.id, (refusal ? refusal + " " : "") + "A " + account.provider + " sign-in started earlier is still open. Finish it in the window " + account.harness + " opened.",
        true, latest.attempt, false, refusal);
      await followSignIn(account, latest.attempt, refusal);
      return;
    }
    // The status on the row may predate this outcome, so read it again.
    report(account.id, "Last sign-in from this console: " + outcomeText(account, latest.state), true, latest.attempt, true);
  }
  function signInControl(account) {
    const label = !account.verifiable ? "Open " + account.harness : (account.status === "signed-in" || account.status === "signed-in-with-credential-file") ? "Sign in again" : "Sign in with " + account.provider;
    const button = element("button", "button secondary", label);
    button.type = "button";
    // Each provider shows its own replacement warning beside its button.
    const warning = element("p", "sign-in-warning");
    warning.setAttribute("role", "status");
    const control = element("div", "sign-in-control");
    control.append(button, warning);
    // A row drawn while this provider's sign-in runs gets a working control,
    // disabled until the sign-in ends.
    if (signInAttempts.has(account.id)) {
      button.textContent = "Signing in to " + account.provider + "…";
      button.disabled = true;
    }
    // The server checks the harness again before it starts, and returns a
    // single-use confirmation when a credential could be replaced.
    function pending() {
      const held = pendingConfirmations.get(account.id);
      if (held && held.until > Date.now()) return held;
      pendingConfirmations.delete(account.id);
      return null;
    }
    function show() {
      const held = pending();
      // Only the button that displays the warning may send its confirmation.
      if (held) held.shownBy = button;
      warning.textContent = held ? held.text : "";
      if (!signInAttempts.has(account.id)) button.textContent = held ? "Replace and sign in" : label;
    }
    let expiry = 0;
    function arm() {
      window.clearTimeout(expiry);
      const held = pending();
      // The warning and button go back once the confirmation can no longer be used.
      if (held) expiry = window.setTimeout(() => { if (button.isConnected) show(); }, held.until - Date.now());
    }
    show();
    arm();
    signInControls.set(account.id, (following = false) => {
      if (following) {
        if (button.isConnected) {
          button.textContent = "Signing in to " + account.provider + "…";
          button.disabled = true;
        }
        return;
      }
      if (button.isConnected && !signInAttempts.has(account.id)) {
        button.disabled = false;
        show();
        arm();
      }
    });
    button.addEventListener("click", async () => {
      // A sign-in this page is already following, for example one resumed
      // after a reload before the row was redrawn, is not started again.
      if (signInAttempts.has(account.id)) {
        button.disabled = true;
        return;
      }
      button.disabled = true;
      const endpoint = "/api/providers/sign-in/" + account.id;
      const post = {Authorization: "Bearer " + token};
      const held = pending();
      // A confirmation stored while this button was drawn without its
      // warning, for example during a redraw, is not sent: the server warns
      // again instead.
      if (held && held.shownBy === button) post["X-Factory-Replace-Confirmation"] = held.token;
      pendingConfirmations.delete(account.id);
      window.clearTimeout(expiry);
      warning.textContent = "";
      // Held from the request on, so a redraw meanwhile does not resume the
      // attempt this request starts as well.
      signInAttempts.add(account.id);
      try {
        const response = await fetch(endpoint, {method: "POST", headers: post, cache: "no-store"});
        if (response.status === 428) {
          signInAttempts.delete(account.id);
          const {status, confirmation: issued} = await response.json();
          if (typeof issued !== "string" || !issued) throw new Error();
          const risk = {
            "signed-in": "sign " + account.harness + " out on this computer until you finish it",
            "signed-in-with-credential-file": "sign " + account.harness + " out on this computer until you finish it, and delete the credential file it keeps in its profile",
            "signed-in-other-store": "sign " + account.harness + " out on this computer until you finish it, and its effect on the existing sign-in is untested",
            "other-credential": "discard the credential " + account.harness + " uses now until you finish it",
            "other-credential-with-credential-file": "discard the credential " + account.harness + " uses now until you finish it, and delete the credential file it keeps in its profile",
            "unread-credential-file": "delete the credential file " + account.harness + " keeps in its profile",
          }[status] || "replace a credential the console could not read";
          // The server accepts the confirmation for two minutes.
          pendingConfirmations.set(account.id, {token: issued, until: Date.now() + 115000,
            text: "Starting a new " + account.provider + " sign-in can " + risk +
              ". Select the button again within two minutes to continue."});
          if (button.isConnected) {
            show();
            arm();
          }
          // A list redrawn meanwhile shows the warning on its current button
          // when the finally block below enables it.
          return;
        }
        if (!response.ok) {
          // The provider stays marked in flight until the refusal is
          // recorded, so a redraw meanwhile cannot follow the attempt
          // without it.
          const refusal = response.status === 409 || response.status === 503
            ? (await response.text()).trim() : "";
          // The server names its attempt when it refused; the refusal is
          // recorded against that one, so only a later attempt replaces it.
          const refusedAt = response.headers.get("X-Factory-Latest-Attempt");
          const current = /^\d+$/.test(refusedAt ?? "") ? refusedAt : null;
          const refused = response.status === 409 || response.status === 503
            ? refusal || (response.status === 409
              ? "A " + account.provider + " sign-in is already open."
              : "Could not start the " + account.harness + " sign-in.")
            : "Could not start the " + account.harness + " sign-in.";
          const refusedAttempt = current ?? seenAttempts.get(account.id) ?? "";
          // Only a refusal the server says the named attempt caused is
          // followed by that attempt's outcome. Another, for example when
          // another console holds the profile, stays as it is until a later
          // attempt replaces it. An outcome the row already shows is not
          // added again; one that ended while this reply was read, but was
          // not shown, is added after the refusal.
          const caused = current !== null && response.headers.get("X-Factory-Refused-By-Attempt") === current;
          const prior = signInOutcomes.get(account.id);
          const outcomeShown = Boolean(refusedAttempt) && prior?.final && (!prior.refused || prior.caused && prior.withOutcome)
            && Number(prior.attempt || 0) >= Number(refusedAttempt);
          report(account.id, refused, false, refusedAttempt, true, refused);
          signInOutcomes.get(account.id).caused = caused;
          if (!caused || outcomeShown) signInOutcomes.get(account.id).withOutcome = true;
          signInAttempts.delete(account.id);
          // An attempt still open, for example one started in another tab,
          // or a later one, is followed or shown here.
          void resumeSignIn(account);
          return;
        }
        const attempt = response.headers.get("X-Factory-Connect-Attempt");
        if (!/^\d+$/.test(attempt ?? "")) throw new Error();
        seenAttempts.set(account.id, attempt);
        button.textContent = "Signing in to " + account.provider + "…";
        report(account.id, "Finish signing in to " + account.provider + " in the window " + account.harness + " opened.",
          // Show the server's file check for this sign-in on the row.
          account.id === "claude", attempt);
        recheckFile(account);
        await followSignIn(account, attempt);
      } catch {
        // If the request failed before its reply arrived, the server may
        // still have started the sign-in: redraw the rows so they read its
        // status, any file check it left, and the attempt itself.
        signInAttempts.delete(account.id);
        report(account.id, "Could not follow the " + account.provider + " sign-in.", true);
        // Read the attempt itself too, in case the status refresh fails.
        void resumeSignIn(account);
        recheckFile(account);
      } finally {
        if (!signInAttempts.has(account.id)) {
          if (button.isConnected) {
            button.disabled = false;
            show();
          } else if (signInView) {
            // The list was redrawn while the request ran, with this
            // provider's button disabled: enable the current one, which also
            // shows any warning, without waiting on a status refresh.
            signInView.enable(account.id);
          }
        }
      }
    });
    return control;
  }
  void refreshSubscriptions();

  function renderConnections(checkOnLoad = false) {
    list.replaceChildren();
    for (const connection of draft.connections) {
      const row = element("fieldset", "provider-connection");
      row.append(element("legend", "", connection.id || "New connection"));
      const id = element("input");
      id.value = connection.id;
      id.required = true;
      id.maxLength = 32;
      id.pattern = "[a-z][a-z0-9\\-]{0,31}";
      id.readOnly = Boolean(settings.config.connections.find((entry) => entry.id === connection.id));
      id.addEventListener("input", () => { connection.id = id.value; });
      const routeSelect = element("select");
      for (const route of routes) routeSelect.add(new Option(route.provider + " · " + route.model, route.id));
      routeSelect.value = connection.route_id;
      const routeSummary = element("p", "subtle");
      const describe = () => {
        const route = routes.find((entry) => entry.id === routeSelect.value);
        routeSummary.textContent = route.harness + " · " + route.transport + " · " + route.authentication + " · " + route.qualification;
        connection.route_id = route.id;
        if (route.credential_ref) connection.credential_ref = route.credential_ref;
        else delete connection.credential_ref;
      };
      routeSelect.addEventListener("change", describe);
      describe();
      const enabled = element("input");
      enabled.type = "checkbox";
      enabled.checked = connection.enabled;
      enabled.addEventListener("change", () => { connection.enabled = enabled.checked; });
      const active = element("label", "switch-row");
      active.append(element("span", "", "Enabled in settings"), enabled);
      row.append(settingsField("Connection ID", id), settingsField("Model route", routeSelect), routeSummary, active);
      const saved = settings.config.connections.find((entry) => entry.id === connection.id);
      if (saved) row.append(readinessControl(saved, settings.revision, checkOnLoad));
      list.append(row);
    }
  }

  const repositories = element("div", "provider-repositories");
  for (const repository of draft.repositories) {
    const allowed = element("select");
    allowed.add(new Option("No selection", ""));
    for (const id of repository.allowed) allowed.add(new Option(id, id));
    allowed.value = repository.selection || "";
    allowed.addEventListener("change", () => { repository.selection = allowed.value; });
    const label = repository.scope.project_id + " / " + repository.scope.repository_id + " / " + repository.scope.source_id;
    repositories.append(settingsField(label, allowed));
  }
  renderConnections(true);
  const releases = element("section", "provider-repositories");
  releases.append(element("h3", "", "Releases & reviews"),
    element("p", "", "Save the release process you want for each repository. GitHub branch protection and review gates are managed separately. Preview cuts require an operator."));
  const trials = element("fieldset", "provider-connection");
  const trialOption = element("label", "switch-row");
  const trialText = element("span");
  trialText.append(element("strong", "", "Enable Git SHA-256 compatibility trials"),
    element("small", "", "Use SHA-256 for the second pair of release tests. Otherwise all four use SHA-1."));
  const includeSHA256 = Object.assign(element("input"), {
    type: "checkbox", checked: draft.include_git_sha256_trials === true,
  });
  includeSHA256.addEventListener("change", () => {
    draft.include_git_sha256_trials = includeSHA256.checked;
  });
  trialOption.append(trialText, includeSHA256);
  trials.append(element("legend", "", "Release testing"), trialOption);
  releases.append(trials);
  if (!draft.repositories.length) releases.append(element("p", "", "Add a repository scope through the CLI to set its release preferences."));
  for (const repository of draft.repositories) {
    const matchesScope = ({scope}) => scope.project_id === repository.scope.project_id &&
      scope.repository_id === repository.scope.repository_id && scope.source_id === repository.scope.source_id;
    releases.append(releaseEditor(repository, calendars.find(matchesScope), proposals.find(matchesScope), settings.revision));
  }
  const policySignatures = policyApprovalPreview(form, releases, settings, draft);
  const buttons = element("div", "provider-buttons");
  buttons.append(reload, save);
  const connections = element("section", "provider-list");
  connections.append(element("h3", "", "Provider connections"), list, add);
  if (canConnect && openAIRoute) {
    const keyButtons = element("div", "provider-buttons");
    keyButtons.append(connect, replaceKey, removeKey);
    connections.append(keyButtons);
  }
  if (draft.repositories.length) {
    connections.append(element("h4", "", "Repository model selection"), repositories);
  }
  const funding = fundingPanel(draft, view);
  const apply = element("button", "button primary", "Save & apply limits");
  apply.type = "submit";
  buttons.append(apply);
  if (view.budget_status) funding.panel.append(
    element("p", "", "Applying replaces the active installation limits. Saving alone holds new managed paid launches until the broker confirms a match."));
  const changed = () => {
    draft.budget = funding.policy;
    const status = funding.panel.querySelector(".funding-status");
    status.textContent = "Unsaved changes";
  };
  funding.panel.addEventListener("input", e => { if (e.target.matches("input")) changed(); });
  funding.panel.addEventListener("click", e => { if (e.target.closest("button[type=button]")) changed(); });
  const involvement = involvementPanel(draft, settings.revision, view.budget_status);
  settingsTabs(target, form, [["Connections", connections], ["Subscriptions", subscriptions],
    ["Funding & budget", funding.panel], ["Releases & reviews", releases], ["Human involvement", involvement.panel]], index => {
      if (index === 4) involvement.draw();
      apply.hidden = index !== 2 || !view.budget_status;
      save.textContent = index === 4 ? "Save preferences" : index === 2 && view.budget_status ? "Save draft" : "Save settings";
      save.className = apply.hidden ? "button primary" : "button secondary";
    });
  form.append(buttons, update);
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const activating = event.submitter === apply && !apply.hidden;
    if (save.disabled) return;
    if (target.dataset.tab === "2") draft.budget = funding.policy;
    apply.disabled = true;
    save.disabled = true;
    reload.disabled = true;
    update.textContent = "Saving factory settings…";
    try {
      const response = await fetch("/api/providers", {
        method: "PUT", headers: {Authorization: "Bearer " + token, "Content-Type": "application/json"},
        body: JSON.stringify({revision: settings.revision, config: draft,
          budget_revision: activating ? view.budget_status.revision : undefined,
          policy_approvals: policySignatures.filter(({signature}) => signature.value.trim())
            .map(({scope, signature}) => ({scope, signature: signature.value.trim()}))}),
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "The settings could not be saved.");
      const saved = await response.json();
      drawProviderEditor(target, saved);
      target.querySelector(".provider-message").textContent = saved.settings.config.budget && !saved.budget_active
        ? "Settings saved. Limits are unconfirmed. New managed paid launches are held. Reload to check the broker."
        : activating ? "Limits saved and applied." : "Factory settings saved.";
    } catch (error) {
      update.textContent = error.message;
    } finally {
      apply.disabled = false;
      save.disabled = false;
      reload.disabled = false;
    }
  });
  target.replaceChildren(form);
}

async function refreshProviders() {
  const target = byID("provider-settings");
  if (!token) {
    target.textContent = "Connect with the terminal access code to read provider settings.";
    return;
  }
  try {
    const response = await fetch("/api/providers", {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
    if (!response.ok) throw new Error("Provider settings are unavailable.");
    drawProviderEditor(target, await response.json());
    target.dataset.loaded = "true";
  } catch {
    if (!target.dataset.loaded) target.textContent = "Factory settings are unavailable.";
    else {
      const message = target.querySelector(".provider-message");
      if (message) message.textContent = "Factory settings could not be reloaded.";
    }
  }
}

const reviewStates = {
  passed: ["Passed", "green"], failed: ["Failed", "red"], stopped: ["Stopped", "red"],
  unconfirmed: ["Unconfirmed", "amber"], unavailable: ["Unavailable", ""],
  not_run: ["Not run", "amber"], skipped: ["Skipped", "amber"], pending: ["Pending", "blue"],
};
const reviewDecisions = {
  hold: "Hold for evidence", awaiting_owner_review: "Awaiting owner decision",
  local_handoff_recorded: "Local handoff recorded",
  service_handoff_pending: "Service handoff pending",
  service_handoff_unconfirmed: "Service handoff unconfirmed",
  owner_approved_handoff_pending: "Owner approved · handoff pending",
  owner_approved_handoff_unconfirmed: "Owner approved · handoff unconfirmed",
};

function checkEvidenceReference(check) {
  const digest = check.evidence_sha256;
  if (typeof digest !== "string" || !/^[a-f0-9]{64}$/.test(digest)) return null;
  const reference = element("details", "check-reference");
  reference.append(element("summary", "", "Evidence digest"), element("code", "", digest));
  if (check.status === "passed" && check.service_principal &&
      typeof check.settings_revision === "string" && /^[0-9a-f]{64}$/.test(check.settings_revision)) {
    reference.append(element("span", "", "Settings revision"), element("code", "", check.settings_revision));
  }
  return reference;
}

function recordedOwnerActions(checks) {
  const labels = {answer_clarification: "Clarification answered", approve_handoff: "Handoff approved"};
  const actions = new Map();
  for (const check of checks) {
    const kind = check.owner_action;
    if (check.service_principal || check.settings_revision ||
        typeof kind !== "string" || !Object.hasOwn(labels, kind) || check.status !== "passed" ||
        typeof check.evidence_sha256 !== "string" || !/^[0-9a-f]{64}$/.test(check.evidence_sha256)) continue;
    if (actions.has(kind)) return [];
    actions.set(kind, labels[kind]);
  }
  return [...actions.values()];
}

function matchesReviewSnapshot(run, report, previous) {
  if (report.candidate_revision !== run.candidate_revision ||
      (run.build_attempt != null && report.attempt !== run.build_attempt)) return false;
  const diff = report.diff;
  if (diff.access === "review-source" || diff.access === "retained-handoff") {
    if (!/^[a-f0-9]{64}$/.test(diff.review_evidence_sha256)) return false;
    if (run.original_bundle_sha256) {
      // The redacted original handoff carries the bundle and artifact digests,
      // but no review digest. Pin both and bind the diff to the first report.
      if (diff.access !== "retained-handoff" || diff.bundle_sha256 !== run.original_bundle_sha256) return false;
    } else if (diff.review_evidence_sha256 !== run.evidence_sha256) return false;
    if (diff.access === "retained-handoff" && (!run.artifact_sha256 ||
        report.handoff_evidence_sha256 !== run.artifact_sha256)) return false;
  }
  // An open review can become a retained handoff on the same Git commit.
  // Never put a new proof under an earlier decision or attempt.
  const facts = value => JSON.stringify(value.checks?.map(check =>
    [check.name, check.status, check.required_for_local_handoff, check.evidence_sha256, check.owner_action,
      check.service_principal, check.settings_revision]));
  return !previous || (facts(previous) === facts(report) && previous.attempt === report.attempt && previous.decision === report.decision &&
    previous.diff.access === diff.access && previous.diff.file === diff.file &&
    previous.diff.bundle_sha256 === diff.bundle_sha256 &&
    previous.diff.review_evidence_sha256 === diff.review_evidence_sha256);
}

function candidateReview(run, source, signal) {
  const panel = element("section", "review-evidence");
  panel.setAttribute("aria-label", "Reviewer report");
  const heading = element("div", "evidence-heading");
  const load = element("button", "button secondary", "Load report");
  load.type = "button";
  heading.append(element("h3", "", "Reviewer report"), load);
  const feedback = element("p", "evidence-feedback", "See the recorded checks and inspect the verified diff when available.");
  feedback.setAttribute("role", "status");
  const results = element("div", "evidence-results");
  panel.append(heading, feedback, results);

  async function read(previous) {
    const evidence = previous?.diff.review_evidence_sha256;
    const query = new URLSearchParams({source: source.id, request: run.request_sha256, run: run.run.run_id,
      candidate: run.candidate_revision || ""});
    if (evidence) query.set("evidence", evidence);
    const response = await fetch("/api/work/review?" + query, {
      headers: {Authorization: "Bearer " + token}, cache: "no-store", signal,
    });
    if (response.status === 404 || response.status === 409 || response.status === 429) {
      throw new Error((await response.text()).trim());
    }
    if (!response.ok) throw new Error("The local console could not read the report.");
    const report = await response.json();
    if (!matchesReviewSnapshot(run, report, previous)) {
      throw new Error("The review changed. Refresh the run list and reopen this candidate.");
    }
    return report;
  }

  load.addEventListener("click", async () => {
    load.disabled = true;
    results.replaceChildren();
    feedback.textContent = "Checking the exact candidate and retained evidence…";
    try {
      const report = await read();
      if (signal.aborted) return;
      feedback.textContent = [reviewDecisions[report.decision] || "Review status unavailable",
        report.attempt && "Attempt " + report.attempt].filter(Boolean).join(" · ");
      load.textContent = "Refresh report";
      const checks = element("ul", "evidence-checks");
      for (const check of report.checks) {
        const [label, tone] = Object.hasOwn(reviewStates, check.status) ? reviewStates[check.status] : reviewStates.unconfirmed;
        const row = element("li", "evidence-check");
        const summary = element("div", "evidence-check-title");
        summary.append(element("strong", "", check.name), element("span", "badge " + tone, label));
        row.append(summary, element("p", "", check.detail));
        const reference = checkEvidenceReference(check);
        if (reference) row.append(reference);
        checks.append(row);
      }
      results.append(checks);
      const actions = recordedOwnerActions(report.checks);
      const activity = actions.length ? "Owner records · " + actions.join(" · ") : "No verified owner actions in this report";
      results.append(element("p", "evidence-feedback", activity + ". Total human interventions unknown."));

      if (!["review-source", "retained-handoff"].includes(report.diff.access)) return;
      const diff = element("div", "candidate-diff");
      const title = element("div", "evidence-heading");
      const open = element("button", "button secondary", "View verified diff");
      open.type = "button";
      title.append(element("code", "", report.diff.file), open);
      const message = element("p", "evidence-feedback");
      message.setAttribute("role", "status");
      const patch = element("pre", "diff-source");
      patch.tabIndex = 0;
      patch.hidden = true;
      patch.setAttribute("aria-label", "Verified unified diff");
      diff.append(title, message, patch);
      results.append(diff);
      open.addEventListener("click", async () => {
        if (!patch.hidden) {
          patch.hidden = true;
          patch.replaceChildren();
          open.textContent = "View verified diff";
          open.setAttribute("aria-expanded", "false");
          message.textContent = "";
          return;
        }
        open.disabled = true;
        message.textContent = "Rechecking source access…";
        try {
          const sourceReport = await read(report);
          if (signal.aborted || !diff.isConnected) return;
          if (!sourceReport.unified_diff) throw new Error("The exact diff is unavailable.");
          const lines = document.createDocumentFragment();
          for (const line of sourceReport.unified_diff.replace(/\n$/, "").split("\n")) {
            lines.append(element("span", line.startsWith("+") ? "diff-add" : line.startsWith("-") ? "diff-remove" :
              line.startsWith("@") ? "diff-hunk" : "", line + "\n"));
          }
          patch.replaceChildren(lines);
          patch.hidden = false;
          open.textContent = "Hide diff";
          open.setAttribute("aria-expanded", "true");
          message.textContent = sourceReport.unified_diff_escaped ? "Control characters are displayed as escapes." : "Verified source read back.";
        } catch (error) {
          if (!signal.aborted) message.textContent = error.message;
        } finally {
          open.disabled = false;
        }
      });
      open.setAttribute("aria-expanded", "false");
    } catch (error) {
      if (!signal.aborted) feedback.textContent = error.message;
    } finally {
      load.disabled = false;
    }
  });
  return panel;
}

let detailRequest;

function deliveryPreview(run, source, signal) {
  const panel = element("section", "review-evidence");
  panel.setAttribute("aria-label", "Delivery preview");
  const header = element("div", "evidence-heading");
  const load = element("button", "button secondary", "Load preview");
  load.type = "button";
  header.append(element("h3", "", "Delivery preview"), load);
  const status = element("p", "evidence-feedback");
  status.setAttribute("role", "status");
  panel.append(header, status);
  const detail = element("div");
  panel.append(detail);
  const actions = {
    review_exact_launch_plan: "Review the exact launch plan",
    review_saved_launch_request: "Review the saved launch request",
    review_stored_launch_grant: "Review the stored launch grant",
    inspect_dispatch_state_before_any_new_approval: "Inspect dispatch state before any new approval",
    inspect_private_plan: "Inspect the private plan",
    inspect_saved_launch_request: "Inspect the saved launch request",
    inspect_current_owner_status: "Inspect current owner status",
  };
  const effects = {
    private_snapshot_only: "Private candidate snapshot",
    separate_publication_approval: "Separate publication approval required",
    denied: "Denied",
    unconfirmed: "Unconfirmed",
  };
  const quoteStates = {
    reviewed_one_call_quote: "Reviewed quote · spending authorization not checked",
    preview_only_quote: "Estimate only · cannot authorize spending",
    quote_outside_window: "Outside the valid spending window",
    running_request_unconfirmed: "Running request unconfirmed",
    synthetic_no_provider_spend: "Synthetic route · no provider charge",
  };
  load.addEventListener("click", async () => {
    load.disabled = true;
    detail.replaceChildren();
    status.textContent = "Checking the exact run and its delivery records…";
    try {
      const query = new URLSearchParams({source: source.id, request: run.request_sha256, run: run.run.run_id});
      const response = await fetch("/api/work/preview?" + query, {
        headers: {Authorization: "Bearer " + token}, cache: "no-store", signal,
      });
      if (!response.ok) throw new Error((await response.text()).trim() || "Delivery preview is unavailable.");
      const report = await response.json();
      if (signal.aborted) return;
      if (report.manifest_sha256 !== run.request_sha256 || report.run?.run_id !== run.run.run_id ||
          ["project_id", "repository_id", "source_id"].some(key => report.scope?.[key] !== source.scope?.[key])) {
        throw new Error("The delivery preview describes a different run or repository.");
      }
      const spend = report.spend;
      const ceiling = spend.one_call_ceiling_micro_usd;
      let quote;
      const hasQuote = spend.state === "preview_only_quote" || spend.state === "reviewed_one_call_quote";
      if (hasQuote && Number.isSafeInteger(ceiling) && ceiling >= 0) {
        const exact = BigInt(ceiling);
        quote = "$" + String(exact / 1000000n) + "." + String(exact % 1000000n).padStart(6, "0");
      }
      const quoteStatus = Object.hasOwn(quoteStates, spend.state) ? quoteStates[spend.state] : "Quote unavailable";
      const expiry = [spend.quote_expires_at, spend.terms_expires_at, report.launch_deadline]
        .map(value => Date.parse(value)).filter(Number.isFinite);
      const builder = report.builder;
      const writes = report.allowed_effects;
      const fields = [
        ["Next decision", actions[report.next_human_decision] || "Inspect current owner status"],
        ["Harness", builder.harness === "codex" ? "Codex " + builder.harness_version : "Unconfirmed"],
        ["Model", builder.model], ["Route", taskLabel(builder.route)],
        ["One-call spending ceiling", quote ? quote + " · " + quoteStatus : quoteStatus],
        ["Launch deadline", report.launch_deadline && formattedDate(report.launch_deadline)],
        ["Quote window ends", quote && expiry.length > 0 && formattedDate(Math.min(...expiry))],
        ["Spend balance", "Not inspected"], ["Dispatch readiness", "Not inspected"],
        ["Candidate file", writes.candidate_file], ["Candidate write", effects[writes.candidate_write]],
        ["Source checkout write", effects[writes.source_checkout_write]], ["GitHub write", effects[writes.github_write]],
        ["Task source write", effects[writes.task_source_write]],
      ];
      const list = element("dl", "preview-facts");
      for (const [label, value] of fields) {
        if (!value) continue;
        const row = element("div");
        row.append(element("dt", "", label), element("dd", "", value));
        list.append(row);
      }
      detail.append(list);
      if (report.required_local_checks.length) {
        const checks = element("ul", "evidence-checks preview-checks");
        for (const check of report.required_local_checks) checks.append(element("li", "evidence-check", check.name));
        detail.append(element("h4", "preview-check-heading", "Required local checks"), checks);
      }
      status.textContent = "Preview of the enrolled run · Checked " + formattedDate(Date.now());
      load.textContent = "Refresh preview";
    } catch (error) {
      if (!signal.aborted) status.textContent = error.message;
    } finally {
      load.disabled = false;
    }
  });
  return panel;
}

async function readRunEvidence(run, source, signal) {
  const query = new URLSearchParams({source: source.id, request: run.request_sha256,
    run: run.run.run_id, artifact: run.artifact_sha256});
  const response = await fetch("/api/work/export?" + query, {
    headers: {Authorization: "Bearer " + token}, cache: "no-store", signal,
  });
  const body = await response.text();
  if (signal.aborted) return;
  if (!response.ok) throw new Error(body.trim() || "Evidence is unavailable.");
  const report = JSON.parse(body);
  if (report.evidence_sha256 !== run.artifact_sha256 || report.run?.run_id !== run.run.run_id ||
      report.run?.workflow_id !== run.run.workflow_id || report.state !== "SUCCEEDED" ||
      ["project_id", "repository_id", "source_id"].some(key => report.scope?.[key] !== source.scope?.[key])) {
    throw new Error("The export describes a different run or repository.");
  }
  return {body, report};
}

function evidenceDownload(run, source, signal) {
  const demo = session.data.mode === "demo";
  const actions = element("div", "evidence-heading");
  const download = element("button", "button secondary", demo ? "Download sample evidence" : "Download redacted evidence");
  download.type = "button";
  const feedback = element("p", "evidence-feedback");
  feedback.setAttribute("role", "status");
  actions.append(download, feedback);
  download.addEventListener("click", async () => {
    download.disabled = true;
    feedback.textContent = "Checking retained evidence…";
    try {
      const evidence = await readRunEvidence(run, source, signal);
      if (!evidence || signal.aborted) return;
      const url = URL.createObjectURL(new Blob([evidence.body], {type: "application/json"}));
      const link = document.createElement("a");
      link.href = url;
      link.download = demo ? "factory-demo-evidence.json" : "factory-evidence.json";
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      feedback.textContent = "Evidence download requested.";
    } catch (error) {
      if (!signal.aborted) feedback.textContent = error.message;
    } finally {
      download.disabled = false;
    }
  });
  return actions;
}

// A detail dialog may outlive its queue entry. A later read or clock change
// can withdraw suggestions, but only reopening a current row can restore them.
function watchDecision(source, run, signal, hold) {
  const cancellation = ["queued", "running"].includes(run.state) && run.permitted_next_actions?.includes("cancel");
  if (session.data?.mode === "demo" || (!cancellation && !["waiting-for-review", "waiting-for-input"].includes(run.state))) return;
  const action = cancellation ? "Cancellation" : "Decision";
  const deadline = Date.parse(run.deadline);
  const expected = decisionSnapshot(run);
  let timer;
  function stop() {
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", check);
    if (session.recheckDecision === check) session.recheckDecision = null;
  }
  function check() {
    clearTimeout(timer);
    if (signal.aborted) return stop();
    const now = Date.now();
    const remaining = deadline - now;
    const reason = decisionHold(run, now, action);
    if (reason) {
      stop();
      hold(reason);
      return;
    }
    const sources = session.data?.sources || [];
    const current = groupedRuns(sources.flatMap(item => item.runs.map(row => ({source: item, run: row}))))
      .find(entry => entry.sources.some(item => item.id === source.id && !item.error &&
        item.enrollment_id === source.enrollment_id) && decisionSnapshot(entry.run) === expected);
    if (session.error || !source.enrollment_id || !current || current.conflict) {
      stop();
      hold(action + " no longer confirmed");
      return;
    }
    timer = setTimeout(check, Math.min(remaining, 60000));
  }
  session.recheckDecision = check;
  signal.addEventListener("abort", stop, {once: true});
  document.addEventListener("visibilitychange", check);
  check();
}

function originalHandoff(run, source, signal) {
  const prior = run.original_handoff;
  const section = element("section", "review-evidence");
  section.setAttribute("aria-label", "Original handoff");
  const heading = element("div", "evidence-heading");
  heading.append(element("h3", "", "Original handoff"));
  const feedback = element("p", "evidence-feedback");
  feedback.setAttribute("role", "status");
  const identity = element("p", "evidence-feedback");
  identity.append("Child run ", element("code", "", prior.run.run_id));
  section.append(heading, identity, feedback);
  if (!session.data?.evidence_requests?.includes(run.request_sha256)) {
    feedback.textContent = "Start the console with this task’s evidence manifest to open the original handoff.";
    return section;
  }
  const open = element("button", "button secondary", "Open original run");
  open.type = "button";
  heading.append(open);
  open.addEventListener("click", async () => {
    open.disabled = true;
    feedback.textContent = "Verifying the original handoff…";
    const original = {run: prior.run, artifact_sha256: prior.artifact_sha256, request_sha256: run.request_sha256,
      task_id: run.task_id, submission_id: run.submission_id, issued_at: run.issued_at};
    try {
      const evidence = await readRunEvidence(original, source, signal);
      if (!evidence || signal.aborted) return;
      const report = evidence.report;
      if (report.kind !== "delivery" || report.original_run || !report.delivery?.candidate_revision ||
          !/^[a-f0-9]{64}$/.test(report.delivery.recorded_bundle_sha256)) {
        throw new Error("The retained record could not confirm the original handoff.");
      }
      showDetail({source, run: {...original, state: "handed-off", candidate_revision: report.delivery.candidate_revision,
        original_bundle_sha256: report.delivery.recorded_bundle_sha256,
        reason: "The owner socket verified the retained handoff."}}, {run, source});
    } catch (error) {
      if (!signal.aborted) feedback.textContent = error.message;
    } finally {
      open.disabled = false;
    }
  });
  return section;
}

function attemptSpendFields(run) {
  if (!run.delivery_stage) return [];
  const observation = attemptObservation(run);
  if (!observation) {
    return [["Builder spending", "Unknown · no confirmed broker record for this attempt"]];
  }
  return [
    ["One-call ceiling", dollars(observation.one_call_ceiling_micro_usd)],
    ["Reserved for this attempt", dollars(observation.reserved_micro_usd)],
    ["Budget remaining under applicable limits", dollars(observation.remaining_micro_usd)],
    ["Broker observation", formattedDate(observation.observed_at)],
    ["Actual provider charge", "Unknown · the broker records reservations only"],
  ];
}

function attemptObservation(run) {
  return run.builder_launch_sha256 && run.spend?.launch_sha256 === run.builder_launch_sha256 ? run.spend : null;
}

function dollars(value) {
  if (!Number.isSafeInteger(value) || value < 0) return "Unknown";
  const amount = BigInt(value);
  return "$" + (amount / 1000000n) + "." + String(amount % 1000000n).padStart(6, "0");
}

function showDetail({run, source}, repair = null) {
  detailRequest?.abort();
  detailRequest = new AbortController();
  const content = byID("detail-content");
  const evidence = [
    ["Candidate revision", run.candidate_revision], ["Evidence digest", run.evidence_sha256],
    ["Artifact digest", run.artifact_sha256], ["Clarification digest", run.question_sha256],
  ].filter(([, value]) => value);
  const fields = [
    ["Project", source.scope?.project_id], ["Repository", repoLabel(source)], ["Task ID", run.task_id],
    ["Task source", source.scope?.source_id],
    ["Submission", run.submission_id], ["Child run ID", run.run?.run_id], ["Workflow ID", run.run?.workflow_id],
    ["Submitted", formattedDate(run.issued_at)], ["Decision or run deadline", run.deadline && (Number.isFinite(Date.parse(run.deadline)) ? formattedDate(run.deadline) : "Unconfirmed")],
    ["Request digest", run.request_sha256],
    ...attemptSpendFields(run),
  ];
  const list = element("dl");
  for (const [label, value] of fields) {
    if (!value) continue;
    const row = element("div");
    row.append(element("dt", "", label), element("dd", "", value));
    list.append(row);
  }
  const heading = element("h2", "", taskLabel(run.task_id));
  heading.id = "detail-title";
  content.replaceChildren(status(run.state), heading, element("p", "detail-scope", repoContext(source)),
    element("p", "", run.reason));
  if (run.delivery_stage) {
    const details = [taskLabel(run.delivery_stage), "Build " + run.build_attempt];
    if (Number.isInteger(run.further_builds)) details.push("Further builds under limit · " + run.further_builds);
    if (run.verification) details.push("Verification · " + taskLabel(run.verification.replaceAll("_", "-")));
    content.append(element("p", "detail-scope", details.join(" | ")),
      element("p", "", "Inspect with factory operator status using this run ID and the original manifest. Build limits do not authorize a retry."));
  }
  if (repair) {
    const back = element("button", "button secondary", "Back to corrective run");
    back.type = "button";
    back.addEventListener("click", () => showDetail(repair));
    content.append(back);
  }
  if (run.original_handoff) content.append(originalHandoff(run, source, detailRequest.signal));
  if (!repair && run.run?.run_id && session.data?.preview_requests?.includes(run.request_sha256)) {
    content.append(deliveryPreview(run, source, detailRequest.signal));
  }
  if (run.run?.run_id && (run.candidate_revision || run.state === "failed") &&
      (session.data?.mode !== "demo" || run.candidate_revision)) {
    content.append(candidateReview(run, source, detailRequest.signal));
  }
  if (finishedStates.has(run.state) && run.run?.run_id && run.artifact_sha256 &&
      session.data?.evidence_requests?.includes(run.request_sha256)) {
    content.append(evidenceDownload(run, source, detailRequest.signal));
  }
  if (run.permitted_next_actions?.length) {
    const tags = element("div", "action-tags");
    tags.append(...run.permitted_next_actions.map((action) => element("span", "", taskLabel(action))));
    const title = element("h3", "", "Permitted actions at last readback");
    const help = element("p", "", "Use the factory CLI with the original manifest and child run ID for an operator action.");
    help.setAttribute("role", "status");
    content.append(title, tags, help);
    watchDecision(source, run, detailRequest.signal, reason => {
      title.textContent = reason;
      tags.remove();
      help.textContent = "Refresh the run list and reopen this run before acting. The evidence shown is historical.";
    });
  }
  if (evidence.length) {
    const refs = element("dl", "evidence-list");
    const feedback = element("p", "copy-feedback");
    feedback.setAttribute("role", "status");
    for (const [label, value] of evidence) {
      const row = element("div");
      const definition = element("dd");
      definition.append(element("code", "", value));
      const copy = element("button", "button secondary", "Copy");
      copy.type = "button";
      copy.setAttribute("aria-label", "Copy " + label.toLowerCase());
      copy.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(value);
          feedback.textContent = label + " copied.";
        } catch {
          feedback.textContent = "Select and copy the value directly.";
        }
      });
      definition.append(copy);
      row.append(element("dt", "", label), definition);
      refs.append(row);
    }
    content.append(element("h3", "", "Candidate evidence"), refs, feedback);
  }
  content.append(element("h3", "", "Run identity"), list);
  if (!byID("detail").open) byID("detail").showModal();
  byID("close-detail").focus();
}
byID("detail").addEventListener("close", () => {
  if (!byID("detail").open) {
    detailRequest?.abort();
    byID("detail-content").replaceChildren();
  }
});
byID("close-detail").addEventListener("click", () => byID("detail").close());

function render() {
  session.recheckDecision?.();
  const attention = [];
  const sources = session.data?.sources || [];
  const scopedSources = selectedSources();
  const ready = scopedSources.some((source) => source.scope);
  const connected = sources.some((source) => source.scope);
  const incomplete = Boolean(session.error) || scopedSources.some((source) => source.error || source.continuation);
  const values = collectedRuns();
  const unavailable = sources.filter((source) => source.error).length;
  const demo = session.data?.mode === "demo";
  if (session.error) attention.push(session.error);
  if (unavailable) attention.push(unavailable + " of " + sources.length + " connections supplied incomplete data.");
  if (scopedSources.some((source) => source.continuation && source.runs.length < maxHistoryRows)) attention.push("More history is available in Runs and Review queue.");
  if (scopedSources.some((source) => source.continuation && source.runs.length >= maxHistoryRows)) attention.push("The browser history limit was reached. Use the CLI for additional runs.");
  if (session.historyExpanded && byID("auto-refresh").checked) attention.push("Auto-refresh pauses while browsing additional history.");
  if (demo) attention.push("Demo data. These runs are examples.");
  const notice = byID("notice");
  notice.hidden = !attention.length;
  notice.textContent = attention.join(" ");
  const connection = byID("connection");
  const label = session.error ? "Readback unavailable" : demo ? "Demo mode" : unavailable ?
    (connected ? "Partial readback" : "Disconnected") : connected ? "Live readback" : session.data ? "No run sources" : "Connecting";
  connection.dataset.tone = session.error || unavailable ? "warn" : demo ? "demo" : connected ? "good" : "";
  connection.querySelector("b").textContent = label;
  byID("mode-label").textContent = demo ? "Sample workspace" : "Operator access";
  byID("snapshot-label").textContent = session.refreshed ? "Last readback " + formattedDate(session.refreshed) : "Read-only operator view";
  renderOverview(values, ready);
  updateRepositorySelectors(sources);
  renderRuns(values);
  renderHistoryControls(scopedSources);
  renderReviews(values, ready, incomplete);
  renderSettings();
}

function startupNoticeControl() {
  const panel = byID("startup-notice");
  const details = byID("startup-notice-details");
  const reason = byID("startup-notice-reason");
  const context = byID("startup-notice-context");
  const acknowledge = byID("startup-notice-ack");
  const feedback = byID("startup-notice-feedback");
  const reasons = {
    trial_merged: "Merged",
    trial_ci_hold: "A required check failed or was skipped. Inspect its recorded result before planning another run.",
    trial_interrupted: "The controller exited before confirming a merge. Check GitHub before taking further action.",
    trial_uncertain: "A write may have reached GitHub. Reconcile its outcome before any new attempt.",
    trial_paused: "The controller exited while paused. This run cannot resume.",
    trial_stopped: "The operator stopped this run. Completed writes remain recorded.",
    trial_denied: "The operator denied this request. The run has ended.",
    preflight_unavailable: "Startup checks stopped. Check the service and network connection.",
    authority_unconfirmed: "The factory could not verify permission to start. Check the grant and settings.",
  };
  const digest = /^[0-9a-f]{64}$/;
  const repository = /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/;
  const announced = new Set();
  let current = null;
  let busy = false;
  let stale = false;

  function say(message) {
    if (feedback.textContent !== message) feedback.textContent = message;
  }

  function evidenceLinks(panel, trial) {
    const refs = trial?.references || trial?.ci_hold;
    panel.hidden = !refs;
    if (!refs) return;
    const repo = refs.repository;
    const root = "https://github.com/" + repo.owner + "/" + repo.name;
    const pr = root + "/pull/" + trial.pull;
    const link = (label, href) => {
      const a = element("a", "", label);
      a.href = href;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
      return a;
    };
    const actions = element("div", "publication-actions");
    actions.append(link("Issue #" + trial.issue, root + "/issues/" + trial.issue),
      link("Exact diff", root + "/compare/" + trial.base + "..." + trial.head));
    if (trial.references) actions.append(link("Code review", pr + "#issuecomment-" + refs.code),
      link("Security review", pr + "#issuecomment-" + refs.security));
    if (trial.merged) actions.append(link("Merge " + trial.merged.slice(0, 12), root + "/commit/" + trial.merged));
    const names = ["check", "Dependency review", "Go checks", "Model gateway fixture",
      "Codex code review", "Codex Security", "Factory Review Policy"];
    const rows = element("ul", "publication-checks");
    const states = {failed: ["Failed", "red", 0], skipped: ["Skipped", "amber", 1],
      unconfirmed: ["Unconfirmed", "amber", 2], passed: ["Passed", "green", 3]};
    const ordered = names.map((name, index) => {
      const id = refs.checks[index];
      const state = trial.ci_hold ? refs.outcomes[index] || "unconfirmed" : id ? "passed" : "unconfirmed";
      return {id, name, label: states[state]};
    }).sort((a, b) => a.label[2] - b.label[2]);
    for (const {id, name, label} of ordered) {
      const row = element("li");
      row.append(id ? link(name, pr + "/checks?check_run_id=" + id) : element("span", "", name),
        element("span", "badge " + label[1], label[0]));
      rows.append(row);
    }
    panel.replaceChildren(actions, rows);
    if (trial.merged) {
      panel.append(element("p", "", "No paid model calls · " + trial.interventions +
          (trial.interventions === 1 ? " recorded operator action" : " recorded operator actions")),
        element("code", "", "Policy " + trial.policy), element("code", "", "Record " + trial.record));
    }
    panel.append(element("p", "", "Single-use trial · No automatic write retries. Results refer to " + trial.head.slice(0, 12) + "."));
  }

  function render() {
    panel.hidden = !current;
    details.hidden = !current;
    if (!current) return;
    const trial = current.trial;
    byID("startup-notice-title").textContent = trial ? "Publication held · Issue #" + trial.issue +
      (trial.pull ? " · PR #" + trial.pull : "") : "Unattended startup";
    byID("notice-record").hidden = !trial;
    evidenceLinks(byID("notice-links"), trial);
    byID("notice-revisions").textContent = trial ? "Base " + trial.base + (trial.head ? "\nHead " + trial.head : "") : "";
    byID("notice-digests").textContent = trial ? "Record " + trial.record +
      (trial.policy ? "\nPolicy " + trial.policy + "\nReview evidence " + trial.evidence : "") : "";
    byID("notice-owner").textContent = trial ?
      "Owner review · No paid model calls in this trial · " + trial.interventions +
      (trial.interventions === 1 ? " recorded operator action." : " recorded operator actions.") + " Acknowledging cannot restart the run." :
      "Only the owner can acknowledge this notice. Work stays on hold.";
    reason.textContent = reasons[current.reason];
    context.textContent = current.repository + " · Settings " + current.revision.slice(0, 12) + " · " + formattedDate(current.at);
    context.title = current.revision;
    acknowledge.textContent = current.acknowledged ? "Acknowledged" : "Acknowledge notice";
    acknowledge.disabled = current.acknowledged || current.read_only || stale || busy;
  }

  function decode(result) {
    const value = result?.history ?? result?.notice;
    if (value === null) return null;
    if (!value || typeof value.id !== "string" || !digest.test(value.id) ||
        typeof value.revision !== "string" || !digest.test(value.revision) ||
        typeof value.repository !== "string" || !repository.test(value.repository) ||
        typeof value.reason !== "string" || !Object.hasOwn(reasons, value.reason) ||
        typeof value.acknowledged !== "boolean" || typeof value.read_only !== "boolean" || typeof value.at !== "string" ||
        !Number.isFinite(Date.parse(value.at))) {
      throw new Error("Invalid startup notice");
    }
    const trial = value.trial;
    const number = id => typeof id === "string" && /^[1-9][0-9]{0,19}$/.test(id);
    const revision = id => typeof id === "string" && /^[0-9a-f]{1,128}$/.test(id);
    if (value.reason.startsWith("trial_") !== Boolean(trial) ||
        (trial && (!number(trial.issue) || !revision(trial.base) || !digest.test(trial.record) ||
          !Number.isSafeInteger(trial.interventions) || trial.interventions < 0 ||
          (("pull" in trial || "head" in trial) && (!number(trial.pull) || !revision(trial.head) || trial.head === trial.base)) ||
          (("policy" in trial || "evidence" in trial || !["trial_interrupted", "trial_ci_hold"].includes(value.reason)) &&
            (!trial.pull || !digest.test(trial.policy) || !digest.test(trial.evidence)))))) {
      throw new Error("Invalid publication notice");
    }
    const held = trial?.ci_hold;
    const refs = trial?.references || held;
    if (Boolean(held) !== (value.reason === "trial_ci_hold") || (held && (trial.references || trial.policy || trial.evidence ||
        !Array.isArray(held.outcomes) || held.outcomes.length !== 4 ||
        !held.outcomes.some(Boolean) || held.outcomes.some((state, i) =>
          !["", "failed", "skipped"].includes(state) || Boolean(state) !== Boolean(held.checks?.[i]))))) {
      throw new Error("Invalid blocked checks");
    }
    const merged = value.reason === "trial_merged";
    if (merged !== Boolean(result.history) || merged !== Boolean(trial?.merged) ||
        (merged && (result.notice !== null || !value.read_only || value.acknowledged ||
          !revision(trial.merged) || trial.merged === trial.base || !refs))) throw new Error("Invalid history");
    if (refs) {
      const repo = refs.repository;
      if ((!held && !trial.policy) || !number(trial.pull) || !number(repo?.id) ||
          typeof repo.owner !== "string" || !/^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/.test(repo.owner) ||
          typeof repo.name !== "string" || !/^[A-Za-z0-9_.-]{1,100}$/.test(repo.name) || [".", ".."].includes(repo.name) ||
          (!held && (!number(refs.code) || !number(refs.security) || refs.code === refs.security || !number(refs.application))) ||
          !Array.isArray(refs.checks) || refs.checks.length !== (held ? 4 : 7) ||
          refs.checks.some((id, i) => !number(id) && (merged || (!held && i < 4) || id !== "")) ||
          new Set(refs.checks.filter(Boolean)).size !== refs.checks.filter(Boolean).length) throw new Error("Invalid evidence");
    }
    return value;
  }

  async function request(expected) {
    const options = {headers: {Authorization: "Bearer " + token}, cache: "no-store",
      signal: AbortSignal.timeout(5000)};
    if (expected) {
      options.method = "POST";
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify({id: expected.id, revision: expected.revision, repository: expected.repository});
    }
    const response = await fetch("/api/startup-notice", options);
    if (!response.ok) throw new Error("Startup notice unavailable");
    return decode(await response.json());
  }

  async function announceOnce(notice) {
    if (document.hidden || announced.has(notice.id)) return;
    const {id, repository, revision} = notice;
    try {
      const response = await fetch("/api/startup-notice/claim", {
        method: "POST", cache: "no-store", signal: AbortSignal.timeout(5000),
        headers: {Authorization: "Bearer " + token, "Content-Type": "application/json"},
        body: JSON.stringify({id, repository, revision}),
      });
      if (!response.ok) return;
      const receipt = await response.json();
      if (receipt.id !== id || typeof receipt.announce !== "boolean") return;
      announced.add(id);
      if (receipt.announce && !document.hidden) {
        say(notice.trial ? "A publication needs owner review." : "A new unattended startup notice needs attention.");
      }
    } catch {
      // The notice stays visible even when the alert receipt is unavailable.
    }
  }

  async function refreshNotice() {
    if (busy || !token) return;
    busy = true;
    const previous = current?.id;
    const recovering = stale || current?.read_only;
    try {
      const response = await request();
      const history = response?.reason === "trial_merged";
      byID("publication-history").hidden = !history;
      if (history) {
        const trial = response.trial;
        byID("publication-summary").textContent = response.repository + " · PR #" + trial.pull + " · Merged · 7 checks passed";
        evidenceLinks(byID("history-links"), trial);
      }
      current = history ? null : response;
      stale = false;
      if (current?.read_only && !current.acknowledged) {
        say("Read-only notice. The current settings could not be matched to this revision.");
      } else {
        if (!current || recovering || current.acknowledged || previous !== current.id) say("");
        render();
        if (current && !current.acknowledged) await announceOnce(current);
      }
    } catch {
      stale = true;
      byID("publication-history").hidden = true;
      say(current ? "Could not verify the displayed startup notice. Refresh before acknowledging." :
        "Could not read the unattended startup notice. Try Refresh.");
    } finally {
      busy = false;
      render();
    }
  }

  acknowledge.addEventListener("click", async () => {
    if (busy || stale || !current || current.read_only || current.acknowledged || !token) return;
    const expected = current;
    busy = true;
    acknowledge.disabled = true;
    try {
      const receipt = await request(expected);
      if (!receipt?.acknowledged || receipt.id !== expected.id || receipt.repository !== expected.repository ||
          receipt.revision !== expected.revision || receipt.reason !== expected.reason || receipt.at !== expected.at ||
          JSON.stringify(receipt.trial) !== JSON.stringify(expected.trial)) {
        throw new Error("Startup notice changed");
      }
      current = receipt;
      say(receipt.trial ? "Publication notice acknowledged." : "Startup notice acknowledged.");
    } catch {
      stale = true;
      say("Could not confirm acknowledgment. Refresh before trying again.");
    } finally {
      busy = false;
      render();
    }
  });

  return {refresh: refreshNotice};
}

const startupNotice = startupNoticeControl();

function runControls() {
  const panel = byID("run-control");
  const feedback = byID("run-control-feedback");
  const cancel = byID("cancel-run-action");
  const buttons = [...panel.querySelectorAll("[data-run-action]")];
  const labels = {pause: "Pause", resume: "Resume", deny: "Deny request", stop: "Stop run"};
  let current = null;
  let confirm = "";
  let busy = false;
  let expiryTimer;

  function render() {
    clearTimeout(expiryTimer);
    panel.hidden = !current;
    if (!current) return;
    const {pull, state, pending, expires} = current;
    const remaining = Date.parse(expires) - Date.now();
    const expired = !Number.isFinite(remaining) || remaining <= 0;
    if (state === "paused" && !expired) {
      expiryTimer = setTimeout(render, Math.min(remaining, 2147483647));
    }
    byID("run-control-detail").textContent = pull.scope.repository_id + " · PR #" + pull.pull_number +
      " · " + pull.head_sha.slice(0, 12) + " · Expires " + formattedDate(expires);
    byID("run-control-state").textContent = state.charAt(0).toUpperCase() + state.slice(1) +
      (state === "paused" && expired ? " · Run expired. Refresh to check the final status." : "") +
      (pending ? " · A write is in progress and may still finish." : "");
    cancel.hidden = !confirm;
    for (const button of buttons) {
      const action = button.dataset.runAction;
      button.hidden = !["running", "paused"].includes(state) || (confirm && confirm !== action) ||
        (action === "pause" && state !== "running") || (action === "resume" && state !== "paused");
      button.disabled = busy || (action === "resume" && (pending || expired));
      button.textContent = confirm === action ? "Confirm " + labels[action].toLowerCase() : labels[action];
    }
  }

  async function request(command) {
    const options = {headers: {Authorization: "Bearer " + token}, cache: "no-store", signal: AbortSignal.timeout(5000)};
    if (command) {
      options.method = "POST";
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(command);
    }
    const result = await fetch("/api/run-control", options);
    if (!result.ok) throw new Error("Unavailable");
    return result.json();
  }

  async function refresh(action) {
    if (!token || busy) return;
    busy = true;
    render();
    try {
      if (action && current) {
        const requestID = Array.from(crypto.getRandomValues(new Uint8Array(32)), n => n.toString(16).padStart(2, "0")).join("");
        const receipt = await request({action, request: requestID, target: current.target, sequence: current.sequence});
        if (receipt.target !== current.target || receipt.sequence !== current.sequence + 1) throw new Error("Stale");
        feedback.textContent = labels[action] + " recorded.";
        current = receipt;
        if (["denied", "stopped"].includes(receipt.state)) return;
      }
      const update = await request();
      if (current?.state !== update?.state || current?.target !== update?.target || current?.sequence !== update?.sequence) {
        confirm = "";
        feedback.textContent = "";
      }
      current = update;
    } catch {
      confirm = "";
      if (current) {
        feedback.textContent = "Run status unconfirmed. Refresh before acting.";
        current = {...current, state: "unavailable"};
      }
    } finally {
      busy = false;
      render();
    }
  }

  for (const button of buttons) {
    button.addEventListener("click", () => {
      if (busy || button.disabled || button.hidden || !current) return;
      const action = button.dataset.runAction;
      // A suspended tab may receive a click before its timer runs.
      if (action === "resume" && !(Date.parse(current.expires) > Date.now())) {
        render();
        return;
      }
      if (["deny", "stop"].includes(action) && confirm !== action) {
        confirm = action;
        feedback.textContent = "This ends the run permanently. Completed work stays recorded.";
        render();
        return;
      }
      confirm = "";
      void refresh(action);
    });
  }
  cancel.addEventListener("click", () => { confirm = ""; feedback.textContent = ""; render(); });
  return {refresh};
}

const activeRun = runControls();


async function refresh() {
  if (session.busy || session.historyLoading) return;
  if (!token) {
    session.error = "Connect using the access code printed by factory gui.";
    render();
    return;
  }
  session.busy = true;
  byID("refresh").disabled = true;
  try {
    const response = await fetch("/api/work", {headers: {Authorization: "Bearer " + token}, cache: "no-store"});
    if (!response.ok) throw new Error(response.status === 401 ? "The console declined that access code." : "Could not refresh the operator view. Try again.");
    session.data = await response.json();
    if (session.historyExpanded) session.page = 0;
    session.historyExpanded = false;
    byID("history-feedback").textContent = "";
    session.refreshed = new Date();
    session.error = "";
    if (byID("announcement").textContent) byID("announcement").textContent = "";
    return true;
  } catch (error) {
    session.error = error instanceof TypeError ? "Could not reach the local console. Check its terminal." : error.message;
    if (session.refreshed) session.error += " The previous readback is displayed.";
    byID("announcement").textContent = session.error;
  } finally {
    session.busy = false;
    byID("refresh").disabled = false;
    render();
    if (session.data) { void startupNotice.refresh(); void activeRun.refresh(); }
  }
}
const accessForm = byID("console-access-form");
accessForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const input = byID("access-code");
  const feedback = byID("access-feedback");
  const connect = accessForm.querySelector("button");
  if (connect.disabled) return;
  const code = input.value.trim();
  input.value = "";
  if (!/^[A-Za-z0-9_-]{43}$/.test(code)) {
    feedback.textContent = "Enter the full access code from the terminal.";
    input.focus();
    return;
  }
  connect.disabled = true;
  feedback.textContent = "Connecting…";
  token = code;
  if (await refresh()) {
    feedback.textContent = "";
    byID("console-access").hidden = true;
    byID("console-workspace").hidden = false;
    byID("main").focus();
  } else {
    token = null;
    feedback.textContent = session.error;
    input.focus();
  }
  connect.disabled = false;
});

const refreshSwitch = byID("auto-refresh");
refreshSwitch.checked = window.sessionStorage.getItem("factory-auto-refresh") === "yes";
refreshSwitch.addEventListener("change", () => {
  window.sessionStorage.setItem("factory-auto-refresh", refreshSwitch.checked ? "yes" : "no");
  render();
});
window.setInterval(() => { if (refreshSwitch.checked && !document.hidden && !session.historyExpanded) refresh(); }, 30000);
byID("refresh").addEventListener("click", refresh);
render();

function involvementPanel(draft, revision, broker) {
  const panel = element("section", "involvement");
  const labels = {
    intake: "Accept task", plan: "Plan work", spend: "Reserve funds", repair: "Retry or repair",
    handoff: "Hand off candidate", push: "Push branch", draft: "Open draft", ready: "Mark ready",
    request_reviews: "Request Codex reviews",
    review: "Record review decisions", merge: "Merge", build: "Build", attest: "Attest",
    release: "Publish release", deploy: "Deploy", rollback: "Roll back"
  };
  const choices = {ask: "Ask", automatic: "Automatic", block: "Block"};
  const targets = [draft, ...draft.repositories];
  const selector = element("select");
  selector.append(new Option("Installation defaults", "0"));
  draft.repositories.forEach(({scope}, i) => selector.append(new Option(
    [scope.project_id, scope.repository_id, scope.source_id].join(" / "), String(i + 1))));
  const top = element("div", "funding-heading");
  const mode = element("strong", "funding-status", "Preview only");
  top.append(element("h3", "", "Human involvement"), mode);
  const presets = element("div", "provider-buttons");
  const rows = element("div");
  const summary = element("p", "involvement-result");
  const sample = element("p", "involvement-sample");
  sample.setAttribute("role", "status");
  const scenario = element("select", "involvement-scenario");
  scenario.append(new Option("First attempt passes", "first"), new Option("One repair after a failed check", "repair"));
  const funding = element("p", "involvement-funding");
  const writes = element("p", "involvement-writes");
  const writeLabels = {push: "Push branch", draft: "Open draft", ready: "Mark ready",
    request_reviews: "Request Codex reviews", review: "Publish review checks", merge: "Merge"};
  let sampleData;
  function showSample() {
    sample.textContent = "";
    funding.textContent = "";
    writes.textContent = "";
    if (!sampleData) return;
    const repair = scenario.value === "repair";
    const pauses = repair ? sampleData.repair_pauses : sampleData.sample_pauses;
    const stop = repair ? sampleData.repair_stop : sampleData.sample_stop;
    if (!Array.isArray(pauses)) {
      sample.textContent = "Preview unavailable for this scenario.";
      return;
    }
    const steps = pauses.map((key, index) => {
      if (key === "spend" && index !== pauses.indexOf("spend")) return "Reserve repair funds";
      return labels[key];
    });
    const budget = sampleData.sample_budget;
    const repairLimit = repair && stop === "repair" && budget?.repair_block;
    if (stop) steps.push("Blocked at " + labels[stop] + (repairLimit ? " · " + repairLimit + " allows no repairs" : ""));
    const ceiling = budget ? "Draft ceiling $" + (budget.ceiling_cents / 100).toFixed(2) + " · " + budget.rule
      : "No draft ceiling configured";
    const lifetime = broker?.lifetime_micro_usd;
    const reserved = broker?.reserved_micro_usd;
    const remaining = Number.isSafeInteger(lifetime) && Number.isSafeInteger(reserved) &&
      reserved >= 0 && lifetime >= reserved
      ? "Broker lifetime remaining at load $" + ((lifetime - reserved) / 1e6).toFixed(6)
      : "Broker balance unavailable";
    funding.textContent = ceiling + ". " + remaining + ". Actual task allowance requires a live check.";
    const reached = repair ? sampleData.repair_writes : sampleData.sample_writes;
    writes.textContent = Array.isArray(reached) && reached.every(key => Object.hasOwn(writeLabels, key))
      ? "Simulated GitHub writes · " + (reached.map(key => writeLabels[key]).join(" → ") || "None")
      : "GitHub write preview unavailable.";
    sample.textContent = (steps.length ? steps.join(" → ") : "No simulated pauses.") + " Live checks still apply.";
  }
  scenario.addEventListener("change", showSample);
  summary.setAttribute("role", "status");
  const target = () => targets[selector.selectedIndex];
  const restricted = key => ["release", "deploy", "rollback"].includes(key);
  let version = 0;
  async function preview() {
    const current = ++version;
    summary.textContent = "Checking preferences…";
    sampleData = null;
    showSample();
    rows.querySelectorAll("output").forEach(out => {
      out.textContent = "";
      delete out.dataset.choice;
    });
    try {
      const response = await fetch("/api/providers", {
        method: "POST", headers: {Authorization: "Bearer " + token, "Content-Type": "application/json"},
        body: JSON.stringify({revision, config: draft, preview_involvement: true})
      });
      if (!response.ok) throw new Error(response.status === 409 ? "Reload Settings to see the latest revision." : "Check the draft settings and try again.");
      const result = await response.json();
      if (current !== version) return;
      const selected = target();
      const matches = result.filter(row => {
        if (selected === draft) return row.scope === undefined;
        return row.scope?.project_id === selected.scope.project_id &&
          row.scope.repository_id === selected.scope.repository_id &&
          row.scope.source_id === selected.scope.source_id;
      });
      if (matches.length !== 1) throw new Error("Preview unavailable for this scope. Reload Settings.");
      const [previewRow] = matches;
      const {stages} = previewRow;
      const fallback = selected === draft ? "Default" : "Inherit";
      for (const stage of stages) {
        const output = rows.querySelector('[data-stage="' + stage.stage + '"]');
        const before = stage.changed ? choices[stage.before] + " · " + stage.before_source + " → " : "";
        const preference = stage.preference_changed
          ? "Preference " + (choices[stage.previous_preference] || fallback) + " → " + (choices[stage.preference] || fallback) + ". "
          : "";
        const limit = stage.constrained ? " · Limited by installation" : "";
        output.textContent = preference + (preference ? "Effective " : "") + before + choices[stage.choice] + " · " + stage.source + limit;
        output.dataset.choice = stage.choice;
      }
      const count = choice => stages.filter(s => s.choice === choice).length;
      sampleData = previewRow;
      showSample();
      summary.textContent = count("ask") + " ask  ·  " + count("automatic") + " automatic  ·  " + count("block") + " blocked";
    } catch (error) {
      if (current === version) summary.textContent = error.message;
    }
  }
  const live = element("fieldset", "funding-box");
  const signing = element("p", "involvement-signing");
  signing.setAttribute("role", "status");
  function showSigningRoute() {
    const selected = target();
    const grant = selected.release?.review_delegation;
    if (selected === draft) {
      signing.textContent = "Select a repository to check its signing policy.";
    } else if (!grant) {
      signing.textContent = selected.release?.reviews?.solo_maintainer
        ? "Solo requires your signature on each PR. Presets cannot delegate it."
        : "No review service configured. Presets only simulate decisions.";
    } else if (grant.review === "block" || grant.merge === "block") {
      signing.textContent = "Review service publication is blocked by policy.";
    } else if (grant.review !== "automatic" || grant.merge !== "automatic") {
      signing.textContent = "Review service publication requires automatic review and merge eligibility.";
    } else {
      signing.textContent = "Eligible changes can use service signing. Grant validity and Keychain access are checked at run time.";
    }
  }
  function draw() {
    live.replaceChildren();
    showSigningRoute();
    const grant = target().release?.review_delegation;
    live.hidden = !grant;
    mode.textContent = grant ? "Service policy configured" : "Preview only";
    if (grant) {
      live.append(element("legend", "", "Enrolled review service"),
        element("p", "", grant.directory + " · " + grant.submitter.login + " · " + grant.review_service.principal),
        element("p", "", "Changes require a policy signature. These settings control the enrolled service. Presets below only simulate choices."));
      for (const [key, label] of [["review", "Service review"], ["merge", "Merge eligibility"]]) {
        const input = element("select");
        for (const [value, text] of Object.entries(choices)) input.append(new Option(text, value));
        input.value = grant[key];
        input.addEventListener("change", () => { grant[key] = input.value; showSigningRoute(); });
        live.append(settingsField(label, input));
      }
    }
    rows.replaceChildren();
    const repo = target() !== draft;
    for (const [key, label] of Object.entries(labels)) {
      const row = element("label", "involvement-row");
      const input = element("select");
      input.setAttribute("aria-label", label);
      input.append(new Option(repo ? "Inherit" : "Default", ""));
      for (const [value, name] of Object.entries(choices)) {
        const option = new Option(name, value);
        option.disabled = restricted(key) && value === "automatic";
        input.append(option);
      }
      input.value = target().involvement_preview?.[key] || "";
      input.addEventListener("change", () => {
        const prefs = target().involvement_preview ??= {};
        if (input.value) prefs[key] = input.value;
        else delete prefs[key];
        void preview();
      });
      const output = element("output");
      output.dataset.stage = key;
      row.append(element("span", "", label), input, output);
      rows.append(row);
    }
    void preview();
  }
  for (const name of ["Supervised", "Review before merge", "Scoped unattended", "Reset"]) {
    const button = element("button", "button secondary", name);
    button.type = "button";
    button.addEventListener("click", () => {
      const prefs = {};
      for (const key of Object.keys(labels)) {
        const ask = name === "Supervised" || (name === "Review before merge" && key === "merge");
        prefs[key] = restricted(key) ? "block" : ask ? "ask" : "automatic";
      }
      if (name === "Reset") delete target().involvement_preview;
      else target().involvement_preview = prefs;
      draw();
    });
    presets.append(button);
  }
  selector.addEventListener("change", draw);
  panel.append(top, signing,
    settingsField("Scope", selector), live, element("h4", "", "Simulate a low-risk change"), presets, summary,
    settingsField("Metered OpenAI task through attestation", scenario), sample, funding, writes,
    element("p", "", "Saving updates the full settings revision. All seven checks remain mandatory. Repository choices cannot relax installation limits. Release, deployment and rollback require separate authority."), rows);
  return {panel, draw};
}
