package server_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	adapterMock "github.com/FuturFusion/operations-center/internal/provisioning/adapter/mock"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestServerService_DeployByNameRecordBMCDuringStep(t *testing.T) {
	ctx := t.Context()

	// Setup
	var blockNext atomic.Bool

	inStep := make(chan struct{})
	release := make(chan struct{})

	w := setupDeploymentWorld(t, ctx, deploymentWorldConfig{
		forceReboot:  true,
		resolution:   deploymentTestResolution(),
		bmcRecording: &fakeBMCRecordingRepo{t: t},
		wrapBMCClient: func(client *adapterMock.BMCServerClientPortMock) {
			getData := client.GetDataFunc
			client.GetDataFunc = func(ctx context.Context, server provisioning.Server) (api.BMCData, error) {
				// Only the call of the first step blocks.
				if blockNext.CompareAndSwap(true, false) {
					close(inStep)
					<-release
				}

				return getData(ctx, server)
			}
		},
	})

	request := deploymentTestRequest(w.tokenUUID)
	request.RecordBMC = true

	require.NoError(t, w.service.DeployByName(ctx, worldServerName, request))

	blockNext.Store(true)

	stepDone := make(chan error, 1)
	go func() { stepDone <- w.service.DeploymentControlLoop(ctx, nil) }()

	<-inStep

	// Run test
	start := time.Now()
	err := w.service.DeployByName(ctx, worldServerName, request)
	elapsed := time.Since(start)

	close(release)
	errStep := <-stepDone

	// Assert
	errassert.OperationNotPermittedErrorContains("only an unregistered server can be deployed")(t, err)
	require.Less(t, elapsed, config.ServerDeploymentLockTimeout, "a running deployment is rejected without waiting for its step")
	require.NoError(t, errStep)
}
