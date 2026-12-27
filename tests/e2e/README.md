# E2E (Playwright)

Browser-level coverage for paths a Go unit test can't reach: real keypresses, real `fetch()`
calls, real cookies. See CLAUDE.md §10 priority 6 and issue #100.

## Running locally

1. Install deps once: `npm install` (repo root), `npx playwright install --with-deps chromium`.
2. Start a dev server: `go run ./scripts/run-app start` (run-app skill). This also brings up
   Postgres and the app container; migrations apply at startup.
3. `npx playwright test`
4. When done: `go run ./scripts/run-app stop`

To test a server somewhere else (e.g. one built from a worktree), set `E2E_BASE_URL`; the default
is `http://localhost:3000`. The server's `ORIGIN` must match it.

## Accounts and the sign-up limit

`accounts.setup.ts` runs first and signs up two throwaway accounts, an owner and a learner, saving
each session and email under `.auth/` (gitignored). Specs load a saved session rather than signing
up or logging in. The shared seeded `test@test.com` account is never touched (CLAUDE.md §16 --
DB-backed tests stay scoped to their own rows and tolerate a populated database), and because specs
share the two accounts, each one names its own decks uniquely.

Sign-ups are limited to 5 per IP per hour (`internal/auth/auth.go`). A run uses 3: the two above
and one for the Study All test, which needs an account with only its own decks. That leaves 2 for
CI's retries. The count is held in the server's memory, so restart the server if repeated local
runs use it up.

`accounts.spec.ts` logs in through the form (20 logins per IP and 5 per email, per 15 minutes),
because joining a set ends the saved session's token. The file uses 4 logins per email, which leaves one
for a retry.

Not auto-started via Playwright's `webServer` option: `run-app start` also owns
Postgres and the app image build, which is more than Playwright's process-per-run model fits, and
CLAUDE.md's dev-server rule is explicit-start-only.
