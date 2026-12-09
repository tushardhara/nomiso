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
	"strings"
	"syscall"
	"time"

	"github.com/tushardhara/nomiso/internal/admin"
	"github.com/tushardhara/nomiso/internal/mail"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/signin"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(admin.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}

	listen := flag.String("listen", ":8080", "address to listen on")
	dbPath := flag.String("db", admin.DefaultDB(), "database file ($NOMISO_DB)")
	publicURL := flag.String("public-url", envOr("NOMISO_PUBLIC_URL", "http://localhost:8080"),
		"the URL people reach the server at, no trailing slash ($NOMISO_PUBLIC_URL)")
	flag.Parse()
	*publicURL = strings.TrimRight(*publicURL, "/")

	// Opening applies pending migrations, so a bad schema stops the server
	// before it listens.
	st, err := store.Open(context.Background(), *dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	signins := &signin.Handler{Store: st, Mailer: chooseMailer(), PublicURL: *publicURL}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           server.New(server.Config{Signin: signins}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Shutdown stops new requests, waits for in-flight ones and for queued
	// sign-in emails, and only then does main return and close the database.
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
	}()

	log.Printf("nomisod %s listening on %s", version.Version, *listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		st.Close()
		log.Fatal(err)
	}
	<-done
	log.Printf("nomisod stopped")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// chooseMailer picks how sign-in email goes out:
//   - RESEND_API_KEY and NOMISO_MAIL_FROM set: Resend;
//   - else NOMISO_DEV_MAILDIR set: write each message to a file there
//     (development only; codes never go to the log);
//   - else nothing is sent, and sign-in cannot complete.
func chooseMailer() mail.Mailer {
	key, from := os.Getenv("RESEND_API_KEY"), os.Getenv("NOMISO_MAIL_FROM")
	if key != "" && from != "" {
		return &mail.Resend{APIKey: key, From: from, UserAgent: "nomisod/" + version.Version}
	}
	if dir := os.Getenv("NOMISO_DEV_MAILDIR"); dir != "" {
		log.Printf("mail: development mode, writing sign-in emails to %s", dir)
		return &mail.Dir{Path: dir}
	}
	log.Printf("mail: RESEND_API_KEY and NOMISO_MAIL_FROM not set; sign-in emails will not be sent")
	return mail.Disabled{}
}
