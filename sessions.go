package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// Signed-in browsers. A session is a random value kept in a cookie; the database holds only its SHA-256, so a copy of the
// database cannot be used to sign in. A session ends after 30 days of not being used, and 90 days after it began.
const (
	sessionIdle  = 30 * 24 * time.Hour
	sessionMax   = 90 * 24 * time.Hour
	sessionTouch = time.Hour // how often use is written down
)

const sessionSchema = `
CREATE TABLE IF NOT EXISTS sessions (
  id      TEXT    PRIMARY KEY,           -- SHA-256 of the cookie's value, in hex
  pw      TEXT    NOT NULL,              -- which password it was made with: a new password ends it
  created INTEGER NOT NULL,
  seen    INTEGER NOT NULL,
  agent   TEXT    NOT NULL DEFAULT ''
) WITHOUT ROWID;
`

func addSessions(db *sql.DB) error {
	_, err := db.Exec(sessionSchema)
	return err
}

func sessionID(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// newSession starts a session and returns the value for its cookie.
func (s *store) newSession(ctx context.Context, pw, agent string, now time.Time) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	if len(agent) > 200 {
		agent = agent[:200]
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (id, pw, created, seen, agent) VALUES (?, ?, ?, ?, ?)`,
		sessionID(token), pw, now.Unix(), now.Unix(), agent)
	if err == nil { // what has run out goes
		_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE created < ? OR seen < ?`,
			now.Add(-sessionMax).Unix(), now.Add(-sessionIdle).Unix())
	}
	return token, err
}

// sessionValid says whether the cookie's value is a live session made with this password, and notes its use.
func (s *store) sessionValid(ctx context.Context, token, pw string, now time.Time) bool {
	if token == "" || len(token) > 100 {
		return false
	}
	var created, seen int64
	var made string
	err := s.ro.QueryRowContext(ctx, `SELECT pw, created, seen FROM sessions WHERE id = ?`, sessionID(token)).Scan(&made, &created, &seen)
	if err != nil || made != pw {
		return false
	}
	if now.Sub(time.Unix(created, 0)) > sessionMax || now.Sub(time.Unix(seen, 0)) > sessionIdle {
		return false
	}
	if now.Sub(time.Unix(seen, 0)) > sessionTouch {
		s.db.ExecContext(ctx, `UPDATE sessions SET seen = ? WHERE id = ?`, now.Unix(), sessionID(token))
	}
	return true
}

// endSession and endSessions say whether the sessions are gone: a sign-out the database refused has signed no one out.
func (s *store) endSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID(token))
	return err
}

func (s *store) endSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}

// sessionCount is how many browsers are signed in with this password.
func (s *store) sessionCount(ctx context.Context, pw string, now time.Time) (n int, err error) {
	err = s.ro.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE pw = ? AND created >= ? AND seen >= ?`,
		pw, now.Add(-sessionMax).Unix(), now.Add(-sessionIdle).Unix()).Scan(&n)
	return n, err
}
