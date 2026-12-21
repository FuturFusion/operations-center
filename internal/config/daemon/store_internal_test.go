package config

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/environment/mock"
	"github.com/FuturFusion/operations-center/internal/lifecycle"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// Test_store_update_concurrent ensures a config update is a proper read modify
// write cycle. Concurrent updates of unrelated sections used to lose each other,
// because the lock was released while validation was delegated.
func Test_store_update_concurrent(t *testing.T) {
	InitTest(t, &mock.EnvironmentMock{
		ClusteredFunc:          func() bool { return false },
		HasIncusOSStateDirFunc: func() bool { return false },
	}, nil)

	// Stand in for the real validators, which do DB queries and HTTP requests and
	// therefore keep an update busy long enough for a second one to interleave.
	lifecycle.UpdatesValidateSignal.AddListenerWithErr(func(_ context.Context, _ system.Updates) error {
		time.Sleep(time.Millisecond)

		return nil
	}, t.Name())
	defer lifecycle.UpdatesValidateSignal.RemoveListener(t.Name())

	const rounds = 50

	// Errors are collected instead of asserted, since require must only be used
	// from the goroutine running the test.
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)

	collect := func(err error) {
		mu.Lock()
		defer mu.Unlock()

		if firstErr == nil {
			firstErr = err
		}
	}

	wg.Add(2)

	go func() {
		defer wg.Done()

		for range rounds {
			collect(UpdateLocalNetwork(t.Context(), system.NetworkLocalPut{
				RestServerAddress: "127.0.0.1:8443",
			}))
		}
	}()

	go func() {
		defer wg.Done()

		for range rounds {
			collect(UpdateSecurity(t.Context(), system.SecurityPut{
				TrustedTLSClientCertFingerprints: []string{"fingerprint"},
			}))
		}
	}()

	wg.Wait()

	require.NoError(t, firstErr)

	require.Equal(t, "127.0.0.1:8443", GetLocalNetwork().RestServerAddress)
	require.Equal(t, []string{"fingerprint"}, GetSecurity().TrustedTLSClientCertFingerprints)
}

// Test_store_reload_concurrent ensures a reload reads the stored configuration only after a change in progress is committed.
func Test_store_reload_concurrent(t *testing.T) {
	InitTest(t, &mock.EnvironmentMock{
		ClusteredFunc:          func() bool { return false },
		HasIncusOSStateDirFunc: func() bool { return false },
	}, nil)

	var dbMu sync.Mutex
	db := "old"

	persisting := make(chan struct{})
	release := make(chan struct{})

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			close(persisting)
			<-release

			dbMu.Lock()
			db = newCfg
			dbMu.Unlock()

			return newCfg, nil, nil
		},
		func(context.Context, section, string, string) error { return nil },
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"old",
	)

	updated := make(chan error)
	go func() {
		updated <- s.Update(t.Context(), sectionChanged, func(context.Context, string) string { return "new" })
	}()

	<-persisting

	reloaded := make(chan error)
	go func() {
		reloaded <- s.reload(t.Context(), func(context.Context) (string, error) {
			dbMu.Lock()
			defer dbMu.Unlock()

			return db, nil
		})
	}()

	// Give the reload the chance to read before the change is committed.
	time.Sleep(50 * time.Millisecond)
	close(release)

	require.NoError(t, <-updated)
	require.NoError(t, <-reloaded)
	require.Equal(t, "new", s.Get())
}

// Test_store_reload_during_publish ensures a reload, as requested by another member, doesn't wait for this member's publish.
func Test_store_reload_during_publish(t *testing.T) {
	InitTest(t, &mock.EnvironmentMock{
		ClusteredFunc:          func() bool { return false },
		HasIncusOSStateDirFunc: func() bool { return false },
	}, nil)

	publishing := make(chan struct{})
	release := make(chan struct{})

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, func(context.Context) error {
				close(publishing)
				<-release

				return nil
			}, nil
		},
		func(context.Context, section, string, string) error { return nil },
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"old",
	)

	updated := make(chan error)
	go func() {
		updated <- s.Update(t.Context(), sectionChanged, func(context.Context, string) string { return "new" })
	}()

	<-publishing
	require.Equal(t, "new", s.Get())

	err := s.reload(t.Context(), func(context.Context) (string, error) { return "other", nil })
	require.NoError(t, err)
	require.Equal(t, "other", s.Get())

	close(release)
	require.NoError(t, <-updated)
}

func Test_store_reload_notifyError(t *testing.T) {
	t.Parallel()

	// Setup
	var notified []section

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, nil, nil
		},
		func(_ context.Context, update section, _ string, newCfg string) error {
			notified = append(notified, update)
			if newCfg == "broken" {
				return errors.New("listener failed")
			}

			return nil
		},
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"initial",
	)

	fetch := func(cfg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return cfg, nil }
	}

	// Run test
	errBroken := s.reload(t.Context(), fetch("broken"))
	gotBroken := s.Get()

	errUpdate := s.Update(t.Context(), sectionChanged, func(context.Context, string) string { return "broken" })

	errFetch := s.reload(t.Context(), func(context.Context) (string, error) { return "", errors.New("fetch failed") })

	errFine := s.reload(t.Context(), fetch("fine"))
	gotFine := s.Get()

	errAgain := s.reload(t.Context(), fetch("fine"))

	// Assert
	require.ErrorContains(t, errBroken, "listener failed", "a listener failing to apply a reloaded config is reported, so the publishing member reverts the change")
	require.Equal(t, "broken", gotBroken, "the reloaded config is committed before the listeners run")
	require.NoError(t, errUpdate, "a change of this member only logs a failing listener")
	require.ErrorContains(t, errFetch, "fetch failed", "a failed fetch is reported")
	require.NoError(t, errFine, "the reload after a failed one succeeds")
	require.Equal(t, "fine", gotFine, "the reload after a failed one commits the config")
	require.NoError(t, errAgain, "a reload without a failure before succeeds")
	require.Equal(t, []section{sectionChanged, sectionChanged, sectionChanged, sectionReapply, sectionChanged}, notified, "the reload after a failed one notifies the changed sections, then every section, also after a failed fetch, then only the changed ones again")
}

func Test_store_reload_retryError(t *testing.T) {
	t.Parallel()

	// Setup
	var notified []section

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, nil, nil
		},
		func(_ context.Context, update section, _ string, newCfg string) error {
			notified = append(notified, update)
			if newCfg == "broken" || update == sectionReapply {
				return errors.New("listener failed")
			}

			return nil
		},
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"initial",
	)

	fetch := func(cfg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return cfg, nil }
	}

	// Run test
	errBroken := s.reload(t.Context(), fetch("broken"))
	errOther := s.reload(t.Context(), fetch("other"))
	errAgain := s.reload(t.Context(), fetch("other"))

	// Assert
	require.ErrorContains(t, errBroken, "listener failed", "a failure of a changed section is reported")
	require.NoError(t, errOther, "a failed retry of the other sections does not revert the change")
	require.NoError(t, errAgain, "a failed retry is not reported")
	require.Equal(t, []section{sectionChanged, sectionChanged, sectionReapply, sectionChanged, sectionReapply}, notified, "a failed retry is retried at the next reload")
}

func Test_store_reload_failedAgain(t *testing.T) {
	t.Parallel()

	// Setup
	var notified []section

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, nil, nil
		},
		func(_ context.Context, update section, oldCfg string, newCfg string) error {
			notified = append(notified, update)
			if newCfg == "broken" && (update == sectionReapply || oldCfg != newCfg) {
				return errors.New("listener failed")
			}

			return nil
		},
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"initial",
	)

	fetch := func(cfg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return cfg, nil }
	}

	// Run test
	errBroken := s.reload(t.Context(), fetch("broken"))
	errAgain := s.reload(t.Context(), fetch("broken"))
	errFine := s.reload(t.Context(), fetch("fine"))
	errFineAgain := s.reload(t.Context(), fetch("fine"))

	// Assert
	require.ErrorContains(t, errBroken, "listener failed", "a failure of a changed section is reported")
	require.ErrorContains(t, errAgain, "listener failed", "a failed retry of the config that failed before is reported, so the publishing member reverts it")
	require.NoError(t, errFine, "the reload of another config succeeds")
	require.NoError(t, errFineAgain, "the reload after a successful retry succeeds")
	require.Equal(t, []section{sectionChanged, sectionChanged, sectionReapply, sectionChanged, sectionReapply, sectionChanged}, notified, "the reload of the failed config retries every section until a retry succeeds")
}

func Test_store_reload_retryLimit(t *testing.T) {
	t.Parallel()

	// Setup
	var notified []section

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, nil, nil
		},
		func(_ context.Context, update section, _ string, newCfg string) error {
			notified = append(notified, update)
			if newCfg == "broken" || update == sectionReapply {
				return errors.New("listener failed")
			}

			return nil
		},
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"initial",
	)

	fetch := func(cfg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return cfg, nil }
	}

	// Run test
	errBroken := s.reload(t.Context(), fetch("broken"))

	errsRetry := make([]error, 0, reloadRetries)
	for range reloadRetries {
		errsRetry = append(errsRetry, s.reload(t.Context(), fetch("other")))
	}

	notifiedRetries := notified
	notified = nil

	errAfter := s.reload(t.Context(), fetch("other"))
	errBrokenAgain := s.reload(t.Context(), fetch("broken"))
	errRetryAgain := s.reload(t.Context(), fetch("other"))

	// Assert
	require.ErrorContains(t, errBroken, "listener failed", "a failure of a changed section is reported")
	require.Equal(t, make([]error, reloadRetries), errsRetry, "a failed retry is not reported")
	require.Equal(t, append([]section{sectionChanged}, slices.Repeat([]section{sectionChanged, sectionReapply}, reloadRetries)...), notifiedRetries, "the reloads retry the failed listeners up to the limit")
	require.NoError(t, errAfter, "the reload after the limit succeeds")
	require.ErrorContains(t, errBrokenAgain, "listener failed", "a new failure of a changed section is reported")
	require.NoError(t, errRetryAgain, "a failed retry after a new failure is not reported")
	require.Equal(t, []section{sectionChanged, sectionChanged, sectionChanged, sectionReapply}, notified, "the reloads stop retrying after the limit, until a changed section fails again")
}

func Test_store_reload_retryLimitFailedConfig(t *testing.T) {
	t.Parallel()

	// Setup
	var notified []section

	s := newStore(nil,
		func(_ context.Context, _ section, _ string, newCfg string) (string, publishFunc, error) {
			return newCfg, nil, nil
		},
		func(_ context.Context, update section, oldCfg string, newCfg string) error {
			notified = append(notified, update)
			if newCfg == "broken" && (update == sectionReapply || oldCfg != newCfg) {
				return errors.New("listener failed")
			}

			return nil
		},
		func(cfg string) (string, error) { return cfg, nil },
		func(context.Context, localConfig, string, string, enver) error { return nil },
		"initial",
	)

	fetch := func(cfg string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return cfg, nil }
	}

	// Run test
	errBroken := s.reload(t.Context(), fetch("broken"))

	errsRetry := make([]error, 0, reloadRetries)
	for range reloadRetries {
		errsRetry = append(errsRetry, s.reload(t.Context(), fetch("broken")))
	}

	notifiedRetries := notified
	notified = nil

	errAfter := s.reload(t.Context(), fetch("broken"))

	// Assert
	require.ErrorContains(t, errBroken, "listener failed", "a failure of a changed section is reported")
	require.Len(t, errsRetry, reloadRetries, "every retry returns")

	for i, err := range errsRetry {
		require.ErrorContains(t, err, "listener failed", "failed retry %d of the config that failed before is reported, including the last one", i+1)
	}

	require.Equal(t, append([]section{sectionChanged}, slices.Repeat([]section{sectionChanged, sectionReapply}, reloadRetries)...), notifiedRetries, "the reloads retry the failed listeners up to the limit")
	require.NoError(t, errAfter, "the reload after the limit does not retry, so it reports no failure")
	require.Equal(t, []section{sectionChanged}, notified, "the reload after the limit only notifies the changed sections")
}
