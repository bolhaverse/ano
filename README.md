# ano

Your year on a Mastodon instance: your most liked and most boosted posts, who started
following you, whom you followed, and who interacted with you most, from the instance and from
outside it. Made when you ask for it, seen only by you. Runs at
[ano.bolha.us](https://ano.bolha.us) for [bolha.us](https://bolha.us).

## Contents

- [Using it](#using-it)
- [What the report counts](#what-the-report-counts)
- [Testing and security](#testing-and-security)
- [Architecture](#architecture)
- [Install](#install)
- [Development](#development)
- [License](#license)

## Using it

Open the site and sign in with your instance account. Press "make my report": it takes a few
seconds and is kept, so the next visit opens it right away. From the next day a "refresh"
button makes it again with the new numbers. Earlier years are listed from the year your account
was made. "Share" opens a post on the instance with your own numbers. "Delete my saved reports"
removes them. Pages are in Portuguese and English.

## What the report counts

The year is São Paulo's (America/Sao_Paulo).

| Item | How |
|---|---|
| Most liked / most boosted post | your public or unlisted posts of the year, by the counters Mastodon keeps; a post with a content warning shows only the warning |
| First post of the year | your first public or unlisted post |
| New followers / accounts followed | follows made in the year **that still exist**: someone who followed and left is not counted |
| Posts, likes and boosts received | your posts of the year (boosts and deleted posts not counted) and their counters |
| Who interacted most | likes (1 point) and boosts (2) of your posts, and posts that mention you, replies included (3); direct messages left out; also left out: accounts you blocked or muted, domains you blocked, suspended or limited accounts, bots. One from the instance, one from outside |
| Most used hashtag | on your public or unlisted posts |
| Busiest month | the month with most of your posts |

Likes and boosts from other servers count only when they reached the instance.

## Testing and security

**Every pipeline.** GitLab CI ([`.gitlab-ci.yml`](.gitlab-ci.yml), plus the shared security
stage from `open/base/ci-templates`, file `security.yml`) runs on every push to `main` and on
merge requests. The image is built and published only from `main`.

- Blocking: `go vet`, a `gofmt` check and the test suite; `govulncheck`; `betterleaks`
  (secrets); `trivy` (critical vulnerabilities with a fix, secrets, misconfigurations).
- Informative: `gosec`, `semgrep`, `hadolint`, `yamllint`, `poutine`.

**The test suite**:

- the report queries on PostgreSQL 17 with Mastodon's schema, **as the read-only user** of
  `docs/database.sql`: totals, the year's bounds in São Paulo, every privacy rule above, an
  empty year, and that the user can't read private keys or `users` and can't write;
- the flow with a fake database: sign-in required, one report per day, refresh on another
  day, years out of range refused, local accounts only, delete, the share text without other
  people's names, database errors without detail on the page;
- the standard checks: security headers and no inline code on every page (report included),
  languages, release notes, panics, healthcheck, settings.

**Reviews.** None yet beyond the automated checks above.

**Reporting a vulnerability.** Write to contato@gutocarvalho.net. Please don't open a public
issue for it.

## Architecture

**Why it exists.** A year in review for the people of the instance, without giving any service
access to their accounts.

**How it works.**

1. The person signs in with the instance (OAuth, scope `profile`); ano learns the username and
   revokes the token at once. The session is a signed cookie.
2. On request, ano reads the report from the instance's PostgreSQL with a read-only user, one
   report and one query at a time, about 5.5 s for the busiest accounts of bolha.us with a
   cold cache
   ([decision 0002](docs/decisions/0002-report-on-request.md)).
3. The report is stored in SQLite and shown from there until the person refreshes it.

```
browser ──HTTPS──▶ reverse proxy ──▶ ano ──OAuth──▶ Mastodon (sign-in only)
                                     ├──SQL (read-only)──▶ Mastodon's PostgreSQL / pgBouncer
                                     └──▶ /data/ano.db (SQLite)
```

**Where data lives.** `ANO_DATA/ano.db`, or a PostgreSQL of its own (`ANO_STORE_HOST`): one row per account and year with the report (numbers,
the start of your featured posts, the names of the two accounts that interacted most), until
you delete it. Cookies: the session, the sign-in state, CSRF and the language. Nothing else.

## Install

1. On the instance, create the database user: `psql -d mastodon_production -f docs/database.sql`,
   then set its password ([decision 0003](docs/decisions/0003-read-only-database-user.md)).
2. On the instance, create an app (Preferences → Development, or `POST /api/v1/apps`) with
   the scope `profile` and the redirect URI `https://<ano's host>/auth/callback`.
3. `cp .env.example .env`, fill it in, and `docker compose up -d --build`. It listens on
   127.0.0.1:8080; put it behind your reverse proxy with HTTPS.

| Variable | Default | Meaning |
|---|---|---|
| `ANO_INSTANCE` | — | the instance's https URL (required) |
| `ANO_BASE_URL` | — | ano's public https URL (required) |
| `ANO_SECRET` | — | 32+ characters, signs the cookies (required) |
| `ANO_CLIENT_ID`, `ANO_CLIENT_SECRET` | — | the app on the instance (required) |
| `ANO_DB_HOST`, `ANO_DB_PORT`, `ANO_DB_NAME`, `ANO_DB_USER`, `ANO_DB_SSLMODE` | `127.0.0.1`, `5432`, `mastodon_production`, `ano`, `disable` | the instance's database |
| `ANO_POST_CLIENT_ID`, `ANO_POST_CLIENT_SECRET` | — | a second app on the instance, scopes `profile write:media write:statuses`, redirect `<ANO_BASE_URL>/card/callback`: turns on "Post the card" (decision 0006) |
| `ANO_HASHTAG` | — | hashtag added to the share post, without `#` (letters, digits, `_`) |
| `ANO_IGNORE` | — | local usernames never shown as "interacted most", comma-separated: service accounts not marked as bots |
| `ANO_DB_PASSWORD` | — | (required) |
| `ANO_DATA` | `/data` | where `ano.db` lives |
| `ANO_STORE_HOST` | SQLite | ano's own PostgreSQL, in place of `ano.db` (`_PORT` 5432, `_NAME` and `_USER` ano, `_PASSWORD`, `_SSLMODE` prefer, `_SSLROOTCERT`). Needed for more than one replica; the first start copies `ano.db` ([0007](docs/decisions/0007-store-in-postgresql.md)) |
| `ANO_LISTEN` | `:8080` | address to listen on; the healthcheck follows it |
| `ANO_METRICS_LISTEN` | off | where `/metrics` (Prometheus) listens, like `:9090`; a port of its own, with no sign-in: never publish it |
| `ANO_LANG` | `en` | language when the browser asks for neither pt nor en |
| `ANO_FAMILY` | `bolha` | the look: `bolha` (yellow) or `gcn` (red) |

pgBouncer in transaction mode works (ano uses no prepared statements). The published image is
`registry.gutocarvalho.net/images/ano:<X.Y.Z-BUILD>`.

## Development

See [AGENTS.md](AGENTS.md) for the commands, the map of the code and the rules a change must keep,
and [docs/decisions/](docs/decisions/) for why the expensive choices were made.

## License

MIT. See [LICENSE](LICENSE).
