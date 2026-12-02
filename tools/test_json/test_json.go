package main

import (
	"encoding/json"
	"fmt"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/smarttransit/sms-auth-backend/tools/internal/dbenv"
)

type TestLeg struct {
	LegIntent json.RawMessage `db:"leg_intent"`
}

func main() {
	db, err := sqlx.Connect("postgres", dbenv.URL())
	if err != nil {
		panic(err)
	}

	// Just select one row from booking_intent_legs
	var t TestLeg
	err = db.Get(&t, "SELECT leg_intent FROM booking_intent_legs LIMIT 1")
	fmt.Printf("Error: %v\n", err)
	fmt.Printf("Data: %s\n", string(t.LegIntent))
}
