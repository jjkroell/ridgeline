// Command obscompact converts a Ridgeline database to the compact observation
// layout (see internal/store/obs_compact.go) and writes a vacuumed copy.
//
//	obscompact -db ridgeline.db -out ridgeline-compact.db
//
// It converts -db IN PLACE first (the same conversion ridgelined runs on
// Open), so point it at a COPY, never at a live database. -out then gets a
// freshly vacuumed file without the space the old table left behind.
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"

	_ "modernc.org/sqlite"
)

func main() {
	dbPath := flag.String("db", "", "database to convert (a copy: it is changed in place)")
	out := flag.String("out", "", "write a vacuumed copy here (must not exist)")
	flag.Parse()
	if *dbPath == "" {
		flag.Usage()
		os.Exit(2)
	}
	t := time.Now()
	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	st.Close()
	fmt.Println("converted in", time.Since(t).Round(time.Second))
	if *out == "" {
		return
	}
	if _, err := os.Stat(*out); err == nil {
		log.Fatalf("%s exists", *out)
	}
	db, err := sql.Open("sqlite", *dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	t = time.Now()
	if _, err := db.Exec(`VACUUM INTO ?`, *out); err != nil {
		log.Fatal(err)
	}
	fi, _ := os.Stat(*out)
	fmt.Printf("wrote %s (%.2f GB) in %s\n", *out, float64(fi.Size())/1e9, time.Since(t).Round(time.Second))
}
