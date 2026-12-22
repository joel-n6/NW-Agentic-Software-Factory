import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import vm from "node:vm";

const source = readFileSync(new URL("../internal/dashboard/web/console.js", import.meta.url), "utf8");
const start = source.indexOf("function attemptSpendFields(");
const end = source.indexOf("function showDetail(", start);
assert.ok(start >= 0 && end > start);
const fields = vm.runInNewContext(source.slice(start, end) + "\nattemptSpendFields", {formattedDate: String});
const run = {delivery_stage: "build", builder_launch_sha256: "first"};
assert.match(fields(run)[0][1], /Unknown/);
run.spend = {launch_sha256: "first", observed_at: "2026-12-01T00:00:00Z",
  one_call_ceiling_micro_usd: 577923, reserved_micro_usd: 0, remaining_micro_usd: 3804397};
const snapshot = structuredClone(run);
const rows = Object.fromEntries(fields(run));
assert.equal(rows["One-call ceiling"], "$0.577923");
assert.equal(rows["Reserved for this attempt"], "$0.000000");
assert.equal(rows["Budget remaining under applicable limits"], "$3.804397");
assert.match(rows["Actual provider charge"], /Unknown/);
assert.deepEqual(run, snapshot);
run.spend.remaining_micro_usd = Number.MAX_SAFE_INTEGER + 1;
assert.equal(Object.fromEntries(fields(run))["Budget remaining under applicable limits"], "Unknown");
run.builder_launch_sha256 = "retry";
assert.match(fields(run)[0][1], /Unknown/);
