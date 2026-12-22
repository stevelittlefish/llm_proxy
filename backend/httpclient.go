package backend

import (
	"net"
	"net/http"
	"time"
)

// connectTimeout bounds establishing a connection to a backend, separately
// from the overall request timeout, so a server that is switched off fails
// fast instead of stalling for the full generation timeout.
const connectTimeout = 5 * time.Second

// newHTTPClient returns a client with a short connect timeout and an
// overall timeout of timeoutSeconds.
func newHTTPClient(timeoutSeconds int) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext
	return &http.Client{
		Timeout:   time.Duration(timeoutSeconds) * time.Second,
		Transport: transport,
	}
}
