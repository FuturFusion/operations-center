package authn

import (
	"net/http"
	"sync/atomic"
)

type Auther interface {
	Auth(w http.ResponseWriter, r *http.Request) (trusted bool, username string, protocol string, _ error)
}

// Authenticator authenticates requests. Copies of an Authenticator share its configuration, which Replace swaps while requests are served.
type Authenticator struct {
	current *atomic.Pointer[authenticatorConfig]
}

type authenticatorConfig struct {
	authers []Auther

	checkTrustedForward func(r *http.Request) bool

	starting bool
	// started is closed once a configuration replaces the starting one.
	started chan struct{}
}

type Option func(a *authenticatorConfig)

// WithTrustedForward sets the trusted forwarded request checker for requests forwarded from cluster members.
func WithTrustedForward(checkTrustedForward func(r *http.Request) bool) Option {
	return func(a *authenticatorConfig) {
		a.checkTrustedForward = checkTrustedForward
	}
}

// WithStarting flags the authenticator to indicate the daemon is still starting.
func WithStarting() Option {
	return func(a *authenticatorConfig) {
		a.starting = true
		a.started = make(chan struct{})
	}
}

func New(authers []Auther, opts ...Option) Authenticator {
	cfg := &authenticatorConfig{
		authers: authers,
	}

	for _, opt := range opts {
		opt(cfg)
	}

	a := Authenticator{current: &atomic.Pointer[authenticatorConfig]{}}
	a.current.Store(cfg)

	return a
}

// Replace makes a and all its copies authenticate the next requests like other. It releases the requests held while starting.
func (a Authenticator) Replace(other Authenticator) {
	next := other.current.Load()
	previous := a.current.Swap(next)

	if previous != next && previous.started != nil {
		close(previous.started)
	}
}
