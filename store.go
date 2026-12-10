package main

import (
	"database/sql"
	"encoding/json"
	"errors"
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

// forget empties the person's reports (the "delete my reports" button): the contents go,
// the build time stays.
func (s *store) forget(accountID int64) error {
	_, err := s.db.Exec(`UPDATE reports SET data = '' WHERE account_id = ?`, accountID)
	return err
}
