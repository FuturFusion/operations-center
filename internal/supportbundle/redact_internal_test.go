package supportbundle

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_redactJournal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		entries []map[string]any
		want    []map[string]any
	}{
		{
			name:    "plain message",
			entries: []map[string]any{{"MESSAGE": "System is ready", "_PID": "1"}},
			want:    []map[string]any{{"MESSAGE": "System is ready", "_PID": "1"}},
		},
		{
			name:    "private key in message",
			entries: []map[string]any{{"MESSAGE": "-----BEGIN PRIVATE KEY-----\n...", "_PID": "1"}},
			want:    []map[string]any{{"MESSAGE": "[REDACTED]", "_PID": "1"}},
		},
		{
			name:    "secret field",
			entries: []map[string]any{{"MESSAGE": "Joined", "TOKEN": "secret"}},
			want:    []map[string]any{{"MESSAGE": "Joined", "TOKEN": "[REDACTED]"}},
		},
		{
			name:    "message as bytes",
			entries: []map[string]any{{"MESSAGE": []any{float64(104), float64(105)}}},
			want:    []map[string]any{{"MESSAGE": []any{float64(104), float64(105)}}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := redactJournal(tc.entries)

			require.NoError(t, err)
			require.Equal(t, tc.want, got, "the redacted journal entries")
		})
	}
}
