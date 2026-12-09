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

	"github.com/tushardhara/nomiso/internal/server"
	"github.com/tushardhara/nomiso/internal/version"
)

func main() {
	listen := flag.String("listen", ":8080", "address to listen on")
	flag.Parse()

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
		log.Fatal(err)
	}
}
