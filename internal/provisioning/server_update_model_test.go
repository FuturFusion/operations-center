package provisioning_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServerUpdate_claim(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 14, 8, 0, 0, 0, time.UTC)

	// A server, that does not take part in a run, has no record at all, and every
	// accessor tolerates that.
	var absent *provisioning.ServerUpdate
	require.False(t, absent.IsActive())
	require.False(t, absent.RebootOwed())
	require.False(t, absent.KeepsEvacuated())
	require.Equal(t, provisioning.ServerUpdateStepNone, absent.InFlightStep(now))

	serverUpdate := &provisioning.ServerUpdate{StartedAt: now}

	// A triggered step is in flight for as long as it has been granted.
	serverUpdate.Claim(now, provisioning.ServerUpdateStepEvacuate)
	require.Equal(t, 1, serverUpdate.Retries)
	require.Equal(t, provisioning.ServerUpdateStepEvacuate, serverUpdate.InFlightStep(now))
	require.Equal(t, provisioning.ServerUpdateStepEvacuate, serverUpdate.InFlightStep(now.Add(config.ClusterRollingUpdateEvacuateTimeout)))

	// Beyond it, nothing is going to report its outcome anymore.
	require.Equal(t, provisioning.ServerUpdateStepNone, serverUpdate.InFlightStep(now.Add(config.ClusterRollingUpdateEvacuateTimeout+time.Second)))

	// A reported failure ends the attempt but keeps the budget, so the retries of
	// one step accumulate no matter how far apart the attempts are.
	serverUpdate.Fail(now, provisioning.ServerUpdateStepEvacuate, boom.Error)
	require.Equal(t, 1, serverUpdate.Retries)
	require.Equal(t, boom.Error.Error(), serverUpdate.FirstError)
	require.Equal(t, boom.Error.Error(), serverUpdate.LastError)
	require.Equal(t, provisioning.ServerUpdateStepNone, serverUpdate.InFlightStep(now))

	// The next attempt of the same step backs off from the failed one.
	require.Equal(t, time.Minute, serverUpdate.RetryBackoffRemaining(now, time.Minute))
	require.Zero(t, serverUpdate.RetryBackoffRemaining(now.Add(time.Minute), time.Minute))

	// The first error is the one, which describes the actual problem, so a later,
	// derived failure does not overwrite it.
	serverUpdate.Fail(now, provisioning.ServerUpdateStepEvacuate, errors.New("derived failure"))
	require.Equal(t, boom.Error.Error(), serverUpdate.FirstError)
	require.Equal(t, "derived failure", serverUpdate.LastError)

	serverUpdate.Claim(now.Add(time.Hour), provisioning.ServerUpdateStepEvacuate)
	require.Equal(t, 2, serverUpdate.Retries)

	// An outcome reported for another step does not retire the current one.
	serverUpdate.Release(provisioning.ServerUpdateStepRestore)
	require.Equal(t, provisioning.ServerUpdateStepEvacuate, serverUpdate.Step)

	// Advancing to the next step starts with a full budget again.
	serverUpdate.Release(provisioning.ServerUpdateStepEvacuate)
	require.Equal(t, provisioning.ServerUpdateStepNone, serverUpdate.Step)
	require.Zero(t, serverUpdate.Retries)
	require.Empty(t, serverUpdate.FirstError)
	require.Empty(t, serverUpdate.LastError)
	require.Zero(t, serverUpdate.FailedAt)
	require.Zero(t, serverUpdate.RetryBackoffRemaining(now, time.Minute))

	serverUpdate.Claim(now, provisioning.ServerUpdateStepRestore)
	require.Equal(t, 1, serverUpdate.Retries)
}

func TestServerUpdate_RunningStatusDetail(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		serverUpdate *provisioning.ServerUpdate

		wantDetail api.ServerStatusDetail
		wantOK     bool
	}{
		{
			name:         "no record",
			serverUpdate: nil,

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "no step in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "evacuate in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now},

			wantDetail: api.ServerStatusDetailReadyEvacuating,
			wantOK:     true,
		},
		{
			name:         "restore in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepRestore, StepTriggeredAt: now},

			wantDetail: api.ServerStatusDetailReadyRestoring,
			wantOK:     true,
		},
		{
			name:         "restore released, outcome pending",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, RestoreTriggeredAt: now},

			wantDetail: api.ServerStatusDetailReadyRestoring,
			wantOK:     true,
		},
		{
			name:         "restore released, outcome not reported in time",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, RestoreTriggeredAt: now.Add(-config.ClusterRollingUpdateRestoreTimeout - time.Second)},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "restore attempt failed to trigger",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepRestore, FailedAt: now, RestoreTriggeredAt: now},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "evacuate timed out",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now.Add(-config.ClusterRollingUpdateEvacuateTimeout - time.Second)},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "update in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepUpdate, StepTriggeredAt: now},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
		{
			name:         "reboot in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepReboot, StepTriggeredAt: now},

			wantDetail: api.ServerStatusDetailNone,
			wantOK:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			detail, ok := tc.serverUpdate.RunningStatusDetail(now)

			// Assert
			require.Equal(t, tc.wantDetail, detail, "status detail of the running step")
			require.Equal(t, tc.wantOK, ok, "whether a step keeps running while the server does not answer")
		})
	}
}

func TestServerUpdate_AcceptAlreadyRunning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		serverUpdate *provisioning.ServerUpdate
		argStep      provisioning.ServerUpdateStep

		wantAccepted bool
		want         *provisioning.ServerUpdate
	}{
		{
			name:         "no record",
			serverUpdate: nil,
			argStep:      provisioning.ServerUpdateStepEvacuate,

			wantAccepted: false,
			want:         nil,
		},
		{
			name:         "first time",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 1},
			argStep:      provisioning.ServerUpdateStepEvacuate,

			wantAccepted: true,
			want:         &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 1, FirstError: "", LastError: boom.Error.Error(), AlreadyRunningAccepted: true},
		},
		{
			name:         "first time after a failed attempt",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 2, FirstError: "earlier error", LastError: "earlier error", FailedAt: now},
			argStep:      provisioning.ServerUpdateStepEvacuate,

			wantAccepted: true,
			want:         &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 2, FirstError: "earlier error", LastError: boom.Error.Error(), FailedAt: now, AlreadyRunningAccepted: true},
		},
		{
			name:         "second time",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 2, LastError: "already evacuating", AlreadyRunningAccepted: true},
			argStep:      provisioning.ServerUpdateStepEvacuate,

			wantAccepted: false,
			want:         &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 2, LastError: "already evacuating", AlreadyRunningAccepted: true},
		},
		{
			name:         "other step",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepRestore, StepTriggeredAt: now, Retries: 1},
			argStep:      provisioning.ServerUpdateStepEvacuate,

			wantAccepted: false,
			want:         &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepRestore, StepTriggeredAt: now, Retries: 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			accepted := tc.serverUpdate.AcceptAlreadyRunning(tc.argStep, boom.Error)

			// Assert
			require.Equal(t, tc.wantAccepted, accepted, "an earlier attempt, which is still running, is accepted once per step")
			require.Equal(t, tc.want, tc.serverUpdate, "the step stays in flight and only the last error changes")
		})
	}
}

func TestServerUpdate_alreadyRunningAcceptedIsReset(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		run  func(u *provisioning.ServerUpdate)

		wantAlreadyRunningAccepted bool
	}{
		{
			name: "failed attempt of the same step",
			run: func(u *provisioning.ServerUpdate) {
				u.Fail(now, provisioning.ServerUpdateStepEvacuate, boom.Error)
			},

			wantAlreadyRunningAccepted: true,
		},
		{
			name: "next attempt of the same step",
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
			},

			wantAlreadyRunningAccepted: true,
		},
		{
			name: "next step",
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepReboot)
			},

			wantAlreadyRunningAccepted: false,
		},
		{
			name: "release",
			run: func(u *provisioning.ServerUpdate) {
				u.Release(provisioning.ServerUpdateStepEvacuate)
			},

			wantAlreadyRunningAccepted: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverUpdate := &provisioning.ServerUpdate{StartedAt: now, Step: provisioning.ServerUpdateStepEvacuate, StepTriggeredAt: now, Retries: 1, AlreadyRunningAccepted: true}

			// Run test
			tc.run(serverUpdate)

			// Assert
			require.Equal(t, tc.wantAlreadyRunningAccepted, serverUpdate.AlreadyRunningAccepted, "an earlier attempt, which is still running, is accepted once per step")
		})
	}
}

func TestServerUpdate_FailureReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		serverUpdate *provisioning.ServerUpdate

		want string
	}{
		{
			name:         "no record",
			serverUpdate: nil,

			want: "",
		},
		{
			name:         "no error",
			serverUpdate: &provisioning.ServerUpdate{Step: provisioning.ServerUpdateStepEvacuate},

			want: "",
		},
		{
			name:         "first error",
			serverUpdate: &provisioning.ServerUpdate{Step: provisioning.ServerUpdateStepEvacuate, FirstError: "first error", LastError: "last error"},

			want: "first error",
		},
		{
			name:         "only last error",
			serverUpdate: &provisioning.ServerUpdate{Step: provisioning.ServerUpdateStepEvacuate, FirstError: "", LastError: "last error"},

			want: "last error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.serverUpdate.FailureReason()

			// Assert
			require.Equal(t, tc.want, got, "the first error describes the cause, the last error is the fallback")
		})
	}
}

func TestServerUpdate_RestoreFailure(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	otherErr := errors.New("Cluster member is not evacuated")

	activeRun := func() *provisioning.ServerUpdate {
		return &provisioning.ServerUpdate{StartedAt: now}
	}

	failedRestore := func() *provisioning.ServerUpdate {
		u := activeRun()
		u.Claim(now, provisioning.ServerUpdateStepRestore)
		u.FailRestore(boom.Error)

		return u
	}

	tests := []struct {
		name         string
		serverUpdate func() *provisioning.ServerUpdate
		run          func(u *provisioning.ServerUpdate)

		wantRestoreFailure        string
		wantRestoreOutcomePending bool
		wantRestoreSettling       bool
	}{
		{
			name:         "restore triggered",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: true,
			wantRestoreSettling:       true,
		},
		{
			name:         "restore triggered beyond its timeout",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now.Add(-provisioning.ServerUpdateStepRestore.Timeout()-time.Second), provisioning.ServerUpdateStepRestore)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       true,
		},
		{
			name:         "restore failed",
			serverUpdate: failedRestore,
			run:          func(u *provisioning.ServerUpdate) {},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "restore failed after the release of the restore",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.Release(provisioning.ServerUpdateStepRestore)
				u.FailRestore(boom.Error)
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "restore attempt failed without an outcome",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.Fail(now, provisioning.ServerUpdateStepRestore, boom.Error)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: true,
			wantRestoreSettling:       true,
		},
		{
			name:         "evacuation failed",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
				u.Fail(now, provisioning.ServerUpdateStepEvacuate, boom.Error)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name: "restore failed outside of a run",
			serverUpdate: func() *provisioning.ServerUpdate {
				return &provisioning.ServerUpdate{}
			},
			run: func(u *provisioning.ServerUpdate) {
				u.FailRestore(boom.Error)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "late failure of a restore, that the run has not triggered",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.FailRestore(boom.Error)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "late success of a restore, that the run has not triggered",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.SucceedRestore(now)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "release of the restore",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Release(provisioning.ServerUpdateStepRestore)
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "release of everything",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.ReleaseAll()
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "next attempt of the restore triggered",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: true,
			wantRestoreSettling:       true,
		},
		{
			name:         "next attempt of the restore failed",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.FailRestore(otherErr)
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "next attempt of the restore succeeded",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.SucceedRestore(now)
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       true,
		},
		{
			name:         "restore succeeded and settled",
			serverUpdate: activeRun,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.SucceedRestore(now)
				u.SettleRestore()
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "wait for the outcome of the next attempt ended",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.SettleRestore()
			},

			wantRestoreFailure:        boom.Error.Error(),
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name:         "end of the run",
			serverUpdate: failedRestore,
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.EndRun()
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
		{
			name: "nil",
			serverUpdate: func() *provisioning.ServerUpdate {
				return nil
			},
			run: func(u *provisioning.ServerUpdate) {
				u.SucceedRestore(now)
				u.SettleRestore()
			},

			wantRestoreFailure:        "",
			wantRestoreOutcomePending: false,
			wantRestoreSettling:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			serverUpdate := tc.serverUpdate()

			// Run test
			tc.run(serverUpdate)

			// Assert
			require.Equal(t, tc.wantRestoreFailure, serverUpdate.RestoreFailure(), "only a successful restore or the end of the run drops the first failed restore")
			require.Equal(t, tc.wantRestoreOutcomePending, serverUpdate.RestoreOutcomePending(now), "the outcome is pending from the trigger until it is reported or the restore times out")
			require.Equal(t, tc.wantRestoreSettling, serverUpdate.RestoreSettling(), "the restore settles from the trigger until the run has waited for the post restore delay")
		})
	}
}

func TestServerUpdate_EvacuatedByRun(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		serverUpdate *provisioning.ServerUpdate
		run          func(u *provisioning.ServerUpdate)

		wantEvacuatedByRun bool
		wantKeepEvacuated  bool
		wantIsEmpty        bool
	}{
		{
			name:         "evacuation triggered",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
			},

			wantEvacuatedByRun: true,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "evacuation triggered for a server to keep evacuated",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, KeepEvacuated: true},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
			},

			wantEvacuatedByRun: true,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "in service while the evacuation is in flight",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
				u.ObserveInService(now)
			},

			wantEvacuatedByRun: true,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "in service after the evacuation failed",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
				u.Fail(now, provisioning.ServerUpdateStepEvacuate, boom.Error)
				u.ObserveInService(now)
			},

			wantEvacuatedByRun: false,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "in service while the restore settles",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now, EvacuatedByRun: true},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepRestore)
				u.Release(provisioning.ServerUpdateStepRestore)
				u.ObserveInService(now)
			},

			wantEvacuatedByRun: true,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "end of the run while evacuated",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
				u.EndRun()
			},

			wantEvacuatedByRun: true,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
		{
			name:         "back in service",
			serverUpdate: &provisioning.ServerUpdate{StartedAt: now},
			run: func(u *provisioning.ServerUpdate) {
				u.Claim(now, provisioning.ServerUpdateStepEvacuate)
				u.EndRun()
				u.ClearEvacuatedByRun()
			},

			wantEvacuatedByRun: false,
			wantKeepEvacuated:  false,
			wantIsEmpty:        true,
		},
		{
			name:         "nil",
			serverUpdate: nil,
			run: func(u *provisioning.ServerUpdate) {
				u.ObserveInService(now)
			},

			wantEvacuatedByRun: false,
			wantKeepEvacuated:  false,
			wantIsEmpty:        false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			tc.run(tc.serverUpdate)

			// Assert
			require.Equal(t, tc.wantEvacuatedByRun, tc.serverUpdate.WasEvacuatedByRun(), "the evacuation outlives the run until the server is back in service")
			require.Equal(t, tc.wantKeepEvacuated, tc.serverUpdate.KeepsEvacuated(), "a server evacuated by a run is not kept evacuated")
			require.Equal(t, tc.wantIsEmpty, tc.serverUpdate.IsEmpty(), "the record is kept as long as it holds the evacuation")
		})
	}
}
