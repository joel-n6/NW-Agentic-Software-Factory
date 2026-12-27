# Does a written correction improve a local repair?

In this [#57](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/57)
pilot, **the two prompts produced byte-identical replies on each task**.
Both corrected the arithmetic. All four replies lacked a final line feed,
so none qualified for handoff. Keep the current fixed reasons. Two small
examples with the same failure mode cannot rule out a benefit on harder tasks.

## What changed between attempts

Each pair started with the same deliberately faulty Python file. The first
build was a fixture. A fresh local model process generated each second build.
There was one second attempt per arm and no retry or automatic formatting.

- **Owner revision, minutes.** Round positive minutes up to whole hours.
  The first file added 60 before dividing by 60. It passed all three initial
  checks but overcounted an exact multiple. The owner reviewed the proposed
  sentence “Exact multiples of an hour should keep their whole-hour count.”
  The fixed reason ran first.
- **Verifier rejection, boxes.** Pack a positive item count into boxes of
  capacity 12. The first file added 12 before dividing by 12. It failed one
  of three checks. The owner reviewed the proposed sentence “A completely
  filled box needs no additional box.” The written correction ran first.

The control used the [factory prompt](../internal/contracts/task_input.go)
at [94a822b](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/94a822bbb9c5101b4b6973eba65a3c725c653b89).
The other arm added only the approved sentence after the same fixed reason.
These sentences were proposed for owner review, so the experiment did not
measure the effort of composing them from scratch. Both requests contained
the public task and prior file. Neither included evaluator inputs, logs,
review notes or external comments. The owner approved both sentences against
their specific candidates before inference. Changing the file, prior text,
revision, instructions, correction, cases, reason or rendered request in
either row invalidated the frozen study in all 16 mutation checks.

## Results

| Trigger | Prompt | Unchanged proposals | Second failures | Verified handoffs | Input / output tokens | Active operator minutes | Billed cost |
| --- | --- | ---: | ---: | ---: | ---: | --- | --- |
| Owner revision | Fixed | 0 | 1 | 0 | 111 / 19 | Unknown | Unknown |
| Owner revision | Written | 0 | 1 | 0 | 123 / 19 | Unknown | Unknown |
| Verifier rejection | Fixed | 0 | 1 | 0 | 108 / 19 | Unknown | Unknown |
| Verifier rejection | Written | 0 | 1 | 0 | 117 / 19 | Unknown | Unknown |

“Unchanged” compares each response to its initial file. Across prompts,
the outputs for minutes matched each other, as did the outputs for boxes.
The [raw file rule](../internal/adapters/lima/native.py) rejected all four.
As a separate diagnostic, we extracted the integer expressions without
executing generated code. Each agreed with all three frozen checks and one
independent probe. That diagnostic confers no delivery credit.

## Conditions and limits

This was an offline prompt comparison outside the installed workflow.
Ollama’s bundled llama-server ran Qwen3 4B Instruct 2507 Q4_K_M on CPU,
using a private Unix socket, 2,048 context tokens, a 512-token output limit,
temperature zero, seed 57 and a 90-second response timeout. No tools,
external model calls or shared prompt cache were used. The local model
substituted for the model named by the prompt renderer. These results do
not qualify a production provider or enter the [manual comparison](manual-comparison.md).

The retained SHA-256 prefixes identify the frozen study (`a62ce33ef166`),
local inference plan (`8e6bdf4485b9`), model weights (`85e4a5b7b8ef`)
and scored results (`fea4f05916f6`). The installed prompt, grants, spending
policy and file acceptance rules stayed unchanged.

Before expanding the sample, test whether the selected offline route can
meet the file format on a separate calibration task. A follow-up should
include different failure types and measure operator time. Any proposed
delivery contract change requires a separate issue and [ADR](adr/README.md).
