package localrecording_test

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/repo/localrecording"
	"github.com/FuturFusion/operations-center/internal/util/testing/fsroot"
	"github.com/FuturFusion/operations-center/internal/version"
	"github.com/FuturFusion/operations-center/shared/api"
)

var (
	startedAt = time.Date(2026, 10, 27, 8, 15, 0, 0, time.UTC)
	now       = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
)

const (
	recordingID = "20261027T081500Z"

	serverID  int64 = 7
	serverDir       = "7"
)

func newTestRepo(t *testing.T) (provisioning.BMCRecordingRepo, string) {
	t.Helper()

	storageDir := filepath.Join(t.TempDir(), "bmc-recordings")
	require.NoError(t, os.Mkdir(storageDir, 0o700))

	repo := localrecording.New(fsroot.Open(t, storageDir), localrecording.WithNow(func() time.Time { return now }))

	return repo, storageDir
}

func testServer() provisioning.Server {
	return provisioning.Server{
		ID:   serverID,
		Name: "server01",
		BMCConfig: api.BMCConfig{
			Endpoint: "https://bmc.example.com",
			Username: "admin",
			Password: "secret-password",
		},
		BMCData: api.BMCData{
			ServerSerialNumber: "SN123456",
			ServerModel:        "Model X",
		},
	}
}

func testDeployment(startedAt time.Time) provisioning.ServerDeployment {
	return provisioning.ServerDeployment{
		State: api.ServerDeploymentStateApplyBIOS,
		Request: provisioning.ServerDeploymentRequest{
			TokenUUID: uuid.MustParse("8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f"),
			Seed:      "seed01",
			ImageType: api.ImageTypeISO,
			Channel:   "stable",
		},
		MediaURL:  "https://oc.example.com/media/seed01.iso",
		StartedAt: startedAt,
	}
}

func readLines(t *testing.T, path string) []api.BMCRecordingExchange {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	var exchanges []api.BMCRecordingExchange

	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		var exchange api.BMCRecordingExchange
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &exchange))

		exchanges = append(exchanges, exchange)
	}

	return exchanges
}

func readManifestFile(t *testing.T, path string) api.BMCRecordingManifest {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	var manifest api.BMCRecordingManifest
	require.NoError(t, json.Unmarshal(content, &manifest))

	return manifest
}

func TestBMCRecording_Open(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	dir := filepath.Join(storageDir, serverDir, recordingID)

	// Run test
	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	defer func() { _ = session.Finalize(t.Context(), testDeployment(startedAt)) }()

	// Assert
	require.FileExists(t, filepath.Join(dir, "exchanges.jsonl"))

	content, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	require.NoError(t, err)
	require.NotContains(t, string(content), "secret-password", "the BMC password never enters the manifest")
	require.NotContains(t, string(content), `"admin"`, "the BMC username never enters the manifest")

	require.Equal(t, api.BMCRecordingManifest{
		FormatVersion:           api.BMCRecordingFormatVersion,
		Server:                  "server01",
		RecordingID:             recordingID,
		Status:                  api.BMCRecordingStatusRecording,
		OperationsCenterVersion: version.Version,
		StartedAt:               startedAt,
		Request:                 testDeployment(startedAt).Request.ToAPI(),
		BMCData:                 testServer().BMCData,
		BMCEndpoint:             "https://bmc.example.com",
		MediaURLs:               []string{"https://oc.example.com/media/seed01.iso"},
	}, readManifestFile(t, filepath.Join(dir, "manifest.json")))

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the recording directory is private")
}

func TestBMCRecording_RecordAndFinalize(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	dir := filepath.Join(storageDir, serverDir, recordingID)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	deployment := testDeployment(startedAt)
	deployment.State = api.ServerDeploymentStateCompleted
	deployment.SecureBootMediaURL = "https://oc.example.com/media/secure-boot.iso"
	deployment.History = []api.ServerDeploymentStep{{State: api.ServerDeploymentStateApplyBIOS, EnteredAt: startedAt}}

	// Run test
	session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET", Status: 200})
	session.Record(t.Context(), api.BMCRecordingExchange{Method: "PATCH", Status: 200, ResponseTruncated: true})
	statsBeforeFinalize := session.Stats()

	err = session.Finalize(t.Context(), deployment)
	require.NoError(t, err)

	session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET", Status: 200})
	errAgain := session.Finalize(t.Context(), deployment)

	// Assert
	exchanges := readLines(t, filepath.Join(dir, "exchanges.jsonl"))
	require.Len(t, exchanges, 2, "the exchange after finalize is dropped")
	require.Equal(t, int64(1), exchanges[0].Sequence)
	require.Equal(t, int64(2), exchanges[1].Sequence)

	info, err := os.Stat(filepath.Join(dir, "exchanges.jsonl"))
	require.NoError(t, err)
	require.Equal(t, provisioning.BMCRecordingStats{Exchanges: 2, Bytes: info.Size(), TruncatedExchanges: 1}, statsBeforeFinalize)
	require.Equal(t, statsBeforeFinalize, session.Stats())
	require.NoError(t, errAgain, "a second finalize is harmless")

	manifest := readManifestFile(t, filepath.Join(dir, "manifest.json"))
	require.Equal(t, api.BMCRecordingStatusComplete, manifest.Status)
	require.Empty(t, manifest.IncompleteReason)
	require.Equal(t, now, manifest.FinishedAt, "without a finish time of the deployment the clock is used")
	require.Equal(t, api.ServerDeploymentStateCompleted, manifest.FinalState)
	require.Equal(t, deployment.History, manifest.History)
	require.Equal(t, []string{"https://oc.example.com/media/seed01.iso", "https://oc.example.com/media/secure-boot.iso"}, manifest.MediaURLs)
	require.Equal(t, int64(2), manifest.Exchanges)
	require.Equal(t, info.Size(), manifest.Bytes)
	require.Equal(t, int64(1), manifest.TruncatedExchanges)
}

func TestBMCRecording_Reopen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string)

		assertErr            require.ErrorAssertionFunc
		wantStatus           api.BMCRecordingStatus
		wantIncompleteReason string
		wantLines            int
	}{
		{
			name: "success - continues after a restart",
			setup: func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string) {
				t.Helper()
			},

			assertErr:            require.NoError,
			wantStatus:           api.BMCRecordingStatusRecording,
			wantIncompleteReason: "",
			wantLines:            3,
		},
		{
			name: "error - complete recording",
			setup: func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string) {
				t.Helper()

				require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))
			},

			assertErr:            require.Error,
			wantStatus:           api.BMCRecordingStatusComplete,
			wantIncompleteReason: "",
			wantLines:            3,
		},
		{
			name: "error - interrupted recording",
			setup: func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string) {
				t.Helper()

				require.NoError(t, session.Interrupt(t.Context(), provisioning.BMCRecordingReasonLeaderChange))
			},

			assertErr:            require.Error,
			wantStatus:           api.BMCRecordingStatusIncomplete,
			wantIncompleteReason: provisioning.BMCRecordingReasonLeaderChange,
			wantLines:            3,
		},
		{
			name: "error - partial last line",
			setup: func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string) {
				t.Helper()

				appendFile(t, path, `{"sequence":4,"method":"GE`)
			},

			assertErr:            require.Error,
			wantStatus:           api.BMCRecordingStatusIncomplete,
			wantIncompleteReason: provisioning.BMCRecordingReasonDamaged,
			wantLines:            3,
		},
		{
			name: "error - invalid line between exchanges",
			setup: func(t *testing.T, repo provisioning.BMCRecordingRepo, session provisioning.BMCRecordingSession, path string) {
				t.Helper()

				appendFile(t, path, `{"sequence":4,"meth`+"\n"+`{"sequence":5}`+"\n")
			},

			assertErr:            require.Error,
			wantStatus:           api.BMCRecordingStatusIncomplete,
			wantIncompleteReason: provisioning.BMCRecordingReasonDamaged,
			wantLines:            5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo, storageDir := newTestRepo(t)
			dir := filepath.Join(storageDir, serverDir, recordingID)
			path := filepath.Join(dir, "exchanges.jsonl")

			first, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
			require.NoError(t, err)

			for range 3 {
				first.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})
			}

			tc.setup(t, repo, first, path)

			// Run test
			_, err = repo.Open(t.Context(), testServer(), testDeployment(startedAt))

			// Assert
			tc.assertErr(t, err)

			manifest := readManifestFile(t, filepath.Join(dir, "manifest.json"))
			require.Equal(t, tc.wantStatus, manifest.Status)
			require.Equal(t, tc.wantIncompleteReason, manifest.IncompleteReason)

			content, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, tc.wantLines, strings.Count(string(content), "\n"), "only a partial last line is cut")
		})
	}
}

func TestBMCRecording_ReopenContinuesCounts(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	path := filepath.Join(storageDir, serverDir, recordingID, "exchanges.jsonl")

	first, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	first.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})
	first.Record(t.Context(), api.BMCRecordingExchange{Method: "GET", RequestTruncated: true})

	// Run test
	second, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	stats := second.Stats()
	second.Record(t.Context(), api.BMCRecordingExchange{Method: "PATCH"})
	require.NoError(t, second.Finalize(t.Context(), testDeployment(startedAt)))

	// Assert
	require.Equal(t, first.Stats(), stats, "the second session continues the counts")

	exchanges := readLines(t, path)
	require.Len(t, exchanges, 3)
	require.Equal(t, int64(3), exchanges[2].Sequence)
	require.Equal(t, "PATCH", exchanges[2].Method)
}

func TestBMCRecording_Interrupt(t *testing.T) {
	t.Parallel()

	// Setup
	repo, _ := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})

	// Run test
	interruptedBefore := session.Interrupted()
	errFirst := session.Interrupt(t.Context(), provisioning.BMCRecordingReasonLeaderChange)
	errSecond := session.Interrupt(t.Context(), provisioning.BMCRecordingReasonServerDeleted)
	session.Record(t.Context(), api.BMCRecordingExchange{Method: "PATCH"})
	errFinalize := session.Finalize(t.Context(), testDeployment(startedAt))

	// Assert
	require.False(t, interruptedBefore)
	require.NoError(t, errFirst)
	require.NoError(t, errSecond)
	require.NoError(t, errFinalize)
	require.True(t, session.Interrupted())

	manifest, err := repo.GetByID(t.Context(), serverID, recordingID)
	require.NoError(t, err)
	require.Equal(t, api.BMCRecordingStatusIncomplete, manifest.Status, "a late finalize does not complete the recording")
	require.Equal(t, provisioning.BMCRecordingReasonLeaderChange, manifest.IncompleteReason, "the first reason is kept")
	require.Equal(t, int64(1), manifest.Exchanges, "a late exchange is dropped")
	require.Zero(t, manifest.FinishedAt)
	require.Empty(t, manifest.FinalState)
}

func TestBMCRecording_InterruptAfterFinalize(t *testing.T) {
	t.Parallel()

	// Setup
	repo, _ := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))

	// Run test
	err = session.Interrupt(t.Context(), provisioning.BMCRecordingReasonLeaderChange)

	// Assert
	require.NoError(t, err)
	require.False(t, session.Interrupted())

	manifest, err := repo.GetByID(t.Context(), serverID, recordingID)
	require.NoError(t, err)
	require.Equal(t, api.BMCRecordingStatusComplete, manifest.Status, "a complete recording stays complete")
}

func TestBMCRecording_InterruptRetriesManifest(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	dir := filepath.Join(storageDir, serverDir, recordingID)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	moved := dir + ".moved"
	require.NoError(t, os.Rename(dir, moved))

	// Run test
	errFirst := session.Interrupt(t.Context(), provisioning.BMCRecordingReasonWriteFailed)

	require.NoError(t, os.Rename(moved, dir))

	errSecond := session.Interrupt(t.Context(), provisioning.BMCRecordingReasonLeaderChange)

	// Assert
	require.Error(t, errFirst)
	require.NoError(t, errSecond)
	require.True(t, session.Interrupted())
	require.Equal(t, provisioning.BMCRecordingReasonWriteFailed, readManifestFile(t, filepath.Join(dir, "manifest.json")).IncompleteReason)
}

func TestBMCRecording_InterruptAll(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	complete, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, complete.Finalize(t.Context(), testDeployment(startedAt)))

	unfinished, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt.Add(time.Hour)))
	require.NoError(t, err)
	unfinished.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})
	appendFile(t, filepath.Join(storageDir, serverDir, "20261027T091500Z", "exchanges.jsonl"), `{"sequence":2`)

	other := testServer()
	other.ID = serverID + 1
	_, err = repo.Open(t.Context(), other, testDeployment(startedAt))
	require.NoError(t, err)

	// Run test
	err = repo.InterruptAll(t.Context(), provisioning.BMCRecordingReasonRestart)

	// Assert
	require.NoError(t, err)

	manifests, err := repo.GetAll(t.Context(), serverID)
	require.NoError(t, err)
	require.Len(t, manifests, 2)
	require.Equal(t, api.BMCRecordingStatusIncomplete, manifests[0].Status)
	require.Equal(t, provisioning.BMCRecordingReasonRestart, manifests[0].IncompleteReason)
	require.Equal(t, int64(1), manifests[0].Exchanges, "the counts are added")
	require.Equal(t, api.BMCRecordingStatusComplete, manifests[1].Status, "a complete recording stays complete")
	require.Empty(t, manifests[1].IncompleteReason)

	manifests, err = repo.GetAll(t.Context(), other.ID)
	require.NoError(t, err)
	require.Len(t, manifests, 1)
	require.Equal(t, api.BMCRecordingStatusIncomplete, manifests[0].Status, "the recordings of all servers are marked")
}

func TestBMCRecording_GetServerIDs(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	for _, name := range []string{"7", "12", "0", "-1", "007", "server01"} {
		require.NoError(t, os.Mkdir(filepath.Join(storageDir, name), 0o700))
	}

	require.NoError(t, os.WriteFile(filepath.Join(storageDir, "13"), nil, 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(storageDir, "7", recordingID), 0o700))

	// Run test
	serverIDs, errServerIDs := repo.GetServerIDs(t.Context())
	ids, errIDs := repo.GetIDs(t.Context(), serverID)

	// Assert
	require.NoError(t, errServerIDs)
	require.ElementsMatch(t, []int64{7, 12}, serverIDs, "other names are ignored")
	require.NoError(t, errIDs)
	require.Equal(t, []string{recordingID}, ids, "a recording without a manifest is included")
}

func appendFile(t *testing.T, path string, content string) {
	t.Helper()

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)

	_, err = f.WriteString(content)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func TestBMCRecording_OpenSameSecond(t *testing.T) {
	t.Parallel()

	// Setup
	repo, _ := newTestRepo(t)

	first, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, first.Finalize(t.Context(), testDeployment(startedAt)))

	// Run test
	_, err = repo.Open(t.Context(), testServer(), testDeployment(startedAt.Add(500*time.Millisecond)))

	// Assert
	require.ErrorContains(t, err, "belongs to another deployment", "a deployment started in the same second does not reuse the recording")
}

func TestBMCRecording_OpenOtherID(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	deployment := testDeployment(startedAt)
	deployment.BMCRecording = &provisioning.ServerDeploymentBMCRecording{ID: "20261027T091500Z"}

	// Run test
	_, err := repo.Open(t.Context(), testServer(), deployment)

	// Assert
	require.ErrorContains(t, err, "does not match the deployment", "a session is only opened for the recording of the deployment")
	require.NoDirExists(t, filepath.Join(storageDir, serverDir, recordingID), "no recording is created")
}

func TestBMCRecording_Prune(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	// Run test
	for i := range config.BMCRecordingsPerServer + 1 {
		session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt.Add(time.Duration(i)*time.Hour)))
		require.NoError(t, err)
		require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))
	}

	// Assert
	entries, err := os.ReadDir(filepath.Join(storageDir, serverDir))
	require.NoError(t, err)
	require.Len(t, entries, config.BMCRecordingsPerServer)
	require.Equal(t, "20261027T091500Z", entries[0].Name(), "the oldest recording is removed")
}

func TestBMCRecording_PruneKeepsOpenRecording(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	for i := range config.BMCRecordingsPerServer {
		session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt.Add(time.Duration(i+1)*time.Hour)))
		require.NoError(t, err)
		require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))
	}

	// Run test
	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))

	// Assert
	entries, err := os.ReadDir(filepath.Join(storageDir, serverDir))
	require.NoError(t, err)
	require.Len(t, entries, config.BMCRecordingsPerServer)
	require.Equal(t, recordingID, entries[0].Name(), "the open recording is kept, even if it is the oldest")
	require.Equal(t, "20261027T101500Z", entries[1].Name(), "the oldest other recording is removed")
}

func TestBMCRecording_GetAll(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	for _, started := range []time.Time{startedAt, startedAt.Add(time.Hour)} {
		session, err := repo.Open(t.Context(), testServer(), testDeployment(started))
		require.NoError(t, err)
		require.NoError(t, session.Finalize(t.Context(), testDeployment(started)))
	}

	require.NoError(t, os.MkdirAll(filepath.Join(storageDir, serverDir, "20261027T101500Z"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(storageDir, serverDir, "not-a-recording"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(storageDir, serverDir, "20261027T111500Z"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(storageDir, serverDir, "20261027T111500Z", "manifest.json"), []byte("{"), 0o600))

	// Run test
	manifests, err := repo.GetAll(t.Context(), serverID)
	require.NoError(t, err)

	unknown, errUnknown := repo.GetAll(t.Context(), serverID+1)

	// Assert
	ids := make([]string, 0, len(manifests))
	reasons := make([]string, 0, len(manifests))
	for _, manifest := range manifests {
		ids = append(ids, manifest.RecordingID)
		reasons = append(reasons, manifest.IncompleteReason)
	}

	require.Equal(t, []string{"20261027T111500Z", "20261027T101500Z", "20261027T091500Z", recordingID}, ids, "the newest recording comes first")
	require.Equal(t, []string{provisioning.BMCRecordingReasonUnreadable, provisioning.BMCRecordingReasonUnreadable, "", ""}, reasons, "an invalid or missing manifest is reported")
	require.Equal(t, api.BMCRecordingStatusIncomplete, manifests[0].Status)
	require.Equal(t, startedAt.Add(3*time.Hour), manifests[0].StartedAt, "the start is taken from the ID")
	require.NoError(t, errUnknown)
	require.Empty(t, unknown)
}

func TestBMCRecording_GetByID(t *testing.T) {
	t.Parallel()

	// Setup
	repo, _ := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))

	// Run test
	manifest, err := repo.GetByID(t.Context(), serverID, recordingID)
	require.NoError(t, err)

	_, errUnknown := repo.GetByID(t.Context(), serverID, "20261027T091500Z")

	// Assert
	require.Equal(t, recordingID, manifest.RecordingID)
	require.ErrorIs(t, errUnknown, domain.ErrNotFound)
}

func TestBMCRecording_GetByIDInvalidManifest(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	dir := filepath.Join(storageDir, serverDir, recordingID)

	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"format_version":1,"recording_id":"`+recordingID+`","status":"complete"}`), 0o600))

	// Run test
	_, errGet := repo.GetByID(t.Context(), serverID, recordingID)
	manifests, errAll := repo.GetAll(t.Context(), serverID)

	// Assert
	require.ErrorContains(t, errGet, "Invalid BMC recording manifest", "a complete recording without an end is rejected")
	require.NoError(t, errAll)
	require.Len(t, manifests, 1, "the recording is listed")
	require.Equal(t, provisioning.BMCRecordingReasonUnreadable, manifests[0].IncompleteReason, "the invalid manifest is reported as unreadable")
}

func TestBMCRecording_GetByIDNewerFormat(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	dir := filepath.Join(storageDir, serverDir, recordingID)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"format_version":99}`), 0o600))

	// Run test
	_, err := repo.GetByID(t.Context(), serverID, recordingID)

	// Assert
	require.ErrorContains(t, err, "format version 99 is newer", "a newer format is rejected")
}

func TestBMCRecording_GetFile(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})
	require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))

	want, err := os.ReadFile(filepath.Join(storageDir, serverDir, recordingID, "exchanges.jsonl"))
	require.NoError(t, err)

	manifest := api.BMCRecordingManifest{RecordingID: recordingID, Status: api.BMCRecordingStatusIncomplete}

	// Run test
	rc, size, err := repo.GetFile(t.Context(), serverID, manifest, "exchanges.jsonl")
	require.NoError(t, err)

	defer rc.Close()

	got, err := io.ReadAll(rc)
	require.NoError(t, err)

	manifestFile, manifestSize, err := repo.GetFile(t.Context(), serverID, manifest, "manifest.json")
	require.NoError(t, err)

	defer manifestFile.Close()

	gotManifest, err := io.ReadAll(manifestFile)
	require.NoError(t, err)

	_, _, errDisallowed := repo.GetFile(t.Context(), serverID, manifest, "../manifest.json")
	_, _, errUnknown := repo.GetFile(t.Context(), serverID, api.BMCRecordingManifest{RecordingID: "20261027T091500Z"}, "manifest.json")

	// Assert
	require.Equal(t, want, got)
	require.Equal(t, int64(len(want)), size)
	require.Equal(t, int64(len(gotManifest)), manifestSize)
	require.Contains(t, string(gotManifest), `"status": "incomplete"`, "the given manifest is returned, not the stored one")
	require.ErrorAs(t, errDisallowed, new(domain.ErrValidation), "only the recording files are served")
	require.ErrorIs(t, errUnknown, domain.ErrNotFound)
}

func TestBMCRecording_GetFileWhileRecording(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)

	session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET"})

	want, err := os.ReadFile(filepath.Join(storageDir, serverDir, recordingID, "exchanges.jsonl"))
	require.NoError(t, err)

	manifest := api.BMCRecordingManifest{RecordingID: recordingID}

	// Run test
	rc, size, err := repo.GetFile(t.Context(), serverID, manifest, "exchanges.jsonl")
	require.NoError(t, err)

	defer rc.Close()

	session.Record(t.Context(), api.BMCRecordingExchange{Method: "PATCH"})

	got, err := io.ReadAll(rc)
	require.NoError(t, err)

	// Assert
	require.Equal(t, string(want), string(got), "an exchange recorded after the file was opened is not served")
	require.Equal(t, int64(len(want)), size, "the size matches the content")
}

func TestBMCRecording_MissingExchangesFile(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	require.NoError(t, err)
	require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))
	require.NoError(t, os.Remove(filepath.Join(storageDir, serverDir, recordingID, "exchanges.jsonl")))

	manifest := api.BMCRecordingManifest{RecordingID: recordingID}

	// Run test
	_, _, errFile := repo.GetFile(t.Context(), serverID, manifest, "exchanges.jsonl")
	_, _, errArchive := repo.GetArchive(t.Context(), serverID, manifest, nil)

	// Assert
	require.ErrorIs(t, errFile, domain.ErrNotFound, "the file is not found")
	require.ErrorIs(t, errArchive, domain.ErrNotFound, "the archive is not found")
}

func TestBMCRecording_GetArchive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rewrite *provisioning.BMCRecordingRewrite

		want func(original string) string
	}{
		{
			name:    "as recorded",
			rewrite: nil,

			want: func(original string) string { return original },
		},
		{
			name: "rewritten",
			rewrite: &provisioning.BMCRecordingRewrite{
				Replacements: []provisioning.BMCRecordingReplacement{
					{Old: "bmc.example.com", New: "bmc.invalid"},
				},
			},

			want: func(original string) string {
				return strings.ReplaceAll(original, "bmc.example.com", "bmc.invalid")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo, storageDir := newTestRepo(t)
			dir := filepath.Join(storageDir, serverDir, recordingID)

			session, err := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
			require.NoError(t, err)

			session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET", URL: "https://bmc.example.com/redfish/v1/"})
			session.Record(t.Context(), api.BMCRecordingExchange{Method: "GET", URL: "https://bmc.example.com/redfish/v1/Systems"})
			require.NoError(t, session.Finalize(t.Context(), testDeployment(startedAt)))

			manifest, err := repo.GetByID(t.Context(), serverID, recordingID)
			require.NoError(t, err)

			manifest.Member = "m1"
			manifestContent, err := json.MarshalIndent(manifest, "", "  ")
			require.NoError(t, err)

			exchangesContent, err := os.ReadFile(filepath.Join(dir, "exchanges.jsonl"))
			require.NoError(t, err)

			originals := map[string]string{
				"manifest.json":   string(manifestContent) + "\n",
				"exchanges.jsonl": string(exchangesContent),
			}

			// Run test
			rc, size, err := repo.GetArchive(t.Context(), serverID, *manifest, tc.rewrite)
			require.NoError(t, err)

			defer rc.Close()

			content, err := io.ReadAll(rc)
			require.NoError(t, err)

			// Assert
			require.Equal(t, len(content), size)

			archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
			require.NoError(t, err)
			require.Len(t, archive.File, 2)

			for _, f := range archive.File {
				original := originals[f.Name]

				r, err := f.Open()
				require.NoError(t, err)

				got, err := io.ReadAll(r)
				require.NoError(t, err)
				require.NoError(t, r.Close())

				require.Contains(t, original, "bmc.example.com", "the file %s carries the value to rewrite", f.Name)
				require.Equal(t, tc.want(original), string(got), "content of %s", f.Name)
			}
		})
	}
}

func TestBMCRecording_GetArchiveNotFound(t *testing.T) {
	t.Parallel()

	repo, _ := newTestRepo(t)

	_, _, err := repo.GetArchive(t.Context(), serverID, api.BMCRecordingManifest{RecordingID: recordingID}, nil)

	require.ErrorIs(t, err, domain.ErrNotFound)
}

func TestBMCRecording_Delete(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)

	for _, started := range []time.Time{startedAt, startedAt.Add(time.Hour)} {
		session, err := repo.Open(t.Context(), testServer(), testDeployment(started))
		require.NoError(t, err)
		require.NoError(t, session.Finalize(t.Context(), testDeployment(started)))
	}

	// Run test
	errByID := repo.DeleteByID(t.Context(), serverID, recordingID)
	_, errAfterDeleteByID := os.Stat(filepath.Join(storageDir, serverDir, recordingID))
	errByIDAgain := repo.DeleteByID(t.Context(), serverID, recordingID)

	errAll := repo.DeleteAll(t.Context(), serverID)
	_, errAfterDeleteAll := os.Stat(filepath.Join(storageDir, serverDir))
	errAllAgain := repo.DeleteAll(t.Context(), serverID)

	// Assert
	require.NoError(t, errByID)
	require.ErrorIs(t, errAfterDeleteByID, os.ErrNotExist)
	require.NoError(t, errByIDAgain, "deleting a missing recording is not an error")
	require.NoError(t, errAll)
	require.ErrorIs(t, errAfterDeleteAll, os.ErrNotExist)
	require.NoError(t, errAllAgain, "deleting the recordings of a server without any is not an error")
}

func TestBMCRecording_Validation(t *testing.T) {
	t.Parallel()

	calls := []struct {
		name string
		call func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64, id string) error
	}{
		{
			name: "GetByID",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64, id string) error {
				t.Helper()

				_, err := repo.GetByID(t.Context(), serverID, id)

				return err
			},
		},
		{
			name: "GetFile",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64, id string) error {
				t.Helper()

				_, _, err := repo.GetFile(t.Context(), serverID, api.BMCRecordingManifest{RecordingID: id}, "manifest.json")

				return err
			},
		},
		{
			name: "GetArchive",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64, id string) error {
				t.Helper()

				_, _, err := repo.GetArchive(t.Context(), serverID, api.BMCRecordingManifest{RecordingID: id}, nil)

				return err
			},
		},
		{
			name: "DeleteByID",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64, id string) error {
				t.Helper()

				return repo.DeleteByID(t.Context(), serverID, id)
			},
		},
	}

	serverOnlyCalls := []struct {
		name string
		call func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64) error
	}{
		{
			name: "Open",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64) error {
				t.Helper()

				server := testServer()
				server.ID = serverID

				_, err := repo.Open(t.Context(), server, testDeployment(startedAt))

				return err
			},
		},
		{
			name: "GetAll",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64) error {
				t.Helper()

				_, err := repo.GetAll(t.Context(), serverID)

				return err
			},
		},
		{
			name: "DeleteAll",
			call: func(t *testing.T, repo provisioning.BMCRecordingRepo, serverID int64) error {
				t.Helper()

				return repo.DeleteAll(t.Context(), serverID)
			},
		},
	}

	invalidServerIDs := []int64{-1, 0}
	invalidIDs := []string{"", "..", "../" + recordingID, recordingID + "/x"}

	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, _ := newTestRepo(t)

			for _, serverID := range invalidServerIDs {
				err := c.call(t, repo, serverID, recordingID)
				require.ErrorAs(t, err, new(domain.ErrValidation), "server ID %d", serverID)
			}

			for _, id := range invalidIDs {
				err := c.call(t, repo, serverID, id)
				require.ErrorAs(t, err, new(domain.ErrValidation), "recording ID %q", id)
			}
		})
	}

	for _, c := range serverOnlyCalls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, _ := newTestRepo(t)

			for _, serverID := range invalidServerIDs {
				err := c.call(t, repo, serverID)
				require.ErrorAs(t, err, new(domain.ErrValidation), "server ID %d", serverID)
			}
		})
	}
}

func TestBMCRecording_SymlinkOutsideOfRoot(t *testing.T) {
	t.Parallel()

	// Setup
	repo, storageDir := newTestRepo(t)
	outsideDir := t.TempDir()
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(storageDir, serverDir)))

	// Run test
	_, errOpen := repo.Open(t.Context(), testServer(), testDeployment(startedAt))
	_, errGetAll := repo.GetAll(t.Context(), serverID)

	// Assert
	require.Error(t, errOpen, "a server directory pointing outside of the root is refused")
	require.Error(t, errGetAll, "a server directory pointing outside of the root is not listed")

	entries, err := os.ReadDir(outsideDir)
	require.NoError(t, err)
	require.Empty(t, entries, "nothing is written outside of the root")
}

func TestBMCRecording_GetArchiveAnonymized(t *testing.T) {
	t.Parallel()

	const operationsCenterAddress = "https://oc.corp.example.net:7443"

	server := provisioning.Server{
		ID:            serverID,
		Name:          "r640-03",
		ConnectionURL: "https://r640-03.corp.example.net:8443",
		BMCConfig: api.BMCConfig{
			Endpoint: "https://bmc.corp.example.net",
			Username: "bmcadmin",
			Password: "Sup3rS3cret!",
		},
		BMCData: api.BMCData{
			ServerSerialNumber: "SN123456",
			ServerSKU:          "R640SKU77",
			ServerAssetTag:     "R&D-07",
			ServerUUID:         "4c4c4544-0042-3510-8051-b3c04f4e3332",
		},
	}

	deployment := testDeployment(startedAt)
	deployment.MediaURL = ""

	tokenUUID := deployment.Request.TokenUUID.String()

	exchanges := []api.BMCRecordingExchange{
		{
			Method:      "POST",
			URL:         "https://BMC.Corp.Example.Net/redfish/v1/Managers/1/VirtualMedia/CD/Actions/VirtualMedia.InsertMedia",
			RequestBody: `{"Image":"https://oc.corp.example.net:7443/1.0/provisioning/tokens/` + tokenUUID + `/seeds/seed01/image.iso"}`,
			Status:      204,
		},
		{
			Method:       "GET",
			URL:          "https://bmc.corp.example.net/redfish/v1/Managers/1",
			Status:       200,
			ResponseBody: `{"SerialNumber":"MGRSN98765","AssetTag":"R&D-07","Oem":{"Dell":{"SystemServiceTag":"7QZ1234"}},"SKU":"R640SKU77"}`,
		},
		{
			Method:       "GET",
			URL:          "https://bmc.corp.example.net/redfish/v1/Managers/1/EthernetInterfaces/1",
			Status:       200,
			ResponseBody: `{"HostName":"idrac-7QZ1234","PermanentMACAddress":"AABBCCDDEEFF","IPv6Addresses":[{"Address":"fe80::aabb:ccff:fedd:eeff"},{"Address":"fd00:1234::10"}],"Password":"Sup3rS3cret!"}`,
		},
		{
			Method:               "GET",
			URL:                  "https://bmc.corp.example.net/redfish/v1/Systems/1/Oem/Dump",
			Status:               200,
			ResponseBody:         base64.StdEncoding.EncodeToString(append([]byte("serial=SN123456 mgr=MGRSN98765 mac=aa:bb:cc:dd:ee:ff "), 0xff)),
			ResponseBodyEncoding: api.BMCRecordingBodyEncodingBase64,
		},
	}

	secrets := []string{
		"oc.corp.example.net",
		"bmc.corp.example.net",
		"r640-03",
		"bmcadmin",
		"Sup3rS3cret!",
		tokenUUID,
		"SN123456",
		"MGRSN98765",
		"R640SKU77",
		"R&D-07",
		`R\u0026D-07`,
		"7QZ1234",
		"aa:bb:cc:dd:ee:ff",
		"aabbccddeeff",
		"fe80::aabb:ccff:fedd:eeff",
		"fd00:1234::10",
		"4c4c4544-0042-3510-8051-b3c04f4e3332",
	}

	tests := []struct {
		name     string
		finalize func(t *testing.T, session provisioning.BMCRecordingSession)
	}{
		{
			name:     "running deployment",
			finalize: func(t *testing.T, session provisioning.BMCRecordingSession) { t.Helper() },
		},
		{
			name: "interrupted recording",
			finalize: func(t *testing.T, session provisioning.BMCRecordingSession) {
				t.Helper()

				require.NoError(t, session.Interrupt(t.Context(), provisioning.BMCRecordingReasonLeaderChange))
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			repo, _ := newTestRepo(t)

			session, err := repo.Open(t.Context(), server, deployment)
			require.NoError(t, err)

			for _, exchange := range exchanges {
				session.Record(t.Context(), exchange)
			}

			tc.finalize(t, session)

			manifest, err := repo.GetByID(t.Context(), server.ID, recordingID)
			require.NoError(t, err)

			rewrite := provisioning.NewBMCRecordingRewrite(server, *manifest, operationsCenterAddress)

			// Run test
			rc, _, err := repo.GetArchive(t.Context(), server.ID, *manifest, rewrite)
			require.NoError(t, err)

			defer rc.Close()

			content, err := io.ReadAll(rc)
			require.NoError(t, err)

			// Assert
			text := anonymizedArchiveText(t, content)

			require.Contains(t, text, "operations-center.example", "the Operations Center host is replaced by its placeholder")

			for _, secret := range secrets {
				require.NotContains(t, strings.ToLower(text), strings.ToLower(secret), "the anonymized archive must not hold %q", secret)
			}
		})
	}
}

// anonymizedArchiveText returns the files of the archive as text. The bodies
// of the exchanges are added once more, base64 decoded, so a test can search
// them.
func anonymizedArchiveText(t *testing.T, content []byte) string {
	t.Helper()

	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	require.NoError(t, err)

	var text strings.Builder
	for _, f := range archive.File {
		r, err := f.Open()
		require.NoError(t, err)

		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())

		text.Write(data)

		if f.Name != "exchanges.jsonl" {
			continue
		}

		for line := range strings.Lines(string(data)) {
			var exchange api.BMCRecordingExchange
			require.NoError(t, json.Unmarshal([]byte(line), &exchange), "an anonymized exchange stays valid JSON")

			for _, body := range []struct{ data, encoding string }{
				{exchange.RequestBody, exchange.RequestBodyEncoding},
				{exchange.ResponseBody, exchange.ResponseBodyEncoding},
			} {
				decoded := []byte(body.data)
				if body.encoding == api.BMCRecordingBodyEncodingBase64 {
					decoded, err = base64.StdEncoding.DecodeString(body.data)
					require.NoError(t, err, "an anonymized base64 body stays valid base64")
				}

				text.Write(decoded)
			}
		}
	}

	return text.String()
}
