# Backend Testing & CI/CD Plan

> **Scope:** the Go backend in this repo (`BusLounge/Passenger-app-backend`). App (Flutter) testing is out of scope and will be planned separately.
> **Goal:** a test suite we trust enough that a green pipeline can deploy the backend automatically.
> **Status:** Phase 0 mostly done (see [§3](#3-phase-0-green-baseline--ci)); later phases not started.

---

## 1. Starting point

Measured on 2026-12-02, before Phase 0.

| | Backend (Go 1.26) |
|---|---|
| Test files | 7 (`internal/database`, `internal/middleware`, `internal/services` ×4, `pkg/jwt`, `pkg/sms` ×2, `pkg/validator`) |
| `go test ./...` | ❌ 14 failing tests in 3 packages (fixed in Phase 0) |
| Coverage | **2.5% overall**: `handlers` 0%, `services` 7.6%, `database` 1.7%, `pkg/jwt` 82%, `pkg/sms` 10%, `pkg/validator` 98% |
| Formatting | 62 files not `gofmt`-formatted (fixed in Phase 0) |
| CI | none (added in Phase 0) |
| Deploy | Render, `autoDeploy: true`: every push deploys, with no checks |

**Things in the code that make testing harder**

1. **The router is built inside `main()`.** All 227 routes are registered inline in `cmd/server/main.go` (lines ~415–1200). Tests can't build the real router without starting the whole server.
2. **There are almost no interfaces.** Only 7 repository interfaces exist. Services and handlers take concrete types, so mocking them would mean refactoring a lot of code first.
3. **Some outside URLs are hard-coded**, so tests can't point them at fake servers:
   - OneSignal (`booking_orchestrator_service.go`, `https://onesignal.com/api/v1/notifications`)
   - Payable payment URLs (`payable_service.go`, `booking_orchestrator_service.go`)
   - Dialog's URL-method endpoint (`pkg/sms/dialog_gateway_url.go`)
   - Open-Meteo geocoding (`search_repository.go`)
4. **The database is Supabase-specific.** The schema dump (`airport/database/passenger_app_db_schema_2026-11-27.sql`: 117 tables, 30 functions, 31 triggers) needs Supabase's roles (`anon`, `authenticated`, `service_role`), the `auth` and `storage` schemas, and the `pg_net` and `pg_cron` extensions. A plain `postgres` container won't load it as is.

---

## 2. Strategy

```mermaid
flowchart LR
    U["Unit tests<br/>pure logic: validators, prices,<br/>route validation, parsers,<br/>middleware<br/><i>no DB, no network</i>"]
    I["Integration tests<br/>repositories + services against a<br/>real Supabase Postgres<br/><i>build tag: integration</i>"]
    A["API tests<br/>real Gin router via httptest,<br/>real DB, fake outside services<br/><i>build tag: integration</i>"]
    E["Smoke tests after deploy<br/>/health, search, auth"]
    U --> I --> A --> E
```

Principles:

- **Use a real database instead of mocks.** The code has few interfaces, and most bugs are in SQL and transactions anyway. A real Postgres loaded from the schema catches far more than `sqlmock`, which also breaks every time a query changes. That's what happened to the 9 user-repository tests removed in Phase 0. Keep `sqlmock` only where it's already used and working (`internal/services` OTP tests).
- **Fake only what is outside our control:** Dialog SMS, PayHere, Payable, OneSignal, Magiya and Open-Meteo. Use `httptest.Server` fakes, the same way `test/search/magiya_service_test.go` does.
- **Test by risk.** Money and login come first: auth/OTP, booking intent → payment → confirm, wallet and webhooks. Admin and bus-owner CRUD comes last.
- **A test for every bug fix.** Each bug fixed from now on gets a test that fails before the fix.
- **Coverage only goes up.** The floor is today's number (2.5%). A pull request may not lower it. There's no arbitrary target.

---

## 3. Phase 0: green baseline + CI

| Step | Status |
|---|---|
| Fix `pkg/validator` tests. The code accepts `074` and `079` (both listed as valid); the tests still treated them as invalid. Updated the tests and used `069`, `073` and `080` as invalid examples | ✅ done |
| Fix `internal/middleware`: `TestAuthMiddleware_InvalidAuthFormat` exposed a **real crash**. A non-Bearer `Authorization` header shorter than 20 characters made the middleware slice `authHeader[:20]` and panic (500 instead of 401). Now it logs only the header length; added test cases for a 1-character header and a long one | ✅ done |
| Remove `internal/database/user_repository_test.go`: 9 tests whose `sqlmock` expectations no longer matched the repository's queries (and whose mock didn't support `Get`). They'll be replaced by real-DB tests in Phase 2 | ✅ done |
| `gofmt -w` the whole repo (62 files, whitespace only) | ✅ done (commit separately, see below) |
| `.github/workflows/ci.yml`: gofmt check, `go vet`, `go build`, `go test -race` with coverage | ✅ done |
| `make ci` runs the same checks locally | ✅ done |
| Protect `Development_Branch` on GitHub: pull requests only, `backend-ci` must pass, branch up to date | ⏳ repo admin (GitHub → Settings → Branches) |
| Try loading the test database (§4.1) | ⏳ needs Docker running + Supabase CLI installed |

**Commit Phase 0 as two commits** so the formatting doesn't hide the real changes:

```bash
# 1. Test fixes, middleware crash fix, CI
git add pkg/validator/phone_test.go internal/middleware/auth_middleware.go \
        internal/middleware/auth_middleware_test.go internal/database/user_repository_test.go \
        .github/workflows/ci.yml Makefile docs/TESTING_AND_CI_PLAN.md docs/INDEX.md
git commit -m "test: fix outdated tests, middleware panic on short auth header; add CI"

# 2. Formatting only
git add -u -- cmd internal pkg tools
git commit -m "style: gofmt"
```

(Leave the deleted `.env.example` out of both commits, as before.)

**Related latent crashes found while fixing the middleware** (not yet fixed; each needs a test first):
- `internal/handlers/auth_handler.go`: logs `ESMSQK[:3]`, which panics if the key is shorter than 3 characters.
- `internal/services/payable_service.go`: logs `MerchantKey[:10]`, which panics if the key is shorter than 10 characters. It also logs the full request payload.

---

## 4. Phase 1: test infrastructure (≈3–5 days)

### 4.1 Test database

**Preferred:** the Supabase CLI local stack (`supabase start`). It provides the Supabase roles, the `auth` and `storage` schemas, and the `pg_net` and `pg_cron` extensions, so the production schema dump loads unchanged. It runs in GitHub Actions through `supabase/setup-cli`. Local setup: Docker Desktop running, plus `brew install supabase/tap/supabase`.

**Fallback:** if the CLI is too slow or flaky in CI, keep a test copy of the schema (`testdata/schema_test.sql`) generated from the dump by a script. The script:
- removes `pg_net`, `pg_cron`, `pg_stat_statements`, the RLS policies, the realtime publication and storage buckets
- creates a stub `auth.users (id uuid primary key)` and the three roles

Then a plain `postgres:17` service container is enough.

Either way:
- **Copy the schema into this repo** (`testdata/schema.sql`) so CI can read it. Today it lives outside the repo, in `airport/database/`.
- **Keep it current.** Every schema change must update this file. CI loads it, so a mismatch fails fast.
- **Never point tests at the live Supabase project.** `testutil.NewDB` should refuse any URL that isn't localhost.

### 4.2 `internal/testutil` package

| Helper | Purpose |
|---|---|
| `testutil.NewDB(t)` | Connects to `TEST_DATABASE_URL` (skips the test if unset), registers `t.Cleanup` to `TRUNCATE … CASCADE` the tables used |
| `testutil.Seed…` builders | e.g. `SeedPassenger`, `SeedRouteWithStops`, `SeedScheduledTrip`, `SeedLounge`, `SeedWallet(t, db, userID, balance)` with sensible defaults, so each test states only what matters |
| `testutil.NewRouter(t, deps)` | Builds the real Gin router (needs refactor 4.3‑1) |
| `testutil.AuthHeader(t, userID, role)` | Signs a JWT with the test secret |
| `testutil.FakeDialog`, `FakePayHere`, `FakePayable`, `FakeOneSignal`, `FakeMagiya` | `httptest` servers that record requests and return scripted responses, including failures and timeouts |

Integration and API test files start with `//go:build integration`. Plain `go test ./...` stays fast and needs no database. CI runs the `integration` set as a separate job with `-p 1`, so packages don't truncate each other's data.

### 4.3 Small refactors that make testing possible

Each one is behaviour-neutral and goes in its own pull request.

1. **Move the router out of `main()`.** Put router construction in `internal/server.NewRouter(cfg, deps) *gin.Engine`. `main()` keeps config loading, DB connection, background jobs and `ListenAndServe`. This is the single most valuable change.
2. **Make outside URLs configurable** through `config` and env, with today's values as defaults: OneSignal, Payable gateways, the Dialog URL method, Open-Meteo. Magiya already is.
3. **Keep background jobs out of the router.** The intent-expiration and trip-generator jobs must be started explicitly from `main()`, never as a side effect of building the router.
4. **Report the commit in `/health`.** Return the running commit (`RENDER_GIT_COMMIT`, which Render sets automatically) instead of the static `version`. The smoke job (§6) uses it to know the new build is live.

### 4.4 CI integration job (draft)

Add to `.github/workflows/ci.yml` once 4.1 works:

```yaml
  integration:
    name: Integration + API tests
    runs-on: ubuntu-latest
    needs: unit
    timeout-minutes: 20
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - uses: supabase/setup-cli@v1
      - name: Start local Supabase
        run: supabase start   # trim unused services with -x once the trial shows what's needed
      - name: Load schema
        run: psql "postgresql://postgres:postgres@127.0.0.1:54322/postgres" -v ON_ERROR_STOP=1 -f testdata/schema.sql
      - name: Run tests
        env:
          TEST_DATABASE_URL: postgresql://postgres:postgres@127.0.0.1:54322/postgres
          JWT_SECRET: test-secret
          JWT_REFRESH_SECRET: test-refresh-secret
          SMS_MODE: production      # so A2 checks the real production path
        run: go test -tags=integration -race -p 1 -coverprofile=coverage-int.out ./...
```

---

## 5. Phase 2: test cases (≈2–3 weeks, in priority order)

✱ = integration/API test (real DB). Everything else is a pure unit test.

### P1: Auth and sessions
| # | Case | Expect |
|---|---|---|
| A1 ✱ | `POST /auth/send-otp` with a valid phone | 200; row in `otp_verifications`; the Dialog fake received a message containing the code |
| A2 ✱ | **`SMS_MODE=production` never returns the OTP in the response** | the response body has no code (security check) |
| A3 ✱ | Invalid or badly formatted phone | 400, no OTP row, no SMS |
| A4 ✱ | Phone or IP rate limit exceeded | 429 |
| A5 ✱ | Dialog fails or times out | 5xx; OTP deleted; phone rate limit refunded (extends `otp_rollback_test.go`) |
| A6 ✱ | `verify-otp` with the correct code, new number | user created, access and refresh tokens returned |
| A7 ✱ | `verify-otp` with the correct code, existing user | same user, no duplicate |
| A8 ✱ | Wrong code ×3, then the correct code | attempts decrease, then locked (correct code rejected) |
| A9 ✱ | Expired code (set `expires_at` in the past) / code reused | rejected |
| A10 ✱ | `verify-otp-staff`, `verify-otp-lounge-owner` | only users with the matching role get through |
| A11 ✱ | `POST /auth/refresh` with valid, expired and revoked tokens | new pair / 401 / 401 |
| A12 ✱ | `POST /auth/logout`, then refresh with the old token | 401 |
| A13 | Auth middleware: missing header, malformed header, expired token, wrong role | 401 / 401 / 401 / 403. Format cases done in Phase 0; add expiry and role cases |
| A14 ✱ | **Every protected route rejects a request with no token.** One table-driven test loops over `router.Routes()` and calls each non-public route without auth | 401 for every route not on an explicit public list. This covers all 227 routes cheaply and catches a route accidentally left open |

### P1: Booking intent → payment → confirm
| # | Case | Expect |
|---|---|---|
| B1 ✱ | `POST /booking/intent` for free seats | intent `held`, seats held until the TTL |
| B2 ✱ | A seat already held by another intent | partial availability / conflict; the other user's hold is not touched |
| B3 ✱ | **Two users hold the same seat at the same moment** (goroutines) | exactly one succeeds |
| B4 ✱ | Transit (2 legs) and round trip intents | the correct legs and seats are held |
| B5 ✱ | `PATCH /booking/intent/:id/add-lounge` | lounge line added, total updated; unknown lounge → 400; someone else's intent → 403/404 |
| B6 ✱ | `POST /booking/intent/:id/initiate-payment` | payment reference created; amount = bus + lounges |
| B7 ✱ | `POST /booking/confirm` after a successful payment | bookings created, seats `booked`, intent `confirmed` |
| B8 ✱ | **`confirm` called twice** (the app does this today) | same result; no duplicate bookings, no double wallet charge |
| B9 ✱ | Confirm with wallet payment and too little balance | rejected; no booking; balance unchanged |
| B10 ✱ | Confirm an expired or cancelled intent | rejected |
| B11 ✱ | `POST /booking/intent/:id/cancel` | seats released |
| B12 ✱ | The intent-expiration job runs on expired intents | seats released, status `expired`; intents that haven't expired are untouched |
| B13 ✱ | `POST /payments/payhere/webhook` with a valid `md5sig` | payment recorded, booking confirmed |
| B14 ✱ | PayHere / Payable (`/payments/webhook`) webhook with an invalid signature | rejected, **no state change** |
| B15 ✱ | The same webhook delivered twice | handled once |

### P1: Wallet
| # | Case | Expect |
|---|---|---|
| W1 ✱ | `GET /wallet` for a new user | 0 balance (or created on demand) |
| W2 ✱ | `POST /wallet/topup/confirm` with a valid / tampered hash | credited / rejected |
| W3 ✱ | `POST /wallet/withdraw` for more than the balance | rejected |
| W4 ✱ | After any sequence of operations | balance = sum of the transaction records |

### P2: Search and Magiya
| # | Case | Expect |
|---|---|---|
| S1 ✱ | `POST /search`: direct route between two seeded stops | trip returned with the correct fare and times |
| S2 ✱ | Stops 4 km off the route | found by the 6 km radius step; at 20 km → no results, no error |
| S3 ✱ | Transit (two routes sharing a stop) | transit option returned |
| S4 ✱ | Date filter / past date | only that day's trips / validation error |
| S5 ✱ | `GET /search/autocomplete`, `GET /search/popular` | prefix matches, limit respected |
| S6 | Magiya timeout, 5xx, stale cache, cooldown | ✅ already covered (`magiya_service_test.go`) |
| S7 ✱ | Magiya down during `/magiya/schedules` | 503 within the cooldown, no hang |

### P2: Staff, lounges, active trips
| # | Case | Expect |
|---|---|---|
| T1 ✱ | `GET /staff/trips/:id/bookings` | returns that trip's bookings. **Currently fails:** the handler reads `c.Param("trip_id")`. Write this test first, then fix |
| T2 ✱ | Staff can only see trips for their own bus | 403 for other buses |
| T3 ✱ | Lounge booking create / cancel; the lounge owner sees it | correct state on both sides |
| T4 ✱ | Active trip start → location update → end | state transitions valid; invalid transitions rejected |

### P3: Pure logic and everything else
- `pkg/validator`, `pkg/jwt`, `pkg/sms` (`FlexString` is already covered)
- `trip_route_validator.go`, fare and lounge price calculation, `trip_generator_service.go` date and recurrence rules
- The latent crashes from Phase 0 (`ESMSQK[:3]`, `MerchantKey[:10]`)
- Admin, bus owner, permits, master routes, seat layouts: one happy path and one forbidden path per resource

---

## 6. Phase 3: continuous deployment

```mermaid
flowchart LR
    PR["Pull request"] --> CI{"backend-ci green?"}
    CI -- no --> Fix["Fix and push"] --> CI
    CI -- yes --> Review["Review"] --> Main["Merge to Development_Branch"]
    Main --> CI2{"CI on Development_Branch green?"}
    CI2 -- yes --> Render["Render deploys<br/>(autoDeployTrigger: checksPass)"]
    Render --> Smoke["Smoke job: wait for /health to show<br/>the new commit, then run smoke tests"]
    Smoke -- fail --> Alert["Alert + roll back in Render"]
```

- **Deploy only after checks pass.** In `render.yaml`, replace `autoDeploy: true` with `autoDeployTrigger: checksPass`. Check the current field name in Render's Blueprint docs before changing it. Render then deploys only commits whose GitHub checks passed.
- **Deploys come from `Development_Branch`, not `main`.** Day-to-day work happens on feature branches merged through pull requests, not by pushing to the branch Render deploys (currently `Bimsara_Working_Branch`).
- **Staging environment:** a second Render service plus a second Supabase project loaded from the same schema. Settings:
  - `SMS_MODE=dev`
  - PayHere/Payable sandbox
  - Magiya stage

  Real users' data is never used for testing.
- **Smoke tests after each deploy:** a GitHub Action on `Development_Branch`
  1. polls `/health` until it reports the new commit (needs refactor 4.3‑4);
  2. runs `scripts/smoke.sh`, built from `test/scripts/test_search_api.sh`, which checks `/health`, `/api/v1/search/health`, a search request and an unauthenticated call to a protected route (expecting 401);
  3. against staging only, adds `send-otp` → `verify-otp` using the dev-mode code.

  On failure: notify (GitHub, email or Slack) and roll back in Render (one click to the previous deploy). Secrets needed: `STAGING_BASE_URL`, `PROD_BASE_URL`.
- **Database migrations:** for now, schema changes are applied by hand. When a pull request changes the schema, it must also update `testdata/schema.sql` and include the migration SQL in `scripts/migrations/`. Automating migrations (e.g. `golang-migrate` in a Render pre-deploy command) is a later step.

---

## 7. Conventions

- **File layout:** all tests live under `test/`, in one folder per feature (`auth`, `sms`, `assistance`, `booking`, `lounge`, `payment`, `search`, `trips`, `utils`). They are outside the packages they test, so private code they need is exposed in that package's `testing_hooks.go` (names end in `ForTest`, for tests only). Integration and API tests use `//go:build integration`. Coverage needs `-coverpkg=./...` (`make ci` and `make test-coverage` set it).
- **Test names:** `Test<Unit>_<Scenario>` (e.g. `TestConfirmBooking_CalledTwiceIsIdempotent`). Use table-driven tests for input variations.
- **No sleeps for timing.** Use client timeouts on fakes, or set timestamps (e.g. `expires_at`) directly in the DB.
- **No real network.** Unit tests must pass offline.
- **Make targets:** `make ci` (exists: same as CI), `make test-integration` (Phase 1: starts the local DB if needed), `make test-coverage` (exists).
- **Pull request rule:** new endpoints and bug fixes come with tests. A reviewer can block a pull request that lowers coverage.

---

## 8. Milestones

| Milestone | Contents | Estimate (1 developer) |
|---|---|---|
| **M0** | Phase 0: green baseline, gofmt, CI, branch protection, test DB trial | ✅ mostly done; trial + branch protection left |
| **M1** | Phase 1: `testutil`, schema in repo, integration job in CI, router moved out of `main()`, configurable URLs | 3–5 days |
| **M2** | P1 tests: auth A1–A14, booking B1–B15, wallet W1–W4 | 1 week |
| **M3** | P2 tests: search, staff (with the T1 fix), lounges, active trips | 3–5 days |
| **M4** | P3 tests + latent crash fixes | 2–4 days |
| **M5** | Phase 3: `checksPass`, staging environment, smoke job | 2–3 days |

Each milestone is useful on its own. CI protects whatever has been written so far.

---

## 9. Open decisions

1. **Test DB approach:** Supabase CLI or a stripped schema with plain Postgres. Decide after the trial.
2. **Branch model:** decided: `Development_Branch` is the CI/CD branch; work reaches it through pull requests. Still open: short-lived feature branches (recommended) or long-lived personal working branches.
3. **Staging cost:** a second Render service and Supabase project. The free tiers may be enough for staging.
4. **Coverage reporting:** CI log only, or a service such as Codecov for pull request comments.
