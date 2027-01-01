// Command ridgelined is the Ridgeline daemon: it ingests MeshCore packets
// from MQTT, decodes them into SQLite, and serves the REST API, WebSocket
// live feed, and the built web UI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/api"
	"github.com/jjkroell/ridgeline/internal/config"
	"github.com/jjkroell/ridgeline/internal/firmware"
	"github.com/jjkroell/ridgeline/internal/github"
	"github.com/jjkroell/ridgeline/internal/ingest"
	"github.com/jjkroell/ridgeline/internal/mail"
	"github.com/jjkroell/ridgeline/internal/metrics"
	"github.com/jjkroell/ridgeline/internal/store"
)

var version = "dev" // set via -ldflags at build time

func main() {
	configPath := flag.String("config", "config.json", "path to config file")
	showVersion := flag.Bool("version", false, "print version and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe the local /api/health endpoint and exit 0 if healthy (for container HEALTHCHECK)")
	flag.Parse()

	if *showVersion {
		fmt.Println("ridgelined", version)
		return
	}
	if *healthcheck {
		os.Exit(healthProbe(*configPath))
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log, *configPath, configFlagGiven()); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// healthProbe hits the daemon's own /api/health and returns a process exit code
// (0 = healthy, 1 = not). It's what the container HEALTHCHECK runs: the distroless
// runtime image has no shell or curl, so the binary probes itself. The port comes
// from the config's listenAddr (defaulting to 8080), dialed on loopback.
func healthProbe(configPath string) int {
	port := "8080"
	if cfg, err := config.Load(configPath); err == nil && cfg.ListenAddr != "" {
		if _, p, err := net.SplitHostPort(cfg.ListenAddr); err == nil && p != "" {
			port = p
		}
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/api/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: unhealthy status", resp.StatusCode)
		return 1
	}
	return 0
}

// configFlagGiven reports whether -config was passed on the command line, as
// opposed to the flag sitting at its default. A path someone typed is a path
// they expect to be read, so a missing one is their mistake rather than the
// absent-config case that defaults exist to cover.
func configFlagGiven() bool {
	given := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			given = true
		}
	})
	return given
}

// fatalConfigError reports whether a config load failure must stop the daemon
// rather than fall back to defaults. Only a genuinely absent file, not asked
// for by name, is recoverable.
func fatalConfigError(err error, configRequired bool) bool {
	return configRequired || !errors.Is(err, fs.ErrNotExist)
}

func run(log *slog.Logger, configPath string, configRequired bool) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		// Falling back to defaults is only ever safe when there is no config at
		// all — running from a checkout with nothing set up. A file that exists
		// but does not load is a different thing entirely: the defaults name a
		// different database and a different broker, so the daemon would come up
		// healthy, ingest nothing, and write to the wrong file, announcing it at
		// WARN where nobody is looking. That happened on prod: an empty password
		// in one subscriber entry swapped in dbPath "ridgeline.db" and broker
		// tcp://localhost:1883, and the only symptom was a crash loop whose
		// error named the database, not the config.
		//
		// A config the operator explicitly asked for counts as present even when
		// it is missing, so a typo in -config stops rather than silently
		// substituting a stand-in deployment.
		if fatalConfigError(err, configRequired) {
			return fmt.Errorf("refusing to start on defaults: %w", err)
		}
		log.Warn("no config file; using defaults", "path", configPath, "reason", err)
		cfg = config.Default()
	}
	log.Info("ridgelined starting", "version", version, "db", cfg.DBPath, "broker", cfg.MQTT.Broker)

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	// One-time seed of advert_tx_count (actual transmissions) from history when
	// the column was just added, before ingest starts touching it.
	if st.NeedsAdvertTxBackfill() {
		if n, txs, err := analytics.BackfillAdvertTx(st); err != nil {
			log.Warn("advert-tx backfill", "err", err)
		} else {
			log.Info("advert-tx backfill complete", "nodes", n, "transmissions", txs)
		}
	}

	// Say so when the store repaired real data on the way up. A silent fix to
	// values people have been looking at is the kind that gets rediscovered as a
	// mystery months later.
	if n := st.MisattributedRadioCleared(); n > 0 {
		log.Info("cleared radio configs a far-side receiver had written onto near-side nodes",
			"nodes", n)
	}

	// Hashtag channels: register the already-confirmed ones so their history
	// decrypts immediately, and seed any configured names as candidates to try.
	if n, err := st.LoadConfirmedChannels(); err != nil {
		log.Warn("load confirmed channels", "err", err)
	} else if n > 0 {
		log.Info("registered confirmed hashtag channels", "count", n)
	}
	// #sos is a permanent channel: always decrypted, confirmed or not, until
	// its integration ends (store.SOSRetireAt; runSOSRetirement).
	store.RegisterSOSChannel()
	for _, name := range cfg.HashtagChannels {
		if _, err := st.AddChannelCandidate(name, store.ChannelSourceConfig, nil); err != nil {
			log.Warn("seed hashtag channel candidate", "name", name, "err", err)
		}
	}
	// Brute-force wordlist pass (default on): try common names against observed
	// traffic each discovery sweep. Harvest alone is sporadic — it only finds a
	// channel when someone references it in a readable message during the window.
	if cfg.ChannelBruteForce == nil || *cfg.ChannelBruteForce {
		words := store.DefaultChannelWordlist()
		if cfg.ChannelWordlistFile != "" {
			if b, err := os.ReadFile(cfg.ChannelWordlistFile); err != nil {
				log.Warn("channel wordlist file unreadable; using built-in list", "file", cfg.ChannelWordlistFile, "err", err)
			} else {
				words = strings.Split(string(b), "\n")
				log.Info("loaded channel wordlist from file", "file", cfg.ChannelWordlistFile, "lines", len(words))
			}
		}
		st.SetChannelWordlist(words)
	}

	apiServer := api.New(st, log, version, cfg.WebDir)
	// #sos alert emails for opted-in accounts (batched; see api/sos_alerts.go).
	st.SetSOSAlertHook(apiServer.NotifySOSAlert)
	// Recording a bridge's far side should take effect at once, not at the next
	// scheduled sweep. One slot: extra requests while a sweep is pending are
	// redundant, so they are dropped rather than queued.
	segmentTrigger := make(chan struct{}, 1)
	apiServer.OnBridgeChanged = func() {
		select {
		case segmentTrigger <- struct{}{}:
		default:
		}
	}
	// A newly submitted hashtag-channel candidate should be tried promptly, not
	// at the next scheduled sweep. One slot, same as the bridge trigger.
	channelTrigger := make(chan struct{}, 1)
	apiServer.OnChannelCandidate = func() {
		select {
		case channelTrigger <- struct{}{}:
		default:
		}
	}

	apiServer.SetEnvironment(cfg.Environment)

	// Outbound transactional email (verification + note notifications). Disabled
	// gracefully when no relay is configured.
	mailer := mail.New(cfg.Email, log)
	mailer.OnResult(func(kind, to, subject string, err error) {
		if lerr := st.LogEmail(kind, to, subject, err); lerr != nil {
			log.Warn("email log", "err", lerr)
		}
	})
	apiServer.SetMailer(mailer)
	// Where the public contact form delivers. Empty leaves that endpoint
	// answering 503, which is the right default for an instance nobody has
	// pointed at a mailbox.
	apiServer.SetContactTo(cfg.Email.ContactTo)
	if err := apiServer.SetInbound(cfg.Email.InboundDomain, cfg.Email.InboundSecret); err != nil {
		log.Error("email replies to the contact inbox are off", "err", err)
	}
	// Member suggestions → GitHub issues, once an admin approves each one.
	apiServer.SetGitHub(github.New(cfg.GitHub.Token, cfg.GitHub.Repo, cfg.GitHub.APIBase), cfg.GitHub.Label)

	// Per-node analytics snapshot, recomputed periodically over a rolling window.
	engine := analytics.New(6)
	apiServer.SetAnalytics(engine)

	// Observer authentication for the JWT broker. Inert until an audience is
	// configured, so this is a no-op on deployments running only the anonymous
	// broker.
	subscribers := make([]api.MQTTSubscriber, 0, len(cfg.MQTTAuth.Subscribers))
	for _, sub := range cfg.MQTTAuth.Subscribers {
		subscribers = append(subscribers, api.MQTTSubscriber{
			Username: sub.Username,
			Password: sub.Password,
			Topics:   sub.Topics,
		})
	}
	publishers := make([]api.MQTTPublisher, 0, len(cfg.MQTTAuth.Publishers))
	for _, pub := range cfg.MQTTAuth.Publishers {
		publishers = append(publishers, api.MQTTPublisher{
			Username: pub.Username,
			Password: pub.Password,
			Topics:   pub.Topics,
		})
	}
	apiServer.SetMQTTAuth(api.MQTTAuthConfig{
		Audience:         cfg.MQTTAuth.Audience,
		ExtraAudiences:   cfg.MQTTAuth.ExtraAudiences,
		ConsumerUsername: cfg.MQTTAuth.ConsumerUsername,
		ConsumerPassword: cfg.MQTTAuth.ConsumerPassword,
		Subscribers:      subscribers,
		Publishers:       publishers,
	})
	if cfg.MQTTAuth.Audience != "" {
		log.Info("observer token auth enabled", "audience", cfg.MQTTAuth.Audience,
			"extraAudiences", cfg.MQTTAuth.ExtraAudiences, "subscribers", len(subscribers),
			"publishers", len(publishers))
	}

	// On-demand firmware builds. ridgelined owns the queue and the artifacts but
	// never compiles anything: cmd/fwagent holds the docker socket and asks for
	// work over /api/firmware/agent/*. Disabled entirely without an agent token.
	apiServer.SetNodeTelemetryToken(cfg.NodeTelemetryToken)
	if cfg.NodeTelemetryToken != "" {
		log.Info("node telemetry ingest enabled")
	}
	apiServer.SetFirmware(api.FirmwareConfig{
		AgentToken:       cfg.Firmware.AgentToken,
		ArtifactDir:      cfg.Firmware.ArtifactDir,
		SourceDir:        cfg.Firmware.SourceDir,
		ArtifactTTLHours: cfg.Firmware.ArtifactTTLHours,
		MaxQueued:        cfg.Firmware.MaxQueued,
		Tags:             cfg.Firmware.Tags,
		TagCommits:       cfg.Firmware.TagCommits,
	})
	if cfg.Firmware.AgentToken != "" {
		log.Info("firmware build service enabled", "artifactDir", cfg.Firmware.ArtifactDir)
		for _, t := range cfg.Firmware.Tags {
			if cfg.Firmware.TagCommits[t] == "" {
				log.Warn("firmware tag not pinned to a commit; builds follow wherever upstream's tag points", "tag", t, "pin", t+"@<commit>")
			}
		}
	}

	// Radio-preset guard. Installed before ingest starts so an observer on a
	// foreign preset is refused from the first packet rather than after a
	// window of its traffic has already been stored.
	st.SetAllowedRadios(cfg.ObserverRadios)
	if n := st.AllowedRadioCount(); n > 0 {
		log.Info("observer radio guard enabled", "presets", cfg.ObserverRadios)
	} else if len(cfg.ObserverRadios) > 0 {
		// Every entry failed to parse. Silently accepting that would leave the
		// guard off while the config says it is on.
		log.Warn("observer radio guard NOT enabled: no configured preset parsed",
			"observerRadios", cfg.ObserverRadios)
	}

	// One ingestor per broker, all writing to the same store (store.Record
	// serializes writes behind a mutex). During the auth migration this is how
	// the anonymous and authenticated brokers both feed one database.
	brokers := append([]config.MQTT{cfg.MQTT}, cfg.ExtraBrokers...)
	ingestors := make([]*ingest.Ingestor, 0, len(brokers))
	// Packets re-sent with identical bytes (see analytics.RepeatTracker). Fed
	// from memory as each observation is stored, so it costs no queries.
	repeats := analytics.NewRepeatTracker()
	apiServer.SetRepeatTracker(repeats)
	counts := metrics.NewCounts()
	onObservation := func(o store.Observation) {
		apiServer.Broadcast(o)
		repeats.Observe(o)
		counts.Observe(o)
	}
	for _, bcfg := range brokers {
		in := ingest.New(bcfg, st, log)
		in.OnObservation = onObservation
		ingestors = append(ingestors, in)
	}
	// Start them concurrently. Ingestor.Start waits up to 10s for a fast connect
	// before letting paho retry in the background; doing that serially would
	// multiply the delay before the HTTP server comes up by the number of
	// brokers, which is exactly what that bounded wait exists to avoid.
	for i, in := range ingestors {
		go func(in *ingest.Ingestor, bcfg config.MQTT) {
			if err := in.Start(); err != nil {
				// Don't abort the whole daemon if a broker is briefly unavailable;
				// paho retries the connection in the background.
				log.Warn("mqtt connect pending", "broker", bcfg.Broker, "err", err)
			}
		}(in, brokers[i])
	}
	defer func() {
		for _, in := range ingestors {
			in.Stop()
		}
	}()

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: apiServer.Handler()}

	go func() {
		log.Info("listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server exited", "err", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go runAnalytics(ctx, engine, st, log)
	go runHashSizeConsensus(ctx, st, log)
	go runRetention(ctx, st, log)
	go runSegmentSweep(ctx, st, log, segmentTrigger)
	go runChannelDiscovery(ctx, st, log, channelTrigger)
	go runSessionPrune(ctx, st, log)
	go runClaimPrune(ctx, st, log)
	go runObservationRecount(ctx, st, log)
	activity := analytics.NewActivityIndex(7 * 24 * time.Hour)
	apiServer.SetActivityIndex(activity)
	go runActivityIndex(ctx, st, activity, log)
	go runRepeatTracker(ctx, st, repeats, log)
	meshHealth := analytics.NewHealthMonitor()
	apiServer.SetHealthMonitor(meshHealth)
	apiServer.SetRetentionDays(cfg.ObservationRetentionDays)
	healthKick := make(chan chan struct{})
	apiServer.SetHealthKick(func() {
		done := make(chan struct{})
		select {
		case healthKick <- done:
		case <-time.After(5 * time.Second):
			return // the loop is busy; the next minute's pass picks it up
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	go runMeshHealth(ctx, st, engine, repeats, meshHealth, healthKick, log)
	if cfg.MetricsListen != "" {
		ms := &metrics.Source{Counts: counts, Ingestors: ingestors, Store: st, API: apiServer, Health: meshHealth,
			Version: version, Started: time.Now()}
		msrv := &http.Server{Addr: cfg.MetricsListen, Handler: ms, ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
		go func() {
			log.Info("metrics listening", "addr", cfg.MetricsListen)
			if err := msrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("metrics server exited", "err", err)
			}
		}()
		defer msrv.Close()
	}
	go loadSOSAlert(ctx, st, log)
	go runSOSRetirement(ctx, st, log)
	go apiServer.WatchSuggestions(ctx)
	if cfg.ObservationRetentionDays > 0 {
		go runObservationRetention(ctx, st, cfg.ObservationRetentionDays, log)
	}
	if cfg.NodeRetentionDays > 0 {
		go runNodeRetention(ctx, st, engine, cfg.NodeRetentionDays, cfg.NodeRetentionMinHopBytes, log)
	}
	if cfg.ObserverRetentionMinutes > 0 {
		go runObserverRetention(ctx, st, cfg.ObserverRetentionMinutes, log)
	}
	if cfg.ScrubArtifacts {
		go runArtifactScrub(ctx, st, log)
	}
	// Reaps expired firmware artifacts and rescues jobs an agent abandoned. Only
	// runs when the build service is configured.
	if cfg.Firmware.AgentToken != "" {
		go firmware.NewSweeper(st, log).Run(ctx)
	}

	<-ctx.Done()

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// runAnalytics recomputes the per-node analytics snapshot immediately, then
// every 90s, until ctx is cancelled.
func runAnalytics(ctx context.Context, engine *analytics.Engine, st *store.Store, log *slog.Logger) {
	recompute := func() {
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("analytics: list nodes", "err", err)
			return
		}
		if err := engine.Recompute(st, nodes); err != nil {
			log.Warn("analytics: recompute", "err", err)
		}
	}
	recompute()
	t := time.NewTicker(90 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			recompute()
		}
	}
}

// hashSizeConsensusWindow is how far back the hash-size vote looks. The vote is
// per-transmission, and nodes advert only about once a day (~30h observed), so
// the window must span several cadences to gather enough independent broadcasts
// for a confident majority — one corrupt transmission must be a clear minority.
// A week gives ~5 transmissions for a typical node while a quiet node simply
// stays untouched until it has spoken enough.
const hashSizeConsensusWindow = 7 * 24 * time.Hour

// hashSizeConsensusInterval is how often the vote re-runs. Frequent enough to
// repair a misread size promptly, cheap enough to scan the window each time.
const hashSizeConsensusInterval = 6 * time.Hour

// runHashSizeConsensus periodically repairs each node's stored hash size by
// majority vote over its recent adverts. Ingest sets hash_size only while it's
// unknown (a corrupt path-length byte can no longer flip an established size),
// but the very first advert seen for a node could itself be corrupt — so this
// pass owns corrections, voting over the window and overriding the stored value
// when a clear winner disagrees with it. Runs shortly after startup, then on a
// fixed interval.
func runHashSizeConsensus(ctx context.Context, st *store.Store, log *slog.Logger) {
	reconcile := func() {
		cutoff := time.Now().Add(-hashSizeConsensusWindow).UTC().Format(time.RFC3339Nano)
		consensus, err := analytics.ConsensusHashSizes(st, cutoff)
		if err != nil {
			log.Warn("hash-size consensus: compute", "err", err)
			return
		}
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("hash-size consensus: list nodes", "err", err)
			return
		}
		current := make(map[string]int, len(nodes))
		manual := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			current[n.PublicKey] = n.HashSize
			if n.HashSizeSource == "manual" {
				manual[n.PublicKey] = true
			}
		}
		// Only write where the verdict differs from what's stored (also fills an
		// unknown 0). Keeps the update small and the log meaningful.
		corrections := map[string]int{} // auto nodes whose stored value is wrong
		unpin := []string{}             // manual nodes the auto vote now agrees with
		for pk, size := range consensus {
			cur, ok := current[pk]
			if !ok {
				continue
			}
			if manual[pk] {
				// Owner pin: never overridden. But once auto-detection reaches a
				// confident verdict that MATCHES the pinned value, the pin has
				// served its purpose — drop it so the node reads as auto again.
				if cur == size {
					unpin = append(unpin, pk)
				}
				continue
			}
			if cur != size {
				corrections[pk] = size
			}
		}
		if len(corrections) > 0 {
			if err := st.SetHashSizes(corrections); err != nil {
				log.Warn("hash-size consensus: update", "err", err)
			} else {
				log.Info("hash-size consensus: corrected node hash sizes", "nodes", len(corrections))
			}
		}
		for _, pk := range unpin {
			if err := st.ClearHashSizeManual(pk); err != nil {
				log.Warn("hash-size consensus: unpin", "node", pk, "err", err)
			}
		}
		if len(unpin) > 0 {
			log.Info("hash-size consensus: auto caught up with owner pin, back to auto", "nodes", len(unpin))
		}
	}

	// Let ingest settle so the window holds recent adverts before the first vote.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	reconcile()
	t := time.NewTicker(hashSizeConsensusInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			reconcile()
		}
	}
}

// runSessionPrune deletes expired login sessions immediately, then daily, until
// ctx is cancelled. Sessions are also validated (and expired ones dropped) on
// use; this just keeps the table from accumulating stale rows.
func runSessionPrune(ctx context.Context, st *store.Store, log *slog.Logger) {
	prune := func() {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if n, err := st.PruneSessions(now); err != nil {
			log.Warn("session prune", "err", err)
		} else if n > 0 {
			log.Info("session prune: removed expired sessions", "rows", n)
		}
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}

// runClaimPrune deletes expired pending node-ownership claims immediately, then
// hourly, until ctx is cancelled. Verified claims are kept; only unfulfilled
// codes past their expiry are cleared.
func runClaimPrune(ctx context.Context, st *store.Store, log *slog.Logger) {
	prune := func() {
		if n, err := st.PruneExpiredClaims(); err != nil {
			log.Warn("claim prune", "err", err)
		} else if n > 0 {
			log.Info("claim prune: removed expired pending claims", "rows", n)
		}
		if n, err := st.PruneExpiredEmailVerifications(); err != nil {
			log.Warn("email-verification prune", "err", err)
		} else if n > 0 {
			log.Info("email-verification prune: removed expired tokens", "rows", n)
		}
		if n, err := st.PruneExpiredPasswordResets(); err != nil {
			log.Warn("password-reset prune", "err", err)
		} else if n > 0 {
			log.Info("password-reset prune: removed expired tokens", "rows", n)
		}
		if n, err := st.PruneEmailLog(); err != nil {
			log.Warn("email-log prune", "err", err)
		} else if n > 0 {
			log.Info("email-log prune: removed rows older than a year", "rows", n)
		}
	}
	prune()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}

// segmentSweepInterval is how often far-side membership is recomputed, and
// segmentWindow is how far back each sweep looks.
//
// The window is a deliberate compromise. Too short and a quiet far-side node
// falls out of its own segment between adverts; too long and it reaches back
// past the day the bridge was installed, when the bridge's two ends were
// ordinary RF relays and transiting them meant nothing about segments. Three
// days was enough on the live mesh for every far-side node to score 100% while
// staying clear of a bridge that had been in place for less than four.
const (
	segmentSweepInterval = 30 * time.Minute
	segmentWindow        = 72 * time.Hour
	segmentScanCap       = 250000
)

// channelDiscoveryInterval is how often hashtag-channel discovery runs, and
// channelDiscoveryWindow / channelDiscoveryCap bound the group-text window each
// pass reads. The window is wide because a quiet channel may only speak a few
// times a day, and confirmation needs just one message; the cap keeps the single
// DB connection free (the query is an indexed received_at range — see
// [[ridgeline-database]]).
const (
	channelDiscoveryInterval = 10 * time.Minute
	channelDiscoveryWindow   = 24 * time.Hour
	channelDiscoveryCap      = 20000
)

// runChannelDiscovery confirms hashtag-channel names by decryption: it harvests
// #tags from decryptable messages, tries every pending candidate against recent
// group-text traffic, and registers any it confirms so their messages decrypt
// from then on. Runs at startup, every channelDiscoveryInterval, and whenever a
// user submits a candidate (trigger). See store.DiscoverChannels.
func runChannelDiscovery(ctx context.Context, st *store.Store, log *slog.Logger, trigger <-chan struct{}) {
	run := func() {
		since := time.Now().Add(-channelDiscoveryWindow).UTC().Format(time.RFC3339Nano)
		confirmed, err := st.DiscoverChannels(since, channelDiscoveryCap)
		if err != nil {
			log.Warn("channel discovery", "err", err)
			return
		}
		if len(confirmed) > 0 {
			log.Info("hashtag channels confirmed", "count", len(confirmed), "names", confirmed)
		}
	}
	run()
	t := time.NewTicker(channelDiscoveryInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		case <-trigger:
			run()
		}
	}
}

// runSegmentSweep keeps nodes.via_bridge in agreement with recent traffic:
// which nodes are reachable only across a sanctioned bridge, and therefore live
// on a radio segment this deployment cannot hear directly. No-ops when no
// sanctioned bridge has a peer recorded — a link needs both ends to define a
// segment.
// trigger asks for an out-of-band sweep (see api.Server.OnBridgeChanged). It is
// buffered with a single slot so a burst of console actions coalesces into one
// recompute instead of queueing several scans of the observation window.
func runSegmentSweep(ctx context.Context, st *store.Store, log *slog.Logger, trigger <-chan struct{}) {
	sweep := func() {
		links, err := st.KnownBridgeLinks()
		if err != nil {
			log.Warn("segment sweep: bridge links", "err", err)
			return
		}
		if len(links) == 0 {
			// No bridge, no far side: clear any membership left from when one
			// was recorded. Returning without this left far-side marks stuck
			// for good once the last known bridge was removed (prod kept 12
			// nodes "On another frequency" after the 909 cutover), since only
			// this sweep ever replaces them. An empty replace is one UPDATE on
			// the small nodes table.
			if _, err := st.ApplySegments(nil); err != nil {
				log.Warn("segment sweep: clear far-side marks", "err", err)
				return
			}
			// Say so. Returning silently made "working, nothing to do" and "not
			// running at all" look identical in the logs, which cost real time
			// diagnosing a deployment that was in fact fine.
			log.Debug("segment sweep: no sanctioned bridge names a far side; far-side marks cleared")
			return
		}
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("segment sweep: list nodes", "err", err)
			return
		}
		// Observers come along so the detector can tell a receiver on the far
		// segment from one on this side — the same zero-hop sighting means
		// opposite things depending on which it was.
		observers, err := st.ListObservers()
		if err != nil {
			log.Warn("segment sweep: list observers", "err", err)
			return
		}
		since := time.Now().Add(-segmentWindow).UTC().Format(time.RFC3339Nano)
		rep, err := analytics.DetectSegments(st, nodes, links, observers, since, segmentScanCap)
		if err != nil {
			log.Warn("segment sweep: detect", "err", err)
			return
		}
		n, err := st.ApplySegments(rep.Members)
		if err != nil {
			log.Warn("segment sweep: apply", "err", err)
			return
		}
		// Radio configs the relay path proved, rather than the operator's
		// declaration standing in for them.
		measured, err := st.ApplyMeasuredRadios(rep.MeasuredRadio)
		if err != nil {
			log.Warn("segment sweep: apply measured radios", "err", err)
		}
		log.Info("segment sweep: far-side nodes",
			"bridges", len(links), "marked", n, "scanned", rep.Scanned,
			"crossings", rep.Crossings, "reverse", rep.Reverse, "rejected", len(rep.Rejected),
			"far_observers", rep.FarObservers, "observed", rep.Observed, "measured", measured)
		if len(rep.ReversedEnds) > 0 {
			// Loud on purpose: swapped ends do not error, they just report an
			// empty far side, which is indistinguishable from a quiet one.
			log.Warn("segment sweep: a bridge's two ends look recorded the wrong way round — "+
				"its far-segment end must be the blocklist entry and its near-side end the peer",
				"bridges", rep.ReversedEnds, "crossings", rep.Crossings, "reverse", rep.Reverse)
		}
	}
	sweep()
	t := time.NewTicker(segmentSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		case <-trigger:
			sweep()
		}
	}
}

// telemetryRetention is how long observer telemetry samples are kept. Two weeks
// leaves room for week-over-week comparison while bounding table growth (~12
// observers × one sample / 5 min ≈ a few thousand rows/day).
const telemetryRetention = 14 * 24 * time.Hour

// nodeTelemetryRetention is how long bot-polled repeater readings are kept.
// They arrive about once an hour per polled repeater, so 90 days is small.
const nodeTelemetryRetention = 90 * 24 * time.Hour

// runRetention prunes aged observer-telemetry samples immediately, then daily,
// until ctx is cancelled.
func runRetention(ctx context.Context, st *store.Store, log *slog.Logger) {
	prune := func() {
		before := time.Now().Add(-telemetryRetention).UTC().Format(time.RFC3339Nano)
		n, err := st.PruneTelemetry(before)
		if err != nil {
			log.Warn("retention: prune telemetry", "err", err)
			return
		}
		if n > 0 {
			log.Info("retention: pruned telemetry", "rows", n)
		}
		nodeBefore := time.Now().Add(-nodeTelemetryRetention).UTC().Format(time.RFC3339Nano)
		if n, err := st.PruneNodeTelemetry(nodeBefore); err != nil {
			log.Warn("retention: prune node telemetry", "err", err)
		} else if n > 0 {
			log.Info("retention: pruned node telemetry", "rows", n)
		}
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}

// runNodeRetention removes nodes that have gone silent past the retention
// threshold — no advert for retentionDays, no flood relay in that window, and
// not running an observer that has reported in it.
// A pruned node's row and stored adverts go; it reappears the moment it
// transmits again, so this only clears genuinely-departed nodes. Like the
// artifact sweep it waits for ingest/analytics to settle, then runs daily.
func runNodeRetention(ctx context.Context, st *store.Store, engine *analytics.Engine, retentionDays, minHopBytes int, log *slog.Logger) {
	prune := func() {
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("node retention: list nodes", "err", err)
			return
		}
		cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
		keys := analytics.StaleNodeKeys(nodes, cutoff)
		if len(keys) == 0 {
			return
		}
		// A node with no advert in the window may still have relayed traffic. The
		// liveness guard above only reaches the short analytics window, so scan the
		// full retention window for relay hops and drop any candidate that relayed.
		relayHops, err := st.RelayHopPrefixesSince(cutoff)
		if err != nil {
			log.Warn("node retention: relay scan", "err", err)
			return
		}
		keys = analytics.FilterRelayedWithin(keys, nodes, relayHops, minHopBytes)
		// A node that runs an observer still reporting is online, adverts or not.
		observers, err := st.ObserverLastSeen()
		if err != nil {
			log.Warn("node retention: observers", "err", err)
			return
		}
		keys = analytics.FilterObserving(keys, observers, cutoff)
		if len(keys) == 0 {
			return
		}
		began := time.Now()
		res, err := st.PurgeTargets(nil, nil, keys)
		if err != nil {
			log.Warn("node retention: purge", "err", err)
			return
		}
		log.Info("node retention: removed silent nodes",
			"thresholdDays", retentionDays, "minHopBytes", minHopBytes, "candidates", len(keys),
			"nodesDeleted", res.Nodes, "observationsDeleted", res.Observations,
			"purgeTook", time.Since(began).Round(time.Millisecond))
	}

	// Let ingest/analytics settle so liveness reflects current relays before the
	// first sweep (a cold snapshot would under-protect active relays).
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Minute):
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}

// observerSweepInterval is how often the stale-observer sweep runs. It's checked
// frequently relative to the (minutes-scale) retention threshold so a silent
// observer is cleared shortly after crossing it.
const observerSweepInterval = 5 * time.Minute

// runObserverRetention periodically removes observer rows that have gone silent
// for longer than retentionMinutes. Only the observers row is deleted; the
// packets it reported are kept, and the observer reappears if it publishes again.
func runObserverRetention(ctx context.Context, st *store.Store, retentionMinutes int, log *slog.Logger) {
	sweep := func() {
		cutoff := time.Now().Add(-time.Duration(retentionMinutes) * time.Minute).UTC().Format(time.RFC3339Nano)
		ids, err := st.DeleteStaleObservers(cutoff)
		if err != nil {
			log.Warn("observer retention: sweep", "err", err)
			return
		}
		if len(ids) > 0 {
			log.Info("observer retention: removed silent observers",
				"thresholdMinutes", retentionMinutes, "count", len(ids), "observers", ids)
		}
	}

	// A short initial delay lets a fresh start ingest current traffic (and any
	// retained status messages) before the first sweep, so live observers aren't
	// briefly seen as stale.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	sweep()
	t := time.NewTicker(observerSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

// artifactScrubInterval is how often the corruption-artifact sweep runs. Daily is
// plenty — artifacts are harmless until removed, and only high-confidence
// (provably corrupt) records are ever deleted.
const artifactScrubInterval = 24 * time.Hour

// runArtifactScrub periodically removes high-confidence packet-corruption
// artifacts — phantom node records whose public key arrived with bytes flipped,
// the same records surfaced in the Hash-IDs UI. It deletes the node row + its
// observations with NO blocklist entry: the exact corrupt key is random and
// unlikely to recur, and if it does the next sweep catches it. Runs a couple of
// minutes after startup, then every 24h.
func runArtifactScrub(ctx context.Context, st *store.Store, log *slog.Logger) {
	scrub := func() {
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("artifact scrub: list nodes", "err", err)
			return
		}
		keys := analytics.HighConfidenceArtifactKeys(nodes)
		if len(keys) == 0 {
			return
		}
		// A claimed node is not a corruption artifact, whatever the heuristic
		// scores it — see store.PartitionClaimed.
		keys, skipped, err := st.PartitionClaimed(keys)
		if err != nil {
			log.Warn("artifact scrub: claim check", "err", err)
			return
		}
		if len(skipped) > 0 {
			log.Info("artifact scrub: skipped claimed nodes", "count", len(skipped), "nodes", skipped)
		}
		if len(keys) == 0 {
			return
		}
		res, err := st.PurgeTargets(nil, nil, keys)
		if err != nil {
			log.Warn("artifact scrub: purge", "err", err)
			return
		}
		log.Info("artifact scrub: removed corruption artifacts",
			"candidates", len(keys), "nodesDeleted", res.Nodes, "observationsDeleted", res.Observations)
	}

	// Let ingest/analytics settle before the first sweep.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	scrub()
	t := time.NewTicker(artifactScrubInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			scrub()
		}
	}
}

// runObservationRetention deletes raw observations older than retentionDays,
// daily (see config.ObservationRetentionDays). It waits 10 minutes after start
// so it never stacks on the startup recompute and the other sweeps, and deletes
// in small batches so the site stays responsive while it runs.
func runObservationRetention(ctx context.Context, st *store.Store, retentionDays int, log *slog.Logger) {
	prune := func() {
		cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
		t0 := time.Now()
		n, err := st.PruneObservationsBefore(ctx, cutoff)
		if err != nil {
			log.Warn("observation retention: prune", "err", err, "deleted", n)
			return
		}
		if n > 0 {
			log.Info("observation retention: pruned old observations",
				"retentionDays", retentionDays, "deleted", n, "took", time.Since(t0).Round(time.Millisecond))
		}
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Minute):
	}
	prune()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			prune()
		}
	}
}

// runObservationRecount re-syncs the in-memory observation count (served by
// /api/stats) with the table once a day. In-process inserts and deletes keep
// it exact; this absorbs anything an external tool (cmd/scrub,
// cmd/purgenodes) changed behind the daemon's back. One COUNT(*) a day.
func runObservationRecount(ctx context.Context, st *store.Store, log *slog.Logger) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := st.RecountObservations(); err != nil {
				log.Warn("observation recount", "err", err)
			}
		}
	}
}

// loadSOSAlert finds the newest #sos alert of the last 12 h, so the UI's flag
// survives a restart. Batched by the hour and off the startup path.
func loadSOSAlert(ctx context.Context, st *store.Store, log *slog.Logger) {
	if err := st.LoadSOSAlert(ctx, time.Now()); err != nil && ctx.Err() == nil {
		log.Warn("sos alert load", "err", err)
	}
}

// runActivityIndex keeps the node-heatmap index current: a batched 7-day
// backfill at start, then every 60 s just the observations stored since.
func runActivityIndex(ctx context.Context, st *store.Store, idx *analytics.ActivityIndex, log *slog.Logger) {
	update := func() {
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("activity index: list nodes", "err", err)
			return
		}
		t0 := time.Now()
		if err := idx.Update(ctx, st, nodes, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("activity index: update", "err", err)
			return
		}
		if d := time.Since(t0); d > 5*time.Second {
			log.Info("activity index: caught up", "took", d.Round(time.Millisecond))
		}
	}
	update()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			update()
		}
	}
}

// runRepeatTracker loads the last 24 h into the repeat tracker, then evaluates
// it every 30 s. A packet that starts repeating is logged once per episode.
func runRepeatTracker(ctx context.Context, st *store.Store, t *analytics.RepeatTracker, log *slog.Logger) {
	t.OnFlag = func(r analytics.Repeat) {
		args := []any{"hash", r.Hash, "type", r.PayloadType, "kind", r.Kind,
			"perHour", r.MaxPerHour, "transmissions", r.Transmissions,
			"intervalSec", r.IntervalSec, "observers", len(r.Observers), "hops", r.Hops}
		if r.NodeKey != "" {
			args = append(args, "node", r.NodeName, "nodeKey", r.NodeKey, "clockUnset", r.ClockUnset)
		}
		log.Warn("packet repeating with identical bytes", args...)
	}
	t0 := time.Now()
	if err := t.Backfill(ctx, st, t0); err != nil {
		if ctx.Err() == nil {
			log.Warn("repeat tracker: backfill", "err", err)
		}
	}
	t.Evaluate(time.Now())
	list, _, _ := t.Repeats()
	log.Info("repeat tracker: ready", "took", time.Since(t0).Round(time.Millisecond), "repeating", len(list))
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.Evaluate(time.Now())
		}
	}
}

// utilAvgWindow is how far back the mesh health score averages airtime.
const utilAvgWindow = 3 * time.Hour

// runMeshHealth re-scores the mesh health meter every minute from memory (the
// repeat tracker and the analytics snapshot). Channel use needs one short scan
// of the last hour, so it is refreshed every 5 minutes only. A send on kick
// (an admin marked a device fixed) re-scores at once.
func runMeshHealth(ctx context.Context, st *store.Store, engine *analytics.Engine, repeats *analytics.RepeatTracker,
	m *analytics.HealthMonitor, kick <-chan chan struct{}, log *slog.Logger) {
	util, utilAt := -1.0, time.Time{}
	// The score's airtime: the mean of the 5-minute samples over utilAvgWindow.
	utilAvg := analytics.NewUtilAverager(utilAvgWindow)
	lastBand := ""
	eval := func() {
		now := time.Now()
		nodes, err := st.ListNodes()
		if err != nil {
			log.Warn("mesh health: list nodes", "err", err)
			return
		}
		if now.Sub(utilAt) >= 5*time.Minute {
			cutoff := now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
			if ma, err := analytics.MeshSummary(st, nodes, cutoff, 0, analytics.DefaultRadio(), 10); err != nil {
				log.Warn("mesh health: channel use", "err", err)
			} else {
				util, utilAt = ma.KPIs.ChannelUtilPct, now
				utilAvg.Add(now, util)
			}
		}
		avgPct, avgHours := utilAvg.Mean(now)
		if avgHours == 0 {
			avgPct, avgHours = util, 1
		}
		list, _, ready := repeats.Repeats()
		details, ok := engine.Details()
		if !ok {
			details = nil
		}
		h := analytics.EvaluateHealth(analytics.HealthInputs{Now: now, Repeats: list, RepeatsReady: ready,
			Details: details, Nodes: nodes, UtilPct: avgPct, UtilHourPct: util, UtilAvgHours: avgHours, Radio: analytics.DefaultRadio(), Fixed: st.HealthFixed(now),
			FloodRequests: repeats.FloodRequesters()})
		m.Set(h)
		if h.Ready && h.Band != lastBand {
			log.Info("mesh health", "band", h.Band, "score", h.Score, "red", h.Red, "amber", h.Amber,
				"utilPct", h.UtilPct, "wastePct", h.WastePct)
			lastBand = h.Band
		}
	}
	// Let the analytics snapshot and the repeat tracker's backfill start first.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	eval()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			eval()
		case done := <-kick:
			eval()
			close(done)
		}
	}
}

// runSOSRetirement ends Ridgeline's #sos integration at store.SOSRetireAt
// (stops decoding #sos and takes it off the channel lists for good), then
// deletes its stored data store.SOSPurgeAfter later. Both steps are idempotent
// and run at startup too if their moment has passed. A minute's tick is
// cheap: until a step is due it only compares times.
func runSOSRetirement(ctx context.Context, st *store.Store, log *slog.Logger) {
	retired, purged := false, false
	step := func() {
		now := time.Now()
		if !retired && store.SOSRetired(now) {
			if err := st.RetireSOS(now); err != nil {
				log.Warn("sos retirement", "err", err)
			} else {
				retired = true
				log.Info("sos integration ended: #sos no longer decoded or listed")
			}
		}
		if retired && !purged && store.SOSPurgeDue(now) {
			if n, err := st.PurgeSOSData(); err != nil {
				log.Warn("sos data purge", "err", err)
			} else {
				purged = true
				log.Info("sos data purged", "accounts", n)
			}
		}
	}
	step()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for !purged {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			step()
		}
	}
}
