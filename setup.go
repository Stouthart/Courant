package main

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// setupView is what the setup page shows: the code it asks for, filled in when the link in the log was followed.
type setupView struct{ Token string }

// secView is Settings' Security card: how many browsers are signed in, and what the last change of the password
// did (pwMessage). On is false without a login (the tests': no card).
type secView struct {
	On        bool
	Browsers  int
	Note, Err string
}

// startSession signs this browser in.
func (w *web) startSession(rw http.ResponseWriter, r *http.Request, id string) error {
	token, err := w.st.newSession(r.Context(), id, r.UserAgent(), w.auth.now())
	if err != nil {
		return err
	}
	http.SetCookie(rw, &http.Cookie{Name: cookieName, Value: token, Path: "/", MaxAge: int(sessionMax / time.Second),
		HttpOnly: true, Secure: w.secureCookies || r.TLS != nil, SameSite: http.SameSiteLaxMode})
	return nil
}

// setup is the first thing Courant shows after it is started without a password: the password to choose. It needs the
// setup code from the log, and is there only while no password is set.
func (w *web) setup(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	p := page{Title: "Set up"}
	if r.Method == http.MethodPost {
		p.Setup.Token = strings.TrimSpace(r.PostFormValue("token"))
		if !w.auth.change.TryLock() {
			rw.Header().Set("Retry-After", "1")
			p.Err = "Courant is handling another password request. Try again in a moment."
			w.renderStatus(rw, r, "setup", p, http.StatusServiceUnavailable)
			return
		}
		defer w.auth.change.Unlock()
	} else {
		p.Setup.Token = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	_, id, err := w.auth.current()
	if err != nil {
		w.fail(rw, err)
		return
	}
	if id != "" {
		http.Redirect(rw, r, "/login", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodPost {
		w.render(rw, r, "setup", p)
		return
	}
	ip := clientIP(r)
	if d := w.auth.take(ip); d > 0 { // the code is checked now, with no slot to wait for
		rw.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		p.Err = "Too many wrong codes. Try again in " + waitText(d) + "."
		w.renderStatus(rw, r, "setup", p, http.StatusTooManyRequests)
		return
	}
	if subtle.ConstantTimeCompare([]byte(p.Setup.Token), []byte(w.auth.setup)) != 1 {
		w.auth.failed(ip)
		p.Err = "That isn't the setup code."
		w.renderStatus(rw, r, "setup", p, http.StatusForbidden)
		return
	}
	problem := func(text string) {
		p.Err = text
		w.renderStatus(rw, r, "setup", p, http.StatusUnprocessableEntity)
	}
	pw := r.PostFormValue("password")
	if pw != r.PostFormValue("again") {
		problem("The two passwords aren't the same.")
		return
	}
	id, err = setPassword(w.auth.file, pw)
	if err != nil {
		if errors.Is(err, errShort) || errors.Is(err, errLong) {
			problem(sentence(err))
		} else {
			w.fail(rw, err)
		}
		return
	}
	w.auth.mu.Lock()
	w.auth.wasSet = true
	w.auth.mu.Unlock()
	w.auth.succeeded(ip)
	if err := w.startSession(rw, r, id); err != nil {
		w.fail(rw, err)
		return
	}
	http.Redirect(rw, r, "/settings?pw=set#security", http.StatusSeeOther)
}

// changePassword takes a new password from a browser that is signed in and knows the old one, and answers with
// Settings, which says (pwMessage) what came of it.
func (w *web) changePassword(rw http.ResponseWriter, r *http.Request) {
	answer := func(code string, more ...string) {
		u := &url.URL{Path: "/settings", Fragment: "security"}
		q := url.Values{"pw": {code}}
		if back := r.PostFormValue("back"); back != "" {
			if prev, err := url.Parse(localPath(back)); err == nil && prev.Path == "/settings" && prev.Query().Has("back") {
				q.Set("back", localPath(prev.Query().Get("back")))
			}
		}
		for i := 0; i+1 < len(more); i += 2 {
			q.Set(more[i], more[i+1])
		}
		u.RawQuery = q.Encode()
		http.Redirect(rw, r, u.String(), http.StatusSeeOther)
	}
	if !w.auth.change.TryLock() {
		answer("busy")
		return
	}
	defer w.auth.change.Unlock()
	hash, _, err := w.auth.current()
	if err != nil {
		w.fail(rw, err)
		return
	}
	ip := clientIP(r)
	if d := w.auth.wait(ip); d > 0 {
		answer("wait", "n", strconv.Itoa(int(d.Seconds())+1))
		return
	}
	ok, busy, d := false, false, time.Duration(0)
	if cur := r.PostFormValue("current"); len(cur) <= maxPassword {
		ok, busy, d = w.auth.verify(ip, hash, cur)
	}
	if d > 0 {
		answer("wait", "n", strconv.Itoa(int(d.Seconds())+1))
		return
	}
	if busy {
		answer("busy")
		return
	}
	if !ok {
		w.auth.failed(ip)
		answer("wrong")
		return
	}
	w.auth.succeeded(ip)
	pw := r.PostFormValue("password")
	if pw != r.PostFormValue("again") {
		answer("mismatch")
		return
	}
	id, err := setPassword(w.auth.file, pw)
	if err != nil {
		switch {
		case errors.Is(err, errShort):
			answer("short")
		case errors.Is(err, errLong):
			answer("long")
		default:
			w.fail(rw, err)
		}
		return
	}
	if err := w.startSession(rw, r, id); err != nil {
		w.fail(rw, err)
		return
	}
	answer("changed")
}

// pwMessage is what Settings says about the last change of the password, from the code the redirect carries (pw=, with
// n= the seconds to wait): a confirmation, or what went wrong. Nothing for a code it does not know.
func pwMessage(code, n string) (note, problem string) {
	switch code {
	case "set":
		return "Password set. This browser is signed in.", ""
	case "changed":
		return "Password changed. Other browsers have to sign in again.", ""
	case "wrong":
		return "", "That isn't the current password."
	case "mismatch":
		return "", "The two new passwords aren't the same."
	case "short":
		return "", sentence(errShort)
	case "long":
		return "", sentence(errLong)
	case "busy":
		return "", "Courant is handling another password request. Try again in a moment."
	case "wait":
		secs, _ := strconv.Atoi(n)
		return "", "Too many wrong passwords. Try again in " + waitText(time.Duration(min(max(secs, 1), 900))*time.Second) + "."
	}
	return "", ""
}

// sentence makes an error a sentence for the page: a capital, and a full stop.
func sentence(err error) string {
	s := err.Error()
	if r, n := utf8.DecodeRuneInString(s); n > 0 {
		s = string(unicode.ToUpper(r)) + s[n:]
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}
