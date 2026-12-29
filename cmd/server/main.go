// Command server runs the v0 memory service (in-memory store).
//
//	go run ./cmd/server            # listens on :8080
//	ADDR=:9000 go run ./cmd/server
package main

import (
	"log"
	"net/http"
	"os"

	"soc-memory-lab/internal/api"
	"soc-memory-lab/internal/memory"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	log.Printf("soc-memory-lab v0 listening on %s (in-memory store)", addr)
	log.Fatal(http.ListenAndServe(addr, api.Handler(memory.NewMemStore())))
}
