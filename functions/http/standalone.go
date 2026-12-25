package function

import "net/http"

// Handler exposes the HTTP mux for standalone (non-Cloud-Functions) servers.
func Handler() http.Handler {
	return mux
}
