package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// The login. One password, kept as an argon2id hash in a file of its own (mode 0600), next to the database. The file is
// read again when it changes, so a new password counts at once, and it ends every session made with the old one. With no
// password set Courant is closed to everyone but the setup page, which asks for the setup code Courant prints in its log
// when it starts: whoever reaches the port first cannot take the app over. No script anywhere: the sign-in and the setup
// are plain forms, and a browser's own cookie is the session.

const (
	minPassword = 12
	maxPassword = 1000
	maxHashFile = 256
	cookieName  = "session"
)

var (
	errShort = fmt.Errorf("a password has at least %d characters", minPassword)
	errLong  = errors.New("that password is too long")
)

// argonCost is what one check of the password costs: about 0.1 s and 32 MB on a router.
type argonCost struct {
	time, memory uint32 // passes; KiB
	threads      uint8
}

var passwordCost = argonCost{3, 32 << 10, 1}

func hashPassword(pw string, c argonCost) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, c.time, c.memory, c.threads, 32)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", c.memory, c.time, c.threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func parsePasswordHash(encoded string) (argonCost, []byte, []byte, bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return argonCost{}, nil, nil, false
	}
	var m, t, p uint32
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || p == 0 || p > 4 {
		return argonCost{}, nil, nil, false
	}
	if m < 8*p || m > 32<<10 || t == 0 || t > 4 {
		return argonCost{}, nil, nil, false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) != 32 || len(salt) != 16 {
		return argonCost{}, nil, nil, false
	}
	return argonCost{t, m, uint8(p)}, salt, want, true
}

// verifyPassword compares pw with a hash made by hashPassword, in the time of the hash and not of the match.
func verifyPassword(encoded, pw string) bool {
	c, salt, want, ok := parsePasswordHash(encoded)
	if !ok {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, c.time, c.memory, c.threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// setPassword replaces the file and returns the password ID to use for the new session.
func setPassword(file, pw string) (string, error) {
	if len([]rune(pw)) < minPassword {
		return "", errShort
	}
	if len(pw) > maxPassword {
		return "", errLong
	}
	h, err := hashPassword(pw, passwordCost)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	if err := writeFile(file, []byte(h+"\n")); err != nil {
		return "", err
	}
	return passwordID(h), nil
}

func passwordID(h string) string {
	sum := sha256.Sum256([]byte(h))
	return hex.EncodeToString(sum[:8])
}

// failure is what one address has got wrong lately.
type failure struct {
	n     int
	until time.Time // no new try before
	last  time.Time
}

const (
	failFree   = 3                // wrong tries that cost nothing but the hash
	failWindow = 10 * time.Minute // the whole house: no more than failAll wrong tries in this time
	failAll    = 30
	failSlow   = 20 * time.Second // past failAll: one try for the whole house this often, rather than none
	failForget = time.Hour
	goodFor    = 30 * 24 * time.Hour // an address that signed in this lately is past failAll's limit for the house
	goodMost   = 32
	// verifySlots is how many passwords are checked at once. A check takes 32 MB; a request that waits for the count of
	// wrong tries before it is checked has not been counted yet, so a crowd of them at once would all get through, and
	// all take their 32 MB: on a router that is its memory, and for a guesser the three free tries many times over.
	verifySlots = 2
)

type auth struct {
	file  string
	st    *store
	now   func() time.Time
	setup string // the setup code, new at every start

	change sync.Mutex // one setup or password change at a time

	mu       sync.Mutex
	info     os.FileInfo // of the password file as read
	hash, id string      // which password a session was made with; empty when unset
	wasSet   bool        // a missing file must not reopen setup before restart
	fails    map[string]*failure
	all      []time.Time
	good     map[string]time.Time // addresses that signed in, and when: a crowd of wrong tries from others can't keep them out
	slowTry  time.Time            // when an address last took the house's one try past failAll, so the next waits failSlow

	slots chan struct{} // one for each password being checked: verifySlots of them
}

func newAuth(file string, st *store) *auth {
	var b [16]byte
	rand.Read(b[:])
	return &auth{file: file, st: st, now: time.Now, setup: hex.EncodeToString(b[:]), fails: map[string]*failure{},
		good:  map[string]time.Time{},
		slots: make(chan struct{}, verifySlots)}
}

// verify checks the address's password against the hash, unless verifySlots checks are going on already: busy then,
// and nothing checked. Whoever is turned away has not been counted as a wrong try, and may try again in a moment. With
// a slot, the try is taken (take): past failAll it may have gone to another address meanwhile, and then it waits too.
func (a *auth) verify(ip, hash, pw string) (ok, busy bool, wait time.Duration) {
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		return false, true, 0
	}
	if d := a.take(ip); d > 0 {
		return false, false, d
	}
	return verifyPassword(hash, pw), false, 0
}

// current is empty only if the password file has been absent since startup.
func (a *auth) current() (hash, id string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fi, err := os.Stat(a.file)
	if errors.Is(err, os.ErrNotExist) && !a.wasSet {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxHashFile {
		return "", "", fmt.Errorf("invalid password file: %s", a.file)
	}
	f, err := os.Open(a.file)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	fi, err = f.Stat()
	if err != nil {
		return "", "", err
	}
	if !fi.Mode().IsRegular() {
		return "", "", fmt.Errorf("invalid password file: %s", a.file)
	}
	// Opening the file also checks readability, which can change without changing its size or modification time.
	if a.info != nil && os.SameFile(a.info, fi) && a.info.ModTime().Equal(fi.ModTime()) && a.info.Size() == fi.Size() {
		return a.hash, a.id, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxHashFile+1))
	if err != nil {
		return "", "", err
	}
	h := strings.TrimSpace(string(b))
	if _, _, _, ok := parsePasswordHash(h); !ok || len(b) > maxHashFile {
		return "", "", fmt.Errorf("invalid password file: %s", a.file)
	}
	a.hash, a.id, a.info, a.wasSet = h, passwordID(h), fi, true
	return a.hash, a.id, nil
}

// wait is how long the address must wait before trying a password. Past failAll wrong tries in the house, a try comes
// failSlow after the last wrong one, not once the window has passed: a crowd of fresh addresses, one wrong try each a
// second, would otherwise take each opening as it came, and keep everyone out. An address that signed in lately isn't
// held back by others' tries at all, only by its own. It only looks: take is the try.
func (a *auth) wait(ip string) time.Duration { return a.waiting(ip, false) }

// take is wait for a try that's made now: past failAll, the house's one try is this address's, and the next waits
// failSlow from now, so two tries at once don't make it two.
func (a *auth) take(ip string) time.Duration { return a.waiting(ip, true) }

func (a *auth) waiting(ip string, take bool) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	var d time.Duration
	if f := a.fails[ip]; f != nil && now.Before(f.until) {
		d = f.until.Sub(now)
	}
	a.trim(now)
	if t, ok := a.good[ip]; ok && now.Sub(t) < goodFor {
		return d
	}
	if len(a.all) >= failAll {
		last := a.all[len(a.all)-1]
		if a.slowTry.After(last) {
			last = a.slowTry
		}
		// Under failAll again once the failAll-th newest leaves the window, not the oldest: newer ones may be as many.
		h := min(a.all[len(a.all)-failAll].Add(failWindow).Sub(now), last.Add(failSlow).Sub(now))
		d = max(d, h)
		if d <= 0 && take {
			a.slowTry = now
		}
	}
	return d
}

func (a *auth) trim(now time.Time) {
	for len(a.all) > 0 && now.Sub(a.all[0]) >= failWindow {
		a.all = a.all[1:]
	}
}

// failed notes a wrong password: after a few, each costs the address twice the wait of the one before, up to a quarter hour.
func (a *auth) failed(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if len(a.fails) > 1000 {
		for k, f := range a.fails {
			if now.Sub(f.last) > failForget {
				delete(a.fails, k)
			}
		}
	}
	f := a.fails[ip]
	if f == nil || now.Sub(f.last) > failForget {
		f = &failure{}
		a.fails[ip] = f
	}
	f.n++
	f.last = now
	if f.n > failFree {
		d := time.Second << min(f.n-failFree-1, 20)
		f.until = now.Add(min(d, 15*time.Minute))
	}
	a.all = append(a.all, now)
}

func (a *auth) succeeded(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.fails, ip)
	now := a.now()
	if _, known := a.good[ip]; !known && len(a.good) >= goodMost { // a new address: the oldest makes room
		oldest := ""
		for k, t := range a.good {
			if oldest == "" || t.Before(a.good[oldest]) {
				oldest = k
			}
		}
		delete(a.good, oldest)
	}
	a.good[ip] = now
}

// clientIP is the address a request came from.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// signedIn says whether the request carries a live session.
func (a *auth) signedIn(r *http.Request, id string) bool {
	if id == "" {
		return false
	}
	c, err := r.Cookie(cookieName)
	return err == nil && a.st.sessionValid(r.Context(), c.Value, id, a.now())
}

// guard lets a request through when it may: signed in, or the pages that sign in or set things up, and the style
// sheets and icons, which need no session. Anything else goes to the sign-in (to the setup while there is no password), a
// page with the way back to it, a form without: Courant has no script, so there is no one to tell "sign in again" to but
// a person, and the sign-in page tells them.
func (w *web) guard(next http.Handler) http.Handler {
	if w.auth == nil {
		return next
	}
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath() // as the routes are matched: /static%2F… is a folder's address, not a file
		if path == "/favicon.ico" || strings.HasPrefix(path, "/static/") || path == "/login" || path == "/setup" {
			next.ServeHTTP(rw, r)
			return
		}
		rw.Header().Set("Cache-Control", "no-store")
		_, id, err := w.auth.current()
		if err != nil {
			w.fail(rw, err)
			return
		}
		if w.auth.signedIn(r, id) {
			next.ServeHTTP(rw, r)
			return
		}
		to := "/setup"
		if id != "" {
			to = "/login"
			if r.Method == http.MethodGet {
				to += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
		}
		http.Redirect(rw, r, to, http.StatusSeeOther)
	})
}

// login is the sign-in page and its form.
func (w *web) login(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	hash, id, err := w.auth.current()
	if err != nil {
		w.fail(rw, err)
		return
	}
	if hash == "" {
		http.Redirect(rw, r, "/setup", http.StatusSeeOther)
		return
	}
	p := page{Title: "Sign in"}
	if r.Method != http.MethodPost {
		p.Back = localPath(r.URL.Query().Get("next"))
		if w.auth.signedIn(r, id) {
			http.Redirect(rw, r, p.Back, http.StatusSeeOther)
			return
		}
		w.render(rw, r, "login", p)
		return
	}
	p.Back = localPath(r.PostFormValue("next"))
	ip := clientIP(r)
	tooMany := func(d time.Duration) {
		rw.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		p.Err = "Too many wrong passwords. Try again in " + waitText(d) + "."
		w.renderStatus(rw, r, "login", p, http.StatusTooManyRequests)
	}
	if d := w.auth.wait(ip); d > 0 {
		tooMany(d)
		return
	}
	pw := r.PostFormValue("password")
	ok, busy, d := false, false, time.Duration(0)
	if len(pw) <= maxPassword {
		ok, busy, d = w.auth.verify(ip, hash, pw)
	}
	if d > 0 {
		tooMany(d)
		return
	}
	if busy {
		rw.Header().Set("Retry-After", "1")
		p.Err = "Courant is checking other passwords. Try again in a moment."
		w.renderStatus(rw, r, "login", p, http.StatusServiceUnavailable)
		return
	}
	if !ok {
		w.auth.failed(ip)
		p.Err = "That isn't the password."
		w.renderStatus(rw, r, "login", p, http.StatusUnauthorized)
		return
	}
	w.auth.succeeded(ip)
	if err := w.startSession(rw, r, id); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, p.Back, http.StatusSeeOther)
}

func waitText(d time.Duration) string {
	switch {
	case d >= 90*time.Second:
		return strconv.Itoa(int(d.Minutes()+0.5)) + " minutes"
	case d > time.Second:
		return strconv.Itoa(int(d.Seconds()+0.5)) + " seconds"
	}
	return "a second"
}

// logout ends this browser's session, or with all=1 every one.
func (w *web) logout(rw http.ResponseWriter, r *http.Request) {
	var err error
	if r.PostFormValue("all") == "1" {
		err = w.st.endSessions(r.Context())
	} else if c, cookieErr := r.Cookie(cookieName); cookieErr == nil {
		err = w.st.endSession(r.Context(), c.Value)
	}
	if err != nil { // the session is still there: say so, and keep the cookie that belongs to it
		w.fail(rw, err)
		return
	}
	http.SetCookie(rw, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: w.secureCookies || r.TLS != nil, SameSite: http.SameSiteLaxMode})
	http.Redirect(rw, r, "/login", http.StatusSeeOther)
}
