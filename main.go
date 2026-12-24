// Command courant is a small self-hosted feed reader: one binary that fetches
// RSS, Atom and JSON feeds into SQLite and serves them as an installable web app.
package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the time zones, in every build: OpenWrt has none, and without them TZ falls back to UTC, unsaid
)

// version is Courant's version, shown in Settings and sent in the User-Agent.
const version = "6.1"

func main() {
	if runCommand(os.Args[1:]) { // courant passwd
		return
	}
	addr := flag.String("addr", ":8843", "listen `address`")
	dbPath := flag.String("db", "courant.db", "SQLite database `file`")
	passwordFile := flag.String("password", "", "`file` with the sign-in password's hash (default: password next to the database)")
	secureCookies := flag.Bool("secure-cookies", false, "always set Secure on the cookies (for an HTTPS reverse proxy)")
	cert := flag.String("cert", "", "TLS certificate `file` (PEM); plain HTTP without it")
	key := flag.String("key", "", "TLS private key `file` (PEM)")
	opml := flag.String("import", "", "import feeds from an OPML `file`, then exit")
	delay := flag.Duration("delay", 30*time.Second, "wait before the first refresh after a boot, so the clock can sync")
	backupDir := flag.String("backups", "",
		"`folder` for dated OPML backups of the feed list (default: backups next to the database)")
	images := flag.String("images", imageLimit,
		"most the image cache, in images next to the database, may take (`size`, such as 500MB); 0 for none")
	quiet := flag.Bool("quiet", false, "log nothing once it's running: only the start, and why it stopped")
	flag.Parse()
	if (*cert == "") != (*key == "") { // one alone would serve plain HTTP, or fail, without saying why
		log.Fatal("-cert and -key go together")
	}
	limit, err := parseSize(*images)
	if err != nil {
		log.Fatal(err)
	}

	st, err := openStore(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.close()
	bk := &backups{st: st, dir: cmp.Or(*backupDir, filepath.Join(filepath.Dir(*dbPath), "backups"))}
	bk.save() // the feed list as it is at start, before anything changes it

	if *opml != "" {
		n, err := importOPML(st, *opml)
		if err != nil {
			log.Fatal(err)
		}
		bk.save()
		log.Printf("imported %d new feeds from %s", n, *opml)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	f := newFetcher(ctx, st)
	f.bk = bk
	go f.run(startWait(*delay, uptime))
	w := newWeb(st, f, bk)
	// The login: Courant is closed to everyone until a password is set (setup.go), whose hash is kept in a file of its own.
	w.auth = newAuth(cmp.Or(*passwordFile, filepath.Join(filepath.Dir(*dbPath), "password")), st)
	w.secureCookies = *secureCookies
	_, passwordID, err := w.auth.current()
	if err != nil {
		log.Fatal(err)
	}
	// The image cache, in images next to the database. Without it, the cards show their images from the sites.
	if limit > 0 {
		if img, err := newImageCache(ctx, st, f.tr, filepath.Join(filepath.Dir(*dbPath), "images"), limit); err != nil {
			log.Print(err)
		} else {
			w.img = img
			go img.run()
		}
	}
	// The logo, next to the database. Without it, the sidebar has none and Settings no Logo card.
	if lg, err := openLogo(filepath.Dir(*dbPath)); err != nil {
		log.Print(err)
	} else {
		w.logo = lg
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           w.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute, // a request, body included: a slow one can't hold a connection
		WriteTimeout:      time.Minute, // Refresh waits up to refreshWait for a pass
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10, // a page repeats its address in a few of its forms: a long one is refused, not grown
	}
	shutdown := make(chan error, 1) // the requests still running get up to 5 seconds before the database closes
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdown <- srv.Shutdown(sctx)
	}()

	log.Printf("courant listening on %s", *addr)
	if passwordID == "" {
		scheme, host, port := "http", "localhost", ""
		if *cert != "" {
			scheme = "https"
		}
		if h, p, err := net.SplitHostPort(*addr); err == nil {
			port = ":" + p
			if h != "" && h != "0.0.0.0" && h != "::" {
				host = h
			}
		}
		log.Printf("Courant isn't set up yet. Setup code: %s", w.auth.setup)
		log.Printf("Open %s://%s%s/setup?token=%s to choose the password.", scheme, host, port, w.auth.setup)
	}
	if *quiet {
		log.SetOutput(io.Discard) // the start above, and a reason to stop below, still show
	}
	if *cert != "" { // read again once it's renewed (cert.go)
		var cs *certs
		if cs, err = loadCerts(*cert, *key); err == nil {
			srv.TLSConfig = &tls.Config{GetCertificate: cs.get}
			err = srv.ListenAndServeTLS("", "")
		}
	} else {
		err = srv.ListenAndServe()
	}
	log.SetOutput(os.Stderr) // why it couldn't start or stopped, -quiet or not
	if !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	if err := <-shutdown; err != nil {
		log.Printf("HTTP shutdown: %v", err)
		if err := srv.Close(); err != nil {
			log.Printf("closing HTTP server: %v", err)
		}
	}
	f.stop()  // let a running pass finish writing before the database closes
	bk.wait() // and a backup Add feed started
	if w.img != nil {
		w.img.stop()
	}
}

// bootWindow is how long after a boot a start counts as one at the boot, when the clock may not be synced yet.
const bootWindow = 5 * time.Minute

// startWait is how long to wait before the first check of the feeds: delay after a boot, or when it can't tell
// (uptime, how long the machine has been up), and nothing at a restart later on, as after an update.
func startWait(delay time.Duration, uptime func() (time.Duration, bool)) time.Duration {
	if up, ok := uptime(); ok && up >= bootWindow {
		return 0
	}
	return delay
}

// uptime is how long the machine has been up, from Linux's /proc/uptime (in a container, the host's); not known
// elsewhere.
func uptime() (time.Duration, bool) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	f, _, _ := strings.Cut(string(b), " ")
	s, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
	if err != nil || s < 0 {
		return 0, false
	}
	return time.Duration(s * float64(time.Second)), true
}
