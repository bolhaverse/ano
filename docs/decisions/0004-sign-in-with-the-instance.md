# 0004. Sign in with the instance, open to every local account

- Status: Accepted
- Date: 2026-12-09

## Context

The report is about one account, so only its owner may see it. The instance already knows who
they are.

## Decision

- goweb's Mastodon provider (OAuth with PKCE, scope `profile`), built in code with
  `SignInWithoutRole`: any local account may sign in, no role needed. The token is revoked
  right after `verify_credentials`; the session is goweb's signed cookie `__Host-ano`.
- The account is found by username with `domain IS NULL` and not suspended. An `acct` with
  `@` (not local) is refused.
- Every POST goes through goweb's CSRF check.

## Consequences

- ano can never act on an account: it holds no token after sign-in. (Posting the card asks
  for a separate token, used once: decision 0006.)
- Other instances can run ano against their own database by changing the env.
