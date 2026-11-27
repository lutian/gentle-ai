# Trust fixtures

Minimal apps that `gentle-ai trust` drivers run against during development and in its own end-to-end tests.
Each fixture ships one planted defect so the feedback loop has something real to find, reproduce, and fix.

| Fixture | Driver | Planted defect (expected vs actual) |
|---------|--------|-------------------------------------|
| `api/` | HTTP | `GET /items/{id}` must return the item with that id; it returns the next item (off by one). |
| `web/` | Playwright | Submitting the form must append the name to the end of the list; it is inserted at the top. |
| `android/` | Android (Maestro) | Tapping **No** must increment the No counter; it increments the Yes counter. |

Driver flows: `api/.trust/items.yaml` (`http`), `web/e2e/add-name.spec.ts` with `web/playwright.config.ts` (`playwright`; run `npm install` in a copy first), `android/.maestro/answer-no.yaml` (`android`).

Never fix a planted defect in place: tests copy the fixture into a temporary directory first.
