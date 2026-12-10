-- The part of Mastodon's schema ano reads (types as in Mastodon 4.x/5.0), for the tests.
-- CI loads it into ano_test, then docs/database.sql, as in production.
DROP TABLE IF EXISTS account_statuses_cleanup_policies, account_domain_blocks, accounts, statuses, status_stats, follows, favourites, mentions, blocks, mutes, statuses_tags, tags, users CASCADE;
CREATE TABLE accounts (id bigint PRIMARY KEY, username varchar NOT NULL, domain varchar, display_name varchar DEFAULT '' NOT NULL,
  url varchar, uri varchar DEFAULT '' NOT NULL, created_at timestamp NOT NULL DEFAULT now(), suspended_at timestamp, silenced_at timestamp,
  actor_type varchar, private_key text, note text DEFAULT '' NOT NULL);
CREATE TABLE users (id bigserial PRIMARY KEY, account_id bigint, email varchar DEFAULT '' NOT NULL, encrypted_password varchar DEFAULT '' NOT NULL);
CREATE TABLE statuses (id bigint PRIMARY KEY, account_id bigint NOT NULL, text text DEFAULT '' NOT NULL, spoiler_text text DEFAULT '' NOT NULL,
  created_at timestamp NOT NULL, visibility integer DEFAULT 0 NOT NULL, reblog_of_id bigint, in_reply_to_account_id bigint,
  deleted_at timestamp, local_only boolean);
CREATE INDEX index_statuses_20190820 ON statuses (account_id, id DESC);
CREATE INDEX index_statuses_on_reblog_of_id_and_account_id ON statuses (reblog_of_id, account_id);
CREATE TABLE status_stats (id bigserial PRIMARY KEY, status_id bigint NOT NULL UNIQUE, replies_count bigint DEFAULT 0 NOT NULL,
  reblogs_count bigint DEFAULT 0 NOT NULL, favourites_count bigint DEFAULT 0 NOT NULL);
CREATE TABLE follows (id bigserial PRIMARY KEY, account_id bigint NOT NULL, target_account_id bigint NOT NULL, created_at timestamp NOT NULL);
CREATE TABLE favourites (id bigserial PRIMARY KEY, account_id bigint NOT NULL, status_id bigint NOT NULL, created_at timestamp NOT NULL DEFAULT now());
CREATE INDEX index_favourites_on_status_id ON favourites (status_id);
CREATE TABLE mentions (id bigserial PRIMARY KEY, account_id bigint, status_id bigint, silent boolean DEFAULT false NOT NULL);
CREATE TABLE blocks (id bigserial PRIMARY KEY, account_id bigint NOT NULL, target_account_id bigint NOT NULL);
CREATE TABLE mutes (id bigserial PRIMARY KEY, account_id bigint NOT NULL, target_account_id bigint NOT NULL);
CREATE TABLE tags (id bigserial PRIMARY KEY, name varchar NOT NULL, display_name varchar);
CREATE TABLE statuses_tags (status_id bigint NOT NULL, tag_id bigint NOT NULL);
CREATE TABLE account_domain_blocks (id bigserial PRIMARY KEY, account_id bigint, domain varchar);
CREATE TABLE account_statuses_cleanup_policies (id bigserial PRIMARY KEY, account_id bigint NOT NULL,
  enabled boolean NOT NULL DEFAULT true, min_status_age integer NOT NULL DEFAULT 1209600, keep_pinned boolean NOT NULL DEFAULT true);
