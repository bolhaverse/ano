-- ano: the read-only database user. Run as a superuser (or the database owner) on the
-- Mastodon database. Safe to run again: it only adds what is missing, so it is also how
-- you upgrade (a new version may read a new table). Decision 0003.
--
--   psql -d mastodon_production -f docs/database.sql
--   psql -d mastodon_production -c '\password ano'     -- a new user: set its password
--
-- -v password="'...'" sets it in the same run, but leaves it in the shell history.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ano') THEN
    CREATE ROLE ano LOGIN;
  END IF;
END $$;

\if :{?password}
ALTER ROLE ano PASSWORD :password;
\endif

-- Never writes, never runs long. No CONNECTION LIMIT: behind pgBouncer the pool keeps idle
-- server connections, more than the two ano opens.
ALTER ROLE ano SET default_transaction_read_only = on;
ALTER ROLE ano SET statement_timeout = '30s';

SELECT format('GRANT CONNECT ON DATABASE %I TO ano', current_database()) \gexec
GRANT USAGE ON SCHEMA public TO ano;

-- accounts holds each local account's signing key: only the columns ano uses.
REVOKE SELECT ON accounts FROM ano;
GRANT SELECT (id, username, domain, display_name, url, uri, created_at, suspended_at, silenced_at, actor_type)
  ON accounts TO ano;
-- The rest holds nothing secret.
GRANT SELECT ON statuses, status_stats, follows, favourites, mentions, blocks, mutes, account_domain_blocks,
  statuses_tags, tags TO ano;
-- Whether the account deletes its old posts automatically, and after how long (0.3.0).
GRANT SELECT (account_id, enabled, min_status_age) ON account_statuses_cleanup_policies TO ano;
