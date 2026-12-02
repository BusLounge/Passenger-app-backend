// Package dbenv gives the one-off scripts in tools/ their database URL.
package dbenv

import (
	"log"

	"github.com/joho/godotenv"
)

// URL returns DATABASE_URL from the .env file in the current directory.
// Run the scripts from the repository root.
func URL() string {
	env, err := godotenv.Read(".env")
	if err != nil {
		// err is not printed: godotenv parse errors can quote the file's contents.
		log.Fatal("cannot read .env: run this from the repository root and check the file's format")
	}
	url := env["DATABASE_URL"]
	if url == "" {
		log.Fatal("DATABASE_URL is not set in .env")
	}
	return url
}
