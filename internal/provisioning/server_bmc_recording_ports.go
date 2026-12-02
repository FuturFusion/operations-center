package provisioning

import (
	"context"
	"io"

	"github.com/FuturFusion/operations-center/shared/api"
)

// BMCRecordingRepo stores the recordings of the BMC exchanges of deployments on this member.
// The database ID of the server is the key, so a rename keeps the recordings.
type BMCRecordingRepo interface {
	// Open creates the recording or reopens it for appending. It fails for a
	// recording that has ended or has a gap.
	Open(ctx context.Context, server Server, deployment ServerDeployment) (BMCRecordingSession, error)
	// GetAll returns the manifests, the newest first. A recording without a
	// readable manifest is returned as incomplete, so every member can find it.
	GetAll(ctx context.Context, serverID int64) ([]api.BMCRecordingManifest, error)
	GetByID(ctx context.Context, serverID int64, id string) (*api.BMCRecordingManifest, error)
	// GetArchive returns a zip of the recording with the given manifest. A nil
	// rewrite returns the exchanges as recorded.
	GetArchive(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, rewrite *BMCRecordingRewrite) (_ io.ReadCloser, size int, _ error)
	// GetFile returns a file of the recording, the given manifest for the manifest file.
	GetFile(ctx context.Context, serverID int64, manifest api.BMCRecordingManifest, filename string) (_ io.ReadCloser, size int64, _ error)
	// GetServerIDs returns the IDs of the servers with stored recordings.
	GetServerIDs(ctx context.Context) ([]int64, error)
	// GetIDs returns the IDs of the recordings, including the ones without a
	// readable manifest, the oldest first.
	GetIDs(ctx context.Context, serverID int64) ([]string, error)
	// InterruptAll marks all recordings that have not ended as incomplete. No
	// recording must be open.
	InterruptAll(ctx context.Context, reason string) error
	DeleteByID(ctx context.Context, serverID int64, id string) error
	DeleteAll(ctx context.Context, serverID int64) error
}

// BMCRecordingSession is an open recording.
type BMCRecordingSession interface {
	BMCRecorder

	// Finalize closes the recording as complete, with the outcome of the
	// deployment. It has no effect on a recording that is already closed.
	Finalize(ctx context.Context, deployment ServerDeployment) error

	// Interrupt closes the recording as incomplete. The first reason is kept. A
	// further call tries to store the reason again. It has no effect on a
	// finalized recording.
	Interrupt(ctx context.Context, reason string) error

	// Interrupted reports if the recording is closed as incomplete. A failed
	// write also interrupts it.
	Interrupted() bool
}

// BMCRecordingMemberPort gives access to the recordings on the cluster members.
type BMCRecordingMemberPort interface {
	// LocalMemberID returns the ID of this member.
	LocalMemberID(ctx context.Context) (int64, error)

	// GetAllFromOthers returns the recordings on each of the other members.
	GetAllFromOthers(ctx context.Context, serverName string) ([]BMCRecordingMember, error)
}
