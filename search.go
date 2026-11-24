package main

import (
	"database/sql"
	"strings"
	"unicode"
)

const (
	searchWords = 20  // a search looks for its first 20 words; thousands only slow it down (2,000: 155 ms on a Mac)
	searchChars = 200 // and keeps no more than its first 200 characters, as the field takes (maxlength)
)

// searchTables are the search's index, an FTS5 table over the items' titles and summaries that keeps no copy of
// them (content = 'items'), and the triggers that keep it as the items come, go and are reworded, whatever the
// statement, as countTriggers keep the counts. Accents count for nothing (één finds een), and words of two and three
// letters have an index of their own, as a search box's words are looked up as beginnings (synth finds Synthtopia).
const searchTables = `
CREATE VIRTUAL TABLE items_fts USING fts5(title, summary, content = 'items', content_rowid = 'id',
  tokenize = 'unicode61 remove_diacritics 2', prefix = '2 3');
CREATE TRIGGER items_fts_insert AFTER INSERT ON items BEGIN
  INSERT INTO items_fts (rowid, title, summary) VALUES (NEW.id, NEW.title, NEW.summary);
END;
CREATE TRIGGER items_fts_delete AFTER DELETE ON items BEGIN
  INSERT INTO items_fts (items_fts, rowid, title, summary) VALUES ('delete', OLD.id, OLD.title, OLD.summary);
END;
CREATE TRIGGER items_fts_update AFTER UPDATE OF title, summary ON items
WHEN OLD.title IS NOT NEW.title OR OLD.summary IS NOT NEW.summary BEGIN
  INSERT INTO items_fts (items_fts, rowid, title, summary) VALUES ('delete', OLD.id, OLD.title, OLD.summary);
  INSERT INTO items_fts (rowid, title, summary) VALUES (NEW.id, NEW.title, NEW.summary);
END;
`

// addSearch gives a database without the search index, or without all of its triggers (an items table rebuilt by
// autoincrementItems loses them), the index and its triggers anew, built from the items as they are now, in one
// transaction.
func addSearch(db *sql.DB) error {
	var has bool
	if err := db.QueryRow(`SELECT COUNT(*) = 4 FROM sqlite_master
		WHERE name IN ('items_fts', 'items_fts_insert', 'items_fts_delete', 'items_fts_update')`).
		Scan(&has); err != nil || has {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DROP TRIGGER IF EXISTS items_fts_insert; DROP TRIGGER IF EXISTS items_fts_delete;
		DROP TRIGGER IF EXISTS items_fts_update; DROP TABLE IF EXISTS items_fts;` + searchTables +
		`INSERT INTO items_fts (items_fts) VALUES ('rebuild');`); err != nil {
		return err
	}
	return tx.Commit()
}

// ftsQuery turns a search box's words into an FTS5 query: every word must begin a word of the title or summary,
// and words between double quotes must stand together, as typed (an opening quote without its closing one takes
// the rest). Each term goes in quotes, so nothing typed is FTS syntax, and a term without a letter or a digit,
// which the index has nothing for, is left out; the first searchWords terms count. "" when nothing is left to
// search for.
func ftsQuery(q string) string {
	var terms []string
	for i, part := range strings.Split(q, `"`) {
		words := strings.Fields(part)
		if i%2 == 1 { // between quotes: one phrase
			words = []string{strings.Join(words, " ")}
		}
		for _, w := range words {
			if !strings.ContainsFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
				continue
			}
			t := `"` + w + `"`
			if i%2 == 0 {
				t += "*" // a beginning
			}
			if terms = append(terms, t); len(terms) == searchWords {
				return strings.Join(terms, " ")
			}
		}
	}
	return strings.Join(terms, " ")
}
