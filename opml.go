package main

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"strings"
)

type outline struct {
	Text     string    `xml:"text,attr"`
	Title    string    `xml:"title,attr,omitempty"`
	Type     string    `xml:"type,attr,omitempty"`
	XMLURL   string    `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string    `xml:"htmlUrl,attr,omitempty"`
	Outlines []outline `xml:"outline"`
}

// importOPML adds the feeds in an OPML file; see readOPML.
func importOPML(st *store, file string) (int, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return readOPML(st, f)
}

// readOPML adds the feeds in OPML, each top-level outline becoming a folder, and returns how many were new.
// Feeds already in the database are left as they are. Other XML, such as a feed itself, is refused rather than
// read as an OPML file without feeds. A name comes in within maxName, as one typed.
func readOPML(st *store, r io.Reader) (int, error) {
	var doc struct {
		XMLName  xml.Name  `xml:"opml"`
		Outlines []outline `xml:"body>outline"`
	}
	d := xml.NewDecoder(r)
	if err := d.Decode(&doc); err != nil {
		return 0, err
	}
	// After </opml> only white space, comments and processing instructions (not a second <?xml?>): a file with more,
	// as a second document, the start of one or text, is refused whole, before a single feed goes in.
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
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
		return 0, errors.New("there's more after </opml>")
	}
	n := 0
	var walk func(folder string, list []outline) error
	walk = func(folder string, list []outline) error {
		for _, o := range list {
			name := short(cmp.Or(o.Title, o.Text), maxName)
			// Only http and https addresses get in; an outline with anything else is skipped, its children not.
			if xmlURL := resolve(nil, o.XMLURL); xmlURL != "" {
				fid, err := st.folderID(folder)
				if err != nil {
					return err
				}
				_, added, err := st.addFeed(fid, cmp.Or(name, short(xmlURL, maxName)), xmlURL, resolve(nil, o.HTMLURL))
				if err != nil {
					return err
				}
				if added {
					n++
				}
			}
			if err := walk(cmp.Or(folder, name), o.Outlines); err != nil {
				return err
			}
		}
		return nil
	}
	return n, walk("", doc.Outlines)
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
