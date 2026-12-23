# Changelog

All notable changes to ano. Versions follow [SemVer](https://semver.org/); images are
published as `registry.gutocarvalho.net/images/ano:<version>-<build>`.

## 0.11.0 — 2026-12-23

- What ano keeps can live in a PostgreSQL of its own (`ANO_STORE_HOST` and the other `ANO_STORE_*`), so more than one copy of the app can run and an update or a machine that stops no longer takes the site down. Without them it stays on SQLite, as before.
- On the first start with PostgreSQL the reports, the public pages and the day's counts are copied from the SQLite file and compared row by row. The file is not changed.
- A card waiting for your authorization now survives a restart. It is kept encrypted for 10 minutes at most, with a key the database never has.
- With PostgreSQL, signing out holds on every copy of the app at once.

## 0.10.0 — 2026-12-22

- `/livez` and `/readyz`, for Kubernetes: the first says the process answers, the second that it can take requests (its database answers and it is not stopping). `/healthz` stays as it was.
- A stop or an update no longer cuts the requests in progress.
- `/metrics` for Prometheus, on a port of its own: `ANO_METRICS_LISTEN` (e.g. `:9090`), off by default.
- The log is one JSON object per line, plain text on a terminal.

## 0.9.1 — 2026-12-22

- Signing out now ends the session on the server too: a copied cookie stops working.
- The shared sign-in module and the libraries are current (goweb 0.35.0), with their security fixes. Go 1.27.

## 0.9.0 — 2026-12-10

- The card leads with followers gained, new follows, likes and boosts. Posts become a line
  below: "posts in the year", or, for an account with auto-delete, "posts still up since"
  the oldest one left, with a note at the foot of the card.
- The most liked post shows its date on the card and in the description.
- With the public page on, the post links to it, inviting people to see the whole year.
- On the page, the auto-delete tile keeps only the yellow pill; what it means is right below the tiles.

## 0.8.0 — 2026-12-10

- Make the report again up to 3 times a day (it was once).
- The text-only post of your numbers now sits right under them; the card section is about
  the card: post it, share it from a phone, download it, copy its description.
- "Share the card" only shows on a phone or tablet: on a computer the system's share menu has
  no Mastodon.
- Names lose the custom emoji codes (":python:") that can't be drawn here.
- The numbers of the top tiles line up, and the small print is bigger.
- Posting the card shows why when it fails.

## 0.7.0 — 2026-12-10

- Post the card on bolha.us: choose who sees it, authorize on bolha.us, and the card goes out
  as a picture with its description and the text, and you land on the post. The access you
  grant is used for that one post and revoked right after.

## 0.6.0 — 2026-12-10

- A public page, if you want one: on your report, "Make it public" gives the year its own
  address, ano.bolha.us/@you, that anyone can open. It shows your numbers, your public or
  unlisted featured posts, your hashtags, your busiest month and day and the card; never who
  interacted with you. "Keep it to myself" takes it down at once.
- Local-only posts are no longer featured, nor counted in your hashtags.

## 0.5.0 — 2026-12-10

- Your busiest day: the date you posted most, and how many posts. On the page and on the card.
- Who talked to you most: the 10 people who mentioned you most in the year, with the same people
  left out as before (bots, service accounts, those you blocked or muted, private messages).
- Your hashtags: the 10 you used most on public and unlisted posts.
- These come with reports made from now on: ask again tomorrow to see them on this year's.

## 0.4.0 — 2026-12-10

- A card to share: your year as a picture, in the page's theme, with your numbers and your most
  liked post (never anyone else). On a phone, "Share the card" sends it to the Mastodon app; on a
  computer, download it and attach it to the post. Its description (alt text) is written for you,
  ready to copy. The post can carry the instance's hashtag (`ANO_HASHTAG`).

## 0.3.0 — 2026-12-10

- If your account deletes old posts automatically, the post count says so, with the number
  of days: the posts counted are the ones still up.

## 0.2.0 — 2026-12-10

- "Interacted most" no longer shows the instance's own service accounts (a monitor, the
  announcement accounts), even when they are not marked as bots. The instance lists them in
  `ANO_IGNORE`. It also leaves out undone boosts, limited posts and accounts that blocked you.

## 0.1.0 — 2026-12-09

- First version: your year on the instance, made when you ask for it. Sign in with your
  account and see your most liked and most boosted posts, your first post of the year, how
  many people started following you and how many accounts you followed, the account from the
  instance and the one from outside that interacted with you most, how many posts you wrote
  and the likes and boosts they got, your most used hashtag and your busiest month.
- The report is kept so you can open it again; from the next day a button refreshes it, and
  another deletes your saved reports. Earlier years are there too, from the year your
  account was made.
- Share the summary on the instance: only your own numbers go in the post, never who
  interacted with you.
- In Portuguese and English.
