//go:build ignore

package main

import (
	"context"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5"
	"github.com/smarttransit/sms-auth-backend/tools/internal/dbenv"
)

func main() {
	connUrl := dbenv.URL()

	config, err := pgx.ParseConfig(connUrl)
	if err != nil {
		log.Fatalf("Parse config failed: %v", err)
	}
	config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	conn, err := pgx.ConnectConfig(context.Background(), config)
	if err != nil {
		log.Fatalf("Unable to connect to database: %v", err)
	}
	defer conn.Close(context.Background())

	fmt.Println("Applying database migration for return trip lounges...")

	// Add new columns to booking_intents
	alterQueries := []string{
		"ALTER TABLE booking_intents ADD COLUMN IF NOT EXISTS return_pre_trip_lounge_intent JSONB;",
		"ALTER TABLE booking_intents ADD COLUMN IF NOT EXISTS return_post_trip_lounge_intent JSONB;",
		"ALTER TABLE booking_intents ADD COLUMN IF NOT EXISTS return_pre_lounge_booking_id UUID REFERENCES lounge_bookings(id);",
		"ALTER TABLE booking_intents ADD COLUMN IF NOT EXISTS return_post_lounge_booking_id UUID REFERENCES lounge_bookings(id);",
	}

	for _, q := range alterQueries {
		_, err := conn.Exec(context.Background(), q)
		if err != nil {
			log.Printf("Error running query: %v\nQuery: %s", err, q)
		} else {
			fmt.Printf("Executed: %s\n", q)
		}
	}

	fmt.Println("Database schema updated successfully!")
}
