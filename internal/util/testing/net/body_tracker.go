package net

import (
	"io"
	"net/http"
	"sync"
	"sync/atomic"
)

// BodyTracker is an http.RoundTripper that counts the response bodies, which
// are not closed.
type BodyTracker struct {
	open atomic.Int64
}

var _ http.RoundTripper = &BodyTracker{}

// RoundTrip implements http.RoundTripper.
func (b *BodyTracker) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	b.open.Add(1)
	resp.Body = &trackedBody{
		ReadCloser: resp.Body,
		onClose:    sync.OnceFunc(func() { b.open.Add(-1) }),
	}

	return resp, nil
}

// Open returns the number of response bodies, which are not closed.
func (b *BodyTracker) Open() int {
	return int(b.open.Load())
}

type trackedBody struct {
	io.ReadCloser

	onClose func()
}

func (t *trackedBody) Close() error {
	t.onClose()

	return t.ReadCloser.Close()
}
