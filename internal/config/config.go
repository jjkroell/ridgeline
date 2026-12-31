// Package config loads ridgelined's runtime configuration from a JSON file.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/jjkroell/ridgeline/internal/auth"
)

// Config is the daemon's runtime configuration.
type Config struct {
	// ListenAddr is the host:port the HTTP/WebSocket server binds to.
	ListenAddr string `json:"listenAddr"`
	// MetricsListen, if set, serves a Prometheus /metrics page there (health
	// counters from memory, no queries). It has no login: bind it to loopback,
	// or inside Docker publish it to the host's 127.0.0.1 only.
	MetricsListen string `json:"metricsListen"`
	// DBPath is the SQLite database file path.
	DBPath string `json:"dbPath"`
	// WebDir is the directory of built static web assets to serve. Empty
	// disables static serving (API only).
	WebDir string `json:"webDir"`
	// MQTT configures the upstream packet source.
	MQTT MQTT `json:"mqtt"`
	// ExtraBrokers are additional observer brokers ingested alongside MQTT, each
	// with its own client. This exists so an authenticated broker can be stood up
	// beside the anonymous one and observers migrated across a node at a time,
	// with both feeding the same store — see MQTTAuth.
	//
	// An observer must publish to exactly ONE of them: store.Record inserts
	// observations unconditionally, so a node publishing to two brokers is
	// counted twice.
	ExtraBrokers []MQTT `json:"extraBrokers"`
	// MQTTAuth configures observer token authentication for the authenticated
	// broker. Empty Audience leaves the /api/mqtt-auth/* endpoints disabled.
	MQTTAuth MQTTAuth `json:"mqttAuth"`
	// Firmware configures the on-demand firmware build service. Empty AgentToken
	// leaves it disabled entirely, endpoints included.
	Firmware Firmware `json:"firmware"`
	// NodeTelemetryToken lets a bot post repeater status readings (battery,
	// noise floor, airtime) to POST /api/node-telemetry with
	// "Authorization: Bearer <token>". Empty = the endpoint does not exist (404).
	// A secret: keep it out of git.
	NodeTelemetryToken string `json:"nodeTelemetryToken"`
	// NOTE: there is no admin token. The /api/admin/* endpoints are gated by the
	// account is_admin flag (session auth); the first account registered on a
	// fresh deployment becomes the protected owner/admin. A legacy "adminToken"
	// key in an old config.json is simply ignored.
	// ScrubArtifacts enables the periodic auto-removal of packet-corruption
	// artifacts (phantom node records whose public key arrived corrupted). Only
	// high-confidence artifacts are ever deleted. Defaults to true; set false to
	// disable the sweep.
	ScrubArtifacts bool `json:"scrubArtifacts"`
	// NodeRetentionDays is how long a node may go without ANY activity before the
	// daily retention sweep removes it. "Activity" means either an advert or a
	// relay: a node that adverted OR relayed a packet anywhere in the window is
	// kept. A removed node reappears the moment it transmits again, so this only
	// clears the genuinely-departed. Defaults to 7; set 0 to disable.
	NodeRetentionDays int `json:"nodeRetentionDays"`
	// NodeRetentionMinHopBytes is the narrowest relay hop that counts as evidence
	// a node is still alive. Hops are recorded at the width the SENDER chose, and
	// the 1-byte space is ~97% saturated within a week of real traffic — so a
	// 1-byte hop matching a node is background noise from whoever actually
	// relayed, not attribution. Crediting it makes any node with a unique 1-byte
	// prefix immortal. 2-byte is ~99.3% unsaturated and is real evidence.
	// Defaults to 2; set 1 to restore the old (permissive) behaviour.
	NodeRetentionMinHopBytes int `json:"nodeRetentionMinHopBytes"`
	// ObserverRetentionMinutes is how long an observer may go without reporting
	// (no packet or status) before the retention sweep removes its row. Only the
	// observers row is deleted — the packets it reported are kept — and it
	// reappears the moment it publishes again, so this just tidies observers that
	// have gone silent. Defaults to 60; set 0 to disable.
	ObserverRetentionMinutes int `json:"observerRetentionMinutes"`
	// ObservationRetentionDays deletes stored observations (raw packets) older
	// than this many days, daily, in small batches. 0 (the default) keeps them
	// forever. Nothing in the UI looks back further than 30 days (the node
	// heatmap's widest window), and node identity/counters live on the nodes
	// table, so 45 loses nothing visible while bounding the database: at
	// ~100k observations/day an uncapped table grows ~1.5 GB/month.
	ObservationRetentionDays int `json:"observationRetentionDays"`

	// ObserverRadios lists the radio presets an observer may report and still
	// have what it hears kept: "freq,bw,sf,cr" entries, e.g.
	// ["910.425,62.5,7,5", "909.000,62.5,7,5"] while a network moves between
	// two channels. An observer reporting anything else is hearing a DIFFERENT
	// network, and its packets arrive indistinguishable from this one's —
	// inventing nodes that are not on the mesh and links that do not exist.
	//
	// Empty disables the check entirely, which is the default: the presets are
	// a property of one deployment's mesh, and a self-hoster's are not these.
	//
	// Matching is by radio.SameSegment, not string equality, so coding rate is
	// deliberately ignored — LoRa carries CR in the packet header and a receiver
	// decodes any sender's rate whatever its own is set to. An observer on CR8
	// hears this mesh perfectly and must not be quarantined for it.
	ObserverRadios []string `json:"observerRadios"`
	// HashtagChannels seeds the hashtag-channel discovery with names to try, in
	// addition to those harvested from traffic and submitted by users. Each entry
	// is a channel name with or without the leading '#'; the key is derived as
	// SHA256("#"+name)[:16] and a name is only listed once it decrypts real
	// traffic. Optional — discovery works without it.
	HashtagChannels []string `json:"hashtagChannels"`
	// ChannelBruteForce enables the built-in wordlist pass in hashtag-channel
	// discovery, which tries common names against observed traffic each sweep
	// (in addition to harvested #mentions and submitted names). Default true.
	ChannelBruteForce *bool `json:"channelBruteForce"`
	// ChannelWordlistFile, when set, replaces the built-in starter wordlist for
	// the brute-force pass with names read from this file (one per line, '#'
	// optional, blank and comment '#'-only lines ignored). Lets the operator
	// point discovery at a large dictionary without rebuilding. Ignored when
	// channelBruteForce is false.
	ChannelWordlistFile string `json:"channelWordlistFile"`
	// Email configures outbound transactional mail (verification + notifications).
	// When Host is empty, email is disabled and those features degrade gracefully.
	Email Email `json:"email"`
	// GitHub is where admins send member suggestions (Contact us → Suggest a
	// change) as issues. Empty token = suggestions stay in the admin inbox.
	GitHub GitHub `json:"github"`
	// Environment names this instance's role, surfaced on /api/health. Set it to
	// "dev" (or "staging") on a non-production box to make the UI show a prominent
	// "not the live site" banner. Empty (the default) means a normal instance with
	// no banner — so production and self-hosters get nothing unless they opt in.
	Environment string `json:"environment"`
}

// Email configures the outbound SMTP relay for transactional mail. For Brevo:
// Host smtp-relay.brevo.com, Port 587, Username the Brevo SMTP login (e.g.
// xxxxxxx@smtp-brevo.com), Password a Brevo SMTP key. From must be an address on
// a domain authenticated at the relay (SPF/DKIM), and BaseURL is the public site
// origin used to build verification links.
type Email struct {
	Host     string `json:"host"`     // SMTP submission host; empty disables email
	Port     int    `json:"port"`     // 587 (STARTTLS) or 465 (implicit TLS)
	Username string `json:"username"` // SMTP auth user (Brevo SMTP login)
	Password string `json:"password"` // SMTP auth password / API key
	From     string `json:"from"`     // envelope + header From, e.g. noreply@send.meshbc.ca
	FromName string `json:"fromName"` // display name, e.g. "Ridgeline"
	BaseURL  string `json:"baseURL"`  // public origin, e.g. https://ridgeline.meshbc.ca
	// ReplyTo is where replies should go when From is an unattended address.
	// Optional: omitted entirely when empty, so mail keeps its current headers.
	// Worth setting if anything sent from here ever invites a reply — a message
	// that says "reply to this" from a noreply address bounces.
	ReplyTo string `json:"replyTo"`
	// ContactTo is where the public contact form delivers. Empty disables that
	// endpoint entirely. Separate from ReplyTo and From on purpose: those are
	// what recipients see on outbound mail, this is an inbox that receives.
	ContactTo string `json:"contactTo"`
	// Replies by email to the contact inbox. Each "Reply via email" gets
	// Reply-To c-<code>@InboundDomain; the provider (Brevo inbound parsing: MX
	// for this domain → Brevo) POSTs what arrives to
	// /api/contact/inbound/<InboundSecret>, and it's filed in the conversation.
	// Both empty = off: replies go to ContactTo as before. The domain must not
	// be the one mail is sent from. The secret is the webhook's only
	// credential (Brevo doesn't sign inbound posts): 32+ random characters.
	InboundDomain string `json:"inboundDomain"`
	InboundSecret string `json:"inboundSecret"`
}

// Enabled reports whether outbound email is fully configured. Requiring the
// password too means the config block can be pre-filled with everything except
// the API key, and email stays safely disabled (registration auto-verifies)
// until the key is added — no accounts get stranded on a keyless instance.
func (e Email) Enabled() bool { return e.Host != "" && e.From != "" && e.Password != "" }

// MQTT configures the connection to a MeshCore observer broker.
type MQTT struct {
	Broker   string   `json:"broker"`   // e.g. tcp://host:1883
	ClientID string   `json:"clientID"` // MQTT client id (must be unique on the broker)
	Username string   `json:"username"`
	Password string   `json:"password"`
	Topics   []string `json:"topics"` // subscriptions, e.g. meshcore/+/+/packets
}

// MQTTAuth configures Ed25519 observer-token authentication, which the JWT
// broker delegates to ridgelined over the compose network.
type MQTTAuth struct {
	// Audience is the hostname observers are configured with via
	// `set mqttN.audience`, and must equal their token's "aud" claim exactly.
	// Empty disables observer authentication.
	Audience string `json:"audience"`
	// ExtraAudiences are other hostnames the same broker answers on, accepted
	// alongside Audience — e.g. both the old and new domain during a move.
	// Audience remains the one new observers are told to use.
	ExtraAudiences []string `json:"extraAudiences,omitempty"`
	// ConsumerUsername/Password is ridgelined's own ingest login on the
	// authenticated broker, which allows anonymous connections from nobody.
	// This is not an observer: it proves no node identity and is granted
	// superuser so it can subscribe across every observer's topics.
	ConsumerUsername string `json:"consumerUsername"`
	ConsumerPassword string `json:"consumerPassword"`
	// Subscribers are read-only downstream consumers -- third parties pulling
	// the raw packet stream for their own site. Each gets its own credential so
	// it can be revoked without touching the others, and NONE of them are
	// superusers: unlike the ingest consumer above they are bound by the ACL
	// check, which is what keeps them from publishing.
	Subscribers []MQTTSubscriber `json:"subscribers"`
	// Publishers are write-only devices that are not MeshCore observers -- the
	// TDOA timing receivers first. Each may publish only inside its own topic
	// filters, which may never reach the meshcore/ feed ridgelined ingests, so
	// whatever they send stays out of Ridgeline's database. A separate
	// subscriber account reads it for whatever stores it.
	Publishers []MQTTPublisher `json:"publishers"`
}

// Firmware configures the on-demand firmware build service.
//
// Builds run in a SEPARATE agent process, never in ridgelined: compiling needs a
// docker daemon, and a docker socket is root on the host — not something the
// internet-facing service should hold. ridgelined owns the queue and the
// database; the agent asks it for work over /api/firmware/agent/* and writes
// artifacts into a directory both can see.
type Firmware struct {
	// AgentToken authenticates the build agent. Empty disables the whole feature,
	// so a deployment that has not deliberately configured this exposes nothing.
	AgentToken string `json:"agentToken"`
	// ArtifactDir is where finished builds land, as ridgelined sees it. The agent
	// writes here (through its own mount) and ridgelined serves downloads from it.
	ArtifactDir string `json:"artifactDir"`
	// SourceDir is a MeshCore checkout used ONLY to enumerate boards, environments
	// and their capabilities for the catalogue. Nothing is built from it.
	SourceDir string `json:"sourceDir"`
	// ArtifactTTLHours is how long a finished build is kept before sweeping.
	// Defaults to 168 (seven days).
	ArtifactTTLHours int `json:"artifactTtlHours"`
	// MaxQueued caps the number of jobs waiting at once, so a burst cannot commit
	// the agent to hours of work. Defaults to 20.
	MaxQueued int `json:"maxQueued"`
	// Tags are the upstream release tags the service will build, newest first.
	// An allowlist rather than a live query of GitHub: it keeps ridgelined off the
	// network, means the catalogue cannot change under users mid-migration, and
	// lets the operator vet a release before anyone can build it.
	//
	// An entry may pin the commit it was vetted at as "tag@<40-hex sha>". A tag
	// is only a name upstream can move; with a pin, a build whose fetched tag
	// resolves anywhere else fails instead of compiling unreviewed code. Load
	// splits pins out into TagCommits and leaves bare names in Tags.
	Tags []string `json:"tags"`
	// TagCommits maps a pinned tag to its vetted commit (filled by Load).
	TagCommits map[string]string `json:"-"`
}

// MQTTSubscriber is one read-only downstream consumer of the authenticated
// broker. Never hand out ConsumerUsername/Password for this: that account is a
// superuser and is shared with ridgelined's own ingest, so it cannot be revoked
// without breaking ingestion.
type MQTTSubscriber struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Topics are the subscription filters this consumer may read, defaulting to
	// meshcore/# (the whole feed). Narrow it to scope someone to one region,
	// e.g. ["meshcore/YCD/#"]. A requested filter is allowed only when one of
	// these fully covers it, so "meshcore/+/+/packets" is refused here.
	Topics []string `json:"topics"`
}

// MQTTPublisher is one write-only device account on the authenticated broker.
type MQTTPublisher struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Topics are the filters this device may publish inside, defaulting to
	// tdoa/<username>/#. None may start with meshcore/ or a wildcard: that is
	// the observer feed, and a publisher writing there would forge observations.
	Topics []string `json:"topics"`
}

// Default returns a Config populated with sensible defaults for local
// development against the dev MeshCore broker.
func Default() Config {
	return Config{
		ListenAddr:               ":8080",
		DBPath:                   "ridgeline.db",
		WebDir:                   "web/build",
		ScrubArtifacts:           true,
		NodeRetentionDays:        7,
		NodeRetentionMinHopBytes: 2,
		ObserverRetentionMinutes: 60,
		Email: Email{
			Port:     587,
			FromName: "Ridgeline",
			// No default BaseURL: each instance must set its own public origin.
			// A hardcoded default here silently sends every instance's links to
			// that origin when the field is omitted — how a dev box ended up
			// emailing prod links. mail.New warns if this is empty while email
			// is enabled.
		},
		MQTT: MQTT{
			Broker:   "tcp://localhost:1883",
			ClientID: "ridgelined",
			Topics:   []string{"meshcore/+/+/packets"},
		},
	}
}

// Load reads and parses the config file at path, applying defaults for any
// fields left unset.
func Load(path string) (Config, error) {
	cfg := Default()

	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	// Decode over the defaults so omitted fields keep their default values.
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, fmt.Errorf("config: parsing %s: %w", path, err)
	}

	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "ridgeline.db"
	}
	if cfg.MQTT.ClientID == "" {
		cfg.MQTT.ClientID = "ridgelined"
	}
	if len(cfg.MQTT.Topics) == 0 {
		cfg.MQTT.Topics = []string{"meshcore/+/+/packets"}
	}
	for i := range cfg.ExtraBrokers {
		if len(cfg.ExtraBrokers[i].Topics) == 0 {
			cfg.ExtraBrokers[i].Topics = cfg.MQTT.Topics
		}
		// Client IDs must be distinct: two clients sharing one on the same broker
		// evict each other in a reconnect loop, and these commonly differ only by
		// host. Derive from the primary rather than leaving it to be forgotten.
		if cfg.ExtraBrokers[i].ClientID == "" {
			cfg.ExtraBrokers[i].ClientID = fmt.Sprintf("%s-extra-%d", cfg.MQTT.ClientID, i+1)
		}
	}

	// The ingest consumer is a broker superuser on username alone, so its
	// password is the whole of its protection. Refuse the examples' placeholder
	// (and an empty one) rather than run with a published credential.
	if cfg.MQTTAuth.Audience != "" && cfg.MQTTAuth.ConsumerUsername != "" && placeholderSecret(cfg.MQTTAuth.ConsumerPassword) {
		return cfg, fmt.Errorf("config: mqttAuth.consumerPassword is empty or still a CHANGE_ME placeholder")
	}

	for i, t := range cfg.Firmware.Tags {
		name, sha, pinned := strings.Cut(strings.TrimSpace(t), "@")
		if !pinned {
			continue
		}
		sha = strings.ToLower(sha)
		if name == "" || !isCommitSHA(sha) {
			return cfg, fmt.Errorf("config: firmware.tags[%d] %q: want tag@<40-hex commit>", i, t)
		}
		if cfg.Firmware.TagCommits == nil {
			cfg.Firmware.TagCommits = map[string]string{}
		}
		cfg.Firmware.Tags[i] = name
		cfg.Firmware.TagCommits[name] = sha
	}

	// Downstream subscriber accounts are checked BEFORE observer tokens, so a
	// misconfigured one could shadow a real identity or the ingest consumer.
	// Refuse to start rather than serve a broker with an ambiguous account.
	seen := make(map[string]bool, len(cfg.MQTTAuth.Subscribers))
	for i := range cfg.MQTTAuth.Subscribers {
		sub := &cfg.MQTTAuth.Subscribers[i]
		switch {
		case sub.Username == "":
			return cfg, fmt.Errorf("config: mqttAuth.subscribers[%d] has no username", i)
		case placeholderSecret(sub.Password):
			// An empty password would authenticate anyone naming the account,
			// and a CHANGE_ME one is published in the example configs.
			return cfg, fmt.Errorf("config: mqttAuth.subscribers[%d] (%s) has no password or a CHANGE_ME placeholder", i, sub.Username)
		case strings.HasPrefix(strings.ToLower(sub.Username), "v1_"):
			return cfg, fmt.Errorf("config: mqttAuth.subscribers[%d] (%s) uses the v1_ observer prefix", i, sub.Username)
		case sub.Username == cfg.MQTTAuth.ConsumerUsername:
			return cfg, fmt.Errorf("config: mqttAuth.subscribers[%d] (%s) collides with the ingest consumer", i, sub.Username)
		case seen[sub.Username]:
			return cfg, fmt.Errorf("config: mqttAuth.subscribers[%d] (%s) is a duplicate", i, sub.Username)
		}
		seen[sub.Username] = true
		if len(sub.Topics) == 0 {
			sub.Topics = []string{"meshcore/#"}
		}
	}

	// Publishers share the namespace: a name must identify exactly one account.
	for i := range cfg.MQTTAuth.Publishers {
		pub := &cfg.MQTTAuth.Publishers[i]
		switch {
		case pub.Username == "":
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] has no username", i)
		case strings.ContainsAny(pub.Username, "/+#$") || strings.TrimSpace(pub.Username) != pub.Username:
			// The name becomes a topic level in the default filter.
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) may not contain / + # $ or surrounding spaces", i, pub.Username)
		case placeholderSecret(pub.Password):
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) has no password or a CHANGE_ME placeholder", i, pub.Username)
		case strings.HasPrefix(strings.ToLower(pub.Username), "v1_"):
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) uses the v1_ observer prefix", i, pub.Username)
		case pub.Username == cfg.MQTTAuth.ConsumerUsername:
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) collides with the ingest consumer", i, pub.Username)
		case seen[pub.Username]:
			return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) duplicates another subscriber or publisher", i, pub.Username)
		}
		seen[pub.Username] = true
		if len(pub.Topics) == 0 {
			pub.Topics = []string{"tdoa/" + pub.Username + "/#"}
		}
		for _, t := range pub.Topics {
			if t == "" || strings.HasPrefix(t, "$") || auth.IsObserverFeedTopic(t) {
				return cfg, fmt.Errorf("config: mqttAuth.publishers[%d] (%s) topic %q is empty, a $ topic, or reaches the meshcore/ observer feed", i, pub.Username, t)
			}
		}
	}
	return cfg, nil
}

// placeholderSecret reports whether a configured secret is empty or still the
// CHANGE_ME placeholder from the example configs.
func placeholderSecret(v string) bool {
	v = strings.TrimSpace(v)
	return v == "" || strings.HasPrefix(strings.ToUpper(v), "CHANGE_ME")
}

// isCommitSHA reports whether v is a full 40-hex-digit git commit id.
func isCommitSHA(v string) bool {
	if len(v) != 40 {
		return false
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// GitHub connects suggestions to a repository's issues. Token: a fine-grained
// personal access token for Repo only, with Issues read and write. Keep it out
// of git like the email password.
type GitHub struct {
	Token string `json:"token"`
	Repo  string `json:"repo"`  // owner/name, e.g. jjkroell/ridgeline
	Label string `json:"label"` // put on each issue; default "suggestion"
	// APIBase overrides https://api.github.com (tests only).
	APIBase string `json:"apiBase"`
}
