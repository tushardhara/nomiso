// Command nomisod is the Nōmiso server.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // load NOMISO_TIMEZONE without the host's zone files

	"github.com/tushardhara/nomiso/internal/admin"
	"github.com/tushardhara/nomiso/internal/api"
	"github.com/tushardhara/nomiso/internal/config"
	"github.com/tushardhara/nomiso/internal/embed"
	"github.com/tushardhara/nomiso/internal/jobs"
	"github.com/tushardhara/nomiso/internal/llm"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/mcpserver"
	"github.com/tushardhara/nomiso/internal/oauth"
	"github.com/tushardhara/nomiso/internal/org"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/version"
	"github.com/tushardhara/nomiso/internal/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(admin.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}

	listen := flag.String("listen", ":8080", "address to listen on")
	dbPath := flag.String("db", admin.DefaultDB(), "database file ($NOMISO_DB)")
	publicURL := flag.String("public-url", "", "the URL people reach the server at, no trailing slash (default $NOMISO_PUBLIC_URL, else "+config.DefaultPublicURL+")")
	flag.Parse()
	getenv := os.Getenv
	if *publicURL != "" {
		getenv = func(k string) string {
			if k == config.EnvPublicURL {
				return *publicURL
			}
			return os.Getenv(k)
		}
	}

	// Opening applies pending migrations, so a bad schema stops the server
	// before it listens.
	st, err := store.Open(context.Background(), *dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	// The configuration (internal/config), validated before anything
	// listens: a value that does not parse stops start-up. The profile comes
	// from NOMISO_PROFILE or else the upgrade marker in the database.
	cfg, err := loadConfig(context.Background(), getenv, st, log.Printf)
	if err != nil {
		st.Close()
		log.Fatal(err)
	}
	team := cfg.Zone
	// A withdrawal renders a stored digest or brief that listed the entry
	// again, as the template (PRD 10.5 step 4).
	st.SetDigestRender(jobs.CorrectedDigestRender(team))

	// One mailer for sign-in mail and the digest.
	mailer := chooseMailer()
	signins := &signin.Handler{Store: st, Mailer: mailer, PublicURL: cfg.PublicURL, FormAction: oauth.RedirectSources}
	clientIP := chooseClientIP(cfg.ClientIPHeader, log.Printf)
	auth, err := oauth.New(oauth.Config{Store: st, PublicURL: cfg.PublicURL, SignIn: signins, ClientIP: clientIP})
	if err != nil {
		st.Close()
		log.Fatal(err)
	}
	signins.Describe = auth.Describe
	signins.Complete = auth.Complete

	// LLM jobs (PRD 7.2): paste extraction (job kind extract), job place,
	// job refresh, and the digest and meeting brief use it. Start-up says whether it is configured and
	// what its caps are. Every job reaches the model through the caps.
	brain, err := capLLM(os.Getenv, chooseLLM(os.Getenv, st, log.Printf), st, team, log.Printf)
	if err != nil {
		st.Close()
		log.Fatal(err)
	}

	// Embeddings (internal/embed): nothing is embedded or sent unless
	// NOMISO_RETRIEVAL=hybrid with a provider; a bad setting stops start-up.
	embedCfg, err := embed.Load(getenv)
	if err != nil {
		st.Close()
		log.Fatal(err)
	}
	log.Printf("%s", embedCfg.Describe())
	var embedder embed.Embedder
	if embedCfg.Hybrid() {
		embedder = embedCfg.New("nomisod/" + version.Version)
	}

	// The team's meetings (PRD 14; NOMISO_MEETINGS): a brief is emailed 30
	// minutes before each.
	meetings := cfg.Meetings
	describeMeetings(meetings, team, log.Printf)

	// The MCP endpoint (PRD sections 5 and 8). The capture mode decides what
	// assistants are told about saving: "ask" (the default) or "asked".
	mcpHandler, err := mcpserver.NewHandler(mcpserver.Config{Store: st, Auth: auth, PublicURL: cfg.PublicURL,
		Mode: cfg.CaptureMode, Org: cfg.Org, Zone: team, Meetings: meetings, Embedder: embedder})
	if err != nil {
		st.Close()
		log.Fatal(err)
	}
	// My page, the paste box, About and sign-out (PRD section 13).
	pages := web.New(web.Config{Store: st, Sessions: signins, PublicURL: cfg.PublicURL, LLM: brain,
		CaptureMode: cfg.CaptureMode, Org: cfg.Org, Zone: team, Logf: log.Printf})
	queue := &jobs.Queue{Store: st}
	queue.Handle(jobs.KindRetention, jobs.RetentionHandler(st, time.Now, log.Printf))
	// The daily digest and the meeting brief (PRD 14), written by the LLM
	// (NOMISO_LLM_MODEL_DIGEST) through the caps, each point cited; the
	// template goes out, labelled, when that fails, is capped or takes
	// longer than jobs.DigestWriteTimeout.
	digester := &jobs.Digester{Store: st, Mailer: mailer, Zone: team, Logf: log.Printf,
		Write: (&jobs.DigestWriter{LLM: brain, Zone: team}).Write}
	queue.Handle(jobs.KindDigest, digester.Handle)
	queue.Handle(jobs.KindMeetingBrief, digester.HandleBrief)
	// The one-line correction notice an author asks for after withdrawing
	// an entry that was in an emailed digest (PRD 10.5 step 5).
	queue.Handle(jobs.KindCorrection, (&jobs.Corrector{Store: st, Mailer: mailer, Zone: team, Logf: log.Printf}).Handle)
	// Job place (PRD 7.2), on the capped LLM: a token cap postpones a
	// placement to the cap's reset.
	placer := &jobs.Placer{Store: st, LLM: brain, Embed: embedder, Queue: queue, Logf: log.Printf}
	queue.Handle(jobs.KindPlace, placer.Handle)
	// Job refresh (PRD 7.2), one job per stale thread, on the stronger
	// model (NOMISO_LLM_MODEL_REFRESH) through the same caps: a token cap
	// postpones a thread's refresh to the cap's reset. The nightly job
	// queues every stale thread; `nomisod admin refresh` does on demand.
	refresher := &jobs.Refresher{Store: st, LLM: brain, Queue: queue, Logf: log.Printf}
	queue.Handle(jobs.KindRefresh, refresher.Handle)
	queue.Handle(jobs.KindRefreshNightly, refresher.HandleNightly)
	// Job review (PRD 7.2), nightly; a token cap moves it to the next night's run.
	queue.Handle(jobs.KindReview, (&jobs.Reviewer{Store: st, LLM: brain, Queue: queue, Zone: team, Logf: log.Printf}).Handle)
	// Jobs a stopped server left running go back in the queue (PRD 11.3)
	// before any worker starts.
	if err := queue.Recover(context.Background()); err != nil {
		log.Fatal(err)
	}
	// Shared entries still waiting for job place (shared before it existed
	// or while no model was configured, or whose job was lost to a stop)
	// are queued again.
	if n, err := jobs.EnqueueUnplaced(context.Background(), st, time.Now()); err != nil {
		log.Fatal(err)
	} else if n > 0 {
		log.Printf("place: %d shared entries waiting to be placed were queued", n)
	}
	sched := &jobs.Scheduler{Queue: queue, Schedules: schedules(team, meetings)}
	if embedder != nil {
		// Job embed: vectors for shared entries, every few minutes.
		queue.Handle(jobs.KindEmbed, (&jobs.Embedder{Store: st, Embed: embedder, Logf: log.Printf}).Handle)
		sched.Schedules = append(sched.Schedules, jobs.EmbedSchedule())
	}

	srv := &http.Server{
		Addr: *listen,
		// The CLI's API takes the same tokens as /mcp (PRD 9: nomiso login
		// gets ordinary OAuth tokens for <public-url>/mcp).
		Handler: server.New(server.Config{Signin: signins, OAuth: auth,
			API: auth.RequireBearer(api.New(api.Config{Store: st, Logf: log.Printf})), MCP: mcpHandler, Web: pages}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// One job worker and the scheduler run until ctx ends. A job still
	// running then has its context cancelled and goes back in the queue.
	var background sync.WaitGroup
	background.Go(func() { queue.Run(ctx) })
	background.Go(func() { sched.Run(ctx) })

	// Shutdown stops new requests, waits for in-flight ones, for queued
	// sign-in emails and for the job worker and scheduler, and only then does
	// main return and close the database.
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown: %v", err)
		}
		signins.Wait()
		background.Wait()
	}()

	log.Printf("nomisod %s listening on %s", version.Version, *listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		st.Close()
		log.Fatal(err)
	}
	<-done
	log.Printf("nomisod stopped")
}

// schedules lists the recurring jobs: retention every hour; the digest daily
// at 20:00 India time (PRD 14); the refresh of stale threads nightly at
// 00:30 India time, after the caps' day starts (PRD 7.2, 15), and review at
// 02:00, after it; and, if any meetings are configured, the meeting brief 30
// minutes before each (PRD 14). A period missed while the server was down is
// caught up on start, except a brief whose meeting has already started
// (jobs.Digester.RunBrief).
func schedules(team *time.Location, meetings jobs.Meetings) []jobs.Schedule {
	s := []jobs.Schedule{jobs.RetentionSchedule(), jobs.DigestSchedule(team), jobs.RefreshSchedule(team),
		jobs.ReviewSchedule(team)}
	if len(meetings) > 0 {
		s = append(s, meetings.Schedule(team))
	}
	return s
}

// loadConfig reads the configuration with the database's profile marker and
// logs what it means and any warning.
func loadConfig(ctx context.Context, getenv func(string) string, st *store.Store, logf func(string, ...any)) (config.Config, error) {
	stored, err := st.InstallSetting(ctx, store.SettingProfile)
	if err != nil {
		return config.Config{}, err
	}
	cfg, warnings, err := config.Load(getenv, stored)
	if err != nil {
		return config.Config{}, err
	}
	logf("%s", cfg.Describe())
	for _, w := range warnings {
		logf("config: warning: %s", w)
	}
	return cfg, nil
}

// describeMeetings says at start-up what NOMISO_MEETINGS means.
func describeMeetings(ms jobs.Meetings, zone *time.Location, logf func(string, ...any)) {
	if len(ms) == 0 {
		logf("meetings: %s is not set; no meeting brief is emailed, and prepare_meeting builds one when asked", jobs.EnvMeetings)
		return
	}
	logf("meetings: %s %s; the brief is emailed %s before each", ms, org.ZoneLabel(zone), jobs.MeetingBriefLead)
}

// chooseClientIP picks how the per-IP OAuth limits find the client address.
// With header ($NOMISO_CLIENT_IP_HEADER) set, it is read from that header
// when the peer is the local reverse proxy. Unset, the TCP peer is used, and
// behind a proxy that is the proxy for every request, so it says so once.
func chooseClientIP(header string, logf func(string, ...any)) func(*http.Request) string {
	if header != "" {
		return oauth.HeaderClientIP(header)
	}
	logf("oauth: NOMISO_CLIENT_IP_HEADER is not set, so per-IP rate limits use the TCP peer address; " +
		"behind a reverse proxy every request shares the proxy's address and the per-IP limits act server-wide " +
		"(behind Caddy, set NOMISO_CLIENT_IP_HEADER=X-Forwarded-For)")
	return oauth.RemoteIP
}

// chooseMailer picks how email (sign-in and digest) goes out:
//   - RESEND_API_KEY and NOMISO_MAIL_FROM set: Resend;
//   - else NOMISO_DEV_MAILDIR set: write each message to a file there
//     (development only; codes never go to the log);
//   - else nothing is sent: sign-in cannot complete, and each digest job
//     retries and then fails.
func chooseMailer() mail.Mailer {
	key, from := os.Getenv("RESEND_API_KEY"), os.Getenv("NOMISO_MAIL_FROM")
	if key != "" && from != "" {
		return &mail.Resend{APIKey: key, From: from, UserAgent: "nomisod/" + version.Version}
	}
	if dir := os.Getenv("NOMISO_DEV_MAILDIR"); dir != "" {
		log.Printf("mail: development mode, writing emails to %s", dir)
		return &mail.Dir{Path: dir}
	}
	log.Printf("mail: RESEND_API_KEY and NOMISO_MAIL_FROM not set; sign-in emails and digests will not be sent")
	return mail.Disabled{}
}

// chooseLLM picks how LLM jobs reach a model (PRD 7.3):
//   - ANTHROPIC_API_KEY set: the Claude API, with the model for each job kind
//     from NOMISO_LLM_MODEL_<KIND>; a kind without one fails when called;
//   - else NOMISO_DEV_LLM_REPLAY set: replay recorded outputs from that
//     directory (development only; an input with no recording fails);
//   - else nothing is sent, and every LLM job fails.
//
// Usage of every call goes to llm_usage. The key is never logged.
func chooseLLM(getenv func(string) string, usage llm.UsageRecorder, logf func(string, ...any)) llm.LLM {
	cfg := llm.ConfigFromEnv(getenv)
	if cfg.APIKey != "" {
		c, err := llm.NewClaude(cfg, usage, "nomisod/"+version.Version)
		if err == nil {
			logf("llm: Claude API configured; %s", cfg.Describe())
			return c
		}
		logf("llm: %v; LLM jobs will fail", err)
		return llm.Disabled{}
	}
	if dir := getenv(llm.EnvDevReplay); dir != "" {
		logf("llm: development mode, replaying recorded outputs from %s; nothing is sent to a model", dir)
		return &llm.Fake{Dir: dir, Usage: usage}
	}
	logf("llm: %s not set; nothing is sent to a model and LLM jobs will fail", llm.EnvAPIKey)
	return llm.Disabled{}
}

// capLLM puts the token caps (PRD 7.3 and 15) in front of inner, counted per
// day in zone from llm_usage, and logs them with the priced models. With
// nothing set the daily cap is llm.DefaultDailyTokens, never unlimited; a
// value that does not parse stops start-up, so a typo never turns a cap off.
func capLLM(getenv func(string) string, inner llm.LLM, usage llm.UsageCounter, zone *time.Location,
	logf func(string, ...any)) (*llm.Capped, error) {
	caps, err := llm.CapsFromEnv(getenv, zone)
	if err != nil {
		return nil, err
	}
	prices, err := llm.ParsePrices(getenv(llm.EnvPrices))
	if err != nil {
		return nil, err
	}
	logf("llm: %s; %s", caps.Describe(), prices.Describe())
	for _, w := range caps.Warnings() {
		logf("llm: warning: %s", w)
	}
	return &llm.Capped{Next: inner, Caps: caps, Usage: usage}, nil
}
