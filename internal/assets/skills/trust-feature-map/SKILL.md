---
name: trust-feature-map
description: "Keep a project's trust feature map current. Trigger: feature_map in .gentle-ai/trust.yaml, a feature-map-stale violation, or features added or moved."
license: Apache-2.0
metadata:
  author: gentleman-programming
  version: "1.0"
---

## When to Use

Load this skill when:

- `.gentle-ai/trust.yaml` sets `feature_map` and you change what the project does or where code lives.
- `gentle-ai trust check` reports `feature-map-stale`.
- A project turns the feature map on for the first time.

The feature map tells an agent where each feature is, what it is for, and how it is used. It is a map, not a spec: expected behavior comes from the ODD `S#` specs a feature links, never from the map.

## Critical Rules

| Rule | Requirement |
|------|-------------|
| You maintain it | Update the map in the same change that adds, moves, renames, or removes a feature. Never leave it for later. |
| Describe, never prescribe | `summary`, `where`, and `usage` describe what exists. Behavior that must hold belongs in a spec. Link that spec with `specs`. |
| Fix the map, not the check | A stale map means the map is wrong. Never remove `feature_map`, point it at another file, or widen `ignore` to silence the check. Removing or moving `feature_map` counts as `guardrails-weakened`. |
| No catch-all features | Never add a feature whose `paths` is a whole root just to cover files. Each feature names the code that implements it. |
| Ignore only what is not a feature | `ignore` is for generated, vendored, or build files. It is never for code you have not mapped yet. |
| Verify before done | Run `gentle-ai trust check --cwd <project-root>` until it reports no `feature-map-stale`. |

## File Format

The file is `.gentle-ai/feature-map.yaml`, or wherever `feature_map` points. Unknown fields are rejected.

```yaml
version: 1
roots: [src]                     # folders whose files must belong to a feature
ignore: ["src/generated/**"]     # optional; generated or vendored files only
features:
  - name: add-name               # unique
    summary: Adds a name to the guest list          # what it is for
    where: Home page -> Guests panel -> Name field  # where a user finds it
    usage: Type a name and press Add; the name appears at the end of the list  # how it is used
    paths: [src/guests/add-name.ts, src/guests/ui]  # files or folders; ** allowed
    specs: ["odd/tasks/guests.md#S2"]               # optional; file#S<n>
    drivers: [add-name]                             # optional; names in trust.yaml drivers
```

`where` follows the user's path, for example `Sidebar -> View >> Panel`. For an API, write the route, such as `POST /items`. For a CLI, write the command.

## What Makes the Map Stale

`gentle-ai trust check` blocks when any of these hold. The baseline never absorbs them.

| Message | Fix |
|---------|-----|
| `feature X: path P matches no file` | Point `paths` at the code's new location, or remove the feature if the code is gone. |
| `feature X: spec F#Sn not found` | Link the spec that exists, or restore it in the feature document. |
| `feature X: driver D is not in .gentle-ai/trust.yaml` | Link an existing driver, or add the driver to the trust config. |
| `<file>: no feature in <map> covers this file` | Add the file to the feature it implements, add a new feature, or `ignore` it if it is generated. |
| `the feature map is missing` | Generate the map (next section). |

## Generating the Map

1. Read `.gentle-ai/trust.yaml`. Note its `drivers` and the feature roots in `guardrails.feature_roots`, if any.
2. List the project's tracked files under the folders that hold product code. Those folders become `roots`.
3. Group the files by the user-facing feature they implement. Use the feature folders when the project has them.
4. For each feature, write `summary`, `where`, and `usage` from the code and the UI or routes. Never write them from guesses. Run the app, or a driver, when the code does not make it clear.
5. Link the ODD specs (`file#S<n>`) and the drivers that exercise each feature.
6. Set `feature_map` in `.gentle-ai/trust.yaml`, and run `gentle-ai trust check --cwd <project-root>` until it is clean.

## Commands

```bash
gentle-ai trust check --cwd <project-root>          # includes feature-map-stale
gentle-ai trust check --cwd <project-root> --json   # machine-readable violations
```
