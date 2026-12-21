package api

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jjkroell/ridgeline/internal/auth"
	"github.com/jjkroell/ridgeline/internal/store"
)

// MQTTAuthConfig configures the endpoints the JWT broker calls to authenticate
// observers. Disabled (and every endpoint 404s) until Audience is set.
type MQTTAuthConfig struct {
	// Audience is the value observers must carry in their token's "aud" claim —
	// the hostname they were told to use via `set mqttN.audience`. A token minted
	// for another broker is refused, so this must match exactly.
	Audience string
	// ExtraAudiences are further hostnames the same broker is reachable under
	// (e.g. a new domain during a move). A token for any of them is accepted;
	// Audience stays the one advertised to new observers.
	ExtraAudiences []string
	// ConsumerUsername is ridgelined's own ingest client. It is not an observer:
	// it holds no node key, subscribes rather than publishes, and so is checked
	// by password and granted superuser instead of going through token
	// verification. Empty disables the account entirely.
	ConsumerUsername string
	ConsumerPassword string
	// Subscribers are read-only downstream consumers of the raw packet stream:
	// password accounts, like the ingest consumer, but deliberately NOT
	// superusers, so every topic they touch goes through the ACL check.
	Subscribers []MQTTSubscriber
	// Publishers are write-only device accounts (password, not token) scoped to
	// topics outside the observer feed. See auth.AuthorizePublisherTopic.
	Publishers []MQTTPublisher
}

// MQTTSubscriber is one read-only downstream consumer, with the subscription
// filters it is scoped to.
type MQTTSubscriber struct {
	Username string
	Password string
	Topics   []string
}

// MQTTPublisher is one write-only device account and the topic filters it may
// publish inside.
type MQTTPublisher struct {
	Username string
	Password string
	Topics   []string
}

// Enabled reports whether observer token auth is configured.
func (c MQTTAuthConfig) Enabled() bool { return c.Audience != "" }

// audiences is every audience a token may carry: the primary plus the extras.
func (c MQTTAuthConfig) audiences() []string {
	return append([]string{c.Audience}, c.ExtraAudiences...)
}

// mosquitto-go-auth's ACL access levels, from mosquitto's plugin header. Only
// WRITE matters to us: observers publish and never read.
const (
	mosqACLRead      = 1
	mosqACLWrite     = 2
	mosqACLSubscribe = 4
)

// mqttAuthReply is mosquitto-go-auth's json response mode: a 2XX status plus
// {Ok, Error}. Both must be satisfied, so a denial is a 200 with Ok=false —
// that way the reason reaches the broker log instead of being flattened into a
// bare status code.
type mqttAuthReply struct {
	Ok    bool   `json:"Ok"`
	Error string `json:"Error,omitempty"`
}

// observerSeen records an account that has authenticated since this process
// started — an observer keyed by public key, or a downstream subscriber keyed
// by username.
type observerSeen struct {
	PublicKey string    `json:"pubkey"`
	FirstAuth time.Time `json:"firstAuth"`
	LastAuth  time.Time `json:"lastAuth"`
	Count     int       `json:"count"`
}

// mqttAuthState tracks which observers have moved onto the authenticated broker.
// In memory by design: it answers "who has migrated so far", which is a question
// about the live transition, and it resets with the daemon rather than pretending
// to be history.
type mqttAuthState struct {
	mu   sync.Mutex
	seen map[string]*observerSeen
}

func newMQTTAuthState() *mqttAuthState {
	return &mqttAuthState{seen: make(map[string]*observerSeen)}
}

func (m *mqttAuthState) record(pubkey string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.seen[pubkey]
	if !ok {
		m.seen[pubkey] = &observerSeen{PublicKey: pubkey, FirstAuth: now, LastAuth: now, Count: 1}
		return true // first time this process has seen it
	}
	e.LastAuth = now
	e.Count++
	return false
}

// get returns the record for one key, if it has authenticated at all.
func (m *mqttAuthState) get(key string) (observerSeen, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.seen[key]
	if !ok {
		return observerSeen{}, false
	}
	return *e, true
}

func (m *mqttAuthState) list() []observerSeen {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]observerSeen, 0, len(m.seen))
	for _, e := range m.seen {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAuth.After(out[j].LastAuth) })
	return out
}

// SetMQTTAuth configures observer token authentication for the JWT broker.
func (s *Server) SetMQTTAuth(cfg MQTTAuthConfig) { s.mqttAuth = cfg }

// mqttAuthUser handles the broker's user check: is this username/password pair
// a legitimate observer (or our own ingest consumer)?
//
// SECURITY: this endpoint must not be reachable from the public internet. The
// broker reaches ridgelined directly over the compose network; the public edge
// (caddy) blocks /api/mqtt-auth/*. It is an oracle for token validity, and the
// consumer password is checked here.
func (s *Server) mqttAuthUser(w http.ResponseWriter, r *http.Request) {
	if !s.mqttAuth.Enabled() {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		ClientID string `json:"clientid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		mqttAuthDeny(w, "malformed request")
		return
	}

	// ridgelined's own ingest client, which has no node identity to prove.
	if s.isMQTTConsumer(req.Username, req.Password) {
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	// A read-only downstream consumer, likewise identified by password alone.
	// Checked before the observer path so a subscriber never has to look like
	// one; config.Load refuses a subscriber named v1_* precisely so this
	// ordering cannot shadow a real observer identity.
	if sub, ok := s.mqttSubscriber(req.Username, req.Password); ok {
		if first := s.mqttSubSeen.record(sub.Username, time.Now()); first {
			s.log.Info("mqtt subscriber connected", "username", sub.Username,
				"clientid", req.ClientID, "topics", strings.Join(sub.Topics, ","))
		}
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	// A write-only device. Same reasoning as subscribers: password only, and
	// config.Load keeps its name out of the observer and subscriber namespaces.
	if pub, ok := s.mqttPublisher(req.Username, req.Password); ok {
		if first := s.mqttPubSeen.record(pub.Username, time.Now()); first {
			s.log.Info("mqtt publisher connected", "username", pub.Username,
				"clientid", req.ClientID, "topics", strings.Join(pub.Topics, ","))
		}
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	if !strings.HasPrefix(strings.ToLower(req.Username), strings.ToLower(auth.ObserverUsernamePrefix)) {
		// Log the username here too. A client whose username is simply shaped
		// differently -- a non-MeshCore observer implementation, say -- is
		// indistinguishable from silence if this path stays quiet, and the
		// broker only reports the bare reason without saying who sent it.
		s.log.Info("mqtt auth rejected: username is not an observer identity",
			"username", req.Username, "clientid", req.ClientID,
			"want_prefix", auth.ObserverUsernamePrefix)
		mqttAuthDeny(w, "unknown account")
		return
	}

	claims, err := auth.VerifyObserverTokenFor(req.Username, req.Password, s.mqttAuth.audiences(), time.Now())
	if err != nil {
		// Logged at info, not warn: during the migration a failure here is far
		// more likely to be a misconfigured node than an attack, and this fires
		// on every reconnect attempt.
		s.log.Info("mqtt auth rejected", "username", req.Username, "clientid", req.ClientID, "err", err)
		mqttAuthDeny(w, err.Error())
		return
	}

	if first := s.mqttAuthSeen.record(claims.PublicKey, time.Now()); first {
		s.log.Info("mqtt observer authenticated for the first time",
			"pubkey", claims.PublicKey, "owner", claims.Owner, "client", claims.Client)
	}
	// Persist it too, so "which observers have migrated?" survives a restart and
	// can be shown on the observer itself rather than only in this process's
	// memory. Throttled and a no-op for an observer with no row yet.
	s.store.RecordObserverJWTAuth(claims.PublicKey)
	writeJSON(w, mqttAuthReply{Ok: true})
}

// mqttAuthSuperuser grants the ingest consumer a blanket pass so it can
// subscribe across every observer's topics. Observers are never superusers, and
// neither are downstream subscribers: superuser bypasses the ACL check
// entirely, which is the only thing standing between a subscriber and
// publishing forged packets under someone else's identity.
func (s *Server) mqttAuthSuperuser(w http.ResponseWriter, r *http.Request) {
	if !s.mqttAuth.Enabled() {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Username string `json:"username"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		mqttAuthDeny(w, "malformed request")
		return
	}
	// Username-only request: the password was already checked at the user stage,
	// so matching the configured consumer name is what identifies it here.
	if s.mqttAuth.ConsumerUsername != "" && req.Username == s.mqttAuth.ConsumerUsername {
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}
	writeJSON(w, mqttAuthReply{Ok: false})
}

// mqttAuthACL binds an authenticated observer to its own topic subtree. Without
// this, any node holding a valid token of its own could publish under another
// observer's public key.
func (s *Server) mqttAuthACL(w http.ResponseWriter, r *http.Request) {
	if !s.mqttAuth.Enabled() {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Username string `json:"username"`
		ClientID string `json:"clientid"`
		Topic    string `json:"topic"`
		Acc      int    `json:"acc"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		mqttAuthDeny(w, "malformed request")
		return
	}

	if s.mqttAuth.ConsumerUsername != "" && req.Username == s.mqttAuth.ConsumerUsername {
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	write := req.Acc == mosqACLWrite

	// Downstream subscribers are scoped to their configured filters and refused
	// write. Matched by username only: the password was checked at the user
	// stage, and this handler is never given one.
	if sub, ok := s.mqttSubscriberByName(req.Username); ok {
		if !auth.AuthorizeSubscriberTopic(sub.Topics, req.Topic, write) {
			s.log.Info("mqtt acl denied for subscriber", "username", req.Username,
				"topic", req.Topic, "acc", req.Acc, "allowed", strings.Join(sub.Topics, ","))
			mqttAuthDeny(w, "topic is outside this subscriber's scope")
			return
		}
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	// Write-only devices: publish inside their own filters, never the observer
	// feed, never read.
	if pub, ok := s.mqttPublisherByName(req.Username); ok {
		if !auth.AuthorizePublisherTopic(pub.Topics, req.Topic, write) {
			s.log.Info("mqtt acl denied for publisher", "username", req.Username,
				"topic", req.Topic, "acc", req.Acc, "allowed", strings.Join(pub.Topics, ","))
			mqttAuthDeny(w, "topic is outside this publisher's scope")
			return
		}
		writeJSON(w, mqttAuthReply{Ok: true})
		return
	}

	// The username was proven to match the token's key at the user stage, so it
	// is the identity to bind against here.
	pubkey := strings.ToUpper(strings.TrimPrefix(
		strings.ToUpper(req.Username), strings.ToUpper(auth.ObserverUsernamePrefix)))

	if !auth.AuthorizeObserverTopic(pubkey, req.Topic, write) {
		s.log.Info("mqtt acl denied", "username", req.Username, "topic", req.Topic, "acc", req.Acc)
		mqttAuthDeny(w, "topic does not belong to this observer")
		return
	}
	writeJSON(w, mqttAuthReply{Ok: true})
}

// adminMQTTAuth reports which observers have authenticated against the JWT
// broker since this process started — the migration progress readout.
func (s *Server) adminMQTTAuth(w http.ResponseWriter, _ *http.Request, _ store.User) {
	// Subscribers are listed from config, not from who has connected, so a
	// provisioned-but-idle consumer is visible as such. Passwords never appear.
	subs := make([]map[string]any, 0, len(s.mqttAuth.Subscribers))
	for _, sub := range s.mqttAuth.Subscribers {
		row := map[string]any{"username": sub.Username, "topics": sub.Topics, "connected": false}
		if seen, ok := s.mqttSubSeen.get(sub.Username); ok {
			row["connected"] = true
			row["firstAuth"] = seen.FirstAuth
			row["lastAuth"] = seen.LastAuth
			row["count"] = seen.Count
		}
		subs = append(subs, row)
	}
	pubs := make([]map[string]any, 0, len(s.mqttAuth.Publishers))
	for _, pub := range s.mqttAuth.Publishers {
		row := map[string]any{"username": pub.Username, "topics": pub.Topics, "connected": false}
		if seen, ok := s.mqttPubSeen.get(pub.Username); ok {
			row["connected"] = true
			row["firstAuth"] = seen.FirstAuth
			row["lastAuth"] = seen.LastAuth
			row["count"] = seen.Count
		}
		pubs = append(pubs, row)
	}
	writeJSON(w, map[string]any{
		"enabled":        s.mqttAuth.Enabled(),
		"audience":       s.mqttAuth.Audience,
		"extraAudiences": s.mqttAuth.ExtraAudiences,
		"observers":      s.mqttAuthSeen.list(),
		"subscribers":    subs,
		"publishers":     pubs,
	})
}

func (s *Server) isMQTTConsumer(user, pass string) bool {
	if s.mqttAuth.ConsumerUsername == "" || s.mqttAuth.ConsumerPassword == "" {
		return false
	}
	// Constant-time on both: the username is as much a secret as the password
	// for a machine account nobody types.
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(s.mqttAuth.ConsumerUsername)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(s.mqttAuth.ConsumerPassword)) == 1
	return userOK && passOK
}

// mqttSubscriber matches a username/password pair against the configured
// read-only consumers. Every entry is compared even after a hit so the work does
// not depend on which account was named.
func (s *Server) mqttSubscriber(user, pass string) (MQTTSubscriber, bool) {
	var match MQTTSubscriber
	found := false
	for _, sub := range s.mqttAuth.Subscribers {
		if sub.Username == "" || sub.Password == "" {
			continue
		}
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(sub.Username)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(sub.Password)) == 1
		if userOK && passOK && !found {
			match, found = sub, true
		}
	}
	return match, found
}

// mqttSubscriberByName looks a subscriber up for the ACL stage, which receives
// no password. Authentication already happened at the user stage; a name that
// never authenticated cannot reach here with a connection open.
func (s *Server) mqttSubscriberByName(user string) (MQTTSubscriber, bool) {
	for _, sub := range s.mqttAuth.Subscribers {
		if sub.Username != "" && sub.Username == user {
			return sub, true
		}
	}
	return MQTTSubscriber{}, false
}

// mqttPublisher matches a username/password pair against the configured
// write-only device accounts, comparing every entry like mqttSubscriber does.
func (s *Server) mqttPublisher(user, pass string) (MQTTPublisher, bool) {
	var match MQTTPublisher
	found := false
	for _, pub := range s.mqttAuth.Publishers {
		if pub.Username == "" || pub.Password == "" {
			continue
		}
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(pub.Username)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(pub.Password)) == 1
		if userOK && passOK && !found {
			match, found = pub, true
		}
	}
	return match, found
}

// mqttPublisherByName looks a publisher up for the ACL stage, which receives no
// password.
func (s *Server) mqttPublisherByName(user string) (MQTTPublisher, bool) {
	for _, pub := range s.mqttAuth.Publishers {
		if pub.Username != "" && pub.Username == user {
			return pub, true
		}
	}
	return MQTTPublisher{}, false
}

func mqttAuthDeny(w http.ResponseWriter, reason string) {
	writeJSON(w, mqttAuthReply{Ok: false, Error: reason})
}
