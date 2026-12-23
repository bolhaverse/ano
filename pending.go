package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"log"
	"time"
)

// The cards waiting for the instance's authorization (post.go) are in the database, because the
// person may come back to another replica (decision 0007). A row is encrypted with a key made
// from ANO_SECRET and the OAuth state. The state is only in the person's own round trip, so
// neither the database nor a backup of it can show a card, or whose it is.

// stored is pendingPost as gob wants it.
type stored struct {
	User       string
	Year       int
	Image      []byte
	Text, Alt  string
	Lang       string
	Visibility string
	Verifier   string
	Idem       string
}

func stateID(state string) string {
	h := sha256.Sum256([]byte(state))
	return hex.EncodeToString(h[:])
}

func (s *server) whoID(user string) string {
	h := hmac.New(sha256.New, []byte(s.cfg.secret))
	h.Write([]byte("ano pending who:" + user))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *server) pendingAEAD(state string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(s.cfg.secret), []byte(state), "ano pending card", 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}

// keepPending stores p under state, in place of an earlier click of the same person. full is
// true when the cards waiting already take maxPending.
func (s *server) keepPending(state string, p pendingPost) (full bool, err error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(stored{p.user, p.year, p.image, p.text, p.alt, p.lang, p.visibility, p.verifier, p.idem}); err != nil {
		return false, err
	}
	aead, err := s.pendingAEAD(state)
	if err != nil {
		return false, err
	}
	id, who := stateID(state), s.whoID(p.user)
	data := aead.Seal(nil, nil, b.Bytes(), []byte(id))
	tx, err := s.st.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // after Commit this is a no-op
	if _, err := tx.Exec(s.st.q(`DELETE FROM pending WHERE expires <= ? OR who = ?`), s.now().Unix(), who); err != nil {
		return false, err
	}
	var held int64
	if err := tx.QueryRow(`SELECT coalesce(sum(size), 0) FROM pending`).Scan(&held); err != nil {
		return false, err
	}
	if held+int64(len(data)) > maxPending {
		return true, nil
	}
	if _, err := tx.Exec(s.st.q(`INSERT INTO pending (who, id, expires, size, data) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (who) DO UPDATE SET id = excluded.id, expires = excluded.expires, size = excluded.size, data = excluded.data`),
		who, id, p.expires.Unix(), len(data), data); err != nil {
		return false, err
	}
	return false, tx.Commit()
}

// takePending removes and returns the pending post of a state, if it is still good. The delete
// is what takes it: of two callbacks with the same state, on any replica, one gets it.
func (s *server) takePending(state string) (pendingPost, bool) {
	id := stateID(state)
	var data []byte
	err := s.st.db.QueryRow(s.st.q(`DELETE FROM pending WHERE id = ? AND expires > ? RETURNING data`), id, s.now().Unix()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return pendingPost{}, false
	}
	if err != nil {
		log.Printf("card waiting: %v", err)
		return pendingPost{}, false
	}
	aead, err := s.pendingAEAD(state)
	if err != nil {
		log.Printf("card waiting: %v", err)
		return pendingPost{}, false
	}
	plain, err := aead.Open(nil, nil, data, []byte(id))
	if err != nil { // ANO_SECRET changed since
		log.Printf("card waiting: %v", err)
		return pendingPost{}, false
	}
	var p stored
	if err := gob.NewDecoder(bytes.NewReader(plain)).Decode(&p); err != nil {
		log.Printf("card waiting: %v", err)
		return pendingPost{}, false
	}
	return pendingPost{user: p.User, year: p.Year, image: p.Image, text: p.Text, alt: p.Alt, lang: p.Lang,
		visibility: p.Visibility, verifier: p.Verifier, idem: p.Idem}, true
}

// dropExpired deletes the cards nobody came back for, every minute until ctx ends.
func (s *server) dropExpired(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.st.db.ExecContext(ctx, s.st.q(`DELETE FROM pending WHERE expires <= ?`), s.now().Unix()); err != nil && ctx.Err() == nil {
				log.Printf("expired cards: %v", err)
			}
		}
	}
}
