package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// connectTimeout bounds establishing a connection to a backend, separately
// from the silence limit, so a server that is switched off fails fast instead
// of stalling for the full generation timeout.
const connectTimeout = 5 * time.Second

// newHTTPClient returns a client with a short connect timeout that gives up on
// a backend once it has sent nothing for timeoutSeconds (0 = never). There is
// deliberately no limit on the whole request: a long prompt or a long reply is
// fine for as long as data or keep-alive pings keep arriving.
func newHTTPClient(timeoutSeconds int) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext
	return &http.Client{
		Transport: &idleTransport{
			base:    transport,
			timeout: time.Duration(timeoutSeconds) * time.Second,
		},
	}
}

// errBackendSilent is the cancellation cause when a backend goes quiet.
var errBackendSilent = errors.New("backend went silent")

// idleTransport cancels a request when the backend sends nothing for timeout,
// both while waiting for the response headers and between reads of the body.
type idleTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t *idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.timeout <= 0 {
		return t.base.RoundTrip(req)
	}
	ctx, cancel := context.WithCancelCause(req.Context())
	silent := fmt.Errorf("%w: nothing received for %s", errBackendSilent, t.timeout)
	timer := time.AfterFunc(t.timeout, func() { cancel(silent) })

	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	timer.Stop()
	if err != nil {
		err = silenceOr(ctx, err)
		cancel(nil)
		return nil, err
	}
	resp.Body = &idleBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, timer: timer, timeout: t.timeout}
	return resp, nil
}

// idleBody runs the timer only while a read is waiting on the backend, so a
// client that is slow to take the reply isn't mistaken for a silent backend.
type idleBody struct {
	io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timer   *time.Timer
	timeout time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.timeout)
	n, err := b.ReadCloser.Read(p)
	b.timer.Stop()
	if err != nil && err != io.EOF {
		err = silenceOr(b.ctx, err)
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}

// silenceOr explains err as the backend going silent if that is what caused it.
func silenceOr(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errBackendSilent) {
		return cause
	}
	return err
}
