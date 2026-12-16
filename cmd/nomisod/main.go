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

	// A failed or unfinished `nomisod admin restore` stops start-up before
	// SQLite opens (or creates) the file.
	if err := admin.CheckRestore(*dbPath); err != nil {
		log.Fatal(err)
	}
	if err := admin.CheckExists(*dbPath, getenv); err != nil {
		log.Fatal(err)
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
	st.SetMaxPeople(cfg.MaxPeople)
	// A withdrawal renders a stored digest or brief that listed the entry
	// again, as the template (PRD 10.5 step 4).
	st.SetDigestRender(jobs.CorrectedDigestRender(team))

	// One mailer for sign-in mail and the digest.
	mailer := chooseMailer(cfg.Mail, log.Printf)
	signins := &signin.Handler{Store: st, Mailer: mailer, PublicURL: cfg.PublicURL, FormAction: oauth.RedirectSources}
	clientIP := chooseClientIP(cfg.ClientIPHeader, log.Printf)
	auth, err := oauth.New(oauth.Config{Store: st, PublicURL: cfg.PublicURL, SignIn: signins, ClientIP: clientIP})
	if err != nil {
		st.Close()
		log.Fatal(err)
	}
	signins.Describe = auth.Describe
	signins.Complete = auth.Complete
	signins.AllowIP = auth.AllowSignin

	// LLM jobs (PRD 7.2): paste extraction (job kind extract), job place,
	// job refresh and job review use it. Start-up says whether it is configured and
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
		daily, err := embed.DailyFromEnv(getenv)
		if err != nil {
			st.Close()
			log.Fatal(err)
		}
		// Every embedding call is recorded in llm_usage and capped per day.
		embedder = &embed.Metered{Next: embedCfg.New("nomisod/" + version.Version), Usage: st, Daily: daily, Zone: team}
		log.Printf("embeddings: at most %d input tokens a day (%s)", daily, embed.EnvDailyTokens)
	}

	// The team's meetings (NOMISO_MEETINGS): prepare_meeting's brief covers
	// the time since the previous one. Nothing is emailed.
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
		CaptureMode: cfg.CaptureMode, Org: cfg.Org, Zone: team, Mailer: mailer, Logf: log.Printf})
	queue := &jobs.Queue{Store: st}
	registerJobs(queue, st, brain, embedder, team, log.Printf)
	if err := recoverQueue(context.Background(), st, queue, log.Printf); err != nil {
		log.Fatal(err)
	}
	// Shared entries still waiting for job place (shared before it existed
	// or while no model was configured, or whose job was lost to a stop)
	// are queued again.
	if n, err := jobs.EnqueueUnplaced(context.Background(), st, time.Now(), false); err != nil {
		log.Fatal(err)
	} else if n > 0 {
		log.Printf("place: %d shared entries waiting to be placed were queued", n)
	}
	sched := &jobs.Scheduler{Queue: queue, Schedules: schedules(team)}
	if embedder != nil {
		// Job embed: vectors for shared entries, every few minutes.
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

// registerJobs gives queue a handler for every job kind nomisod runs.
// The daily digest, the meeting brief and the correction notice emailed
// the team; they are retired (retiredKinds) and have none.
func registerJobs(queue *jobs.Queue, st *store.Store, brain llm.LLM, embedder embed.Embedder, team *time.Location, logf func(string, ...any)) {
	queue.Handle(jobs.KindRetention, jobs.RetentionHandler(st, time.Now, logf))
	// Job place (PRD 7.2), on the capped LLM: a token cap postpones a
	// placement to the cap's reset.
	placer := &jobs.Placer{Store: st, LLM: brain, Embed: embedder, Queue: queue, Logf: logf}
	queue.Handle(jobs.KindPlace, placer.Handle)
	if embedder != nil {
		// Job embed (NOMISO_RETRIEVAL=hybrid): vectors for shared entries.
		queue.Handle(jobs.KindEmbed, (&jobs.Embedder{Store: st, Embed: embedder, Logf: logf}).Handle)
	}
	// Job refresh (PRD 7.2), one job per stale thread, on the stronger
	// model (NOMISO_LLM_MODEL_REFRESH) through the same caps: a token cap
	// postpones a thread's refresh to the cap's reset. The nightly job
	// queues every stale thread; `nomisod admin refresh` does on demand.
	refresher := &jobs.Refresher{Store: st, LLM: brain, Queue: queue, Logf: logf}
	queue.Handle(jobs.KindRefresh, refresher.Handle)
	queue.Handle(jobs.KindRefreshNightly, refresher.HandleNightly)
	// Job review (PRD 7.2), nightly; a token cap moves it to the next night's run.
	queue.Handle(jobs.KindReview, (&jobs.Reviewer{Store: st, LLM: brain, Queue: queue, Zone: team, Logf: logf}).Handle)
}

// retiredKinds are the job kinds that emailed the team: the daily digest,
// the meeting brief and the correction notice (open-source PRD section 4).
var retiredKinds = []string{jobs.KindDigest, jobs.KindMeetingBrief, jobs.KindCorrection}

// recoverQueue readies the queue before any worker starts. Jobs of
// retiredKinds still queued, or left running by the server before an
// upgrade, are marked failed, so none is ever sent; this runs at every
// start and changes nothing the second time. Then jobs a stopped server
// left running go back in the queue (PRD 11.3).
func recoverQueue(ctx context.Context, st *store.Store, queue *jobs.Queue, logf func(string, ...any)) error {
	n, err := st.RetireJobs(ctx, retiredKinds, "retired: nomiso no longer emails digests, meeting briefs or correction notices")
	if err != nil {
		return err
	}
	if n > 0 {
		logf("jobs: %d queued digest, meeting brief or correction notice jobs retired; nothing was sent", n)
	}
	return queue.Recover(ctx)
}

// schedules lists the recurring jobs: retention every hour; the refresh of
// stale threads nightly at 00:30 team time, after the caps' day starts (PRD
// 7.2, 15), and review at 02:00, after it. Nothing is emailed on a schedule.
func schedules(team *time.Location) []jobs.Schedule {
	return []jobs.Schedule{jobs.RetentionSchedule(), jobs.RefreshSchedule(team), jobs.ReviewSchedule(team)}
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
		logf("meetings: %s is not set; prepare_meeting covers the last %d days", jobs.EnvMeetings, jobs.DefaultBriefDays)
		return
	}
	logf("meetings: %s %s; prepare_meeting covers the time since the previous one", ms, org.ZoneLabel(zone))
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

// chooseMailer makes the mailer internal/config chose (docs/mail.md) and
// says which at start-up, never with a secret. Disabled sends nothing, so no
// sign-in can complete: the code is checked as always and reaches nobody.
func chooseMailer(m config.Mail, logf func(string, ...any)) mail.Mailer {
	how := ""
	if m.Detected {
		how = " (" + config.EnvMailProvider + " is not set; chosen from the other mail settings)"
	}
	switch m.Provider {
	case config.MailResend:
		logf("mail: Resend%s", how)
		return &mail.Resend{APIKey: m.ResendKey, From: m.From, UserAgent: "nomisod/" + version.Version}
	case config.MailSMTP:
		s := m.SMTP
		auth := "no AUTH"
		if s.Username != "" {
			auth = "AUTH"
		}
		logf("mail: SMTP via %s:%d, TLS %s, %s%s", s.Host, s.Port, s.TLS, auth, how)
		return &s
	case config.MailDev:
		logf("mail: development mode, writing emails to %s; never use this on a server%s", m.DevDir, how)
		return &mail.Dir{Path: m.DevDir}
	}
	logf("mail: disabled, no email is sent, so nobody can sign in%s", how)
	return mail.Disabled{}
}

// chooseLLM picks how LLM jobs reach a model (PRD 7.3; docs/models.md) from
// NOMISO_LLM_PROVIDER:
//   - unset: as before there were providers: ANTHROPIC_API_KEY set, the
//     Claude API; else NOMISO_DEV_LLM_REPLAY set, replay recorded outputs
//     from that directory (development only); else nothing is sent;
//   - anthropic or openai: that API (openai: or NOMISO_LLM_BASE_URL);
//   - replay: recorded outputs, as above;
//   - disabled: nothing is sent, whatever keys are set.
//
// The model for each job kind comes from NOMISO_LLM_MODEL_<KIND>; a kind
// without one is off and sends nothing. Settings that do not check out give
// Disabled here, and capLLM, which reads the same settings, stops start-up
// with the error. Usage of every call goes to llm_usage. No key is logged.
func chooseLLM(getenv func(string) string, usage llm.UsageRecorder, logf func(string, ...any)) llm.LLM {
	setup, err := llm.SetupFromEnv(getenv)
	if err != nil {
		return llm.Disabled{Reason: "the LLM settings are not valid"}
	}
	l, err := setup.New(usage, "nomisod/"+version.Version)
	if err != nil {
		logf("llm: %v; LLM jobs will fail", err)
		return llm.Disabled{Reason: err.Error()}
	}
	logf("llm: %s", setup.Describe())
	return l
}

// capLLM puts the token caps (PRD 7.3 and 15) in front of inner, counted per
// day in zone from llm_usage, and logs them with the priced models, then
// which job kinds are on. With nothing set the daily cap is
// llm.DefaultDailyTokens, never unlimited; a value that does not parse stops
// start-up, so a typo never turns a cap off. So does a provider setting that
// does not check out (chooseLLM).
func capLLM(getenv func(string) string, inner llm.LLM, usage llm.UsageCounter, zone *time.Location,
	logf func(string, ...any)) (*llm.Capped, error) {
	if _, err := llm.SetupFromEnv(getenv); err != nil {
		return nil, err
	}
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
	capped := &llm.Capped{Next: inner, Caps: caps, Usage: usage}
	logf("llm: %s", llm.DescribeCapabilities(capped.Capabilities()))
	return capped, nil
}
