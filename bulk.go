package main

import "database/sql"

// Bulk adds many pages in large transactions. A page whose text has not
// changed is left alone, so a folder can be imported again after an edit.
type Bulk struct {
	s  *Store
	tx *sql.Tx
	n  int

	Dupes [][2]string // new titles that differ only in capitals from the one beside them
}

func (s *Store) bulk() *Bulk {
	s.w.Exec(`pragma cache_size=-32768`) // nobody reads meanwhile, and the indexes grow much faster
	return &Bulk{s: s}
}

// add keeps to the rules of save. A page that breaks one is not added: the error is then ErrTitle or
// a Refused, and the next page can follow. Titles that differ in capitals stay two pages.
func (b *Bulk) add(title, text string) (err error) {
	title, text = nowCalled(b.s, cleanTitle(title)), tidy(text)
	if !validTitle(title) {
		return ErrTitle
	}
	if err = tooLarge(text); err != nil {
		return err
	}
	if b.tx == nil {
		if b.tx, err = b.s.w.Begin(); err != nil {
			return err
		}
	}
	p := &Page{Title: title}
	var was []byte
	err = b.tx.QueryRow(`select p.id, r.text from pages p join revisions r on r.id=p.rev where p.title=?`, title).Scan(&p.ID, &was)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if t, _ := unpack(was); p.ID != 0 {
		// Older imports stored texts untidied. That needs a new version only where the top was not understood.
		before, _ := split(t)
		if now, _ := split(text); t == text || before == now && tidy(t) == text {
			return nil
		}
	}
	if p.ID == 0 {
		var other string
		if b.tx.QueryRow(`select p.title from names n join pages p on p.name=n.id where n.name=? and p.deleted=0 limit 1`, fold(title)).Scan(&other) == nil {
			b.Dupes = append(b.Dupes, [2]string{title, other})
		}
	}
	if err = store(b.tx, p, title, text, "import", ""); err != nil {
		return err
	}
	if b.n++; b.n%20000 == 0 {
		return b.done()
	}
	return nil
}

func (b *Bulk) done() error {
	if b.tx == nil {
		return nil
	}
	tx := b.tx
	b.tx = nil
	return tx.Commit()
}
