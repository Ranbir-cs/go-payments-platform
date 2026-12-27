// Command worker delivers queued webhook events to the merchant endpoint.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Ranbir-cs/go-payments-platform/internal/store"
	"github.com/Ranbir-cs/go-payments-platform/internal/webhooks"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer db.Close()

	wk := webhooks.NewWorker(db.Pool, webhooks.Config{
		MerchantURL: mustEnv("MERCHANT_WEBHOOK_URL"),
		Secret:      mustEnv("WEBHOOK_SECRET"),
	})
	log.Println("webhook worker started")
	wk.Run(ctx)
	log.Println("webhook worker stopped")
}

func mustEnv(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("missing required env var %s", k)
	}
	return v
}
