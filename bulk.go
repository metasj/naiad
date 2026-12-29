package main

import (
	"database/sql"
	"time"
)

// Bulk adds many pages in large transactions. A page whose text has not
// changed is left alone, so a folder can be imported again after an edit.
type Bulk struct {
	s  *Store
	tx *sql.Tx
	n  int
}

func (s *Store) bulk() *Bulk {
	s.w.Exec(`pragma cache_size=-32768`) // nobody reads meanwhile, and the indexes grow much faster
	return &Bulk{s: s}
}

// add keeps to the rules of save. A page that breaks one is not added: the error is then ErrTitle or
// a Refused, and the next page can follow.
func (b *Bulk) add(title, text string) error {
	title, text = nowCalled(b.s, cleanTitle(title)), tidy(text)
	if !validTitle(title) {
		return ErrTitle
	}
	if err := tooLarge(text); err != nil {
		return err
	}
	if b.tx == nil {
		tx, err := b.s.w.Begin()
		if err != nil {
			return err
		}
		b.tx = tx
	}
	var id, name int64
	var old []byte
	err := b.tx.QueryRow(`select p.id, r.text from pages p join revisions r on r.id=p.rev where p.title=?`, title).Scan(&id, &old)
	if err == nil {
		t, _ := unpack(old)
		if t == text {
			return nil
		}
		// Older imports stored texts untidied. That needs a new version only where the top was not understood.
		was, _ := split(t)
		if now, _ := split(text); was == now && tidy(t) == text {
			return nil
		}
		if err = unindex(b.tx, id); err != nil {
			return err
		}
	} else if err == sql.ErrNoRows {
		if name, err = nameID(b.tx, fold(title)); err != nil {
			return err
		}
		r, err := b.tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, name)
		if err != nil {
			return err
		}
		id, _ = r.LastInsertId()
	} else {
		return err
	}
	r, err := b.tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,'import','',?,?)`, id, time.Now().Unix(), len(text), pack(text))
	if err != nil {
		return err
	}
	rev, _ := r.LastInsertId()
	if _, err = b.tx.Exec(`update pages set rev=?, deleted=0 where id=?`, rev, id); err != nil {
		return err
	}
	if err = index(b.tx, id, title, text); err != nil {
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
