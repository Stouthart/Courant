package main

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

type outline struct {
	Text     string    `xml:"text,attr"`
	Title    string    `xml:"title,attr,omitempty"`
	Type     string    `xml:"type,attr,omitempty"`
	XMLURL   string    `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string    `xml:"htmlUrl,attr,omitempty"`
	Outlines []outline `xml:"outline"`
}

// importOPML adds the feeds in an OPML file, however many; see readOPML.
func importOPML(st *store, file string) (int, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return readOPML(st, f, 0)
}

// errTooMany is an import's file with more in it than the form takes at once: every feed added is fetched from then
// on, and every favorite a write, so a file's size alone doesn't bound what it sets off.
var errTooMany = errors.New("too many for one import")

// readOPML adds the feeds in OPML, each top-level outline becoming a folder, and returns how many were new.
// Feeds already in the database are left as they are. Other XML, such as a feed itself, is refused rather than
// read as an OPML file without feeds. A name comes in within maxName, as one typed. With a limit, a file with more
// feeds than that is refused whole (errTooMany). The new feeds and their folders go in together or not at all, and a
// folder only with a feed that is new: one whose feeds are all here already, elsewhere, isn't made to stand empty.
func readOPML(st *store, r io.Reader, limit int) (int, error) {
	var doc struct {
		XMLName  xml.Name  `xml:"opml"`
		Outlines []outline `xml:"body>outline"`
	}
	d := xml.NewDecoder(r)
	if err := d.Decode(&doc); err != nil {
		return 0, badFile{err}
	}
	if err := onlyBlank(d, "</opml>"); err != nil { // before a single feed goes in
		return 0, err
	}
	if limit > 0 {
		var count func(list []outline) int
		count = func(list []outline) (n int) {
			for _, o := range list {
				if resolve(nil, o.XMLURL) != "" {
					n++
				}
				n += count(o.Outlines)
			}
			return n
		}
		if count(doc.Outlines) > limit {
			return 0, errTooMany
		}
	}
	tx, err := st.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	var walk func(folder string, list []outline) error
	walk = func(folder string, list []outline) error {
		for _, o := range list {
			name := short(cmp.Or(o.Title, o.Text), maxName)
			// Only http and https addresses get in; an outline with anything else is skipped, its children not.
			if xmlURL := resolve(nil, o.XMLURL); xmlURL != "" {
				if folder != "" {
					if _, err := tx.Exec(`INSERT INTO folders (name) SELECT ?1
						WHERE NOT EXISTS (SELECT 1 FROM folders WHERE name = ?1 COLLATE NOCASE)
						AND NOT EXISTS (SELECT 1 FROM feeds WHERE url = ?2)`, folder, xmlURL); err != nil {
						return err
					}
				}
				res, err := tx.Exec(`INSERT INTO feeds (folder_id, title, url, site, last_new)
					SELECT (SELECT id FROM folders WHERE ?1 <> '' AND name = ?1 COLLATE NOCASE), ?2, ?3, ?4, ?5
					WHERE NOT EXISTS (SELECT 1 FROM feeds WHERE url = ?3)`,
					folder, cmp.Or(name, short(xmlURL, maxName)), xmlURL, resolve(nil, o.HTMLURL), time.Now().Unix())
				if err != nil {
					return err
				}
				added, err := res.RowsAffected()
				if err != nil {
					return err
				}
				n += int(added)
			}
			if err := walk(cmp.Or(folder, name), o.Outlines); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("", doc.Outlines); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// badFile is an import's file that isn't what it should be, which its form says in so many words; any other error of
// an import is Courant's own, as a database that fails.
type badFile struct{ error }

// onlyBlank reads what follows a document's closing tag: only white space, comments and processing instructions (not
// a second <?xml?>) may. A file with more, as a second document, the start of one or text, is refused whole.
func onlyBlank(d *xml.Decoder, tag string) error {
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return badFile{err}
		}
		switch t := tok.(type) {
		case xml.Comment:
			continue
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				continue
			}
		case xml.CharData:
			if len(bytes.TrimSpace(t)) == 0 {
				continue
			}
		}
		return badFile{errors.New("there's more after " + tag)}
	}
}

// writeOPML writes every feed as OPML: one outline per folder, A to Z, with its feeds in it; feeds without a
// folder at the top. It carries no date, so two exports of the same feeds are the same bytes.
func writeOPML(w io.Writer, st *store) error {
	rows, err := st.ro.Query(`SELECT COALESCE(fo.id, 0), COALESCE(fo.name, ''), f.title, f.url, f.site
		FROM feeds f LEFT JOIN folders fo ON fo.id = f.folder_id
		ORDER BY fo.id IS NULL, fo.name COLLATE NOCASE, fo.id, f.title COLLATE NOCASE, f.url`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var body []outline
	var last int64
	for rows.Next() {
		var id int64
		var folder string
		o := outline{Type: "rss"}
		if err := rows.Scan(&id, &folder, &o.Title, &o.XMLURL, &o.HTMLURL); err != nil {
			return err
		}
		o.Text = o.Title
		if id == 0 {
			body = append(body, o)
			continue
		}
		if id != last {
			body = append(body, outline{Text: folder, Title: folder})
			last = id
		}
		body[len(body)-1].Outlines = append(body[len(body)-1].Outlines, o)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	doc := struct {
		XMLName  xml.Name  `xml:"opml"`
		Version  string    `xml:"version,attr"`
		Title    string    `xml:"head>title"`
		Outlines []outline `xml:"body>outline"`
	}{Version: "2.0", Title: "Courant feeds", Outlines: body}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n")
	return err
}
