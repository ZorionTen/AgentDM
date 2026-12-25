// Command agentdm-server runs the AgentDM HTTP bot as a plain process on
// 127.0.0.1:$PORT (for ZLambda or any container host).
package main

import (
	"log"
	"net"
	"net/http"
	"os"
	"time"

	function "github.com/zorionten/agentdm/functions/http"
)

func main() {
	host := os.Getenv("HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := net.JoinHostPort(host, port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           function.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("agentdm-server listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
