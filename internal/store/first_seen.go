package store

import (
	"database/sql"
	"fmt"
)

// node_first_seen is a permanent record of when each node was FIRST heard. The
// node-retention sweep deletes a node that has been silent for a week and the
// node's next advert recreates the row, so nodes.first_seen alone reads "first
// seen since it last went quiet": a repeater online since June showed a first
// seen of last Tuesday. The ledger survives retention (like claims do) and the
// upsert reads it back, so a returning node keeps its original date. A
// deliberate removal (admin/owner scrub, off-mesh guard) deletes the entry too,
// so a scrubbed node really is forgotten. Only a key and a date are kept.
const firstSeenLedgerSchema = `
CREATE TABLE IF NOT EXISTS node_first_seen (
	pubkey     TEXT PRIMARY KEY,   -- same spelling as nodes.pubkey (uppercase hex)
	first_seen TEXT NOT NULL
);`

// migrateFirstSeenLedger creates the ledger, folds in every current node's
// first_seen and the earliest claim on each node (a claim can only be made on a
// node that existed, so it bounds a date that retention already reset), then
// moves any node whose stored first_seen is later than the ledger back to the
// ledger's date. Idempotent; a few hundred rows, so it runs on every open.
func migrateFirstSeenLedger(db *sql.DB) error {
	for _, q := range []string{
		firstSeenLedgerSchema,
		`INSERT INTO node_first_seen (pubkey, first_seen)
			SELECT UPPER(pubkey), MIN(first_seen) FROM nodes WHERE first_seen <> '' GROUP BY UPPER(pubkey)
			ON CONFLICT(pubkey) DO UPDATE SET first_seen = MIN(node_first_seen.first_seen, excluded.first_seen)`,
		`INSERT INTO node_first_seen (pubkey, first_seen)
			SELECT UPPER(node_pubkey), MIN(created_at) FROM node_claims WHERE created_at <> '' GROUP BY UPPER(node_pubkey)
			ON CONFLICT(pubkey) DO UPDATE SET first_seen = MIN(node_first_seen.first_seen, excluded.first_seen)`,
		`UPDATE nodes SET first_seen = (SELECT f.first_seen FROM node_first_seen f WHERE f.pubkey = UPPER(nodes.pubkey))
			WHERE first_seen > (SELECT f.first_seen FROM node_first_seen f WHERE f.pubkey = UPPER(nodes.pubkey))`,
	} {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("store: first-seen ledger: %w", err)
		}
	}
	return nil
}

// forgetNodeHistory drops what is kept about a node beyond its own row (the
// first-seen ledger entry and bot-polled telemetry); for deliberate removals only.
func forgetNodeHistory(tx *sql.Tx, upperKey string) error {
	if _, err := tx.Exec(`DELETE FROM node_first_seen WHERE pubkey = ?`, upperKey); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM node_telemetry WHERE pubkey = ?`, upperKey)
	return err
}
