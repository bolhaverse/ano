package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"reflect"
	"strings"

	"gitlab.gutocarvalho.net/open/base/goweb/dbkit"
	"gitlab.gutocarvalho.net/open/base/goweb/pgkit"
	"gitlab.gutocarvalho.net/open/base/goweb/sqlitekit"
)

// ano's own PostgreSQL, so that several replicas answer as one (decision 0007). It is not the
// instance's database, which ano only reads. A released step is never edited: add a new one.
var migrations = []pgkit.Migration{{Name: "ano-1", SQL: `
CREATE TABLE reports (
  account_id BIGINT NOT NULL,
  year       BIGINT NOT NULL,
  generated  TEXT   NOT NULL,            -- RFC 3339, UTC, as on SQLite
  data       TEXT   NOT NULL,
  PRIMARY KEY (account_id, year)
);
CREATE TABLE public (
  account_id BIGINT NOT NULL,
  year       BIGINT NOT NULL,
  username   TEXT   NOT NULL,
  since      TEXT   NOT NULL,
  PRIMARY KEY (account_id, year)
);
CREATE INDEX public_username ON public (username);
CREATE TABLE builds (
  account_id BIGINT NOT NULL,
  year       BIGINT NOT NULL,
  day        TEXT   NOT NULL,
  n          BIGINT NOT NULL,
  PRIMARY KEY (account_id, year)
);
CREATE TABLE building (
  account_id BIGINT NOT NULL,
  year       BIGINT NOT NULL,
  holder     TEXT   NOT NULL,
  until      BIGINT NOT NULL,
  PRIMARY KEY (account_id, year)
);
CREATE UNLOGGED TABLE pending (          -- minutes long: never in the write-ahead log
  who     TEXT   NOT NULL PRIMARY KEY,
  id      TEXT   NOT NULL UNIQUE,
  expires BIGINT NOT NULL,
  size    BIGINT NOT NULL,
  data    BYTEA  NOT NULL
);
CREATE TABLE imported (name TEXT PRIMARY KEY, at TIMESTAMPTZ NOT NULL DEFAULT now());
`}}

// storeURL builds the DSN from ANO_STORE_*; empty without ANO_STORE_HOST (SQLite).
func storeURL() (string, error) {
	host := os.Getenv("ANO_STORE_HOST")
	if host == "" {
		return "", nil
	}
	pass := os.Getenv("ANO_STORE_PASSWORD")
	if pass == "" {
		return "", errors.New("ANO_STORE_PASSWORD is required with ANO_STORE_HOST")
	}
	q := url.Values{"sslmode": {env("ANO_STORE_SSLMODE", "prefer")}}
	if ca := os.Getenv("ANO_STORE_SSLROOTCERT"); ca != "" {
		q.Set("sslrootcert", ca)
	}
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(host, env("ANO_STORE_PORT", "5432")), Path: "/" + env("ANO_STORE_NAME", "ano"),
		User: url.UserPassword(env("ANO_STORE_USER", "ano"), pass), RawQuery: q.Encode()}
	return u.String(), nil
}

// openPostgres opens the store on PostgreSQL and, the first time, takes in the SQLite file an
// earlier version kept at old. The file is only read: it stays for a way back.
func openPostgres(dsn, old string) (*store, error) {
	db, err := pgkit.Open(dsn, pgkit.Options{MaxConns: 3}, migrations...)
	if err != nil {
		return nil, err
	}
	s := &store{db: db}
	n, err := s.importSQLite(old)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("importing %s: %w", old, err)
	}
	if n != nil {
		log.Printf("store: copied from %s to PostgreSQL and compared: %v", old, n)
	}
	return s, nil
}

// copied: the tables taken from SQLite and their columns, the key first. building and pending
// last minutes and are not.
var copied = []struct{ table, columns string }{
	{"reports", "account_id, year, generated, data"},
	{"public", "account_id, year, username, since"},
	{"builds", "account_id, year, day, n"},
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func tableRows(db querier, table, columns string) ([][]any, error) {
	rows, err := db.Query(`SELECT ` + columns + ` FROM ` + table + ` ORDER BY account_id, year`) // both from copied
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := strings.Count(columns, ",") + 1
	var out [][]any
	for rows.Next() {
		row, dst := make([]any, n), make([]any, n)
		for i := range row {
			dst[i] = &row[i]
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// importSQLite copies the SQLite file at path, once: all of it or nothing, read back and
// compared before the commit. It says how many rows of each table, nil when there was nothing
// to do. It refuses a database that already has rows from elsewhere.
func (s *store) importSQLite(path string) (map[string]int, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // after Commit this is a no-op
	// the row is also the lock: a second replica waits here, then finds it taken
	res, err := tx.Exec(`INSERT INTO imported (name) VALUES ('sqlite') ON CONFLICT DO NOTHING`)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, err
	}
	old, err := sqlitekit.Open(path, true)
	if err != nil {
		return nil, err
	}
	defer old.Close()
	done := map[string]int{}
	for _, c := range copied {
		have, err := tableRows(tx, c.table, c.columns)
		if err != nil {
			return nil, err
		}
		if len(have) > 0 {
			return nil, fmt.Errorf("the PostgreSQL database already has %d row(s) in %s; move the file away or empty the tables", len(have), c.table)
		}
		src, err := tableRows(old, c.table, c.columns)
		if err != nil {
			return nil, err
		}
		insert := dbkit.Number(`INSERT INTO ` + c.table + ` (` + c.columns + `) VALUES (?, ?, ?, ?)`)
		for _, row := range src {
			if _, err := tx.Exec(insert, row...); err != nil {
				return nil, fmt.Errorf("%s of %v/%v: %w", c.table, row[0], row[1], err)
			}
		}
		got, err := tableRows(tx, c.table, c.columns)
		if err != nil {
			return nil, err
		}
		if len(got) != len(src) {
			return nil, fmt.Errorf("%s: %d rows in the file, %d copied", c.table, len(src), len(got))
		}
		for i := range src {
			if !reflect.DeepEqual(got[i], src[i]) {
				return nil, fmt.Errorf("%s of %v/%v came out different", c.table, src[i][0], src[i][1])
			}
		}
		done[c.table] = len(src)
	}
	return done, tx.Commit()
}
