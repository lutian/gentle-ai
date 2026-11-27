---
name: trust-feedback-loop
description: "Prove a feature by driving the running app like a user, on any stack. Trigger: a project with .gentle-ai/trust.yaml and a feature to build, fix, or verify."
license: Apache-2.0
metadata:
  author: gentleman-programming
  version: "1.0"
---

## When to Use

Load this skill when a project has `.gentle-ai/trust.yaml` and you build, fix, or verify a feature.

Run the app and use it the way a person would. Open it, navigate, click, fill forms, and check that the result is what the spec expects. Then leave that walk-through behind as a committed E2E test, with evidence. Expected behavior comes from the ODD `S#` specs, never from what the app currently does.

## Critical Rules

| Rule | Requirement |
|------|-------------|
| Spec first | Write down which `S#` you are proving before you touch the app. Assert what the spec says, not what the code does. |
| See it fail | When a test proves a fix, watch it fail on the unfixed code first. A test that never failed proves nothing. |
| Never weaken a test to pass | Never edit or delete an existing E2E test just to get green. A change that a spec requires needs an entry in `.gentle-ai/test-changes.yaml` (`path`, `spec: file#S<n>`, `reason`). `trust check` blocks the change without one. |
| Ask before installing | Never install an SDK, emulator, browser, or package manager without the user's approval. Say what you need and why. |
| Reuse before building | Look for a stack kit before you scaffold a test base. Save the base as a kit once it works. |
| Evidence or it did not happen | Every driver leaves a log. Screen-based features also leave a recording or screenshots, and `trust run` stores them. |
| Map it | When the feature map is on, update `.gentle-ai/feature-map.yaml` in the same change (see the `trust-feature-map` skill). |

## The Loop

1. **Know the stack.** Find what the project is from its marker files, such as `package.json`, `angular.json`, `pubspec.yaml`, `build.gradle.kts`, `pyproject.toml`, `go.mod`, or `compose.yaml`. Check the toolchain the test needs with `command -v <tool>`. If a tool is missing, stop and ask the user before installing it.
2. **Reuse a kit.** Run `gentle-ai trust kit list --cwd <project-root>`.
   - If a kit fits, run `gentle-ai trust kit apply <stack> --cwd <project-root>`, run the `setup:` commands it prints (they install things, so ask first), and add the driver entry it prints under `drivers:`, with its paths adapted to the project.
   - If none fits, scaffold the smallest test base for the stack (next section).
3. **Write the flow for the spec.** Name the test after the behavior, and assert the exact values the `S#` states.
4. **Bring the environment up.** If the app runs with Docker Compose and `trust.yaml` has no `environment`, add one: `environment: {compose: <compose file>, ports: [<VAR>...]}`. The compose file must publish each host port from its variable, as in `"${TRUST_API_PORT:-8000}:8000"`. Each variable gets a free port, and drivers see it too (`${TRUST_API_PORT}` in an `http` flow). If the app needs other services, declare them under `environment.dependencies`. Run data stores (Postgres, Redis, queues) real, from a pinned `image` with seed data in `mounts`. Stub HTTP services owned elsewhere from their `openapi` contract, or from `recordings` (WireMock mappings) when a fixed answer matters; set `openapi` next to `recordings` so `trust check` blocks any recording the contract does not allow. Anything the change touches runs real. Then run `gentle-ai trust env up --cwd <project-root> --feature <name>`.
5. **Run it:** `gentle-ai trust run --cwd <project-root> --feature <name>`. Read the failing driver's log and evidence under the printed artifacts folder before changing anything.
6. **Iterate.** Fix the product code, never the expectation, and rerun until every driver passes. When the app runs in the environment, rebuild it after each fix with `trust env down` then `trust env up`. That also drops state the app keeps in memory between runs. If the spec itself is wrong, stop and ask the user.
7. **Save the base** the first time a stack works in a project that had no kit: `gentle-ai trust kit save <stack> --cwd <project-root> --driver <name> --detect <marker>... --file <glob>... [--requires <tool>]... [--setup <command>]...`. Include what makes the base reusable in another project: runner configs, helpers, and one test to copy from. Never include product code or secrets.
8. **Finish.** Run `gentle-ai trust env down --cwd <project-root> --feature <name>` and `gentle-ai trust check --cwd <project-root>`. Commit the test together with its `trust.yaml` changes. When the test proves a fix, commit the test before the fix, so the history shows it failing first.

## Choosing a Driver

| The feature is | Driver | Notes |
|----------------|--------|-------|
| An HTTP API | `http` | `flow`: YAML steps with `method`, `path`, `json`, and `expect.status` plus a `json` subset. |
| A web page, in a project that has `@playwright/test` | `playwright` | `app`: the folder with `package.json`; `flow`: the spec. Video, screenshots, and a trace are forced on. |
| A native Android app | `android` | `app`: the Gradle project; `flow`: a Maestro flow; `avd` to boot an emulator. |
| Anything else (Flutter, iOS, desktop, CLI, a game) | `command` | `run`: the stack's own E2E runner; `artifacts`: globs of the screenshots or videos it writes. |

Every driver accepts a `timeout`, which defaults to 30 minutes.

`drivers:` in `.gentle-ai/trust.yaml` is a list. Run `trust check` after editing it: unknown or misplaced fields are rejected.

```yaml
version: 1
enabled: true
environment:              # only when the app runs with Docker Compose
  compose: compose.yaml
  ports: [TRUST_API_PORT]
drivers:
  - name: items           # also the prefix of its artifacts
    kind: http
    flow: e2e/items.yaml
  - name: checkout
    kind: command
    run: [flutter, test, integration_test/checkout_test.dart]
    artifacts: ["build/screenshots/**/*.png"]
    timeout: 15m
```

An `http` flow file holds the URL and the steps. The driver does not.

```yaml
base_url: http://127.0.0.1:${TRUST_API_PORT}
steps:
  - name: create a
    method: POST
    path: /items
    json: {name: a}
    expect: {status: 201}          # status is required
  - name: get item 1
    method: GET
    path: /items/1
    expect:
      status: 200
      json: {id: 1, name: a}       # a subset: extra fields are fine
```

A dependency entry, next to `compose` and `ports` under `environment`:

```yaml
  dependencies:
    - name: postgres              # also its host name inside compose
      port: TRUST_PG_PORT         # the app reads the host port from it
      image: postgres:16.4        # pinned; latest is refused
      container_port: 5432
      env: {POSTGRES_PASSWORD: trust}
      mounts: [{from: db/seed, to: /docker-entrypoint-initdb.d}]
      healthcheck: [pg_isready, -U, postgres]
    - name: bff
      port: TRUST_BFF_PORT
      openapi: contracts/bff.yaml # served from its examples
```

To prove an error path, give the driver a scenario: put WireMock mappings in `<recordings>/scenarios/<name>/mappings/` (a `402`, a `fixedDelayMilliseconds` for a timeout, a `fault` for a dropped connection) and add `scenarios: {<dependency>: <name>}` to the driver. Each driver starts from the default mappings. For an `openapi` stub, send `Prefer: code=404` in the flow's `headers` instead.

`trust check` validates `trust.yaml` but not the flow files. A mistake in a flow shows up at `trust run`.

## Scaffolding a Stack Without a Kit

Use the stack's own E2E tooling. Never invent a framework. Examples:

- **Flutter:** `integration_test` with `flutter test integration_test/<flow>_test.dart -d <device>`, saving screenshots with `binding.takeScreenshot`. The driver is `command`, with `artifacts: ["build/integration_test/**/*.png"]` or wherever the test writes them.
- **React Native or Expo:** Maestro flows run through `command` (`run: [maestro, test, .maestro/<flow>.yaml, --format, junit]`).
- **Angular, Vue, or plain web:** add `@playwright/test` (ask first) and use the `playwright` driver.
- **A CLI:** a shell or language test that runs the binary and checks its output and exit code, run through `command`.

Keep the base minimal: one config, one helper if needed, and one test. Once it passes, save it as a kit (step 7).

## Converting Exploration Into a Test

Anything you checked by hand while exploring becomes a committed E2E test in the same change. Add it next to the existing E2E tests. Then make sure `trust.yaml` runs it, through a driver `flow` or an `e2e_tests` glob for `command` suites. From then on, `trust check` protects it from silent edits.

## Commands

```bash
gentle-ai trust kit list --cwd <project-root>
gentle-ai trust kit apply <stack> --cwd <project-root>
gentle-ai trust env up|down --cwd <project-root> --feature <name>
gentle-ai trust run --cwd <project-root> --feature <name> [--json]
gentle-ai trust kit save <stack> --cwd <project-root> --driver <name> --detect <file>... --file <glob>...
gentle-ai trust check --cwd <project-root>
```
