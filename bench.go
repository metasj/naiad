//go:build bench

package main

import (
	"database/sql"
	"os"
)

// NAIAD_OUT=new.db naiad-bench load:part0.db ... loads (title, text) rows from another SQLite file; for size tests only.
func init() {
	for _, f := range os.Args[1:] {
		if len(f) > 5 && f[:5] == "load:" {
			st, err := open(os.Getenv("NAIAD_OUT"), 3000)
			check(err)
			b := st.bulk()
			src, err := sql.Open("sqlite3", f[5:])
			check(err)
			rows, err := src.Query("select title,text from a")
			check(err)
			for rows.Next() {
				var t, x string
				check(rows.Scan(&t, &x))
				if err := b.add(t, x); err != ErrTitle {
					check(err)
				}
			}
			check(b.done())
		}
	}
	if os.Getenv("NAIAD_OUT") != "" {
		os.Exit(0)
	}
}
