# 0007. ano's own data can live in PostgreSQL

- Status: Accepted
- Date: 2026-12-23
- Amends 0002 (SQLite stays the default) and 0006 (where the waiting card is kept)

## Context

SQLite on one volume, and three things in memory (the card waiting for authorization, the mark of
a report being made, the sessions that ended), mean one replica: every update and every machine
that stops takes the site down.

## Decision

- **`ANO_STORE_*` turns PostgreSQL on.** It is ano's own database, with its own role, never the
  instance's (`ANO_DB_*`, read-only, decision 0003). The same statements run on both (`dbkit.Rebind`),
  and CI runs the store's tests on both.
- **One import, all or nothing.** On the first start `ANO_DATA/ano.db`, if there, is copied in one
  transaction, read back and compared before the commit. The table `imported` keeps it from running
  twice. It never writes over rows that exist and only reads the file: it is the way back.
- **The waiting card goes to the database**, because the instance may send the person back to another
  replica. 0006 kept it in memory only, so here it is encrypted (AES-GCM) with a key made from
  `ANO_SECRET` and the OAuth state, which is in the person's round trip and not in the database; who it
  belongs to is a keyed hash. The row goes when it is used, replaced, or 10 minutes old (each replica
  sweeps once a minute). On PostgreSQL the table is `UNLOGGED`. The token is still never stored.
- **One build per account and year** is a row with a holder and an end, taken by whichever replica gets
  it. Clicks on two replicas at once never pass the day's limit; a replica that dies frees it in 2 minutes.
- **Ended sessions live there too** (goweb decision 0021).
- **`/readyz` does not check PostgreSQL.** It is shared: if it stops, every replica would leave at once
  and people would see the gateway's error in place of ano's. `/metrics` says it is down.

## Consequences

- **The first start with PostgreSQL must be alone**, with the old version stopped.
- Going back to SQLite brings what there was on the day of the import.
- Reports are made one at a time per replica, so two replicas may put two on the instance's database at once.
- Up to 7 connections per replica (3 for the store, 4 for the sessions): count them in `max_connections`.
- Changing `ANO_SECRET` loses the cards waiting at that moment, besides signing everyone out.
