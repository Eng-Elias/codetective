package main

import (
	"database/sql"
	"os/exec"
)

var token = "ghp_hardcoded123456"

// hits: go.security.exec-sh-c
func shellOut(userInput string) error {
	cmd := exec.Command("sh", "-c", userInput)
	return cmd.Run()
}

// hits: go.performance.query-in-loop
func loadOrders(db *sql.DB, userIDs []int) {
	for _, id := range userIDs {
		rows, _ := db.Query("SELECT * FROM orders WHERE user_id = ?", id)
		rows.Close()
	}
}

// clean: parameterized single query, no shell
func ping() error {
	return exec.Command("echo", "ok").Run()
}
