package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/gcn/goweb/sqlitekit"
)

// The reports people asked for, one per account and year, so the page opens without
// touching the instance's database until they ask again (decision 0002). Only the numbers
// and what the page shows; deleting a row loses nothing that can't be made again.
var schema = []string{`
CREATE TABLE IF NOT EXISTS reports (
  account_id INTEGER NOT NULL,          -- the instance's account id
  year       INTEGER NOT NULL,
  generated  TEXT    NOT NULL,          -- RFC 3339, UTC
  data       TEXT    NOT NULL,          -- the report as JSON; '' once the person deleted it
  PRIMARY KEY (account_id, year)
)`, `
CREATE TABLE IF NOT EXISTS public (
  account_id INTEGER NOT NULL,          -- a report its owner chose to show at /@username
  year       INTEGER NOT NULL,
  username   TEXT    NOT NULL,          -- lowercase: the page is found without the instance's database
  since      TEXT    NOT NULL,          -- RFC 3339, UTC
  PRIMARY KEY (account_id, year)
)`, `CREATE INDEX IF NOT EXISTS public_username ON public (username)`}

type store struct{ db *sql.DB }

func openStore(path string) (*store, error) {
	db, err := sqlitekit.Open(path, false, schema...)
	if err != nil {
		return nil, err
	}
	return &store{db: db}, nil
}

func (s *store) Close() error { return s.db.Close() }

// get: the stored report, ok false when there is none (or it was deleted).
func (s *store) get(accountID int64, year int) (report, bool, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM reports WHERE account_id = ? AND year = ?`, accountID, year).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && data == "") {
		return report{}, false, nil
	}
	if err != nil {
		return report{}, false, err
	}
	var r report
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		return report{}, false, err
	}
	return r, true, nil
}

func (s *store) put(accountID int64, r report) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO reports (account_id, year, generated, data) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id, year) DO UPDATE SET generated = excluded.generated, data = excluded.data`,
		accountID, r.Year, r.Generated.UTC().Format(time.RFC3339), string(data))
	return err
}

// built: when the report of that year was last made, zero if never. Survives forget, so
// deleting doesn't buy a second build on the same day.
func (s *store) built(accountID int64, year int) (time.Time, error) {
	var v string
	err := s.db.QueryRow(`SELECT generated FROM reports WHERE account_id = ? AND year = ?`, accountID, year).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, v)
}

// forget empties the person's reports (the "delete my reports" button): the contents go,
// the build time stays.
func (s *store) forget(accountID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	if _, err := tx.Exec(`UPDATE reports SET data = '' WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM public WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

// setPublic shows (on) or hides the report of a year at /@username.
func (s *store) setPublic(accountID int64, year int, username string, on bool, now time.Time) error {
	if !on {
		_, err := s.db.Exec(`DELETE FROM public WHERE account_id = ? AND year = ?`, accountID, year)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO public (account_id, year, username, since) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id, year) DO UPDATE SET username = excluded.username`,
		accountID, year, strings.ToLower(username), now.UTC().Format(time.RFC3339))
	return err
}

// publicYears: the years of an account its owner made public, newest first.
func (s *store) publicYears(accountID int64) ([]int, error) {
	return s.years(`SELECT year FROM public WHERE account_id = ? ORDER BY year DESC`, accountID)
}

// publicByName: whose public page /@username is, and its years; id 0 when there is none.
func (s *store) publicByName(username string) (int64, []int, error) {
	var id int64
	err := s.db.QueryRow(`SELECT account_id FROM public WHERE username = ? LIMIT 1`, strings.ToLower(username)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	ys, err := s.publicYears(id)
	return id, ys, err
}

func (s *store) years(q string, args ...any) ([]int, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ys []int
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		ys = append(ys, y)
	}
	return ys, rows.Err()
}
