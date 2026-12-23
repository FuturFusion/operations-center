package provisioning_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestBMCRecordingID(t *testing.T) {
	t.Parallel()

	zurich, err := time.LoadLocation("Europe/Zurich")
	require.NoError(t, err)

	startedAt := time.Date(2026, 10, 27, 8, 15, 0, 0, time.UTC)

	tests := []struct {
		name      string
		startedAt time.Time

		wantID string
	}{
		{
			name:      "UTC",
			startedAt: startedAt,

			wantID: "20261027T081500Z",
		},
		{
			name:      "non UTC",
			startedAt: startedAt.In(zurich),

			wantID: "20261027T081500Z",
		},
		{
			name:      "sub second precision",
			startedAt: startedAt.Add(500 * time.Millisecond),

			wantID: "20261027T081500Z",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			id := provisioning.BMCRecordingID(tc.startedAt)

			// Assert
			require.Equal(t, tc.wantID, id, "the ID is the UTC start time with one second precision")
			require.NoError(t, provisioning.ValidateBMCRecordingID(id), "a derived ID must be valid")
		})
	}
}

func TestValidateBMCRecordingID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		id   string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "valid",
			id:   "20261027T081500Z",

			assertErr: require.NoError,
		},
		{
			name: "error - empty",
			id:   "",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - parent directory",
			id:   "..",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - parent directory prefix",
			id:   "../20261027T081500Z",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - path separator suffix",
			id:   "20261027T081500Z/x",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - too short",
			id:   "20261027T0815Z",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - lower case",
			id:   "20261027t081500z",

			assertErr: errassert.ValidationError,
		},
		{
			name: "error - invalid month",
			id:   "20261327T081500Z",

			assertErr: errassert.ValidationError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := provisioning.ValidateBMCRecordingID(tc.id)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

func TestValidateBMCRecordingManifest(t *testing.T) {
	t.Parallel()

	finishedAt := time.Date(2026, 10, 27, 8, 45, 0, 0, time.UTC)

	tests := []struct {
		name     string
		manifest api.BMCRecordingManifest

		assertErr require.ErrorAssertionFunc
	}{
		{
			name:     "recording",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusRecording},

			assertErr: require.NoError,
		},
		{
			name:     "complete",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusComplete, FinishedAt: finishedAt, FinalState: api.ServerDeploymentStateCompleted},

			assertErr: require.NoError,
		},
		{
			name:     "incomplete",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusIncomplete, IncompleteReason: provisioning.BMCRecordingReasonWriteFailed},

			assertErr: require.NoError,
		},
		{
			name:     "error - invalid ID",
			manifest: api.BMCRecordingManifest{RecordingID: "..", Status: api.BMCRecordingStatusRecording},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - unknown status",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: "foo"},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - recording with a reason",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusRecording, IncompleteReason: provisioning.BMCRecordingReasonWriteFailed},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - recording with an end",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusRecording, FinishedAt: finishedAt},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - recording with a final state",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusRecording, FinalState: api.ServerDeploymentStateCompleted},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - complete with a reason",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusComplete, FinishedAt: finishedAt, IncompleteReason: provisioning.BMCRecordingReasonWriteFailed},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - complete without an end",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusComplete},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - incomplete without a reason",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusIncomplete},

			assertErr: errassert.ValidationError,
		},
		{
			name:     "error - incomplete with an end",
			manifest: api.BMCRecordingManifest{RecordingID: "20261027T081500Z", Status: api.BMCRecordingStatusIncomplete, IncompleteReason: provisioning.BMCRecordingReasonWriteFailed, FinishedAt: finishedAt},

			assertErr: errassert.ValidationError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := provisioning.ValidateBMCRecordingManifest(tc.manifest)

			// Assert
			tc.assertErr(t, err)
		})
	}
}

type fakeBMCRecorder struct{}

func (fakeBMCRecorder) Record(context.Context, api.BMCRecordingExchange) {}

func (fakeBMCRecorder) Stats() provisioning.BMCRecordingStats {
	return provisioning.BMCRecordingStats{}
}

func TestBMCRecordingScopeFromContext(t *testing.T) {
	t.Parallel()

	scope := provisioning.BMCRecordingScope{
		Recorder: fakeBMCRecorder{},
		State:    api.ServerDeploymentStateApplyBIOS,
		Retries:  2,
	}

	tests := []struct {
		name string
		ctx  context.Context

		wantScope provisioning.BMCRecordingScope
		wantOK    bool
	}{
		{
			name: "scope found",
			ctx:  provisioning.ContextWithBMCRecordingScope(context.Background(), scope),

			wantScope: scope,
			wantOK:    true,
		},
		{
			name: "plain context",
			ctx:  context.Background(),

			wantScope: provisioning.BMCRecordingScope{},
			wantOK:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			gotScope, gotOK := provisioning.BMCRecordingScopeFromContext(tc.ctx)

			// Assert
			require.Equal(t, tc.wantOK, gotOK, "scope presence")
			require.Equal(t, tc.wantScope, gotScope, "the scope of the context")
		})
	}
}

func TestBMCRecordingRewrite_Apply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		rewrite func() *provisioning.BMCRecordingRewrite
		line    string

		want string
	}{
		{
			name: "nil receiver",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return nil
			},
			line: "serial ABC123",

			want: "serial ABC123",
		},
		{
			name: "no replacements",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{}
			},
			line: "serial ABC123",

			want: "serial ABC123",
		},
		{
			name: "no match",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "XYZ", New: "SERIAL-1"},
					},
				}
			},
			line: "serial ABC123",

			want: "serial ABC123",
		},
		{
			name: "one replacement",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "ABC123", New: "SERIAL-1"},
					},
				}
			},
			line: "serial ABC123",

			want: "serial SERIAL-1",
		},
		{
			name: "multiple occurrences",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "ABC123", New: "SERIAL-1"},
					},
				}
			},
			line: `{"a":"ABC123","b":"ABC123"}`,

			want: `{"a":"SERIAL-1","b":"SERIAL-1"}`,
		},
		{
			name: "overlapping values, longer wins",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "bmc", New: "host-1"},
						{Old: "bmc.example.com", New: "bmc.invalid"},
					},
				}
			},
			line: "https://bmc.example.com/redfish/v1 bmc",

			want: "https://bmc.invalid/redfish/v1 host-1",
		},
		{
			name: "case insensitive",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "AA:BB:CC:DD:EE:FF", New: "00:00:5E:00:53:01", CaseInsensitive: true},
					},
				}
			},
			line: "mac aa:bb:cc:dd:ee:ff AA:BB:CC:DD:EE:FF",

			want: "mac 00:00:5E:00:53:01 00:00:5E:00:53:01",
		},
		{
			name: "case sensitive",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "ABC123", New: "SERIAL-1"},
					},
				}
			},
			line: "serial abc123",

			want: "serial abc123",
		},
		{
			name: "special characters are literal",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "10.0.0.1", New: "192.0.2.1"},
					},
				}
			},
			line: "10.0.0.1 10x0x0x1",

			want: "192.0.2.1 10x0x0x1",
		},
		{
			name: "empty value ignored",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "", New: "EMPTY"},
						{Old: "ABC123", New: "SERIAL-1"},
					},
				}
			},
			line: "serial ABC123",

			want: "serial SERIAL-1",
		},
		{
			name: "only empty values",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "", New: "EMPTY"},
					},
				}
			},
			line: "serial ABC123",

			want: "serial ABC123",
		},
		{
			name: "replaced text is not rewritten again",
			rewrite: func() *provisioning.BMCRecordingRewrite {
				return &provisioning.BMCRecordingRewrite{
					Replacements: []provisioning.BMCRecordingReplacement{
						{Old: "a", New: "b"},
						{Old: "b", New: "c"},
					},
				}
			},
			line: "ab",

			want: "bc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			rewrite := tc.rewrite()

			// Run test
			got := rewrite.Apply(tc.line)
			gotAgain := rewrite.Apply(tc.line)

			// Assert
			require.Equal(t, tc.want, got, "the line with the replacements applied")
			require.Equal(t, tc.want, gotAgain, "a second call must use the same compiled rewrite")
		})
	}
}
