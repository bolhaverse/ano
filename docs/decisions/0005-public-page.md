# 0005. A public page, only when its owner turns it on

- Status: Accepted
- Date: 2026-12-10

## Context

People asked to show their year to others, as numeros does with its /@user pages. The report
was private by rule 0: it counts favourites and mentions, including those in followers-only
posts, and names the people who interacted with the person.

## Decision

- Off by default, per account and year. The owner turns it on or off on their own report
  page (POST /public, CSRF-checked, acting on whoever is signed in). Off, or "delete my
  reports", takes it down at once.
- `/@username` is found in ano's SQLite (`public` table, lowercase username): a visitor
  never makes ano query the instance's database, except the account lookup that checks the
  account still exists and isn't suspended (remembered for an hour, as everywhere).
- It shows the person's numbers, busiest month and day, hashtags, the card, and the featured
  posts and hashtags only when the report left local-only posts out (`report.Open`,
  `post.Open`; older reports show neither there). It never shows anyone else: no "interacted most", no "who
  talked to you most" (`publicView`).
- Featured posts and hashtags now leave local-only posts out on every report, so a post meant
  for the instance never becomes the face of someone's year in public.
- Served from the catch-all route, not a `/{name}` pattern, which clashes with the sign-in
  routes.

## Consequences

- numeros lists people on its public pages with extra rules (public mentions only,
  discoverable profiles, `#nonumeros`). Doing that here needs columns the `ano` role can't
  read (decision 0003); revisit if people ask for it.
- A suspended account's page can stay up for up to an hour.
