package server

import "net/http"

// booxLogSink is the BOOX log host. The tablet's log uploads end here: every
// method gets 204 and the request body is never read, so nothing is stored.
func booxLogSink(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}
