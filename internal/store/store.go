// Package store is ridgelined's SQLite persistence layer. A single writer (the
// ingest loop) holds the write mutex; API reads run concurrently against the
// same WAL-mode database.
package store

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	radiopkg "github.com/jjkroell/ridgeline/internal/radio"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS nodes (
	pubkey       TEXT PRIMARY KEY,
	name         TEXT,
	role         TEXT,
	latitude     REAL,
	longitude    REAL,
	has_location INTEGER NOT NULL DEFAULT 0,
	first_seen   TEXT NOT NULL,
	last_seen    TEXT NOT NULL,
	last_advert  TEXT,
	advert_count INTEGER NOT NULL DEFAULT 0,
	advert_tx_count INTEGER NOT NULL DEFAULT 0,
	hash_size    INTEGER NOT NULL DEFAULT 0,
	-- Display name of the node's last verified owner, retained after that owner
	-- deleted their account (so the node can show "previously owned by …").
	-- Cleared when the node gains a new verified owner.
	prev_owner_name TEXT
);

CREATE TABLE IF NOT EXISTS observers (
	id           TEXT PRIMARY KEY,
	region       TEXT,
	pubkey       TEXT,
	first_seen   TEXT NOT NULL,
	last_seen    TEXT NOT NULL,
	packet_count INTEGER NOT NULL DEFAULT 0
);

-- observations: compact layout + compatibility view, see obs_compact.go.

-- observer_telemetry is an append-only time series of each observer's
-- self-reported device telemetry. The observers row only keeps the LATEST
-- /status (overwritten in place); this log preserves history so battery/noise/
-- airtime can be trended. Only the non-reconstructable device fields live here
-- (radio config is static and stays on the observers row).
CREATE TABLE IF NOT EXISTS observer_telemetry (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	observer_id  TEXT NOT NULL,
	recorded_at  TEXT NOT NULL,
	battery_mv   INTEGER,
	uptime_secs  INTEGER,
	noise_floor  REAL,
	tx_air_secs  REAL,
	rx_air_secs  REAL,
	recv_errors  INTEGER,
	queue_len    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_tel_obs_time ON observer_telemetry(observer_id, recorded_at DESC);

-- blocklist holds nodes/observers/bridges an admin has quarantined as injected
-- traffic (RF bridge or rogue MQTT publisher). Entries drop matching data at
-- ingest and hide it from the API; purging additionally hard-deletes stored rows.
CREATE TABLE IF NOT EXISTS blocklist (
	kind       TEXT NOT NULL,            -- observer | bridge | node | allow (allow = dismissed candidate)
	key        TEXT NOT NULL,            -- observer id, or node/bridge pubkey
	name       TEXT,                     -- friendly label captured at block time
	reason     TEXT,
	created_at TEXT NOT NULL,
	PRIMARY KEY (kind, key)
);

-- users holds registered accounts. Registration is open, but the sensitive
-- features (claiming nodes, storing a node's private exact location) are gated
-- behind can_claim, which an admin grants. The very first account created is
-- bootstrapped as admin + can_claim so the deployment has an owner.
CREATE TABLE IF NOT EXISTS users (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	email         TEXT NOT NULL UNIQUE,     -- stored lowercased
	password_hash TEXT NOT NULL,            -- Argon2id PHC string
	display_name  TEXT,                     -- callsign / handle shown on public notes
	is_admin      INTEGER NOT NULL DEFAULT 0,
	can_claim     INTEGER NOT NULL DEFAULT 0,
	blocked       INTEGER NOT NULL DEFAULT 0, -- suspended: cannot log in, existing sessions void
	protected     INTEGER NOT NULL DEFAULT 0, -- the initial/owner admin: cannot be demoted/blocked/removed
	created_at    TEXT NOT NULL,
	last_login    TEXT,
	sos_alerts    INTEGER NOT NULL DEFAULT 0, -- opted in to #sos alert emails
	sos_alert_tests INTEGER NOT NULL DEFAULT 0, -- …including messages that say they're a test
	sos_alerts_at TEXT NOT NULL DEFAULT '',     -- when sos_alerts last changed
	sos_alert_tests_at TEXT NOT NULL DEFAULT '', -- when sos_alert_tests last changed
	sos_monitor   INTEGER NOT NULL DEFAULT 0, -- says they monitor #sos (public list)
	sos_monitor_name TEXT NOT NULL DEFAULT '', -- the radio's name; kept while off
	sos_monitor_at TEXT NOT NULL DEFAULT '',    -- when it was switched on
	sos_monitor_channel TEXT NOT NULL DEFAULT 'sos' -- the channel it was for (SOSChannel; 'mayday' from v0.24.88 until #sos came back)
);

-- sessions are server-side so they can be revoked. token_hash is the SHA-256 of
-- the opaque token in the user's cookie; the plaintext is never stored. csrf is
-- the double-submit token echoed back on mutating requests.
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	csrf       TEXT NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	last_seen  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

-- email_verifications holds pending account-verification tokens. token_hash is
-- the SHA-256 of the opaque token emailed to the user; the plaintext is never
-- stored. One row per outstanding request (a resend replaces prior rows).
CREATE TABLE IF NOT EXISTS email_verifications (
	token_hash TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_email_verif_user ON email_verifications(user_id);

-- password_resets holds pending password-reset tokens. Same shape as
-- email_verifications: token_hash is the SHA-256 of the opaque token emailed to
-- the user (plaintext never stored), one row per outstanding request (a new
-- request replaces prior rows), short TTL.
CREATE TABLE IF NOT EXISTS password_resets (
	token_hash TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_pw_reset_user ON password_resets(user_id);

-- node_claims records a user's claim on a node. A pending claim carries a
-- verification code the owner temporarily embeds in the node's advertised name;
-- the ingest verifier promotes it to 'verified' when a signature-valid advert
-- from that node carries the code. One verified owner per node (partial unique
-- index below); one claim row per (node,user).
-- audit_log records destructive owner-initiated actions. It exists because the
-- act of scrubbing a node deletes its claim — the only record of who owned it —
-- so without this there would be no trace of who removed what from a shared
-- public observatory. Written BEFORE the cascade, and deliberately not keyed to
-- users(id) or nodes(pubkey): the row must outlive both.
CREATE TABLE IF NOT EXISTS audit_log (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	at          TEXT NOT NULL,
	actor_id    INTEGER,                 -- users.id at the time; NOT a foreign key
	actor_email TEXT NOT NULL DEFAULT '',
	action      TEXT NOT NULL,           -- node_retire | node_unretire | node_scrub
	target      TEXT NOT NULL,           -- node pubkey, uppercase hex
	detail      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_target ON audit_log(target);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_log(at);

CREATE TABLE IF NOT EXISTS node_claims (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	node_pubkey TEXT NOT NULL,           -- uppercase hex
	user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	code        TEXT NOT NULL,
	status      TEXT NOT NULL,           -- pending | verified
	created_at  TEXT NOT NULL,
	expires_at  TEXT NOT NULL,           -- pending-challenge expiry
	verified_at TEXT,
	UNIQUE(node_pubkey, user_id)
);
CREATE INDEX IF NOT EXISTS idx_claims_node ON node_claims(node_pubkey);
CREATE UNIQUE INDEX IF NOT EXISTS idx_claims_one_owner ON node_claims(node_pubkey) WHERE status = 'verified';
-- No two open (pending) claims may share a verification code, so a code is
-- globally unambiguous while it's live. Verified claims keep their (now spent)
-- code but are excluded here, so they never block a new pending code.
CREATE UNIQUE INDEX IF NOT EXISTS idx_claims_pending_code ON node_claims(code) WHERE status = 'pending';

-- node_notes are user-authored annotations on a node. Public notes are visible
-- to everyone on the node page; private notes are visible only to their author.
CREATE TABLE IF NOT EXISTS node_notes (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	node_pubkey TEXT NOT NULL,             -- uppercase hex
	user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	visibility  TEXT NOT NULL,             -- public | private
	body        TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notes_node ON node_notes(node_pubkey);
CREATE INDEX IF NOT EXISTS idx_notes_user ON node_notes(user_id);

-- node_private_locations holds a node's owner-set exact coordinates. This is
-- SENSITIVE (a ham operator's real antenna/home location) and is DELIBERATELY
-- separate from the nodes table: it is never joined into /api/nodes, node detail,
-- the live WebSocket, or analytics. Only the node's verified owner (and, in a
-- later phase, users they explicitly share with) may read it. One row per node.
CREATE TABLE IF NOT EXISTS node_private_locations (
	node_pubkey TEXT PRIMARY KEY,            -- uppercase hex
	user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, -- who set it
	latitude    REAL NOT NULL,
	longitude   REAL NOT NULL,
	label       TEXT NOT NULL DEFAULT '',    -- optional owner note ("rooftop", "repeater site")
	updated_at  TEXT NOT NULL
);

-- location_shares grants specific registered users READ access to a node's
-- private exact location. Only the node's verified owner may grant/revoke; a
-- grantee can read the location but never edit it or re-share it. Rows are
-- dropped when the owner releases the node (see claimDelete) or either user is
-- deleted (cascade).
CREATE TABLE IF NOT EXISTS location_shares (
	node_pubkey     TEXT NOT NULL,           -- uppercase hex
	owner_user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	grantee_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at      TEXT NOT NULL,
	seen            INTEGER NOT NULL DEFAULT 0, -- grantee has seen this share (badge/alert)
	PRIMARY KEY (node_pubkey, grantee_user_id)
);
CREATE INDEX IF NOT EXISTS idx_location_shares_grantee ON location_shares(grantee_user_id);
-- firmware_jobs are firmware build requests. A build takes minutes, so the API
-- hands back a job id immediately and the worker fills the row in as it goes.
--
-- cache_key is the sha256 of tag|env|flags: two people asking for byte-identical
-- firmware must not compile it twice. A finished job whose artifacts have not
-- expired is served directly, which is what keeps the common case instant when a
-- build itself costs three minutes.
--
-- flags is the CANONICALISED option string (sorted, space separated). Sorting
-- matters: "-D A -D B" and "-D B -D A" produce the same firmware and must hash
-- to the same key, or the cache silently misses on equivalent requests.
CREATE TABLE IF NOT EXISTS firmware_jobs (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	cache_key    TEXT NOT NULL,
	tag          TEXT NOT NULL,            -- upstream git tag, e.g. repeater-v1.17.1
	env          TEXT NOT NULL,            -- PlatformIO environment
	flags        TEXT NOT NULL DEFAULT '', -- canonicalised -D flags
	state        TEXT NOT NULL,            -- queued | building | done | failed
	requested_by INTEGER,                  -- users.id at request time; NOT a foreign key
	error        TEXT NOT NULL DEFAULT '',
	artifact_dir TEXT NOT NULL DEFAULT '', -- filesystem dir holding the outputs
	created_at   TEXT NOT NULL,
	started_at   TEXT,
	finished_at  TEXT,
	expires_at   TEXT                      -- when artifacts may be reaped; NULL until done
);
CREATE INDEX IF NOT EXISTS idx_fwjobs_state ON firmware_jobs(state);
-- The cache lookup is "newest usable build for this exact request", so the index
-- carries state and recency rather than cache_key alone.
CREATE INDEX IF NOT EXISTS idx_fwjobs_cache ON firmware_jobs(cache_key, state, created_at);

-- channel_candidates tracks hashtag channel names we are trying to confirm, and
-- the ones we have. A name is tried by deriving SHA256("#"+name)[:16] and seeing
-- if it decrypts observed group-text traffic (the 2-byte MAC is the oracle), so
-- "confirmed" means proven against real packets, never guessed. Names are stored
-- WITHOUT the leading '#', verbatim and case-sensitive (the firmware hashes them
-- verbatim, so "Weather" and "weather" are different channels).
CREATE TABLE IF NOT EXISTS channel_candidates (
	name         TEXT PRIMARY KEY,         -- hashtag name without '#', case-sensitive
	source       TEXT NOT NULL,            -- harvested | user | config
	status       TEXT NOT NULL,            -- pending | confirmed
	key_hex      TEXT,                     -- derived 16-byte key, set when confirmed
	added_by     INTEGER,                  -- users.id for source=user; not a foreign key
	first_added  TEXT NOT NULL,
	confirmed_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_chancand_status ON channel_candidates(status);

-- The latest neighbour table each repeater published on its MQTT /neighbors
-- topic (openHop, firmware WITH_MQTT_NEIGHBORS). One row per reporter, replaced
-- on every publish. See neighbors.go.
CREATE TABLE IF NOT EXISTS neighbor_reports (
	reporter      TEXT PRIMARY KEY,        -- reporting node pubkey (UPPER), from the topic
	observer_id   TEXT NOT NULL,
	reported_at   TEXT NOT NULL,           -- server receive time (RFC3339)
	self_scopes   TEXT NOT NULL DEFAULT '',
	default_scope TEXT NOT NULL DEFAULT '',
	rows_json     TEXT NOT NULL            -- []NeighborEntry
);

-- #sos alerts an admin marked resolved: the map ring on that sender's node goes
-- for everyone, until they send a new alert. One row per sender name.
CREATE TABLE IF NOT EXISTS sos_resolved (
	sender      TEXT PRIMARY KEY,
	resolved_at TEXT NOT NULL,             -- server time (RFC3339); alerts up to it are cleared
	user_id     INTEGER NOT NULL DEFAULT 0 -- the admin who cleared it
);
-- Map notices an admin put on a node (node_notices.go): a marker on every map
-- over the node that opens an explanation. kind says which (only "repeating"
-- so far: its advert is being re-sent with identical bytes); hash is the
-- packet it was about. One per node; deleting the row takes the marker off.
CREATE TABLE IF NOT EXISTS node_notices (
	pubkey  TEXT PRIMARY KEY,
	kind    TEXT NOT NULL,
	hash    TEXT NOT NULL DEFAULT '',
	set_at  TEXT NOT NULL,
	user_id INTEGER NOT NULL DEFAULT 0
);
-- Devices on the mesh health meter (mesh_health.go) that an admin confirmed may
-- be named publicly. Until then the public meter lists them without a name.
CREATE TABLE IF NOT EXISTS mesh_health_named (
	pubkey   TEXT PRIMARY KEY,
	named_at TEXT NOT NULL,
	user_id  INTEGER NOT NULL DEFAULT 0
);
-- Devices an admin marked fixed on the mesh health meter (mesh_health.go):
-- trouble heard up to fixed_at no longer counts against the mesh.
CREATE TABLE IF NOT EXISTS mesh_health_fixed (
	pubkey   TEXT PRIMARY KEY,
	fixed_at TEXT NOT NULL,
	user_id  INTEGER NOT NULL DEFAULT 0
);
-- A signed-in user who hid a node's map notice on their own maps. Cleared for
-- the node when an admin takes the notice off, so a later notice shows again.
CREATE TABLE IF NOT EXISTS node_notice_hides (
	user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	pubkey    TEXT NOT NULL,
	hidden_at TEXT NOT NULL,
	PRIMARY KEY (user_id, pubkey)
);
-- Survey answers (api/survey.go): one row per submission, the answers as the
-- server's own normalised JSON. user_id is 0 for a visitor who wasn't signed in.
CREATE TABLE IF NOT EXISTS survey_responses (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	survey     TEXT NOT NULL,
	answers    TEXT NOT NULL,
	created_at TEXT NOT NULL,              -- server time (RFC3339)
	user_id    INTEGER NOT NULL DEFAULT 0,
	ip_hash    TEXT NOT NULL DEFAULT ''    -- salted hash of the sender's IP (never the IP), to spot repeats
);
CREATE INDEX IF NOT EXISTS survey_responses_survey ON survey_responses(survey, id);
-- Contact us messages (store/contact.go, api/contact_inbox.go). Admins read
-- them in the admin console, add notes among themselves, and answer by email.
-- One row per conversation; waiting = it needs an answer from us.
CREATE TABLE IF NOT EXISTS contact_threads (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id         INTEGER NOT NULL DEFAULT 0, -- the member who sent it, if signed in
	name            TEXT NOT NULL DEFAULT '',
	email           TEXT NOT NULL,              -- where replies go; never sent to the browser
	subject         TEXT NOT NULL,
	created_at      TEXT NOT NULL,
	last_at         TEXT NOT NULL,              -- latest message, note or reply
	replied_at      TEXT,                       -- our latest emailed reply
	replies         INTEGER NOT NULL DEFAULT 0,
	last_inbound_at TEXT,                       -- when they last emailed back
	waiting         INTEGER NOT NULL DEFAULT 1,
	reply_token     TEXT UNIQUE                 -- c-<token>@inbound domain, made on first reply
);
-- Everything in a conversation: their message ('message'), an admin's note
-- ('note', never sent), our emailed reply ('reply'), their emailed reply ('inbound').
CREATE TABLE IF NOT EXISTS contact_posts (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	thread_id  INTEGER NOT NULL REFERENCES contact_threads(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	user_id    INTEGER NOT NULL DEFAULT 0,
	body       TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS contact_posts_thread ON contact_posts(thread_id, id);
-- Emailed replies already filed, by Message-ID, so a webhook retry can't file one twice.
CREATE TABLE IF NOT EXISTS contact_inbound (
	message_id  TEXT PRIMARY KEY,
	thread_id   INTEGER NOT NULL REFERENCES contact_threads(id) ON DELETE CASCADE,
	received_at TEXT NOT NULL
);
-- Site-wide switches an admin sets from the admin panel (e.g. the live map's
-- seasonal theme). A few rows, read once at open and kept in memory.
CREATE TABLE IF NOT EXISTS site_settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at TEXT NOT NULL,             -- server time (RFC3339)
	user_id    INTEGER NOT NULL DEFAULT 0 -- the admin who set it
);
-- Every email handed to the SMTP relay, and whether it took it: who was sent
-- what, and when. Kept a year (PruneEmailLog).
CREATE TABLE IF NOT EXISTS email_log (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	sent_at   TEXT NOT NULL,               -- server time (RFC3339)
	kind      TEXT NOT NULL,               -- verification, sos-alert, note, …
	recipient TEXT NOT NULL,
	subject   TEXT NOT NULL,
	error     TEXT NOT NULL DEFAULT ''     -- empty: the relay accepted it
);
CREATE INDEX IF NOT EXISTS email_log_sent ON email_log(sent_at);
-- Each change to an account's #sos alert-email settings, so "who was signed
-- up when that alert went out" has an answer. One row per actual change.
CREATE TABLE IF NOT EXISTS sos_alert_changes (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id    INTEGER NOT NULL,
	setting    TEXT NOT NULL,              -- 'alerts' or 'tests'
	value      INTEGER NOT NULL,           -- 1 on, 0 off
	changed_at TEXT NOT NULL               -- server time (RFC3339)
);
CREATE INDEX IF NOT EXISTS sos_alert_changes_user ON sos_alert_changes(user_id);

`

// Store wraps a SQLite database.
type Store struct {
	// obsCount is the number of rows in observations, kept in memory so the
	// Overview's /api/stats (polled every 5 s per open tab) need not run
	// COUNT(*) over millions of rows — 1.1 s on the single connection each time.
	// Seeded at Open, adjusted by every insert/delete in this process, and
	// re-synced daily (RecountObservations) to absorb external tools.
	obsCount atomic.Int64
	// Write timing for metrics: observations recorded, total and longest time
	// in Record (lock wait included: that is what ingest feels).
	recN, recNs, recMaxNs atomic.Int64

	// path is the database file, for reporting its size on disk.
	path string

	db *sql.DB
	mu sync.Mutex // serializes writes (single-writer model)

	// channelWordlist holds brute-force hashtag-channel candidate names tried
	// transiently each discovery sweep. Set once at startup; read-only after.
	channelWordlist []string

	// confirmedChans mirrors the confirmed rows of channel_candidates (and
	// pendingChans the pending count) so the public discovery endpoint never
	// queues behind the single DB connection — see [[ridgeline-database]].
	// Filled by LoadConfirmedChannels at startup, appended by confirmChannel.
	chanMu         sync.RWMutex
	confirmedChans []ChannelCandidate
	removedChans   map[string]bool // names an admin removed; discovery skips them
	pendingChans   int

	// heardWritten throttles last_heard writes from node-discover replies to one
	// per key per heardThrottle (a reply reaches several observers at once and
	// probes repeat). Guarded by mu, which Record holds.
	heardWritten map[string]time.Time

	// needAdvertTxBackfill is set on open when the advert_tx_count column was
	// just added, so a caller can seed it once from history.
	needAdvertTxBackfill bool

	// misattributedRadioCleared counts node radio values dropped at open because
	// a far-side receiver had written them onto near-side nodes. Reported once at
	// startup: a silent repair of real data is the kind that gets rediscovered as
	// a mystery months later.
	misattributedRadioCleared int

	// Blocklist cache, consulted on the hot ingest path. Guarded separately
	// from mu so reads don't contend with writes. Refreshed from the table on
	// open and after every mutation.
	blockMu          sync.RWMutex
	blockedObservers map[string]bool // observer id (exact)
	blockedNodes     map[string]bool // node/bridge pubkey (UPPER) — origin-advert block
	blockedBridges   []string        // bridge pubkeys (UPPER) — path-prefix block
	blockedLinks     []blockedLink   // directed hop pairs (UPPER) — path-adjacency block
	allowedNodes     map[string]bool // node pubkey (UPPER) — dismissed detection candidates
	knownBridges     map[string]bool // node pubkey (UPPER) — sanctioned bridges, labelled not hidden

	// Standby cache, consulted on the hot ingest path alongside the blocklist.
	// standbyDropped counts packets discarded per observer since this process
	// started; it is in memory because a per-packet DB write would cost more than
	// storing the packet. See observer_standby.go.
	standbyMu        sync.RWMutex
	standbyObservers map[string]bool      // observer id (exact)
	standbyDropped   map[string]int64     // observer id -> packets discarded
	standbySeen      map[string]time.Time // observer id -> last last_seen refresh

	// Radio-preset guard. allowedRadios is parsed once from config; empty means
	// the check is off. quarantinedRadios is the set currently failing it, held
	// in memory for the ingest hot path and rebuilt from the table on open.
	radioMu           sync.RWMutex
	allowedRadios     []radiopkg.Profile
	quarantinedRadios map[string]bool      // observer id (exact) — verdict: refused
	confirmedRadios   map[string]bool      // observer id (exact) — verdict: accepted
	radioDropped      map[string]int64     // observer id -> packets discarded
	radioSeen         map[string]time.Time // observer id -> last last_seen refresh

	// Set of node pubkeys (UPPER) with an open pending ownership claim. Consulted
	// on the hot ingest path so the advert verifier only touches the DB for nodes
	// that actually have a claim awaiting a code. Refreshed on claim mutations.
	claimMu           sync.RWMutex
	pendingClaimNodes map[string]bool

	// Latest /neighbors report per reporter (pubkey UPPER). Tiny, read on every
	// node page, so it lives in memory rather than queueing on the single DB
	// connection. See neighbors.go.
	neighborMu      sync.RWMutex
	neighborReports map[string]NeighborReport

	// #sos monitor roster, read by the public endpoint so it never queues on
	// the DB connection. sosRosterMu serializes its writers. See sos.go.
	sosRosterMu  sync.Mutex
	sosMu        sync.RWMutex
	sosMonitors  []SOSMonitor
	sosLastAlert string            // newest #sos message with an emergency word (RFC3339)
	sosAlerts    []SOSAlertSender  // who sent the alerts in the last SOSAlertWindow (the maps ring them)
	sosResolved  map[string]string // sender → when an admin cleared their ring (RFC3339)

	// Map notices on nodes (node_notices.go), read on every map poll.
	noticeMu sync.RWMutex
	notices  map[string]NodeNotice

	// Mesh health devices an admin confirmed may be named (mesh_health.go).
	healthNamedMu sync.RWMutex
	healthNamed   map[string]string // pubkey → named_at
	healthFixedMu sync.RWMutex
	healthFixed   map[string]time.Time // pubkey → when an admin marked it fixed

	// season is the admin's seasonal-theme switch (site_settings "season"):
	// "" = none chosen, follow each theme's dates; "none" = all off; else a theme id.
	season atomic.Value // string
	// emergency is the admin's switch for the emergency-channel integration
	// (site_settings "emergency" = "on"; off when unset). See EmergencyEnabled.
	emergency    atomic.Bool
	sosAlertHook func(SOSAlertMsg)
}

// Open opens (creating if needed) the SQLite database at path, enables WAL
// mode, and applies the schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	// Pin to a single connection. SQLite pragmas (busy_timeout, WAL) are
	// per-connection, so with database/sql's default pool the timeout never
	// reaches the extra connections it opens for concurrent queries — which is
	// what produced spurious SQLITE_BUSY errors. One connection also guarantees
	// every statement runs with the pragmas below.
	//
	// ⚠ THIS VALUE IS LOAD-BEARING FOR CORRECTNESS, not just for the pragmas.
	// It is the ONLY thing serializing writes: s.mu guards some write paths but
	// around three dozen (users, sessions, claims, notes, shares, locations,
	// verification, password resets, observer status) do not take it at all.
	// Raising it without first putting every write behind one mutex turns those
	// into concurrent writers colliding on SQLITE_BUSY. Moving the pragmas into
	// the DSN (?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)) is verified
	// to work on this driver and removes the pragma objection — but the
	// write-serialization work has to come first.
	//
	// The cost is head-of-line blocking: one slow query holds the only
	// connection and everything else queues. So any query here that can scan the
	// observations table is a site-wide outage risk — see the warning on rawSince.
	db.SetMaxOpenConns(1)
	// WAL keeps reads fast; busy_timeout is belt-and-suspenders for any retry.
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("store: %s: %w", pragma, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: schema: %w", err)
	}
	if _, err := db.Exec(nodeTelemetrySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: node telemetry schema: %w", err)
	}
	if err := ensureCompactObservations(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: %w", err)
	}
	// Lightweight migrations for databases created before a column existed.
	// Errors are expected (and ignored) when the column is already present.
	db.Exec(`ALTER TABLE observers ADD COLUMN pubkey TEXT`)
	db.Exec(`ALTER TABLE nodes ADD COLUMN hash_size INTEGER NOT NULL DEFAULT 0`)
	// hash_size_source is 'auto' (learned by the consensus vote) or 'manual' (pinned
	// by the node's verified owner). The consensus pass never overrides a 'manual' row.
	db.Exec(`ALTER TABLE nodes ADD COLUMN hash_size_source TEXT NOT NULL DEFAULT 'auto'`)
	db.Exec(`ALTER TABLE observers ADD COLUMN status_json TEXT`)
	db.Exec(`ALTER TABLE observers ADD COLUMN last_status_at TEXT`)
	db.Exec(`ALTER TABLE observers ADD COLUMN radio TEXT`)
	db.Exec(`ALTER TABLE nodes ADD COLUMN radio TEXT`)
	// advert_tx_count counts actual advert *transmissions* (re-flood/multi-observer
	// copies of one advert collapsed by a 30s gap), vs advert_count which counts
	// raw observations. If the column is new on an existing DB, flag a one-time
	// backfill from the stored observation history.
	needAdvertTxBackfill := !columnExists(db, "nodes", "advert_tx_count")
	db.Exec(`ALTER TABLE nodes ADD COLUMN advert_tx_count INTEGER NOT NULL DEFAULT 0`)
	// prev_owner_name records a node's last verified owner after they delete their
	// account, so the public page can show "previously owned by …".
	db.Exec(`ALTER TABLE nodes ADD COLUMN prev_owner_name TEXT`)
	// retired_at withdraws a node from the map/lists without deleting anything it
	// sent. The node upsert's ON CONFLICT branch never touches this column, so a
	// re-advert leaves a retired node retired — the same reason RetireObserver
	// keeps its row rather than deleting it.
	db.Exec(`ALTER TABLE nodes ADD COLUMN retired_at TEXT`)
	// The observer's friendly name is a label, not its identity — see
	// migrateObserversToPubkey, run at the end of migrate().
	db.Exec(`ALTER TABLE observers ADD COLUMN name TEXT`)
	// observers.retired_at is RETIRED ITSELF (v0.9.9). Observer retirement was
	// removed in favour of standby + delete: hiding a receiver while continuing to
	// ingest everything it reported turned out to be the opposite of what it was
	// reached for. The column is still created because migrateObserversToPubkey
	// carries it through a merge, but nothing reads it any more — and it is
	// cleared once below so no observer stays hidden by state no UI can reach.
	db.Exec(`ALTER TABLE observers ADD COLUMN retired_at TEXT`)
	// Standby suspends INGEST for an observer while leaving it connected and
	// visible: its /status keeps flowing (so it still reports online with live
	// telemetry) and every packet it publishes is discarded. NULL means in
	// service; a stand-down stamps the RFC3339 time it began. Like retired_at,
	// the status upsert never touches this column, so a retained /status replay
	// cannot return an observer to service behind the operator's back.
	db.Exec(`ALTER TABLE observers ADD COLUMN standby_since TEXT`)
	// jwt_auth_at is the last time this observer authenticated to the broker with
	// a token signed by its own node key — i.e. proof it has moved to the
	// authenticated broker. NULL means it has never done so and is presumably
	// still on the anonymous one. Persisted rather than tracked in memory
	// precisely so it survives a daemon restart: the question it answers ("who is
	// left to migrate?") outlives any one process.
	db.Exec(`ALTER TABLE observers ADD COLUMN jwt_auth_at TEXT`)

	// radio_quarantined_at marks an observer whose reported preset is not one
	// this deployment accepts (config observerRadios). Its packets are dropped
	// at ingest; it stays connected and keeps reporting status, so the operator
	// can see what it is set to and tell them.
	db.Exec(`ALTER TABLE observers ADD COLUMN radio_quarantined_at TEXT`)
	db.Exec(`ALTER TABLE observers ADD COLUMN radio_quarantine_radio TEXT`)
	// Why it was quarantined: "preset" (it reported one this mesh does not run)
	// or "no-status" (it published packets but never said what it was on). The
	// second is not a wrong answer, it is no answer, and the distinction is what
	// the operator needs to tell its owner.
	db.Exec(`ALTER TABLE observers ADD COLUMN radio_quarantine_reason TEXT`)
	// radio_ok_at is when this observer LAST reported a preset that passed —
	// the last moment we knew it was on this mesh. When a later status fails,
	// everything it stored since then was accepted on the strength of a preset
	// it no longer runs, and is retracted from here forward. NULL means we have
	// never vouched for it, so there is nothing to retract.
	db.Exec(`ALTER TABLE observers ADD COLUMN radio_ok_at TEXT`)
	// blocklist.peer records the far side of a SANCTIONED bridge (kind='known'):
	// the neighbour it carries traffic to, so the console can show the link as
	// "this node -> that node" instead of naming only one end. Uppercase pubkey,
	// NULL when the operator hasn't said (or the entry isn't a known bridge).
	db.Exec(`ALTER TABLE blocklist ADD COLUMN peer TEXT`)
	// peer_radio is the OPERATOR-DECLARED radio config of the far side of a
	// sanctioned bridge ("freq,bw,sf,cr"). It cannot be observed: with no receiver
	// on the far side, nothing reports it, and nodes.radio is inherited from
	// whichever observer heard a node — which for a far-side node is a listener on
	// THIS side and is therefore wrong. Declaring it here is the only honest source.
	db.Exec(`ALTER TABLE blocklist ADD COLUMN peer_radio TEXT`)
	// via_bridge marks a node that lives on the far side of a sanctioned bridge:
	// the uppercase pubkey of the bridge's near end. Set by the segment sweep, not
	// by ingest. via_bridge_conf is how that was established — 'observed' (a
	// receiver on the far segment heard it directly, a measurement), 'confirmed'
	// (the crossing was proved with >=2-byte path hops) or 'probable' (a 1-byte
	// path, where only the far end's byte is unique). NULL means this side.
	db.Exec(`ALTER TABLE nodes ADD COLUMN via_bridge TEXT`)
	db.Exec(`ALTER TABLE nodes ADD COLUMN via_bridge_conf TEXT`)
	// last_heard is the latest time the node itself transmitted something we
	// can attribute to it by key: an advert, or a node-discover reply (which
	// carries the responder's key but is not an advert, so last_seen never
	// moved for it). Relays are attributed separately by analytics.
	db.Exec(`ALTER TABLE nodes ADD COLUMN last_heard TEXT`)
	// A claim keeps a copy of its node's name, role and last-heard time from the
	// moment retention removes the node row, so a dormant claim still says WHICH
	// node it is and when it was last on the air. last_heard keeps advancing
	// while dormant if the node is heard answering discovery.
	db.Exec(`ALTER TABLE node_claims ADD COLUMN node_name TEXT`)
	db.Exec(`ALTER TABLE node_claims ADD COLUMN node_role TEXT`)
	db.Exec(`ALTER TABLE node_claims ADD COLUMN last_heard TEXT`)
	// User account status columns (added after the initial users table shipped).
	db.Exec(`ALTER TABLE users ADD COLUMN blocked INTEGER NOT NULL DEFAULT 0`)
	db.Exec(`ALTER TABLE users ADD COLUMN protected INTEGER NOT NULL DEFAULT 0`)
	// #sos alert emails are opt-in: every existing account starts off.
	db.Exec(`ALTER TABLE users ADD COLUMN sos_alerts INTEGER NOT NULL DEFAULT 0`)
	// Test messages on #sos ("SOS test…") are left out of those emails unless
	// the account opts in to them too.
	db.Exec(`ALTER TABLE users ADD COLUMN sos_alert_tests INTEGER NOT NULL DEFAULT 0`)
	// When each of those was last changed (empty: never, or before this was kept).
	db.Exec(`ALTER TABLE users ADD COLUMN sos_alerts_at TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE users ADD COLUMN sos_alert_tests_at TEXT NOT NULL DEFAULT ''`)
	// "I'm monitoring #sos": opt-in, so the public list starts empty.
	db.Exec(`ALTER TABLE users ADD COLUMN sos_monitor INTEGER NOT NULL DEFAULT 0`)
	db.Exec(`ALTER TABLE users ADD COLUMN sos_monitor_name TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE users ADD COLUMN sos_monitor_at TEXT NOT NULL DEFAULT ''`)
	// Expert tooltips (a registered-user feature), off until the user turns them on.
	db.Exec(`ALTER TABLE users ADD COLUMN expert_tips INTEGER NOT NULL DEFAULT 0`)
	// v0.24.88 moved the emergency channel from #sos to #mayday, with its own
	// list; #sos is back, so the old #sos listings count again and the
	// #mayday ones are dropped (Jesse, 2026-12-14).
	db.Exec(`ALTER TABLE users ADD COLUMN sos_monitor_channel TEXT NOT NULL DEFAULT 'sos'`)
	db.Exec(`UPDATE users SET sos_monitor = 0, sos_monitor_name = '', sos_monitor_channel = 'sos' WHERE sos_monitor_channel = 'mayday'`)
	db.Exec(`ALTER TABLE survey_responses ADD COLUMN ip_hash TEXT NOT NULL DEFAULT ''`)
	// Suggestions (Contact us → Suggest a change) are conversations too, with a
	// title (subject), the page they're about, and the GitHub issue an admin
	// sent them to (api/suggestions.go).
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN kind TEXT NOT NULL DEFAULT 'contact'`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN page TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN credit INTEGER NOT NULL DEFAULT 0`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN gh_issue INTEGER NOT NULL DEFAULT 0`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN gh_url TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN gh_state TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN gh_reason TEXT NOT NULL DEFAULT ''`)
	// Suggested text edits (kind 'edit'): the paragraph's markup before and after.
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN edit_old TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN edit_new TEXT NOT NULL DEFAULT ''`)
	// Closed by an admin ('' = open): set aside at the bottom of the inbox.
	db.Exec(`ALTER TABLE contact_threads ADD COLUMN closed_at TEXT NOT NULL DEFAULT ''`)
	db.Exec(adminLogSchema) // admin_log.go
	// Email verification: new accounts must confirm their address before logging
	// in. Accounts that predate this feature are grandfathered as verified on the
	// one-time column add, so nobody is locked out.
	if !columnExists(db, "users", "email_verified") {
		db.Exec(`ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0`)
		db.Exec(`UPDATE users SET email_verified = 1`)
	}
	// Claiming is now universal (no admin approval) — grant every existing account
	// the can_claim right so members created before this change can claim too.
	db.Exec(`UPDATE users SET can_claim = 1 WHERE can_claim = 0`)
	// Per-grantee "seen" flag on shares, for the Shared-with-me badge. Existing
	// shares are treated as already seen so they don't retroactively alert.
	if !columnExists(db, "location_shares", "seen") {
		db.Exec(`ALTER TABLE location_shares ADD COLUMN seen INTEGER NOT NULL DEFAULT 0`)
		db.Exec(`UPDATE location_shares SET seen = 1`)
	}
	// Backfill: if the protected/owner flag exists on nobody yet but accounts do,
	// mark the first-registered account (lowest id = the bootstrap admin) as the
	// protected owner. Idempotent — once one row is protected this is a no-op.
	db.Exec(`UPDATE users SET protected = 1
		WHERE id = (SELECT MIN(id) FROM users)
		  AND (SELECT COUNT(*) FROM users) > 0
		  AND NOT EXISTS (SELECT 1 FROM users WHERE protected = 1)`)
	// Re-key observers by public key. Runs last: it reads and rewrites the columns
	// every migration above has finished adding.
	if err := migrateObserversToPubkey(db); err != nil {
		db.Close()
		return nil, err
	}
	// Permanent first-seen record; see first_seen.go.
	if err := migrateFirstSeenLedger(db); err != nil {
		db.Close()
		return nil, err
	}
	// One-time release of any observer still held by the removed retirement
	// feature. Runs after the pubkey merge so a retirement carried through that
	// merge is cleared too. Without this an observer retired before the upgrade
	// would keep a value in a column no code reads and no screen can clear —
	// harmless today, but exactly the kind of invisible state that turns into a
	// mystery later. Idempotent.
	db.Exec(`UPDATE observers SET retired_at = NULL WHERE retired_at IS NOT NULL`)
	// One-time (and idempotent) rounding of stored radio configs to kHz. Two
	// spellings of one channel would otherwise be two segments to every consumer
	// that groups or compares them — see internal/radio.
	if err := normalizeStoredRadio(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: normalize radio: %w", err)
	}
	s := &Store{db: db, path: path, needAdvertTxBackfill: needAdvertTxBackfill, removedChans: map[string]bool{}}
	if err := s.loadBlocklist(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load blocklist: %w", err)
	}
	if err := s.loadRadioQuarantine(); err != nil {
		return nil, err
	}
	if err := s.loadStandby(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load standby: %w", err)
	}
	if err := s.loadPendingClaims(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load pending claims: %w", err)
	}
	if err := s.loadNeighborReports(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load neighbor reports: %w", err)
	}
	if err := s.loadSOSMonitors(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load sos monitors: %w", err)
	}
	if err := s.loadSOSResolved(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load sos resolved: %w", err)
	}
	if err := s.loadNodeNotices(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load node notices: %w", err)
	}
	if err := s.loadHealthNamed(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load mesh health names: %w", err)
	}
	if err := s.loadHealthFixed(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load mesh health fixes: %w", err)
	}
	if err := s.loadSeason(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load season: %w", err)
	}
	if err := s.loadEmergency(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load emergency switch: %w", err)
	}
	// One-time repair of radio values a far-side receiver wrote onto near-side
	// nodes back when any hop count could set one. Needs the blocklist loaded
	// (that is where sanctioned bridges live), so it runs last.
	cleared, err := s.clearMisattributedRadio()
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("store: clear misattributed radio: %w", err)
	}
	s.misattributedRadioCleared = cleared
	if err := s.RecountObservations(); err != nil {
		return nil, fmt.Errorf("store: count observations: %w", err)
	}
	return s, nil
}

// UpsertObserverStatus records an observer's latest self-reported status (radio
// config + device telemetry) from its /status message, creating the observer row
// if a status arrives before any packet. statusJSON is the marshalled
// ObserverStatus; receivedAt is the server's receipt time (RFC3339).
func (s *Store) UpsertObserverStatus(id, name, region, pubkey, statusJSON, radio, receivedAt string) error {
	radio = radiopkg.Normalize(radio)
	_, err := s.db.Exec(`
		INSERT INTO observers (id, name, region, pubkey, first_seen, last_seen, packet_count, status_json, last_status_at, radio)
		VALUES (?,?,?,?,?,?,0,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			status_json    = excluded.status_json,
			last_status_at = excluded.last_status_at,
			name           = COALESCE(NULLIF(excluded.name,''), observers.name),
			radio          = COALESCE(NULLIF(excluded.radio,''), observers.radio),
			region         = COALESCE(NULLIF(excluded.region,''), observers.region),
			pubkey         = COALESCE(NULLIF(excluded.pubkey,''), observers.pubkey)`,
		id, name, region, pubkey, receivedAt, receivedAt, statusJSON, receivedAt, radio)
	return err
}

// RetireNode withdraws a node from the map and node lists while keeping every
// packet it sent. The row stays on purpose: the advert upsert's ON CONFLICT
// branch leaves retired_at alone, so a node that is still transmitting stays
// hidden instead of reappearing on its next advert (which is what makes this
// meaningful for a decommissioned node that is briefly still on air).
func (s *Store) RetireNode(pubkey, at string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE nodes SET retired_at = ? WHERE UPPER(pubkey) = ?`, at, strings.ToUpper(pubkey))
	return err
}

// UnretireNode returns a retired node to the map and node lists.
func (s *Store) UnretireNode(pubkey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE nodes SET retired_at = NULL WHERE UPPER(pubkey) = ?`, strings.ToUpper(pubkey))
	return err
}

// IsNodeRetired reports whether a node is currently withdrawn.
func (s *Store) IsNodeRetired(pubkey string) (bool, error) {
	var retired sql.NullString
	err := s.db.QueryRow(`SELECT retired_at FROM nodes WHERE UPPER(pubkey) = ?`, strings.ToUpper(pubkey)).Scan(&retired)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return retired.Valid && retired.String != "", err
}

// AuditEntry is one recorded destructive action.
type AuditEntry struct {
	At         string `json:"at"`
	ActorID    int64  `json:"actorId"`
	ActorEmail string `json:"actorEmail"`
	Action     string `json:"action"`
	Target     string `json:"target"`
	Detail     string `json:"detail,omitempty"`
}

// ListAudit returns the audit rows for a target (uppercase hex), newest first.
// Pass "" for every row.
func (s *Store) ListAudit(target string) ([]AuditEntry, error) {
	q := `SELECT at, COALESCE(actor_id,0), actor_email, action, target, detail FROM audit_log`
	args := []any{}
	if target != "" {
		q += ` WHERE target = ?`
		args = append(args, strings.ToUpper(target))
	}
	q += ` ORDER BY at DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var a AuditEntry
		if err := rows.Scan(&a.At, &a.ActorID, &a.ActorEmail, &a.Action, &a.Target, &a.Detail); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// WriteAudit records a destructive action. Best-effort by design: an audit
// failure must not block the user's action, but it is logged by the caller.
func (s *Store) WriteAudit(at string, actorID int64, actorEmail, action, target, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO audit_log (at, actor_id, actor_email, action, target, detail) VALUES (?,?,?,?,?,?)`,
		at, actorID, actorEmail, action, strings.ToUpper(target), detail)
	return err
}

// UpdateObserverStatusIfPresent refreshes an existing observer's status without
// ever creating a row, and reports whether one was updated.
//
// This is the path for RETAINED status messages. Observers publish /status with
// the retain flag, and the broker replays that message to the daemon on every
// reconnect — for as long as it exists, whether or not the device is still on
// the air. Feeding a replay through UpsertObserverStatus would INSERT a row for
// a decommissioned observer, stamping first_seen/last_seen with the reconnect
// time and resurrecting it on the observers page. A retained status is a stale
// last-known value, never evidence the device is live, so it may refresh an
// observer that already exists but must not conjure one.
func (s *Store) UpdateObserverStatusIfPresent(id, name, region, pubkey, statusJSON, radio, receivedAt string) (bool, error) {
	radio = radiopkg.Normalize(radio)
	res, err := s.db.Exec(`
		UPDATE observers SET
			status_json    = ?,
			last_status_at = ?,
			name           = COALESCE(NULLIF(?,''), name),
			radio          = COALESCE(NULLIF(?,''), radio),
			region         = COALESCE(NULLIF(?,''), region),
			pubkey         = COALESCE(NULLIF(?,''), pubkey)
		WHERE id = ?`,
		statusJSON, receivedAt, name, radio, region, pubkey, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteStaleObservers removes observer rows whose last_seen is older than the
// given RFC3339 cutoff, returning the ids removed. Only the observers row is
// deleted — the observations (packets) it reported, and its telemetry history,
// are left intact so past traffic and "heard by" attribution survive. A removed
// observer reappears the moment it publishes again (its next packet or status
// re-creates the row), so this only clears observers that have genuinely gone
// silent.
//
// Observers on STANDBY are skipped. RecordStandbyDrop keeps their last_seen
// current while they are still being heard, so a live one never reaches the
// cutoff anyway — but one that goes off the air DURING a stand-down would, and
// deleting the row would silently discard the operator's stand-down along with
// it. A held row is held.
func (s *Store) DeleteStaleObservers(cutoff string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT id FROM observers WHERE last_seen < ? AND standby_since IS NULL`, cutoff)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if _, err := s.db.Exec(`DELETE FROM observers WHERE last_seen < ? AND standby_since IS NULL`, cutoff); err != nil {
		return nil, err
	}
	return ids, nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// Observation is one observer's sighting of one packet, ready to persist.
type Observation struct {
	Packet *meshcore.Packet
	RawHex string // full raw packet hex as received
	// ObserverID is the observer's stable identity — its public key, which the
	// MQTT topic carries on every message. It falls back to the friendly name
	// only when no key is available, since a name changes and is not distinct.
	ObserverID string
	// ObserverName is the friendly label shown in the UI. It follows the device
	// through renames and never identifies it.
	ObserverName   string
	ObserverPubkey string // observer node public key (origin_id), for geo-locating
	Region         string
	SNR            *float64
	RSSI           *float64
	ReceivedAt     time.Time // server ingest time — authoritative for ordering
	// NoNewNode stores an advert without creating a node row for an unknown
	// key; an existing node is still updated. Set by ingest once the reporting
	// observer has spent its new-node ration.
	NoNewNode bool
}

// Record persists an observation: it inserts the observation row, updates the
// observer, and (for Adverts) upserts the announcing node.
func (s *Store) Record(o Observation) error {
	start := time.Now()
	defer func() {
		d := int64(time.Since(start))
		s.recN.Add(1)
		s.recNs.Add(d)
		for m := s.recMaxNs.Load(); d > m && !s.recMaxNs.CompareAndSwap(m, d); m = s.recMaxNs.Load() {
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ts := o.ReceivedAt.UTC().Format(time.RFC3339Nano)
	p := o.Packet

	// A #sos alert's FIRST stored copy fires the alert hook (email). Checked
	// before the insert, on idx_obs_hash; only alert packets — rare — pay it.
	// Switched off (EmergencyEnabled), nothing is noted or emailed.
	sosAlert := isSOSAlert(p) && s.EmergencyEnabled()
	sosAlertNew := false
	if sosAlert {
		var one int
		sosAlertNew = tx.QueryRow(`SELECT 1 FROM obs WHERE message_hash = ? LIMIT 1`,
			p.MessageHash).Scan(&one) == sql.ErrNoRows
	}

	// For a node-writing advert, note when this advert (its message hash) was
	// last stored, BEFORE this copy goes in: that decides whether the copy is a
	// new transmission (see advertTxIncrement). One idx_obs_hash probe, adverts only.
	var prevHashAt string
	if a := p.Advert; a != nil && a.PublicKey != "" && a.SignatureValid {
		tx.QueryRow(`SELECT COALESCE(MAX(received_at),'') FROM obs WHERE message_hash = ?`,
			p.MessageHash).Scan(&prevHashAt)
	}

	rawHex := o.RawHex
	if rawHex == "" {
		rawHex = p.PayloadRaw
	}
	if err := insertCompactObs(tx, obsRow{
		MessageHash: p.MessageHash,
		RawHex:      rawHex,
		RouteType:   p.RouteType.String(),
		PayloadType: p.PayloadType.String(),
		PathHops:    p.PathHopCount,
		ObserverID:  o.ObserverID,
		Region:      sql.NullString{String: o.Region, Valid: o.Region != ""},
		SNR:         optF(o.SNR),
		RSSI:        optF(o.RSSI),
		ReceivedAt:  ts,
	}); err != nil {
		return fmt.Errorf("store: insert observation: %w", err)
	}

	if o.ObserverID != "" {
		// The name is a label that follows the device: an operator renaming their
		// receiver must not fork it into a second observer, so the friendly name is
		// overwritten on every packet rather than preserved.
		if _, err := tx.Exec(`
			INSERT INTO observers (id, name, region, pubkey, first_seen, last_seen, packet_count)
			VALUES (?,?,?,?,?,?,1)
			ON CONFLICT(id) DO UPDATE SET
				last_seen    = excluded.last_seen,
				name         = COALESCE(NULLIF(excluded.name,''), observers.name),
				region       = COALESCE(NULLIF(excluded.region,''), observers.region),
				pubkey       = COALESCE(NULLIF(excluded.pubkey,''), observers.pubkey),
				packet_count = observers.packet_count + 1`,
			o.ObserverID, nullStr(o.ObserverName), nullStr(o.Region),
			nullStr(o.ObserverPubkey), ts, ts,
		); err != nil {
			return fmt.Errorf("store: upsert observer: %w", err)
		}
	}

	// Only a signature-valid advert may create or mutate the authoritative node
	// row (name, role, location, hash size, counts). The observation itself is
	// already stored above, so a corrupt or forged advert still shows in the live
	// feed — it just can't deface a node's identity. Without this guard a single
	// RF-garbled copy (e.g. "UBCV//Zenith" arriving as "P#e//jnitm") overwrites the
	// real name, and corrupt copies also spawn phantom nodes.
	if a := p.Advert; a != nil && a.PublicKey != "" && a.SignatureValid && s.mayUpsertNode(tx, o, a.PublicKey) {
		var lat, lon interface{}
		if a.HasLocation {
			lat, lon = a.Latitude, a.Longitude
		}
		// A node inherits the radio config of the observer that heard it — its own
		// freq/bw/sf/cr aren't in the packet (they're a PHY setting), but the
		// observing observer reports them via /status.
		//
		// ⚠ ONLY FROM A ZERO-HOP RECEPTION. A direct demodulation proves the node
		// transmits on that channel, because otherwise the receiver could not have
		// decoded it. A relayed copy proves nothing of the kind: it says only that
		// the packet reached that receiver eventually, possibly across a bridge
		// onto an entirely different band. Inheriting at any hop count is how a
		// receiver on the 909 segment came to stamp 909 onto a dozen ordinary
		// 910.425 nodes whose adverts merely crossed the bridge into it.
		var observerRadio string
		if o.ObserverID != "" && p.PathHopCount == 0 {
			tx.QueryRow(`SELECT COALESCE(radio,'') FROM observers WHERE id = ?`, o.ObserverID).Scan(&observerRadio)
			// A direct reception pins the channel, bandwidth and spreading factor
			// — but NOT the coding rate, which LoRa carries in the packet header
			// so a receiver decodes whatever the sender used. The receiver's own
			// rate is therefore no evidence about the node's. Where the stored
			// value already names this same RF network, keep it: rewriting would
			// flip a node between "…,7,5" and "…,7,8" according to whichever
			// receiver last heard it, which is churn dressed as information.
			if observerRadio != "" {
				var current string
				tx.QueryRow(`SELECT COALESCE(radio,'') FROM nodes WHERE pubkey = ?`, a.PublicKey).Scan(&current)
				if current != "" && radiopkg.SameSegmentString(current, observerRadio) {
					observerRadio = ""
				}
			}
		}
		// Count actual advert transmissions, not raw observations: re-flood and
		// multi-observer copies of one advert share its message hash, so a copy is
		// a new transmission only when its hash is new (or last seen long ago).
		// (Mirrors analytics.summarizeAdverts.)
		txInc := advertTxIncrement(prevHashAt, o.ReceivedAt)
		// The advert's path-length byte carries the originating node's own
		// hash size (1, 2, or 3 bytes) — the length of the key prefix by which
		// this node is identified in packet paths. A zero-hop (direct) advert
		// is sent with path_len=0, which always decodes as size 1 regardless of
		// the node's setting, so it carries no usable hash-size signal: feed 0
		// (unknown) for those and let a flood advert (or the periodic consensus
		// pass) establish the real size.
		advertHashSize := 0
		if p.RouteType.IsFlood() {
			advertHashSize = p.PathHashSize
		}
		if _, err := tx.Exec(`
			INSERT INTO nodes
				(pubkey, name, role, latitude, longitude, has_location,
				 first_seen, last_seen, last_advert, advert_count, advert_tx_count, hash_size, radio, last_heard)
			VALUES (?,?,?,?,?,?,COALESCE((SELECT first_seen FROM node_first_seen WHERE pubkey = UPPER(?)), ?),?,?,1,?,?,?,?)
			ON CONFLICT(pubkey) DO UPDATE SET
				name         = COALESCE(NULLIF(excluded.name,''), nodes.name),
				role         = excluded.role,
				latitude     = COALESCE(excluded.latitude, nodes.latitude),
				longitude    = COALESCE(excluded.longitude, nodes.longitude),
				has_location = nodes.has_location | excluded.has_location,
				last_seen    = excluded.last_seen,
				last_advert  = excluded.last_advert,
				advert_count = nodes.advert_count + 1,
				advert_tx_count = nodes.advert_tx_count + ?,
				-- Only set hash_size from an advert while it's still unknown. A
				-- single advert with a corrupt path-length byte must not flip an
				-- established size; the periodic consensus pass (analytics) owns
				-- corrections from there, voting over many adverts.
				hash_size    = CASE WHEN nodes.hash_size = 0 THEN excluded.hash_size ELSE nodes.hash_size END,
				radio        = COALESCE(NULLIF(excluded.radio,''), nodes.radio),
				last_heard   = MAX(COALESCE(nodes.last_heard,''), excluded.last_heard)`,
			a.PublicKey, nullStr(a.Name), a.DeviceRole.String(),
			lat, lon, boolInt(a.HasLocation), a.PublicKey, ts, ts, ts, txInc, advertHashSize, nullStr(observerRadio), ts,
			txInc,
		); err != nil {
			return fmt.Errorf("store: upsert node: %w", err)
		}
		// Remember the first sighting for good (a PK probe; no-op once recorded),
		// so retention deleting the row can't reset it. See first_seen.go.
		if _, err := tx.Exec(`INSERT INTO node_first_seen (pubkey, first_seen) VALUES (UPPER(?), ?)
			ON CONFLICT(pubkey) DO NOTHING`, a.PublicKey, ts); err != nil {
			return fmt.Errorf("store: first-seen ledger: %w", err)
		}
	}

	// A node-discover reply proves its sender is on the air even though it is
	// not an advert. Credit it to the node (or, if retention already removed
	// the node row, to its claim) so "last heard" reflects it.
	if c := p.Control; c != nil && c.SubType == meshcore.ControlNodeDiscoverResp {
		if err := s.noteDiscoverHeard(tx, c.PublicKey, ts, o.ReceivedAt); err != nil {
			return fmt.Errorf("store: note heard: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.obsCount.Add(1)
	if sosAlert {
		s.noteSOSAlert(ts, p.GroupText.Sender)
		if sosAlertNew {
			s.sosMu.RLock()
			hook := s.sosAlertHook
			s.sosMu.RUnlock()
			if hook != nil {
				hook(SOSAlertMsg{Hash: p.MessageHash, Sender: p.GroupText.Sender,
					Message: p.GroupText.Message, ReceivedAt: o.ReceivedAt})
			}
		}
	}
	return nil
}

// mayUpsertNode reports whether this advert may write its node row: always,
// unless the observation is flagged NoNewNode and the node does not exist yet.
func (s *Store) mayUpsertNode(tx *sql.Tx, o Observation, pubkey string) bool {
	if !o.NoNewNode {
		return true
	}
	var n int
	tx.QueryRow(`SELECT COUNT(*) FROM nodes WHERE pubkey = ?`, pubkey).Scan(&n)
	return n > 0
}

// advertTxGap: copies of one advert (same message hash) landing within this of
// the previous copy belong to the same transmission (late reflood through distant
// hops can trail the first copy by a minute); a copy arriving later than that is
// a fresh transmission of the same bytes, i.e. a replay. Keep in sync with
// analytics.advertTxGap (backfill, cadence grouping, hash-size vote).
const advertTxGap = 90 * time.Second

// advertTxIncrement returns 1 when an advert copy received at receivedAt starts
// a new transmission and 0 when it's another copy of one already counted.
// prevHashAt is the latest stored reception of the same message hash ("" when
// none). Each advert carries its own timestamp and so its own hash, which is why
// adverts sent seconds apart still count separately; grouping by time alone
// merged them, because every trailing copy kept the window open.
func advertTxIncrement(prevHashAt string, receivedAt time.Time) int {
	if prevHashAt == "" {
		return 1
	}
	pt, err := time.Parse(time.RFC3339Nano, prevHashAt)
	if err != nil {
		return 1
	}
	if receivedAt.UTC().Sub(pt) > advertTxGap {
		return 1
	}
	return 0
}

// columnExists reports whether a table already has a column (used to gate
// one-time backfills on a freshly-migrated column).
func columnExists(db *sql.DB, table, col string) bool {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt interface{}
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false
		}
		if name == col {
			return true
		}
	}
	return false
}

func nullStr(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// DBBytes is the database's size on disk: the main file plus its WAL, which
// holds recent writes until the next checkpoint. A file stat, no query.
// 0 for an in-memory database or when the file can't be read.
func (s *Store) DBBytes() int64 {
	if s.path == "" || strings.HasPrefix(s.path, ":memory:") || strings.HasPrefix(s.path, "file::memory:") {
		return 0
	}
	file := strings.TrimPrefix(strings.SplitN(s.path, "?", 2)[0], "file:")
	var n int64
	for _, f := range []string{file, file + "-wal"} {
		if info, err := os.Stat(f); err == nil {
			n += info.Size()
		}
	}
	return n
}

// RecountObservations resets the in-memory observation count from the table.
// One full COUNT(*) (~1 s on prod): run at Open and once a day, never per request.
func (s *Store) RecountObservations() error {
	var n int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM obs`).Scan(&n); err != nil {
		return err
	}
	s.obsCount.Store(n)
	return nil
}

// optF turns an optional float into a driver value (nil = NULL).
func optF(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

// WriteStats reports observations recorded since start, their total time in
// Record, and the longest single one since the last call (which resets it).
func (s *Store) WriteStats() (n int64, total, longest time.Duration) {
	return s.recN.Load(), time.Duration(s.recNs.Load()), time.Duration(s.recMaxNs.Swap(0))
}

// ObservationCount is the in-memory row count of observations (no query).
func (s *Store) ObservationCount() int64 { return s.obsCount.Load() }
