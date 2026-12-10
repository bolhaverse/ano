# 0002. The report is made when the person asks, and kept

- Status: Accepted
- Date: 2026-12-09

## Context

The instance's PostgreSQL is shared with Mastodon and is its known bottleneck. A nightly batch
for every account would read for people who never open the page. Measured on bolha.us (Dec
2026, 100 GB database, 11 M statuses): the heaviest query of a report took 1.3 s for its
busiest accounts with a cold cache: the slowest query 2.4 s, a whole report about 5.5 s.

## Decision

- Nothing is read until the signed-in person presses "make my report". It runs inside the
  request (20 s budget, 10 s per query), one report at a time; the next waits up to 8 s and
  otherwise gets "try again". Two connections: the second serves the account lookups, which
  are remembered for an hour, so opening a stored report doesn't touch the database.
- The result is stored in SQLite (`ANO_DATA/ano.db`, one row per account and year, the report
  as JSON) and shown from there. It can be made again once per day (São Paulo), with a POST.
- A year is São Paulo's: status ids are compared with the year's bounds turned into
  Mastodon's id format, timestamps with the bounds in UTC.
- The person can delete their stored reports. The build time stays, so deleting doesn't
  allow a second build on the same day.

## Consequences

- The database sees at most one report per person per day per year.
- Numbers are as of the day the report was made; the page says when.
- If one report ever passes the budget, move the build to a background job with a page that
  refreshes, instead of raising the timeouts.
