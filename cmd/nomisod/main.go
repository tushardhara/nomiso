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
	"syscall"
	"time"

	"github.com/tushardhara/nomiso/internal/admin"
	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/store"
	"github.com/tushardhara/nomiso/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		os.Exit(admin.Run(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}

	listen := flag.String("listen", ":8080", "address to listen on")
	dbPath := flag.String("db", admin.DefaultDB(), "database file ($NOMISO_DB)")
	flag.Parse()

	// Opening applies pending migrations, so a bad schema stops the server
	// before it listens.
	st, err := store.Open(context.Background(), *dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	srv := &http.Server{
		Addr:              *listen,
		Handler:           server.New(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("nomisod %s listening on %s", version.Version, *listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		st.Close()
		log.Fatal(err)
	}
}
