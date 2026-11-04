// Command migrate-test applies embedded migrations to DATABASE_URL (test helper).
package main

import (
	"context"
	"fmt"
	"os"

	"docarchive/internal/platform/postgres"
)

func main() {
	ctx := context.Background()
	pool, err := postgres.Connect(ctx, os.Getenv("DATABASE_URL"), 2)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
	fmt.Println("migrations applied")
}
