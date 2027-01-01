// Package api serves ridgelined's REST endpoints and the live WebSocket feed
// over the store.
package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/github"
	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

// mailSender is the subset of the mailer the API uses. An interface (rather than
// the concrete *mail.Mailer) so tests can inject a capturing fake and never send
// real email.
type mailSender interface {
	Enabled() bool
	BaseURL() string
	SendAsync(kind, to, subject, text, html string)
	SendAsyncReplyTo(kind, to, replyTo, subject, text, html string)
}

// Server holds API dependencies and serves HTTP.
// Static files are typed by extension; the host's mime.types decides
// otherwise, and Debian's maps .webm to audio/webm (the /intro clips).
func init() {
	_ = mime.AddExtensionType(".webm", "video/webm")
}

type Server struct {
	httpStats httpStats // per-route request counts for metrics
	store   *store.Store
	log     *slog.Logger
	version string
	env     string // instance role ("dev"/"staging"/…); surfaced on /api/health
	webDir  string
	hub     *hub
	// nodeCache shares and briefly reuses the expensive per-node scans
	// (heatmap, observers, history). See respcache.go.
	nodeCache *respCache
	// nodeList briefly reuses the node-list scan (see nodelist.go).
	nodeList nodeList
	// summaryCache holds the mesh figures the page summaries quote (page_summary.go).
	summaryCache summaryCache
	// site is the public name and origin from the web build's share-site.json,
	// set when the web UI is mounted; sitemapCache holds /sitemap.xml (seo.go).
	site         shareSite
	sitemapCache sitemapCache
	// activity serves node heatmaps from memory (see analytics.ActivityIndex);
	// nil, or not yet backfilled, falls back to scanning.
	activity *analytics.ActivityIndex
	// repeats finds packets re-sent with identical bytes (see repeats.go).
	repeats *analytics.RepeatTracker
	// health is the mesh health meter (mesh_health.go).
	meshHealthMon *analytics.HealthMonitor
	healthKick    func() // re-evaluate mesh health now (SetHealthKick)
	// retentionDays is how many days of observations are kept (0 = forever),
	// reported by /api/stats so the Overview can say how much history it holds.
	retentionDays int
	up            websocket.Upgrader
	analytics     *analytics.Engine
	keyChal       *keyChallengeStore // pending private-key ownership challenges
	mail          mailSender         // outbound transactional email (nil/disabled ok)
	// contactTo is the fallback contact mailbox (see SetContactTo).
	// Empty disables the endpoint; the submitter never chooses a recipient.
	contactTo string
	// Emailed replies to the contact inbox; both empty = off (see SetInbound).
	inboundDomain, inboundSecret string
	// Suggestions go to GitHub through this (nil = not connected; see suggestions.go).
	gh      *github.Client
	editSrc editSource // page sources for suggested edits (edits.go)
	ghLabel string
	// Observer token auth for the JWT broker, and which observers have used it
	// so far. Inert until SetMQTTAuth supplies an audience.
	mqttAuth     MQTTAuthConfig
	mqttAuthSeen *mqttAuthState
	// firmware configures the on-demand build service. Inert until SetFirmware
	// supplies an agent token; ridgelined never builds anything itself.
	firmware FirmwareConfig
	// nodeTelemetryToken authenticates bots posting repeater status readings.
	nodeTelemetryToken string
	// firmwareLimiter throttles build submissions per ACCOUNT. A build costs
	// minutes of a core, so this is far tighter than the read-path limiters.
	firmwareLimiter *rateLimiter
	channelLimiter  *rateLimiter
	// Downstream read-only subscribers are tracked separately: mqttAuthSeen
	// answers "which observers have migrated", and mixing consumers into it
	// would corrupt the readout that decides when the anonymous broker retires.
	mqttSubSeen *mqttAuthState
	// Write-only device accounts (publishers), kept apart for the same reason.
	mqttPubSeen *mqttAuthState
	// Rate limiters for the unauthenticated email-sending endpoints (register,
	// resend-verification, forgot-password), keyed by client IP and by target email address.
	emailIPLimiter   *rateLimiter
	emailAddrLimiter *rateLimiter
	// Brute-force limiters for the login + password-reset endpoints, keyed by
	// client IP and by target account (login only).
	authIPLimiter   *rateLimiter
	authAddrLimiter *rateLimiter
	// nodeLifecycleLimiter bounds owner-initiated retire/scrub. Keyed by user
	// rather than IP: the action is irreversible and per-account, and a shared
	// NAT must not let one user exhaust another's budget.
	nodeLifecycleLimiter *rateLimiter
	// noteLimiter bounds note creation per author, and noteMailLimiter bounds
	// "new note on your node" emails per owner — each note mails a third party,
	// so without these one account could flood an owner's inbox.
	noteLimiter     *rateLimiter
	noteMailLimiter *rateLimiter
	// noticeMailLimiter bounds map-notice emails per node owner (notice_mail.go).
	noticeMailLimiter *rateLimiter
	// sosMail batches #sos alert emails (see sos_alerts.go).
	sosMail sosNotifier
	// shareLimiter bounds share grants per owner: sharing by email answers
	// "is this address registered?", so it must not be a free oracle.
	shareLimiter *rateLimiter
	// OnBridgeChanged asks for an immediate far-side segment sweep. Set by the
	// daemon; nil in tests and when the sweep isn't running.
	//
	// Without it, recording a bridge did nothing visible until the next 30-minute
	// tick — the operator does the right thing in the console and the app appears
	// to ignore them. Must not block: the implementation coalesces.
	OnBridgeChanged func()

	// OnChannelCandidate asks for an immediate hashtag-channel discovery pass,
	// so a name a user just submitted is tried now rather than at the next tick.
	// Set by the daemon; nil in tests. Must not block: the implementation coalesces.
	OnChannelCandidate func()
}

// maxRequestBody caps the size of a request body the API will read. Every
// endpoint decodes small JSON (the largest field is a note, a few KB), so 64 KB
// is generous headroom while preventing an unbounded POST from exhausting memory
// during json.Decode. Applied by limitBody to all routes except the WebSocket
// upgrade, whose "body" is the hijacked connection.
const maxRequestBody = 64 << 10 // 64 KB

// SetAnalytics attaches the analytics engine used by the node-detail endpoint.
func (s *Server) SetAnalytics(e *analytics.Engine) { s.analytics = e }

// SetMailer attaches the outbound mailer. When nil or disabled, email features
// (verification, note notifications) degrade to no-ops.
func (s *Server) SetMailer(m mailSender) { s.mail = m }

// SetEnvironment records this instance's role (e.g. "dev"), reported by
// /api/health so the UI can show a non-production banner. Empty = no banner.
func (s *Server) SetEnvironment(env string) { s.env = env }

// mailEnabled reports whether outbound email is configured.
func (s *Server) mailEnabled() bool { return s.mail != nil && s.mail.Enabled() }

// New creates an API Server. If webDir is non-empty and exists, the built SPA
// is served from it with an index.html fallback for client routes. The admin
// console is gated by the is_admin account flag (session auth), not a token.
func New(st *store.Store, log *slog.Logger, version, webDir string) *Server {
	return &Server{
		store:     st,
		log:       log,
		version:   version,
		webDir:    webDir,
		hub:       newHub(),
		nodeCache: newRespCache(2000),
		// Only allow the live WebSocket from the site's own origin (or non-browser
		// clients that send no Origin); blocks cross-site WebSocket hijacking.
		up:           websocket.Upgrader{CheckOrigin: sameOriginWS},
		keyChal:      newKeyChallengeStore(),
		mqttAuthSeen: newMQTTAuthState(),
		mqttSubSeen:  newMQTTAuthState(),
		mqttPubSeen:  newMQTTAuthState(),
		// ~5 emails/IP then 1 every 2 min; ~2 per target address then 1 every 10 min.
		emailIPLimiter:   newRateLimiter(1.0/120, 5),
		emailAddrLimiter: newRateLimiter(1.0/600, 2),
		// Login/reset brute-force: ~10 attempts/IP then 1 every 6s; ~5 per account
		// then 1 every 30s — generous for a mistyped password, tight for guessing.
		nodeLifecycleLimiter: newRateLimiter(1.0/30, 5), // ~2/min sustained, burst 5
		authIPLimiter:        newRateLimiter(1.0/6, 10),
		firmwareLimiter:      newRateLimiter(1.0/60, 3), // ~1/min sustained, burst 3
		authAddrLimiter:      newRateLimiter(1.0/30, 5),
		// Hashtag-channel candidate submissions: ~8/IP then 1 every 10s. A
		// candidate is only a name to try and is confirmed only by real traffic,
		// so this guards table growth, not a secret.
		channelLimiter: newRateLimiter(1.0/10, 8),
		// Notes: ~10 per author then 1 every 30s. Owner emails: ~3 then 1 every
		// 10 min per owner; past that the note still posts, it just isn't mailed.
		noteLimiter:       newRateLimiter(1.0/30, 10),
		noteMailLimiter:   newRateLimiter(1.0/600, 3),
		noticeMailLimiter: newRateLimiter(1.0/600, 4), // on+off twice, then 1 per 10 min
		shareLimiter:      newRateLimiter(1.0/60, 10), // ~10 then 1/min per owner
		sosMail:           sosNotifier{coalesce: sosAlertCoalesce, minGap: sosAlertMinGap},
	}
}

// Handler returns the configured HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("POST /api/contact", s.contact)
	mux.HandleFunc("POST /api/suggestions", s.requireUser(s.suggest))
	mux.HandleFunc("GET /api/edits", s.editsEnabled)
	mux.HandleFunc("POST /api/edits/source", s.requireUser(s.editSourceParagraph))
	mux.HandleFunc("POST /api/edits", s.requireUser(s.suggestEdit))
	mux.HandleFunc("POST /api/contact/inbound/{secret}", s.inboundEmail)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/page-summary", s.pageSummaryAPI)
	mux.HandleFunc("GET /api/nodes", s.nodes)
	mux.HandleFunc("GET /api/nodes/{pubkey}", s.nodeDetail)
	mux.HandleFunc("GET /api/notices", s.notices)
	mux.HandleFunc("GET /api/mesh-health", s.meshHealth)
	mux.HandleFunc("GET /api/account/notice-hides", s.requireUser(s.noticeHides))
	mux.HandleFunc("POST /api/account/notice-hides", s.requireUser(s.setNoticeHide))
	mux.HandleFunc("GET /api/nodes/{pubkey}/history", s.nodeHistory)
	mux.HandleFunc("GET /api/nodes/{pubkey}/observers", s.nodeObservers)
	mux.HandleFunc("GET /api/nodes/{pubkey}/heatmap", s.nodeHeatmap)
	mux.HandleFunc("GET /api/nodes/{pubkey}/claim", s.nodeClaimStatus)
	mux.HandleFunc("GET /api/nodes/{pubkey}/notes", s.nodeNotes)
	mux.HandleFunc("GET /api/mesh-analytics", s.meshAnalytics)
	mux.HandleFunc("GET /api/observers", s.observers)
	mux.HandleFunc("GET /api/observers/{id}/analytics", s.observerAnalytics)
	mux.HandleFunc("GET /api/observers/{id}/telemetry", s.observerTelemetry)
	mux.HandleFunc("GET /api/nodes/{key}/telemetry", s.nodeTelemetry)
	mux.HandleFunc("POST /api/node-telemetry", s.postNodeTelemetry)
	mux.HandleFunc("GET /api/observations", s.observations)
	mux.HandleFunc("GET /api/recent", s.recent)
	mux.HandleFunc("GET /api/packets/{hash}", s.packet)
	mux.HandleFunc("GET /api/channels/recent", s.channelsRecent)
	// Hashtag-channel discovery: the confirmed list (public), and candidate
	// submissions. Submission is open (anonymous visitors add channels to their
	// browser too) but IP-rate-limited; a candidate is only a name to try and is
	// confirmed solely by decrypting real traffic, so the endpoint reveals and
	// grants nothing — the limiter guards table growth, not a secret.
	mux.HandleFunc("GET /api/channels/discovered", s.channelsDiscovered)
	mux.HandleFunc("POST /api/channels/candidates", s.channelCandidateCreate)
	// The emergency channel's (#sos) monitor roster and alert state; public.
	mux.HandleFunc("GET /api/channels/sos", s.channelsSOS)
	mux.HandleFunc("GET /api/live", s.live)

	// Accounts: registration, login/logout, current-user probe. Mutating auth
	// endpoints are same-origin POSTs; CSRF is enforced on authenticated
	// mutations elsewhere (requireUser) once a session exists.
	// The pre-session ones carry no CSRF token (there is no session yet), so
	// they also insist on a JSON body: a cross-site form or text/plain POST is
	// refused, and a cross-site JSON POST needs a CORS preflight never granted.
	// Cross-origin browser requests are refused outright (see Handler).
	mux.HandleFunc("POST /api/auth/register", jsonOnly(s.authRegister))
	mux.HandleFunc("POST /api/auth/login", jsonOnly(s.authLogin))
	mux.HandleFunc("POST /api/auth/logout", s.authLogout)
	mux.HandleFunc("GET /api/auth/me", s.authMe)
	mux.HandleFunc("POST /api/auth/verify", jsonOnly(s.authVerifyEmail))
	mux.HandleFunc("POST /api/auth/resend-verification", jsonOnly(s.authResendVerification))
	mux.HandleFunc("POST /api/auth/forgot", jsonOnly(s.authForgotPassword))
	mux.HandleFunc("POST /api/auth/reset", jsonOnly(s.authResetPassword))
	// Self-service account editing (authenticated + CSRF via requireUser).
	mux.HandleFunc("PUT /api/account/profile", s.requireUser(s.accountUpdateProfile))
	mux.HandleFunc("POST /api/account/password", s.requireUser(s.accountChangePassword))
	mux.HandleFunc("POST /api/account/email", s.requireUser(s.accountChangeEmail))
	mux.HandleFunc("POST /api/account/delete", s.requireUser(s.accountDelete))
	mux.HandleFunc("PUT /api/account/sos-alerts", s.requireUser(s.accountSOSAlerts))
	mux.HandleFunc("PUT /api/account/expert-tips", s.requireUser(s.accountExpertTips))
	mux.HandleFunc("PUT /api/account/sos-monitor", s.requireUser(s.accountSOSMonitor))

	// Node ownership claims (authenticated; creating requires the can_claim gate).
	mux.HandleFunc("POST /api/claims", s.requireUser(s.claimCreate))
	mux.HandleFunc("GET /api/claims/mine", s.requireUser(s.claimsMine))
	mux.HandleFunc("DELETE /api/claims/{pubkey}", s.requireUser(s.claimDelete))
	// Admin shortcut: grant ownership with no proof of possession. Audit-logged.
	mux.HandleFunc("POST /api/admin/claims", s.requireAdminUser(s.adminClaim))
	// Alternative ownership proof: sign a server challenge with the node's private key.
	mux.HandleFunc("POST /api/nodes/{pubkey}/retire", s.requireUser(s.nodeRetire))
	mux.HandleFunc("POST /api/nodes/{pubkey}/unretire", s.requireUser(s.nodeUnretire))
	mux.HandleFunc("POST /api/nodes/{pubkey}/scrub", s.requireUser(s.nodeScrub))
	mux.HandleFunc("POST /api/nodes/{pubkey}/claim/key-challenge", s.requireUser(s.claimKeyChallenge))
	mux.HandleFunc("POST /api/nodes/{pubkey}/claim/key-verify", s.requireUser(s.claimKeyVerify))

	// Node private exact location (owner-only, all methods). Kept entirely
	// separate from the public node data — never joined into /api/nodes or WS.
	mux.HandleFunc("GET /api/nodes/{pubkey}/private-location", s.requireUser(s.privateLocationGet))
	mux.HandleFunc("PUT /api/nodes/{pubkey}/private-location", s.requireUser(s.privateLocationSet))
	mux.HandleFunc("DELETE /api/nodes/{pubkey}/private-location", s.requireUser(s.privateLocationDelete))
	// Owner-pinned hash-ID length (overrides the auto consensus). Owner-only.
	mux.HandleFunc("PUT /api/nodes/{pubkey}/hash-size", s.requireUser(s.hashSizeSet))
	mux.HandleFunc("DELETE /api/nodes/{pubkey}/hash-size", s.requireUser(s.hashSizeClear))

	// Sharing a node's private location with specific registered users (owner-only).
	mux.HandleFunc("GET /api/nodes/{pubkey}/location-shares", s.requireUser(s.locationSharesList))
	mux.HandleFunc("POST /api/nodes/{pubkey}/location-shares", s.requireUser(s.locationShareCreate))
	mux.HandleFunc("DELETE /api/nodes/{pubkey}/location-shares/{userId}", s.requireUser(s.locationShareDelete))

	// User autocomplete for the share picker (signed-in; returns id + name only).
	mux.HandleFunc("GET /api/users/search", s.requireUser(s.usersSearch))

	// Grantee-facing: nodes shared with me + mark-them-seen (clears the badge).
	mux.HandleFunc("GET /api/shares/mine", s.requireUser(s.sharesMine))
	mux.HandleFunc("POST /api/shares/mark-seen", s.requireUser(s.sharesMarkSeen))

	// Node notes (public/private/team). Reading is public; writing needs a login.
	mux.HandleFunc("POST /api/nodes/{pubkey}/notes", s.requireUser(s.noteCreate))
	mux.HandleFunc("PATCH /api/notes/{id}", s.requireUser(s.noteUpdate))
	mux.HandleFunc("DELETE /api/notes/{id}", s.requireUser(s.noteDelete))

	// The admin console is one session-gated area for any is_admin account:
	// member administration + injection detection / quarantine / purge. (The old
	// static admin-token gate has been removed in favour of the account login.)
	// Broker-facing observer authentication. These are called by the JWT broker
	// over the compose network and are NOT session-authenticated — the public
	// edge must block /api/mqtt-auth/* (see deploy/Caddyfile). They 404 until an
	// audience is configured.
	mux.HandleFunc("GET /api/firmware/catalogue", s.requireUser(s.firmwareCatalogue))
	mux.HandleFunc("POST /api/firmware/build", s.requireUser(s.firmwareBuild))
	mux.HandleFunc("GET /api/firmware/builds", s.requireUser(s.firmwareBuilds))
	mux.HandleFunc("GET /api/firmware/jobs/{id}", s.requireUser(s.firmwareJob))
	mux.HandleFunc("GET /api/firmware/jobs/{id}/download/{name}", s.requireUser(s.firmwareDownload))

	// Firmware build agent. Same rule as the mqtt-auth endpoints above: the agent
	// reaches ridgelined over the compose network and the public edge must block
	// /api/firmware/agent/* (see deploy/Caddyfile). They 404 without the token.
	mux.HandleFunc("POST /api/firmware/agent/claim", s.requireAgent(s.firmwareAgentClaim))
	mux.HandleFunc("POST /api/firmware/agent/result", s.requireAgent(s.firmwareAgentResult))
	mux.HandleFunc("POST /api/mqtt-auth/user", s.mqttAuthUser)
	mux.HandleFunc("POST /api/mqtt-auth/superuser", s.mqttAuthSuperuser)
	mux.HandleFunc("POST /api/mqtt-auth/acl", s.mqttAuthACL)

	mux.HandleFunc("GET /api/admin/mqtt-auth", s.requireAdminUser(s.adminMQTTAuth))
	mux.HandleFunc("GET /api/admin/users", s.requireAdminUser(s.adminListUsers))
	mux.HandleFunc("GET /api/admin/email-log", s.requireAdminUser(s.adminEmailLog))
	mux.HandleFunc("POST /api/admin/users/flags", s.requireAdminUser(s.adminSetUserFlags))
	mux.HandleFunc("POST /api/admin/users/block", s.requireAdminUser(s.adminBlockUser))
	mux.HandleFunc("POST /api/admin/users/verify", s.requireAdminUser(s.adminVerifyUser))
	mux.HandleFunc("POST /api/admin/sos/resolve", s.requireAdminUser(s.adminResolveSOS))
	mux.HandleFunc("GET /api/admin/channels", s.requireAdminUser(s.adminChannels))
	mux.HandleFunc("POST /api/admin/channels/remove", s.requireAdminUser(s.adminRemoveChannel))
	mux.HandleFunc("POST /api/admin/channels/restore", s.requireAdminUser(s.adminRestoreChannel))
	mux.HandleFunc("POST /api/admin/season", s.requireAdminUser(s.adminSetSeason))
	mux.HandleFunc("POST /api/admin/emergency", s.requireAdminUser(s.adminSetEmergency))
	mux.HandleFunc("GET /api/admin/contact", s.requireAdminUser(s.adminContactList))
	mux.HandleFunc("GET /api/admin/contact/{id}", s.requireAdminUser(s.adminContactGet))
	mux.HandleFunc("POST /api/admin/contact/{id}/notes", s.requireAdminUser(s.adminContactNote))
	mux.HandleFunc("POST /api/admin/contact/{id}/reply", s.requireAdminUser(s.adminContactReply))
	mux.HandleFunc("POST /api/admin/contact/{id}/status", s.requireAdminUser(s.adminContactStatus))
	mux.HandleFunc("POST /api/admin/contact/{id}/close", s.requireAdminUser(s.adminContactClose))
	mux.HandleFunc("GET /api/admin/log", s.requireAdminUser(s.adminLogList))
	mux.HandleFunc("DELETE /api/admin/contact/{id}", s.requireAdminUser(s.adminContactDelete))
	mux.HandleFunc("POST /api/admin/contact/{id}/github", s.requireAdminUser(s.adminSuggestionToGitHub))
	mux.HandleFunc("POST /api/admin/users/delete", s.requireAdminUser(s.adminDeleteUser))
	mux.HandleFunc("GET /api/admin/detect", s.requireAdminUser(s.adminDetect))
	mux.HandleFunc("GET /api/admin/repeats", s.requireAdminUser(s.adminRepeats))
	mux.HandleFunc("POST /api/admin/notices", s.requireAdminUser(s.adminSetNotice))
	mux.HandleFunc("GET /api/admin/mesh-health", s.requireAdminUser(s.adminMeshHealth))
	mux.HandleFunc("POST /api/admin/mesh-health/name", s.requireAdminUser(s.adminSetHealthNamed))
	mux.HandleFunc("POST /api/admin/mesh-health/fixed", s.requireAdminUser(s.adminSetHealthFixed))
	mux.HandleFunc("GET /api/admin/blocklist", s.requireAdminUser(s.adminBlocklist))
	mux.HandleFunc("POST /api/admin/block", s.requireAdminUser(s.adminBlock))
	mux.HandleFunc("DELETE /api/admin/block", s.requireAdminUser(s.adminUnblock))
	mux.HandleFunc("POST /api/admin/purge", s.requireAdminUser(s.adminPurge))
	mux.HandleFunc("POST /api/admin/delete", s.requireAdminUser(s.adminDelete))
	mux.HandleFunc("POST /api/admin/observers/standby", s.requireAdminUser(s.adminStandbyObserver))
	mux.HandleFunc("POST /api/admin/observers/resume", s.requireAdminUser(s.adminResumeObserver))

	if s.webDir != "" {
		if info, err := os.Stat(s.webDir); err == nil && info.IsDir() {
			mux.Handle("/", s.crawlRules(s.shareHandler(staticHandler(s.webDir))))
			mux.HandleFunc("GET /sitemap.xml", s.sitemap)
			s.log.Info("serving web UI", "dir", s.webDir)
		} else {
			s.log.Warn("web dir not found, serving API only", "dir", s.webDir)
		}
	}
	// Refuse cross-origin browser writes on every route (Sec-Fetch-Site, else
	// Origin vs Host); non-browser clients send neither header and pass. This is
	// what stops login CSRF, where no session token exists to check.
	xo := http.NewCrossOriginProtection()
	return limitBody(xo.Handler(noStoreWhenSignedIn(s.freshNodesAfterWrites(s.countRequests(mux)))))
}

// noStoreWhenSignedIn marks every API response to a signed-in request
// Cache-Control: no-store. Many of them depend on who is asking (account,
// claims, notes, private locations), and the service worker caches /api/
// responses by URL alone for offline use; a shared browser would otherwise
// show one account's data to the next person offline.
func noStoreWhenSignedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if _, err := r.Cookie(sessionCookie); err == nil {
				w.Header().Set("Cache-Control", "no-store")
			}
		}
		next.ServeHTTP(w, r)
	})
}

// jsonOnly refuses a request whose body is not declared application/json.
func jsonOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
			writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
			return
		}
		h(w, r)
	}
}

// freshNodesAfterWrites drops the cached node list after every write request
// (retire, scrub, hash-size override, …) so the writer's next read shows the
// change; only ingest-driven changes wait out nodeListTTL.
func (s *Server) freshNodesAfterWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.nodeList.invalidate()
		}
	})
}

// limitBody caps request bodies at maxRequestBody so a malicious or buggy client
// can't force the server to buffer an arbitrarily large payload while decoding.
// The /api/live WebSocket is skipped: it hijacks the connection rather than
// reading a request body, and MaxBytesReader would wrap the wrong thing. When a
// body exceeds the cap the subsequent json.Decode fails and the handler returns
// its usual 400 — memory stays bounded either way.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/live" && r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		}
		next.ServeHTTP(w, r)
	})
}

// LiveEvent is the JSON shape broadcast to WebSocket clients per observation.
type LiveEvent struct {
	MessageHash    string `json:"messageHash"`
	RouteType      string `json:"routeType"`
	PayloadType    string `json:"payloadType"`
	PayloadVersion uint8  `json:"payloadVersion"`
	PathHops       int    `json:"pathHops"`
	HashSize       int    `json:"hashSize"`
	// Path holds the per-hop relay key prefixes (uppercase hex) the packet
	// accumulated as it flooded — the chain of repeaters that relayed it.
	Path           []string   `json:"path,omitempty"`
	TransportCodes *[2]uint16 `json:"transportCodes,omitempty"`
	PayloadRaw     string     `json:"payloadRaw,omitempty"`
	Raw            string     `json:"raw,omitempty"`
	// GroupText channel fields. ChannelHash is always set for GroupText; the
	// rest are populated only when the message decrypts (e.g. public channel).
	ChannelHash string `json:"channelHash,omitempty"`
	Channel     string `json:"channel,omitempty"`
	Sender      string `json:"sender,omitempty"`
	Text        string `json:"text,omitempty"`
	// ObserverID is the observer's stable identity (its public key);
	// ObserverName is the label to show. Resolved server-side so the client
	// renders a name even for an observer that has since been retired.
	ObserverID   string   `json:"observerId,omitempty"`
	ObserverName string   `json:"observerName,omitempty"`
	Region       string   `json:"region,omitempty"`
	SNR          *float64 `json:"snr,omitempty"`
	RSSI         *float64 `json:"rssi,omitempty"`
	ReceivedAt   string   `json:"receivedAt"`
	// Node is populated for Advert packets.
	Node *LiveNode `json:"node,omitempty"`
}

// LiveNode summarizes the node announced by an Advert.
type LiveNode struct {
	PublicKey string   `json:"publicKey"`
	Name      string   `json:"name"`
	Role      string   `json:"role"`
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	Timestamp uint32   `json:"timestamp,omitempty"` // advertised unix time
}

// newLiveEvent builds the JSON event shape from a decoded packet and its
// reception envelope. Shared by the live broadcast and the /api/recent replay
// so both render identically.
func newLiveEvent(pkt *meshcore.Packet, rawHex, observerID, observerName, region, receivedAt string, snr, rssi *float64) LiveEvent {
	ev := LiveEvent{
		MessageHash:    pkt.MessageHash,
		RouteType:      pkt.RouteType.String(),
		PayloadType:    pkt.PayloadType.String(),
		PayloadVersion: pkt.PayloadVersion,
		PathHops:       pkt.PathHopCount,
		HashSize:       pkt.PathHashSize,
		Path:           pkt.Path,
		TransportCodes: pkt.TransportCodes,
		PayloadRaw:     pkt.PayloadRaw,
		Raw:            strings.ToUpper(rawHex),
		ObserverID:     observerID,
		ObserverName:   observerName,
		Region:         region,
		SNR:            snr,
		RSSI:           rssi,
		ReceivedAt:     receivedAt,
	}
	if a := pkt.Advert; a != nil {
		n := &LiveNode{
			PublicKey: a.PublicKey,
			Name:      a.Name,
			Role:      a.DeviceRole.String(),
			Timestamp: a.Timestamp,
		}
		if a.HasLocation {
			lat, lon := a.Latitude, a.Longitude
			n.Latitude, n.Longitude = &lat, &lon
		}
		ev.Node = n
	}
	if gt := pkt.GroupText; gt != nil {
		ev.ChannelHash = gt.ChannelHash
		if gt.Decrypted {
			ev.Channel = gt.Channel
			ev.Sender = gt.Sender
			ev.Text = gt.Message
		}
	}
	return ev
}

// Broadcast pushes an observation to live WebSocket subscribers.
func (s *Server) Broadcast(o store.Observation) {
	ev := newLiveEvent(o.Packet, o.RawHex, o.ObserverID, o.ObserverName, o.Region,
		o.ReceivedAt.UTC().Format(time.RFC3339Nano), o.SNR, o.RSSI)
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.hub.broadcast(b)
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	h := map[string]string{"status": "ok", "version": s.version}
	if s.env != "" {
		h["environment"] = s.env
	}
	// The mesh's one radio preset, shown site-wide in place of per-node labels
	// (see store.MeshRadio). In memory, like the rest of health: no DB access.
	if r := s.store.MeshRadio(); r != "" {
		h["meshRadio"] = r
	}
	// The admin's seasonal-theme switch (store.Season); absent = follow dates.
	if v := s.store.Season(); v != store.SeasonAuto {
		h["season"] = v
	}
	// The emergency-channel switch (store.EmergencyEnabled); absent = off.
	if s.store.EmergencyEnabled() {
		h["emergency"] = store.SOSChannel
	}
	// Ridgeline's #sos integration has ended (store.SOSRetireAt).
	if store.SOSRetired(time.Now()) {
		h["sosRetired"] = "1"
	}
	writeJSON(w, h)
}

func (s *Server) stats(w http.ResponseWriter, _ *http.Request) {
	st, err := s.store.Stats()
	if err != nil {
		s.fail(w, err)
		return
	}
	st.RetentionDays = s.retentionDays
	writeJSON(w, st)
}

// SetRetentionDays records how many days of observations the daemon keeps.
func (s *Server) SetRetentionDays(days int) { s.retentionDays = days }

// nodeWithLiveness augments a stored node with its recent relay activity so the
// UI can compute a true "alive in the mesh" status (advert recency OR traffic).
type nodeWithLiveness struct {
	store.Node
	LastRelayed  string `json:"lastRelayed,omitempty"`
	RelayCount1h int    `json:"relayCount1h,omitempty"`
	// Claimed reports that the node has a verified owner (public "claimed" badge).
	Claimed bool `json:"claimed,omitempty"`
	// Clock health, so the nodes list can flag a wrong clock without fetching
	// each node's detail. See analytics.NodeDetail for the derivation.
	ClockDriftSec *float64 `json:"clockDriftSec,omitempty"`
	ClockUnset    bool     `json:"clockUnset,omitempty"`
	// Unscoped flood relays — a repeater base-config problem. See
	// analytics.NodeDetail.UnscopedRelayCount.
	UnscopedRelayCount int `json:"unscopedRelayCount,omitempty"`
	// ObserverID is set when this node also runs an observer, so the list can
	// badge it and the node page can link to the observer's page.
	ObserverID string `json:"observerId,omitempty"`
	// LastObserved is that observer's last packet or live status. An observer
	// feeding the system is on the air, so status counts it like an advert.
	LastObserved string `json:"lastObserved,omitempty"`
}

// nodeObserver is the observer running on a node: its id and last report.
type nodeObserver struct {
	ID       string
	LastSeen string
}

// observersByNode maps a node's upper-cased public key to the observer running
// on it. An observer's id IS its node's public key, so this is a key match; the
// map exists only to normalise case. Small (one row per observer).
func (s *Server) observersByNode() (map[string]nodeObserver, error) {
	seen, err := s.store.ObserverLastSeen()
	if err != nil {
		return nil, err
	}
	out := make(map[string]nodeObserver, len(seen))
	for id, at := range seen {
		out[strings.ToUpper(id)] = nodeObserver{ID: id, LastSeen: at}
	}
	return out, nil
}

// activeNodes drops owner-retired nodes from a listing.
func activeNodes(in []store.Node) []store.Node {
	out := in[:0:0]
	for _, n := range in {
		if n.RetiredAt == "" {
			out = append(out, n)
		}
	}
	return out
}

func (s *Server) nodes(w http.ResponseWriter, _ *http.Request) {
	nodes, err := s.cachedNodes()
	if err != nil {
		s.fail(w, err)
		return
	}
	// Retired nodes are withdrawn from the public list by their owner. The store
	// still returns them (retention and hop resolution need the full set), so the
	// filter lives here at the API boundary.
	nodes = activeNodes(nodes)
	var live map[string]analytics.LiveSignal
	if s.analytics != nil {
		live = s.analytics.Liveness()
	}
	claimed, err := s.store.ClaimedNodeKeys()
	if err != nil {
		s.fail(w, err)
		return
	}
	observers, err := s.observersByNode()
	if err != nil {
		s.fail(w, err)
		return
	}
	out := make([]nodeWithLiveness, 0, len(nodes))
	for _, n := range nodes {
		if s.store.IsNodeBlocked(n.PublicKey) {
			continue // quarantined injected node — hidden from public views
		}
		nw := nodeWithLiveness{Node: n}
		if sig, ok := live[n.PublicKey]; ok {
			nw.LastRelayed = sig.LastRelayed
			nw.RelayCount1h = sig.RelayCount1h
			nw.ClockDriftSec = sig.ClockDriftSec
			nw.ClockUnset = sig.ClockUnset
			nw.UnscopedRelayCount = sig.UnscopedRelayCount
		}
		nw.Claimed = claimed[strings.ToUpper(n.PublicKey)]
		if o, ok := observers[strings.ToUpper(n.PublicKey)]; ok {
			nw.ObserverID, nw.LastObserved = o.ID, o.LastSeen
		}
		out = append(out, nw)
	}
	writeJSON(w, out)
}

// nodeDetail returns one node's row plus its computed analytics snapshot.
func (s *Server) nodeDetail(w http.ResponseWriter, r *http.Request) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	if s.store.IsNodeBlocked(pubkey) {
		// Quarantined — return a marker (not the node) so the UI can show a
		// "suspected bridge" notice instead of node detail.
		writeJSON(w, struct {
			Quarantined bool              `json:"quarantined"`
			Block       *store.BlockEntry `json:"block,omitempty"`
		}{Quarantined: true, Block: s.store.NodeBlock(pubkey)})
		return
	}
	nodes, err := s.cachedNodes()
	if err != nil {
		s.fail(w, err)
		return
	}
	var node *store.Node
	for i := range nodes {
		if strings.ToUpper(nodes[i].PublicKey) == pubkey {
			node = &nodes[i]
			break
		}
	}
	resp := struct {
		Node        *store.Node           `json:"node"`
		Detail      *analytics.NodeDetail `json:"detail"`
		GeneratedAt string                `json:"generatedAt,omitempty"`
		// ObserverID / LastObserved: this node also runs an observer (see
		// nodeWithLiveness).
		ObserverID   string `json:"observerId,omitempty"`
		LastObserved string `json:"lastObserved,omitempty"`
		// RFNeighbors: published zero-hop neighbour tables (see neighbors.go).
		RFNeighbors *RFNeighbors `json:"rfNeighbors,omitempty"`
		// Repeating: this node's adverts being re-sent with identical bytes in
		// the last 24 h — a stuck node, usually a reboot loop.
		Repeating []analytics.Repeat `json:"repeating,omitempty"`
	}{Node: node}
	if node != nil {
		if obs, err := s.observersByNode(); err == nil {
			if o, ok := obs[strings.ToUpper(node.PublicKey)]; ok {
				resp.ObserverID, resp.LastObserved = o.ID, o.LastSeen
			}
		}
		resp.RFNeighbors = s.rfNeighbors(node.PublicKey, nodes)
		resp.Repeating = s.nodeRepeats(node.PublicKey)
	}
	if s.analytics != nil && node != nil {
		d, gen := s.analytics.Get(node.PublicKey)
		resp.Detail = d
		if !gen.IsZero() {
			resp.GeneratedAt = gen.UTC().Format(time.RFC3339)
		}
		// NO FALLBACK TO "the radio of whoever heard this node". It used to fill
		// an empty value with the most common config among the observers that
		// heard the node at ANY hop count, which is the same unfounded claim
		// ingest stopped making in v0.15.1 — a relayed copy says nothing about
		// the sender's PHY. It also silently undid annotateBridgeSegments, which
		// blanks a far-side node's radio precisely because it describes a
		// listener on the near side: the page ended up printing that listener's
		// frequency directly under a callout explaining that the far side's
		// frequency cannot be measured from here.
		//
		// An empty radio now means what it says: nothing has heard this node
		// directly, so its PHY is unknown. It fills in on the node's next
		// zero-hop advert.
	}
	writeJSON(w, resp)
}

// knownNode answers 404 for a pubkey with no node row, before any scan. The
// per-node scans cost the same for a key that matches nothing, so without this
// an arbitrary pubkey bought a full window scan that no cache entry absorbs.
func (s *Server) knownNode(w http.ResponseWriter, pubkey string) bool {
	known, err := s.store.NodeExists(pubkey)
	if err != nil {
		s.fail(w, err)
		return false
	}
	if !known {
		writeErr(w, http.StatusNotFound, "unknown node")
		return false
	}
	return true
}

// nodeHistory returns a node's stored observations over an arbitrary time range
// (its own adverts + packets it relayed), newest first. Unlike nodeDetail's
// fixed-window analytics snapshot, this queries the database on demand.
func (s *Server) nodeHistory(w http.ResponseWriter, r *http.Request) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	sinceSec := snapUp(queryInt(r, "since", 86400, 1, 7*86400), 3600, 6*3600, 86400, 3*86400, 7*86400)
	limit := snapUp(queryInt(r, "limit", 200, 1, 1000), 100, 200, 300, 500, 1000)
	if !s.knownNode(w, pubkey) {
		return
	}
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)

	body, err := s.nodeCache.get(fmt.Sprintf("history|%s|%d|%d", pubkey, sinceSec, limit), nodeHistoryTTL, func() (any, error) {
		nodes, err := s.store.ListNodes()
		if err != nil {
			return nil, err
		}
		return analytics.NodeHistory(s.store, nodes, pubkey, cutoff, 0, limit)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

// nodeObservers returns, per observer, the reception of a node's adverts over a
// selectable time range (default 3 days). Computed on demand — the fixed-window
// snapshot's "Heard by" list only spans a few hours, which rarely catches a
// node's ~30h advert cadence, so the detail page lets the user widen the range.
func (s *Server) nodeObservers(w http.ResponseWriter, r *http.Request) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	sinceSec := snapUp(queryInt(r, "since", 3*86400, 1, 7*86400), 3600, 6*3600, 86400, 3*86400, 7*86400)
	now := time.Now()
	if !s.knownNode(w, pubkey) {
		return
	}

	// Answered from memory when the activity index covers the window (it holds
	// 7 days); the scan below remains for anything it can't answer.
	if s.activity != nil {
		if names, err := s.store.ObserverNames(); err == nil {
			if obs, ok := s.activity.HeardBy(pubkey, now.Add(-time.Duration(sinceSec)*time.Second), now, names); ok {
				writeJSON(w, obs)
				return
			}
		}
	}

	cutoff := now.Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)
	body, err := s.nodeCache.get(fmt.Sprintf("observers|%s|%d", pubkey, sinceSec), nodeObserversTTL, func() (any, error) {
		nodes, err := s.store.ListNodes()
		if err != nil {
			return nil, err
		}
		return analytics.NodeObservers(s.store, nodes, pubkey, cutoff, 0)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

// nodeHeatmap returns a node's weekday×hour activity grid over the last `days`.
func (s *Server) nodeHeatmap(w http.ResponseWriter, r *http.Request) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	days := snapUp(queryInt(r, "days", 7, 1, 30), 1, 7, 14, 30)
	if !s.knownNode(w, pubkey) {
		return
	}
	if s.activity != nil {
		if grid, ok := s.activity.Heatmap(pubkey, days, time.Now()); ok {
			writeJSON(w, grid)
			return
		}
	}
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	body, err := s.nodeCache.get(fmt.Sprintf("heatmap|%s|%d", pubkey, days), nodeHeatmapTTL, func() (any, error) {
		nodes, err := s.store.ListNodes()
		if err != nil {
			return nil, err
		}
		return analytics.NodeHeatmap(s.store, nodes, pubkey, cutoff, 0, days)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

// How long the expensive per-node responses are reused. The heatmap is a 7-day
// weekday×hour grid, so minutes of staleness change nothing visible; observers
// and history are the "last N hours" lists, kept fresher.
const (
	nodeHeatmapTTL   = 5 * time.Minute
	nodeObserversTTL = time.Minute
	nodeHistoryTTL   = time.Minute
	// Matches the pages' own 30s poll: one scan per window for everyone.
	meshAnalyticsTTL = 30 * time.Second
	// Windows over 6h (the 24h view).
	meshAnalyticsLongTTL = 2 * time.Minute
	// The observer page polls every 15 s.
	observerAnalyticsTTL = 30 * time.Second
)

// meshAnalytics returns a mesh-wide aggregate (traffic mix, link/RF health,
// channel utilisation, busiest relays) over a selectable window. Computed on
// demand from stored raw_hex, like nodeHistory.
func (s *Server) meshAnalytics(w http.ResponseWriter, r *http.Request) {
	sinceSec := snapUp(queryInt(r, "since", 6*3600, 1, 24*3600), 3600, 6*3600, 24*3600)
	bucketMin := snapUp(queryInt(r, "bucket", 10, 1, 1440), 1, 2, 5, 10, 15, 30, 60, 1440)
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)

	// Polled every 30s by every open Overview (the landing page's activity
	// widget), Topology and Analytics tab — 0.6s of scanning each at the
	// default 6h window, 2.2s at 24h. Shared, so all viewers cost one scan.
	// A full day (~280k receptions) takes seconds to decode, and its 30-min
	// bars barely move in 30 s — refresh the long windows less often.
	ttl := meshAnalyticsTTL
	if sinceSec > 6*3600 {
		ttl = meshAnalyticsLongTTL
	}
	body, err := s.nodeCache.get(fmt.Sprintf("mesh|%d|%d", sinceSec, bucketMin), ttl, func() (any, error) {
		nodes, err := s.store.ListNodes()
		if err != nil {
			return nil, err
		}
		return analytics.MeshSummary(s.store, nodes, cutoff, 0, analytics.DefaultRadio(), bucketMin)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

func (s *Server) observers(w http.ResponseWriter, _ *http.Request) {
	obs, err := s.store.ListObservers()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, obs)
}

// observerAnalytics returns one observer's feed metrics (throughput, payload mix,
// SNR, RF neighbours, clock skew) over the last `since` seconds. On demand.
func (s *Server) observerAnalytics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sinceSec := snapUp(queryInt(r, "since", 24*3600, 1, 7*86400), 3600, 6*3600, 86400, 3*86400, 7*86400)
	if known, err := s.store.ObserverExists(id); err != nil {
		s.fail(w, err)
		return
	} else if !known {
		writeErr(w, http.StatusNotFound, "unknown observer")
		return
	}
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)
	// The observer page polls this every 15 s; share one computation per 30 s.
	body, err := s.nodeCache.get(fmt.Sprintf("observer|%s|%d", id, sinceSec), observerAnalyticsTTL, func() (any, error) {
		nodes, err := s.store.ListNodes()
		if err != nil {
			return nil, err
		}
		return analytics.ObserverSummary(s.store, nodes, id, cutoff, 0)
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

// observerTelemetry returns an observer's device-telemetry time series (battery,
// noise floor, airtime, errors) plus a derived health summary (battery/noise
// trends, reboot count) over the last `since` seconds.
func (s *Server) observerTelemetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sinceSec := queryInt(r, "since", 24*3600, 1, 7*86400)
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)
	points, err := s.store.ObserverTelemetry(id, cutoff, 0)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, analytics.ObserverTelemetryReport{
		ID:      id,
		Points:  points,
		Summary: analytics.SummarizeTelemetry(points),
	})
}

func (s *Server) observations(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 100, 1, 500)
	obs, err := s.store.RecentObservations(limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, obs)
}

// packet returns every observation of ONE transmission (by message hash) in the
// same live-event shape as /api/recent, so a shared link can re-open that exact
// packet in the feed modal. Public — the feed is public. Empty array if the hash
// is unknown or has aged out of storage.
func (s *Server) packet(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	raws, err := s.store.RawByHash(hash)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Observations store the observer's stable id; resolve labels once per request.
	obsNames, _ := s.store.ObserverNames()
	out := make([]LiveEvent, 0, len(raws))
	for _, ro := range raws {
		pkt, err := meshcore.DecodeHex(ro.RawHex)
		if err != nil || pkt == nil {
			continue
		}
		if s.store.ShouldDrop(pkt, ro.ObserverID) {
			continue // keep quarantined traffic hidden here too
		}
		out = append(out, newLiveEvent(pkt, ro.RawHex, ro.ObserverID, obsNames[ro.ObserverID], ro.Region, ro.ReceivedAt, ro.SNR, ro.RSSI))
	}
	writeJSON(w, out)
}

// recent returns the last `since` seconds (default 1h, max 6h) of observations
// re-decoded into the same shape as live WebSocket events, newest first, so the
// feed can render history identically without waiting for fresh packets.
func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	sinceSec := queryInt(r, "since", 3600, 1, 6*3600)
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)

	raws, err := s.store.RecentRaw(cutoff, 3000)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Observations store the observer's stable id; resolve labels once per request.
	obsNames, _ := s.store.ObserverNames()

	out := make([]LiveEvent, 0, len(raws))
	for _, ro := range raws {
		pkt, err := meshcore.DecodeHex(ro.RawHex)
		if err != nil || pkt == nil {
			continue
		}
		// Hide quarantined traffic from feed history too (live WS is already
		// clean — blocked packets are dropped at ingest before broadcast).
		if s.store.ShouldDrop(pkt, ro.ObserverID) {
			continue
		}
		out = append(out, newLiveEvent(pkt, ro.RawHex, ro.ObserverID, obsNames[ro.ObserverID], ro.Region, ro.ReceivedAt, ro.SNR, ro.RSSI))
	}
	writeJSON(w, out)
}

// channelsRecent returns channel (GroupText) message history in the live-event
// shape, newest first, over the last `since` seconds (default & max 24h). Unlike
// /api/recent it filters to GroupText and returns one row per distinct message
// (collapsing observer copies), so the chat reader can show a full day of
// messages without the all-traffic row cap truncating history to ~30 minutes.
func (s *Server) channelsRecent(w http.ResponseWriter, r *http.Request) {
	sinceSec := queryInt(r, "since", 24*3600, 1, 24*3600)
	// Shared and briefly reused: every caller (overview widget, /channels,
	// /m/channels) asks for the same 24h window, and one run holds the single
	// DB connection for ~0.7s plus ~1s of decoding (prod, 2026-11-20: 153k
	// GroupText observation rows a day). Clients merge the live feed on top,
	// so a few seconds of staleness is invisible.
	body, err := s.nodeCache.get(fmt.Sprintf("channels-recent|%d", sinceSec), channelsRecentTTL, func() (any, error) {
		cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339Nano)
		raws, err := s.store.RecentGroupText(cutoff, 10000)
		if err != nil {
			return nil, err
		}
		// Observations store the observer's stable id; resolve labels once per run.
		obsNames, _ := s.store.ObserverNames()
		out := make([]LiveEvent, 0, len(raws))
		for _, ro := range raws {
			pkt, err := meshcore.DecodeHex(ro.RawHex)
			if err != nil || pkt == nil {
				continue
			}
			if s.store.ShouldDrop(pkt, ro.ObserverID) {
				continue
			}
			out = append(out, newLiveEvent(pkt, ro.RawHex, ro.ObserverID, obsNames[ro.ObserverID], ro.Region, ro.ReceivedAt, ro.SNR, ro.RSSI))
		}
		return out, nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeCachedJSON(w, body)
}

// channelsRecentTTL bounds how stale shared channel history may be.
const channelsRecentTTL = 15 * time.Second

// Live-feed WebSocket limits. Clients never send anything meaningful (the
// reader only detects close), so inbound messages are capped tiny; pings with
// a pong deadline drop dead or stalled peers; maxLiveClients and
// maxLiveClientsPerIP bound the hub, per visitor as clientIP sees them.
const (
	liveReadLimit  = 512
	livePongWait   = 60 * time.Second
	livePingEvery  = 25 * time.Second
	liveWriteWait  = 10 * time.Second
	maxLiveClients = 1000
	// maxLiveClientsPerIP leaves room for a household or office behind one
	// address with many tabs, while keeping one client from taking the pool.
	maxLiveClientsPerIP = 20
)

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !s.hub.reserve(ip, maxLiveClients, maxLiveClientsPerIP) {
		writeErr(w, http.StatusServiceUnavailable, "too many live connections")
		return
	}
	defer s.hub.release(ip)
	conn, err := s.up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(liveReadLimit)
	conn.SetReadDeadline(time.Now().Add(livePongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(livePongWait))
	})
	ch := s.hub.add(conn)
	defer s.hub.remove(conn)

	// Reader pump: discard input, detect close (or an oversized message, or a
	// missed pong, which ends the read with an error). gone ends the writer at
	// once, so a departed client's slot is freed without waiting for a write.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				conn.Close()
				return
			}
		}
	}()

	ping := time.NewTicker(livePingEvery)
	defer ping.Stop()
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(liveWriteWait))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-gone:
			return
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(liveWriteWait)); err != nil {
				return
			}
		}
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("api error", "err", err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	json.NewEncoder(w).Encode(map[string]string{"error": "internal error"})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// queryInt reads an integer query parameter, falling back to def when absent or
// unparseable, then clamps the result to [min, max].
// snapUp returns the smallest preset >= v, or the largest preset if v exceeds
// them all. Public scan endpoints key their shared cache on these parameters,
// so a free integer would give every caller a fresh, uncached scan; snapping to
// the UI's presets keeps the key space to a handful of values.
func snapUp(v int, presets ...int) int {
	for _, p := range presets {
		if v <= p {
			return p
		}
	}
	return presets[len(presets)-1]
}

func queryInt(r *http.Request, key string, def, min, max int) int {
	v := def
	if s := r.URL.Query().Get(key); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			v = n
		}
	}
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return v
}

// SetActivityIndex lets node heatmaps be answered from memory.
func (s *Server) SetActivityIndex(a *analytics.ActivityIndex) { s.activity = a }
