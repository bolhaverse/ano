# 0006. Post the card with a token used once

- Status: Accepted. Where the waiting card is kept: see 0007
- Date: 2026-12-10

## Context

The card (0.4.0) could be downloaded, or shared from a phone, but on a computer the person
had to download it and attach it by hand. Posting it for them needs a token that can upload
media and publish, which sign-in never keeps (decision 0004: scope `profile`, revoked at once).

## Decision

- A second app on the instance, `ANO_POST_CLIENT_ID`/`ANO_POST_CLIENT_SECRET`, with the scopes
  `profile write:media write:statuses`, asked for only when the person clicks "Post the card".
  Optional: without it the button doesn't show and the routes answer 404.
- The browser sends the PNG it drew (POST /card/post, CSRF-checked). The server checks it is a
  PNG of the card's size, makes the post's text and description from the stored report (never
  from the browser), keeps them in memory for 10 minutes (24 MiB in all, one per person) and
  sends the browser to authorize, with PKCE and a random state.
- GET /card/callback takes the pending post out before anything else, so it runs once. The
  signed-in session must be the one that asked, and the token's account must be that person.
  The image goes up with its description, the post goes out with an Idempotency-Key, and the
  token is revoked, on error too. The token is never stored or logged.
- The browser then lands on the new post.

## Consequences

- ano can now act on an account, only within one request the person started and approved on
  the instance, and only to publish this card.
- A restart in the minutes between the click and the authorization loses the pending card:
  the person clicks again.
