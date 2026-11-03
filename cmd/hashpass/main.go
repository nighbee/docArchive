// Command hashpass prints an argon2id PHC hash for a password (dev/seed use).
package main

import (
	"fmt"
	"os"

	"docarchive/internal/modules/identity/infrastructure"
)

func main() {
	pw := "password"
	if len(os.Args) > 1 {
		pw = os.Args[1]
	}
	h, err := infrastructure.Argon2Hasher{}.Hash(pw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(h)
}
