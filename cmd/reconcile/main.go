// Command reconcile compares captured payments against ledger entries and
// reports mismatches. Intended to run nightly (cron / scheduled job).
package main

import (
	"context"
	"log"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/Ranbir-cs/go-payments-platform/internal/store"
)

func main() {
	ctx := context.Background()
	db, err := store.Open(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer db.Close()

	// For every captured (or refunded) intent, the net of its ledger entries
	// must match what we expect: +amount once captured, 0 once refunded.
	rows, err := db.Pool.Query(ctx, `
		SELECT pi.id, pi.status, pi.amount,
		       COALESCE(SUM(le.amount), 0) AS ledger_net
		  FROM payment_intents pi
		  LEFT JOIN ledger_entries le ON le.payment_intent_id = pi.id
		 WHERE pi.status IN ('captured','refunded')
		 GROUP BY pi.id, pi.status, pi.amount
	`)
	if err != nil {
		log.Fatalf("query: %v", err)
	}
	defer rows.Close()

	mismatches := 0
	checked := 0
	for rows.Next() {
		var (
			id        string
			status    string
			amount    int64
			ledgerNet int64
		)
		if err := rows.Scan(&id, &status, &amount, &ledgerNet); err != nil {
			log.Fatalf("scan: %v", err)
		}
		checked++
		expected := expectedNet(status, amount)
		if ledgerNet != expected {
			mismatches++
			log.Printf("MISMATCH %s status=%s expected_net=%d ledger_net=%d",
				id, status, expected, ledgerNet)
		}
	}
	if err := rows.Err(); err != nil && err != pgx.ErrNoRows {
		log.Fatalf("rows: %v", err)
	}

	log.Printf("reconciliation complete: checked=%d mismatches=%d", checked, mismatches)
	if mismatches > 0 {
		os.Exit(1)
	}
}

func expectedNet(status string, amount int64) int64 {
	switch status {
	case "captured":
		return amount
	case "refunded":
		return 0
	default:
		return 0
	}
}

func mustEnv(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("missing required env var %s", k)
	}
	return v
}
