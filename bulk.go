package main

import (
	"database/sql"
	"time"
)

// Bulk adds many pages in large transactions. A page whose text has not
// changed is left alone, so a folder can be imported again after an edit.
type Bulk struct {
	s     *Store
	tx    *sql.Tx
	n     int
	names map[string]int64
	Dupes [][2]string // [newTitle, existingTitle] pairs that differ only in case
}

func (s *Store) bulk() *Bulk {
	s.w.Exec(`pragma cache_size=-32768`) // nobody reads meanwhile, and the indexes grow much faster
	return &Bulk{s: s, names: map[string]int64{}}
}

func (b *Bulk) nameID(tx *sql.Tx, name string) (int64, error) {
	if id, ok := b.names[name]; ok {
		return id, nil
	}
	id, err := nameID(tx, name)
	if err == nil {
		if len(b.names) >= 200000 {
			clear(b.names)
		}
		b.names[name] = id
	}
	return id, err
}

func (b *Bulk) abort(err error) error {
	if b.tx != nil {
		b.tx.Rollback()
		b.tx = nil
		clear(b.names)
	}
	return err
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
			return b.abort(err)
		}
	} else if err == sql.ErrNoRows {
		if name, err = b.nameID(b.tx, fold(title)); err != nil {
			return b.abort(err)
		}
		var other string
		if b.tx.QueryRow(`select title from pages where name=? and deleted=0 limit 1`, name).Scan(&other) == nil && other != title {
			b.Dupes = append(b.Dupes, [2]string{title, other})
		}
		r, err := b.tx.Exec(`insert into pages(title,name,rev) values(?,?,0)`, title, name)
		if err != nil {
			return b.abort(err)
		}
		id, _ = r.LastInsertId()
	} else {
		return b.abort(err)
	}
	d := prepare(text)
	r, err := b.tx.Exec(`insert into revisions(page,time,author,comment,size,text) values(?,?,'import','',?,?)`, id, time.Now().Unix(), len(d.text), d.blob)
	if err != nil {
		return b.abort(err)
	}
	rev, _ := r.LastInsertId()
	if _, err = b.tx.Exec(`update pages set rev=?, deleted=0 where id=?`, rev, id); err != nil {
		return b.abort(err)
	}
	if err = indexWith(b.tx, id, title, d, b.nameID); err != nil {
		return b.abort(err)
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
	if err := tx.Commit(); err != nil {
		clear(b.names)
		return err
	}
	return nil
}
