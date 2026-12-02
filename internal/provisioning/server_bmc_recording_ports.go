package provisioning

import (
	"context"
	"io"

	"github.com/FuturFusion/operations-center/shared/api"
)

// BMCRecordingRepo stores the recordings of the BMC exchanges of deployments.
// The database ID of the server is the key, so a rename keeps the recordings.
type BMCRecordingRepo interface {
	// Open creates the recording or reopens it for appending after a restart.
	Open(ctx context.Context, server Server, deployment ServerDeployment) (BMCRecordingSession, error)
	GetAll(ctx context.Context, serverID int64) ([]api.BMCRecordingManifest, error)
	GetByID(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error)
	// GetArchive returns a zip of the recording. A nil rewrite returns it as recorded.
	GetArchive(ctx context.Context, serverID int64, id string, rewrite *BMCRecordingRewrite) (_ io.ReadCloser, size int, _ error)
	GetFile(ctx context.Context, serverID int64, id string, filename string) (_ io.ReadCloser, size int64, _ error)
	DeleteByID(ctx context.Context, serverID int64, id string) error
	DeleteAll(ctx context.Context, serverID int64) error
}

// BMCRecordingSession is an open recording.
type BMCRecordingSession interface {
	BMCRecorder

	// Finalize writes the manifest with the outcome and closes the recording.
	// A zero deployment keeps the stored outcome and only adds the counts.
	Finalize(ctx context.Context, deployment ServerDeployment) error
}
