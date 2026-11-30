---
name: trust-loop
description: "Deliver a task in gentle-trust's loop until it is proven, without asking the user. Trigger: a project with .gentle-ai/trust.yaml and a task to deliver."
license: Apache-2.0
metadata:
  author: gentleman-programming
  version: "1.0"
---

## When to Use

Load this skill when a project has `.gentle-ai/trust.yaml` and you build, fix, or change anything in it. It is the outer loop: `trust-feedback-loop` proves the feature, `trust-feature-map` keeps the map current, and this skill drives both until the task is delivered.

## The Rule

The loop runs until the task is delivered as a verified pull request. You do not stop to ask the user about anything the loop can resolve. Every block that `gentle-ai trust` prints says what is wrong and gives the exact command to run next: do that, then check again.

Stop and report to the user only when:

- a message says `needs your decision` (a skill or a skill merge still failed after its last iteration), or
- `trust eval` says it was paused by the usage limit: say so, and rerun the same command once the limit resets.

Never make a block go away by weakening the guard: do not disable a rule, raise the baseline, delete or loosen an E2E test, or remove a driver, a dependency, a feature root, or a `skill_evals` entry. `trust check` reports each of those as `guardrails-weakened` or `baseline-growth`, and that block is fixed by undoing the change.

## The Loop

1. Make the change for the task, with its tests.
2. Run `gentle-ai trust check --cwd <project-root>`.
3. Fix every line it prints, then go back to step 2:

   | Rule | What you do |
   |------|-------------|
   | a guardrail (`no-code-comments`, `feature-isolation`, `custom-*`, ...) | fix the code that breaks it |
   | `baseline-growth`, `guardrails-weakened` | undo the change that grew the baseline or weakened the guard |
   | `feature-map-stale` | update the feature map with `trust-feature-map` |
   | `e2e-test-changed` | if the edit is required by a spec, add the entry to `.gentle-ai/test-changes.yaml` naming that spec; otherwise restore the test |
   | `stub-contract-drift` | fix the recording so it matches the OpenAPI contract, or fix the contract when the service really changed |
   | `skill-unproven` | run the `gentle-ai trust eval` command the message gives, then commit the skill and `.gentle-ai/evals/<skill>.json` |

4. When `trust check` is clean, prove the feature with `trust-feedback-loop`: `gentle-ai trust env up --cwd <project-root> --feature <name>`, `gentle-ai trust run --cwd <project-root> --feature <name>`, and fix the code until every driver passes.
5. Run `gentle-ai trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"`. Each missing part it lists is another block: fix it and rerun. A playwright or android driver leaves a video and a screenshot; a text log is not evidence. On Cursor, the stop hook sends you back until that recording exists for the current tree.
6. Commit, push the feature branch (never the default branch), and run `gentle-ai trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"`. Never merge: merging is the user's step.

## When a Bug Repeats

A bug found while validating is a lesson for the next task. Write it as a skill, and add its folder and the task that reproduces the bug to `skill_evals` in `.gentle-ai/trust.yaml`. Then run `gentle-ai trust eval`. Inside Cursor that exam runs cursor-agent; Claude Code keeps running it headless. If the new skill does the same job as an existing one, the eval merges it into that skill and proves the merge on both tasks. You do not choose.

## Commands

```bash
gentle-ai trust check --cwd <project-root>
gentle-ai trust eval --cwd <project-root> --skill <skill-folder> --task <task-file>
gentle-ai trust run --cwd <project-root> --feature <name>
gentle-ai trust evidence --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
gentle-ai trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk "<summary>"
```
