package main

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"
)

// The one command: courant passwd [-db file] [-password file] sets a new password from the computer Courant runs on, for
// the day the old one is forgotten (in Docker: docker exec -it <name> /courant passwd). Everything else, the first
// password and changing it, is done in the browser.

// runCommand runs the command args names and reports whether it was one.
func runCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	var err error
	switch args[0] {
	case "passwd":
		err = cmdPasswd(args[1:], os.Stdin, os.Stdout)
	default:
		return false
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "courant "+args[0]+":", err)
		os.Exit(1)
	}
	return true
}

// cmdPasswd sets the password for signing in: asked for twice with nothing shown when there is a terminal, or read as
// one line from the input when there is not. The file is the one Courant reads: the one -password names, else the one
// next to the database -db names, as Courant has it; by default the working folder's (the image's /data).
func cmdPasswd(args []string, in *os.File, out io.Writer) error {
	var file, db string
	fs := flag.NewFlagSet("passwd", flag.ContinueOnError)
	fs.StringVar(&file, "password", "", "the password `file` (default: password next to the database)")
	fs.StringVar(&db, "db", "courant.db", "SQLite database `file`, which the password file is next to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	file = cmp.Or(file, filepath.Join(filepath.Dir(db), "password"))
	var pw string
	if term.IsTerminal(int(in.Fd())) {
		fmt.Fprint(out, "New password: ")
		a, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return err
		}
		fmt.Fprint(out, "Again: ")
		b, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return err
		}
		if string(a) != string(b) {
			return errors.New("the two are not the same")
		}
		pw = string(a)
	} else {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && line == "" {
			return errors.New("no password on the input")
		}
		pw = strings.TrimRight(line, "\r\n")
	}
	if _, err := setPassword(file, pw); err != nil {
		return err
	}
	fmt.Fprintf(out, "Password set (%s). Every browser signed in before has to sign in again.\n", file)
	return nil
}
