package main

import (
	"cmp"
	"encoding/xml"
	"io"
	"os"
	"slices"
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
// read as an OPML file without feeds.
func readOPML(st *store, r io.Reader) (int, error) {
	var doc struct {
		XMLName  xml.Name  `xml:"opml"`
		Outlines []outline `xml:"body>outline"`
	}
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return 0, err
	}
	n := 0
	var walk func(folder string, list []outline) error
	walk = func(folder string, list []outline) error {
		for _, o := range list {
			name := cmp.Or(o.Title, o.Text)
			// Only http and https addresses get in; an outline with anything else is skipped, its children not.
			if xmlURL := resolve(nil, o.XMLURL); xmlURL != "" {
				fid, err := st.folderID(folder)
				if err != nil {
					return err
				}
				_, added, err := st.addFeed(fid, cmp.Or(name, xmlURL), xmlURL, resolve(nil, o.HTMLURL))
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
	feeds, err := st.feedList(0)
	if err != nil {
		return err
	}
	folders, err := st.folderList()
	if err != nil {
		return err
	}
	byFolder := map[int64][]outline{}
	for _, f := range feeds {
		byFolder[f.FolderID] = append(byFolder[f.FolderID], outline{Text: f.Title, Title: f.Title, Type: "rss",
			XMLURL: f.URL, HTMLURL: f.Site})
	}
	var body []outline
	for _, fo := range folders {
		if list := byFolder[fo.ID]; len(list) > 0 {
			body = append(body, outline{Text: fo.Name, Title: fo.Name, Outlines: sortOutlines(list)})
		}
	}
	body = append(body, sortOutlines(byFolder[0])...)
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

// sortOutlines orders feeds by title, ignoring case; feedList sorts failing feeds first, which an export doesn't want.
func sortOutlines(list []outline) []outline {
	slices.SortStableFunc(list, func(a, b outline) int {
		return cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return list
}
