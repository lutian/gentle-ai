# gentle-trust — agent trust layer (feedback loop, agent evals, guardrails)
Objective: opt-in `gentle-ai trust` feature so agents prove, evaluate, and constrain their own work and deliver a verified PR the user only merges. Branch: `feat/gentle-trust`; base: `c26d38c04`. Track A only (harness); applying it to a product (viviplay) is out of scope here.
Delivery: ask-on-risk, chain strategy `feature-branch-chain`, local only: work-unit commits stay on `feat/gentle-trust`, nothing is pushed until the whole feature works, and the user opens the PR. Upstream: build first, design issue later. Runner: Go tests with isolated temporary homes (Go 1.25.10 toolchain not yet installed locally).

## Specs

- S1 — Embedded in the gentle-ai fork as a user feature: "embutida no gentle-ai/gentle-shell, a principio criaria uma feature minha e faria os testes necessários, caso o sistema funcionar posso propor um PR para eles avaliarem". Opt-in and off by default so non-users are unaffected (assumption, derived from the upstream goal). Command family `gentle-ai trust ...`; per-project config file (new; location to be fixed in T1).
- S2 — Runtime-agnostic: "o gentle-ai pode ser usado com codex, cursor, opencode, pi, etc." Core in Go CLI; thin per-runtime adapters through the existing `agents.Adapter` mechanism.
- S3 — Separation from products: "temos que desenvolver e entregar o gentle-trust, uma vez que estiver fechado pegamos qualquer projeto (neste caso viviplay) e aplicamos o gentle-trust para testar o desenvolvimento". Development targets in-repo fixture apps (assumption: minimal Kotlin/Compose Android app, minimal FastAPI API, minimal web page, with planted bugs) that double as the feature's own e2e tests.
- S4 — Pillar 3, guardrails: "Skill 'Não faça X' -> Guardrail (Bloqueia se o agente faz X)". Origin: "Base global e opinativa" with per-project disable/extend. Examples from the request: ban `useEffect` in React, ban explanatory code comments, one folder per feature, forbid mixing code that must stay apart.
- S4a — Initial global base approved by the user ("aprovo a lista"): (1) all languages: no explanatory comments in code (public API doc comments allowed); (2) all languages: feature isolation, a feature folder imports another feature only through its public surface; (3) React/TS: no `useEffect`; (4) Kotlin/Compose: no `LaunchedEffect`/`DisposableEffect` in screens (effects live in the ViewModel); (5) Python/FastAPI: routers do not access the database directly (no `session.execute`/`select()` in the HTTP layer). Assumptions for the deterministic engine: a feature's public surface is its top level (nested folders/packages are private); the HTTP layer is any Python file importing `fastapi`; per-project extension uses custom regex rules.
- S5 — Legacy handling: "Baseline". Existing violations are recorded; only new violations block. The baseline may only shrink; growing it blocks (anti-shortcut rule).
- S6 — Enforcement point independent of runtime: `gentle-ai trust` check in pre-commit, CI, and before opening the PR; native runtime hooks only as reinforcement.
- S7 — Pillar 1, feedback loop: "O agente interage com a aplicação como se fosse uma pessoa normal, abrir o projeto e navegar as telas, clicar nos botões, preencher formulários, etc., e ver se os resultados são os esperados." Versatile drivers: "se for uma web será o playwright, se for um app será outra coisa, tem que ser versátil". First driver: Android (native Kotlin/Compose), then HTTP and Playwright.
- S8 — Environment: "Docker compose por projeto"; isolated, disposable environment per feature (project prefix, free ports).
- S9 — Feature map: "Gerado e mantido pelo agente". Expected behavior comes from the ODD `S#` specs, never from the map. A stale map blocks.
- S10 — Exploration becomes committed E2E tests: "Sim, vira teste E2E commitado". Editing or deleting an existing E2E test without an `S#` justification blocks.
- S11 — PR evidence package: "todos, checklist de specs e gravação ou capturas (nos casos que tenha telas) obrigatórios". Contents: spec checklist, recordings/screenshots, feedback-loop log, guardrail report, risk summary. Missing mandatory parts block PR creation. Storage: "Artifacts do GitHub Actions".
- S12 — Autonomy boundary: "PR aberto e verificado, eu só faço o merge". The agent never merges.
- S13 — Pillar 2, agent evals: coordinator writes the exam (acceptance criteria), parallel candidates use the skill, a judge scores, the coordinator revises the skill and repeats. Trigger: "automático". Limits: "máximo 3 iterações e 3 agentes". Dedupe against existing skills. User is on a Pro subscription (usage limit, not money).
- S14 — Eval blocking rule (user correction): "se o desenvolvimento precisa que a skill funcione e a skill não funciona bem, continuar o desenvolvimento pode gerar erros indesejados." A skill on the current task's path blocks that task until it passes; after 3 failed iterations it becomes a Needs your decision item. Skills off the path are queued. Usage exhaustion pauses, never skips.

## Tasks

- T1 [S1] — `trust init|status --cwd <root>` and opt-in `.gentle-ai/trust.yaml` (`version: 1`, `enabled: true`, strict fields), help and docs. Route: inline (small unit, no writer reason). Status: done. RED observed (undefined `Load`, `RunTrust`); GREEN: `go test ./internal/trust/` ok, `go test ./internal/app/` ok (224s), `go test -timeout 45m ./internal/cli/` ok (1051s), refusal ratchet ok, deadcode ratchet no new entries (its stale-entry note pre-exists on base). Commit: `cfe1a9e4e`. Native assess: medium, `under_budget` (pending in slice). Risk: none (adds a command; touches no existing command behavior).
- T2 [S3] — Fixture apps (Android, FastAPI, web) with planted bugs under `testdata/trust/fixtures/`. Route: inline. Status: done. Evidence: API in isolated compose project `trustfx-api` returned `{"id":2,"name":"b"}` for `GET /items/1` (defect reproduced); Android flow `.maestro/answer-no.yaml` failed on emulator `gentle-trust-35` with `Assertion is false: "No: 1"` (screenshot showed Yes: 1, No: 0), and passed (exit 0) on a scratch copy with the defect fixed. Web fixture written; its behavior check moves to T8 with the Playwright driver. Authored ~300 lines plus generated Gradle wrapper scripts. Risk: none (test data only).
- T3 [S4, S4a] — Guardrail rule engine (own deterministic lexer for Kotlin/TS-JS/Python; `internal/verify` not reused: it models install-time pass/fail checks with rollback, not per-line violations), global base of five rules, per-project `guardrails:` overrides (`disable`, `feature_roots`, `custom` regex rules), `gentle-ai trust check --cwd <root> [--json]`. Route: inline. Status: done (`ad85069a5`, review fix `dfc2a5bab`; see L8); RED observed (undefined `Violation`, then five failing `TestRunTrustCheck*`); GREEN `go test ./internal/trust/`, focused cli/app tests and refusal ratchet; end-to-end binary run on a scratch copy of the fixtures reported the 4 planted violations and none on the original fixtures; full suites ok (`trust`, `app` 156s, `cli -timeout 45m` 778s). Commit: `ad85069a5`. Risk: none (new command; init/status parsing shares the argument check and their existing tests pass).
- T4 [S5] — Shrink-only baseline and anti-cheat rules. Route: inline. Status: done. RED: `undefined: BaselineFrom`, then 6 CLI tests failing; GREEN: `internal/trust` and `TestRunTrust*` plus refusal ratchet pass; e2e on a fixtures copy: init records baseline, disabling after enablement blocks with `guardrails-weakened`. Commit: `feat(trust): add shrink-only baseline and anti-cheat checks`. Risk: none (new subcommand and flag; init output gains one line, its test updated per S5).
- T5 [S6] — Runtime-agnostic enforcement install (git pre-commit, pre-pr gate). Route: inline. Status: pending.
- T6 [S7, S8] — Driver interface and per-feature Compose environment isolation. Route: inline. Status: pending.
- T7 [S7] — Android driver (emulator, flows, recording). Route: inline. Status: pending.
- T8 [S7] — HTTP and Playwright drivers. Route: inline. Status: pending.
- T9 [S9] — Feature map generation skill and staleness guardrail. Route: inline. Status: pending.
- T10 [S7, S10] — Feedback-loop skill and E2E conversion with test-edit guard. Route: inline. Status: pending.
- T11 [S11] — CI workflow template: run E2E, record, upload artifacts. Route: inline. Status: pending.
- T12 [S11, S12] — Evidence package and PR generation with mandatory-part gate. Route: inline. Status: pending.
- T13 [S13, S14] — Eval loop: trigger, dedupe, exam, candidates in worktrees, judge, revise, block/queue, pause. Route: inline. Status: pending.
- T14 [S2] — Per-runtime adapters for trust skills and hooks. Route: inline. Status: pending.

## Log

- L1 (2026-11-24) — Original request, verbatim:
  > Vi um vídeo de Lauren Tan, a engenheira de software de spacex que criou grok bot, ela falou que utiliza muitos agentes de IA para fazer desenvolvimento e não valida o código na entrega, senão que os próprios agentes validam o próprio código, a ideia por trás está na confianza nos agentes, constituída em 3 pilares:
  >
  > 1- Feedback loop
  >
  > - Ensinar a meus agentes a comprovar o seu trabalho (para evitar eu ser o gargalo)
  > Como fazer isso?
  > - O agente interage com a aplicação como se fosse uma pessoa normal, abrir o projeto e navegar as telas, clicar nos botões, preencher formulários, etc., e ver se os resultados são os esperados.
  > Como sabe o agente onde está cada funcionalidad?
  > - Mediante um Feature Map, que explica onde está cada coisa, para que serve e como se usa (ex: barra lateral -> Vista >> painel)
  > - Com isso o agente consegue reproduzir o erro/bug e resolve-lo. Ou seja, fecha o feedback loop (o agente faz o código, testa o fluxo, encontra um bug, resolve o bug, testa de novo) hasta conseguir finalizar a tarefa. Com isso garantizo que o código é o certo.
  >
  > 2- Agent Evals (para garantir que o código escrito pelos agentes seja bom e escalável com boas práticas)
  >
  > - Converter os erros dos agentes em skills que possam utilizar posteriormente, utilizando evals que uns agentes utilizam para avaliar o desempenho de outros agentes.
  >
  > a. Agente coordinador prepara um exame para avaliar o agente que vamos avaliar (quais critérios de aceite deve aprovar)
  > b. Lança varios agentes em paralelo para realizar uma tarefa utilizando essa skill
  > c. Ao finalizar, outro agente evalua o resultado dos agentes, quais seguiram as intruções e quais não, e define uma pontuação a cada agente.
  > d. se os resultados não são bons o suficiente, o coordinador pode modificar a skill e repetir o exame até todos os agentes passarem a evaluação (Aqui temos um eval loop: skill -> agentes -> exame -> revisar skill -> volta a skill. Deixando a skill muito mais confiável)
  >
  > 3- Guardrails (para evitar que os agentes não possam pular instruções das skills)
  >
  > - Skill "Não faça X" -> Guardrail (Bloqueia se o agente faz X)
  > - No vídeo ela fala que tem banido o uso de "useEffect" em react (por exemplo), também baniram os comentários de código (muitas vezes os agentes deixam muita explicação comentada nos métodos)
  > - cada feature está separada numa pasta, para quando o agente tiver que trabalhar em algo específico já sabe onde encontrar. E proibe misturar partes do código que devem ficar afastadas.
  >
  > Por que fez desse jeito, porque os agentes tentam encontrar o caminho mais curto para resolver um problema, então a melhor forma de resolver essa questão é que o caminho mais curto seja o melhor caminho para o agente.
  >
  > Então basicamente ela conseguiu fazer desenvolvimento quase sem ter fazer code review.
  >
  > Então a minha ideia é tomar o que ela fez e aplica-lo nos meu projetos, como uma camada acima (ou embutida nele) de gentle-ai/gentle-shell que consiga fazer isso, deixar os agentes bem autónomos, entregando código sem eu ter que avaliar o que foi feito em cada feature.
  >
  > Preciso que me faça todas as perguntas necessárias para criar um plano para implementar essa ideia.
- L2 (2026-11-24) — Planning answers captured in S1–S14. Fork `lutian/gentle-ai` cloned; extension points mapped: command dispatch `internal/app/app.go:112-170`, skills `internal/assets/skills/<id>` via `agents.Adapter`, gates `reviewtransaction.GateKind`, headless runners `internal/reviewerprovider` and `internal/agentbuilder/engine.go`, checks `internal/verify`, ratchet precedent `scripts/deadcode-ratchet.sh` (not strictly shrink-only). No overlap with drivers, feature map, skill evals, or a guardrail engine.
- L3 (2026-11-25) — User correction, verbatim: "estamos misturando uma mudança importante dentro do arnês de gentle-ai com um projeto. Ao meu ver, temos que separar os projetos". Then: "construir primeiro, depois abrimos a issue. Aqui vamos fazer só a trilha A". Upstream constraints to honor later: approved issue first, 400-line PR limit, AI-use disclosure, no `Co-Authored-By` for AI (`AI_POLICY.md:38`).
- L4 (2026-11-25) — Go 1.25.10 installed at `~/.local/go` (checksum verified, user approved). T1 implemented; `internal/cli` full suite exceeds the default 10m `go test` timeout on this WSL host, rerun with `-timeout 45m`.
- L5 (2026-11-25) — Delivery decision, verbatim: "não pode ir para main de jeito nenhum, porque eles aceitam um PR. Mas a gente não vai enviar commits para gentle-ai até não ter tudo funcional, e aí eu vou abrir o PR".
- L6 (2026-11-25) — Local toolchain for drivers: JDK 17 (`~/.local/jdk-17`), Android SDK (`~/Android/Sdk`, installed through the new `android --no-metrics sdk install` CLI; `sdkmanager` now delegates to it), AVD `gentle-trust-35` (android-35 google_apis x86_64), Maestro 2.12.1 (`~/.maestro`; analytics on by default, drivers must export `MAESTRO_CLI_NO_ANALYTICS=1`). Emulator needs the user in group `kvm` (done by the user). Fixture Compose `testTagsAsResourceId` needs `@OptIn(ExperimentalComposeUiApi::class)`.
- L7 (2026-11-25) — Native review of slice `c26d38c04..8ec21bccc` (T1+T2): assessed high (executable `gradlew` mode); user granted consent; lenses readability + reliability; approved, acknowledged, authority burned (lineage `review-a997c6c76a0663e3`). Required `gentle-ai sync --agent claude-code` first (stop `managed_assets_outdated`, user approved). Informational follow-ups applied in the next commit: atomic `init` (temp file + link, R3-partial-init-file), distinct missing-version error (RED observed), tests for `enabled: false` and malformed status, neutral `gitShowTopLevel` helper (R2-codegraph-helper-coupling), single usage constant. Left as-is: subcommand-level `--help`, fixture defect wording.
- L8 (2026-11-25) — T3 committed `ad85069a5`. Native review of `8ec21bccc..ad85069a5` (assessed high: `process_boundary`, git subprocess in `internal/cli/trust.go`); user granted; lenses risk, readability, reliability. Reliability raised CRITICAL `R3-lexer-line-drift-unterminated-string` (comment line numbers drift after a quoted string cut by a newline). Fixed with RED (comments reported 2 lines early) then GREEN, commit `dfc2a5bab`. The provider targeted validator failed twice with `claude reviewer transport failed: signal: killed` at ~10 min, mutation not started; per bounded retry no third attempt. User decision, verbatim: "liberar e seguir com o T4". Lineage `review-82895e2b2f27fe5c` released with `gentle-ai review abandon` (reason operator_disposition, actor lutian). The fix is proven only by its regression test and suites, not by the native validator.
- L9 (2026-11-25) — T4: baseline `.gentle-ai/guardrails-baseline.txt` keyed by file+rule→count; `trust init` records it; `trust baseline --tighten` only lowers; `trust check [--base-ref <ref>]` blocks keys over their count plus `baseline-growth` and `guardrails-weakened` against the base (default HEAD; a base without trust config is a bootstrap and passes). No human override flag.
- Next step: T5 enforcement install. Next review base: `8ec21bccc`.
