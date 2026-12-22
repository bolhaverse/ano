package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/sqlitekit"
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
)`, `CREATE INDEX IF NOT EXISTS public_username ON public (username)`, `
CREATE TABLE IF NOT EXISTS builds (
  account_id INTEGER NOT NULL,          -- how many times a report was made on one day
  year       INTEGER NOT NULL,
  day        TEXT    NOT NULL,          -- São Paulo date, 2006-01-02
  n          INTEGER NOT NULL,
  PRIMARY KEY (account_id, year)
)`}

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

// buildsOn: how many times the report of that year was made on now's day (São Paulo).
// Survives forget. A report made before the count existed counts as one.
func (s *store) buildsOn(accountID int64, year int, now time.Time) (int, error) {
	today := now.In(zone).Format(time.DateOnly)
	var day string
	var n int
	err := s.db.QueryRow(`SELECT day, n FROM builds WHERE account_id = ? AND year = ?`, accountID, year).Scan(&day, &n)
	if err == nil && day == today {
		return n, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err == nil { // counted on another day
		return 0, nil
	}
	last, err := s.built(accountID, year)
	if err != nil || last.IsZero() || !sameDay(last, now) {
		return 0, err
	}
	return 1, nil
}

// noteBuild records that the report of that year was made n times today (buildsOn read
// before the build, plus one). The caller holds the account's build lock (handleGenerate).
func (s *store) noteBuild(accountID int64, year int, now time.Time, n int) error {
	_, err := s.db.Exec(`INSERT INTO builds (account_id, year, day, n) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id, year) DO UPDATE SET day = excluded.day, n = excluded.n`,
		accountID, year, now.In(zone).Format(time.DateOnly), n)
	return err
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
