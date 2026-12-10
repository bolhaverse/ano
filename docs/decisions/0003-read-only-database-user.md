# 0003. Read the instance's database with its own read-only user

- Status: Accepted
- Date: 2026-12-09

## Context

The API can't answer "who interacted with me most" without one call per post (favourited_by,
reblogged_by), hundreds per person. The database answers it with the indexes Mastodon already
has. But the database holds secrets: each local account's private key, e-mails and password
hashes.

## Decision

- User `ano` from `docs/database.sql`: `default_transaction_read_only`, `statement_timeout`
  30 s, no CONNECTION LIMIT (pgBouncer keeps idle server connections).
- `accounts` only by column (id, username, domain, display_name, url, uri, created_at,
  suspended_at, silenced_at, actor_type); whole tables only where nothing is secret:
  statuses, status_stats, follows, favourites, mentions, blocks, mutes, account_domain_blocks,
  statuses_tags, tags.
  No `users`.
- Queries use the simple protocol (pgBouncer in transaction mode).
- `TestReportFromTheDatabase` runs as that user in CI, and checks it can't read the key,
  can't read `users` and can't write.

## Consequences

- A Mastodon upgrade that renames a column breaks the report: the test schema
  (`testdata/mastodon.sql`) and the grants must follow.
- A new item that needs a new table means a new grant: run `docs/database.sql` again.
- 0.3.0 added three columns of `account_statuses_cleanup_policies` (whether the account
  deletes old posts, and after how long). That one query runs outside the report's
  transaction and is never fatal, so the app can ship before the grant is applied.
