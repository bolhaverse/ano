# AGENTS.md — ano


## Commands

```sh
gofmt -l .                  # must print nothing
go vet ./...
go test -p 1 ./...          # what CI runs (no -race: CI builds with CGO_ENABLED=0)
go install golang.org/x/vuln/cmd/govulncheck@v1.9.0 && "$(go env GOPATH)/bin/govulncheck" ./...
~/storage/bin/sec-check .   # the CI security gates, locally
docker build --build-arg BUILD=local -t ano:local .
```

Run it: `go run .` with the ANO_* variables of `.env.example` (an instance app and a database
user are required). The database tests need PostgreSQL: see the comment at the top of
`db_test.go`; without `ANO_TEST_DB_HOST` they skip locally, never in CI.

## Map

| File | What it holds |
|---|---|
| `main.go` | config from env (ANO_*: instance, sign-in, database, data dir), `-healthcheck`, the HTTP server with its timeouts, JSON logs and the stop (goweb `logkit`, `probe`) |
| `ops.go`, `ops_test.go` | `/metrics`, `/livez`, `/readyz` (goweb decisions 0018, 0020): `/metrics` only on the ANO_METRICS_LISTEN listener, never on the app's port |
| `server.go` | routes, sign-in wiring (goweb auth, decision 0004), security headers, panic recovery, page rendering, error pages |
| `pages.go` | the home page, the report page, POST /generate (once a day per year) and POST /forget; number, month and date formatting; the share text |
| `report.go` | the report and its queries on the instance's PostgreSQL (read-only user, decisions 0002 and 0003); the year in São Paulo |
| `card.go`, `assets/ano-card.js` | the share card: its data and alt text (Go), drawn on a canvas in the browser, downloaded or shared with the Web Share API |
| `public.go` | the public page `/@username` and its on/off switch (decision 0005) |
| `post.go` | posting the card on the instance: its own OAuth app, a token used once and revoked (decision 0006) |
| `store.go` | the reports people asked for and the build lock; SQLite (`ANO_DATA/ano.db`) or PostgreSQL, the same statements (`s.q`) |
| `pending.go` | the card waiting for the instance's authorization, encrypted in the store |
| `postgres.go`, `postgres_test.go` | `ANO_STORE_*`, the PostgreSQL schema, the one-time import ([0007](docs/decisions/0007-store-in-postgresql.md)). Tests need `GOWEB_TEST_POSTGRES` (a server they may create databases on); `GOWEB_TEST_BACKEND=postgres` runs the store's tests there too |
| `app_test.go` | the pages and the flow with a fake database |
| `db_test.go`, `testdata/mastodon.sql` | the queries on PostgreSQL as the `ano` user: totals, privacy rules, grants |
| `docs/database.sql` | the read-only database user and its grants (run again on upgrade) |
| `i18n.go` | every text in pt and en; language from `?lang=`, cookie, Accept-Language, ANO_LANG |
| `version.go` | version `X.Y.Z-BUILD` from `VERSION` + CI build number; releases from `CHANGELOG.md` |
| `internal/relnotes/` | copy of open/gcn/relnotes (update with its `sync.sh`, never by hand) |
| `templates/` | `base.html` (head/foot), one file per page, `error.html` |
| `assets/` | `style.css` (copy from open/base/ui, never edited here); app CSS/JS beside it; nothing inline |
| `VISUAL.md` | the visual standard (copy from open/base/ui) |
| `server_test.go` | tests for everything above |
| `.gitlab-ci.yml` | shared security stage + test job + image build on `main` |
| `Dockerfile`, `docker-compose.yml`, `.env.example` | how it runs |
| `docs/decisions/` | one short file per decision that is expensive to change (data model, sign-in, grants, storage) |

## Rules a change must keep

0. **Privacy of the report** (ano's own): only the person sees their report, unless they turn
   on its public page (decision 0005), which never shows anyone else; featured posts
   are public or unlisted and not local-only, a post with a content warning shows the warning, not the text;
   "who interacted most" and "who talked to you most" leave out blocked, muted, suspended, silenced and bot accounts, the local accounts in `ANO_IGNORE`,
   accounts that blocked the person, direct and limited messages and undone boosts; the share text and the share card (`card.go`) carry only the person's own numbers and post. Each rule has a
   check in `db_test.go` or `app_test.go`.

1. **Security headers on every response**, errors and assets included: strict CSP with no
   `unsafe-inline`, `nosniff`, `Referrer-Policy`, frame denial (`TestSecurityHeadersEverywhere`).
   Pages have no inline script, style or event handler (`TestPagesHaveNothingInline`). If a page
   needs more, loosen one directive and write why next to it.
2. **No internal detail on a page.** Database, upstream or file errors are logged; the visitor
   gets the translated error page with the status (`renderError`). Panics cost one request a 500
   (`TestPanicIsContained`).
3. **The healthcheck follows ANO_LISTEN** in every form (`:8080`, `0.0.0.0:9000`, `[::1]:7000`)
   (`TestHealthURL`). Never hardcode the port anywhere else.
4. **Timeouts and limits.** The server has read/write/idle timeouts and a header limit. Every
   handler's own work (outbound calls included) must finish well inside `WriteTimeout`. Every
   read from the network or a client has a size limit (`http.MaxBytesReader`, `io.LimitReader`).
   Outbound HTTP clients have a timeout.
5. **Both languages.** Every text exists in pt and en (`TestTextsInBothLanguages`); e-mails and
   messages the app sends too.
6. **Tests run in CI for real.** If a test needs PostgreSQL or Redis, add the service to the CI
   test job (template in `.gitlab-ci.yml`) and make the test refuse a database whose name does
   not end in `_test`. A test skipped in CI is a gap.
7. **Config only from env**, validated at start with a message that says what is expected.
   Secrets never in the repository, the image or the logs.
8. **Container**: static binary, distroless nonroot (65532), read-only root, no capabilities.
9. **The look is [VISUAL.md](VISUAL.md)**, from `open/base/ui`: `assets/style.css` and
   `VISUAL.md` are copies made by its `sync.sh` (never edit them here; app rules go in a second
   stylesheet) and its `check.sh` must pass. Light and dark, Ubuntu (from `assets/fonts/`, CSP `font-src 'self'`), header with the
   bubble, hero, cards, pills, the fixed footer, badges explained on the page. `ANO_FAMILY` (`bolha` yellow, `gcn` red) sets the accent;
   `new.sh` picks it from the path (`TestFamily`).
10. **Expensive decisions are written down** in `docs/decisions/` (see its README), in the same
    commit as the change. Read them before undoing something that looks odd.

## Releasing

- `VERSION` holds `X.Y.Z`; CI adds the build number (`X.Y.Z-BUILD`, shown in the footer and in
  `/release-notes.json`). A fix is a patch, a new feature or option a minor, a breaking change a
  major; docs, tests or CI alone need no bump.
- Every version needs its `CHANGELOG.md` entry (`TestChangelogHasVersion`). It is also the public
  `/release-notes` page, so write it for the people who use the app. Unreleased work can sit
  under `## Unreleased`.
- Images go to `registry.gutocarvalho.net/images/<app>` (never the project's own registry). Pin
  the immutable `X.Y.Z-BUILD` tag in deployments.
- Code, comments, commits and the README in English; the app's pages in pt and en. Keep commits
  small with a message that says why.

## Security checks

CI runs `go vet`, the `gofmt` check, the tests and govulncheck in the test job, and the shared
security stage from open/base/ci-templates: betterleaks, govulncheck and trivy block; gosec,
semgrep, hadolint, yamllint, shellcheck and poutine inform. Fix findings at the root; for a
false positive use a narrow `#nosec G### -- reason`, never a broader exception. Before a
release that touches sign-in, permissions, outbound requests or user content, also review it
by hand (`bolha-sec` modes 1+2): scanners don't see authorization.
