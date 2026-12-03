package editor

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
)

type config struct {
	Name string `yaml:"name"`
}

func TestFromReader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    io.Reader
		opts     []Option
		applyErr error

		assertErr   require.ErrorAssertionFunc
		wantApplied []config
	}{
		{
			name:  "success",
			input: strings.NewReader("name: one\n"),

			assertErr:   require.NoError,
			wantApplied: []config{{Name: "one"}},
		},
		{
			name:  "error - read",
			input: iotest.ErrReader(boom.Error),

			assertErr:   boom.ErrorIs,
			wantApplied: nil,
		},
		{
			name:  "error - unknown field",
			input: strings.NewReader("unknown: one\n"),

			assertErr:   errassert.Contains("field unknown not found in type"),
			wantApplied: nil,
		},
		{
			name:  "error - unknown field with hint",
			input: strings.NewReader("unknown: one\n"),
			opts:  []Option{WithUnknownFieldHints(map[string]string{"unknown": "Do not use it."})},

			assertErr:   errassert.HintIs("Do not use it."),
			wantApplied: nil,
		},
		{
			name:     "error - apply",
			input:    strings.NewReader("name: one\n"),
			applyErr: boom.Error,

			assertErr:   boom.ErrorIs,
			wantApplied: []config{{Name: "one"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var applied []config
			apply := func(c config) error {
				applied = append(applied, c)
				return tc.applyErr
			}

			// Run test
			err := FromReader(tc.input, apply, tc.opts...)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantApplied, applied)
		})
	}
}

func TestEdit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		current    any
		stdin      string
		spawned    [][]byte
		spawnErrAt int
		applyErrs  []error
		opts       []Option

		assertErr     require.ErrorAssertionFunc
		wantSpawnedIn []string
		wantApplied   []config
		wantStdout    string
		assertStderr  func(t *testing.T, stderr string)
	}{
		{
			name:       "success",
			current:    config{Name: "one"},
			spawned:    [][]byte{[]byte("name: two\n")},
			spawnErrAt: -1,
			applyErrs:  []error{nil},

			assertErr:     require.NoError,
			wantSpawnedIn: []string{"### help\n\nname: one\n"},
			wantApplied:   []config{{Name: "two"}},
			wantStdout:    "",
			assertStderr:  stderrEquals(""),
		},
		{
			name:       "success - unknown field, then fixed",
			current:    config{Name: "one"},
			stdin:      "\n",
			spawned:    [][]byte{[]byte("unknown: two\n"), []byte("name: two\n")},
			spawnErrAt: -1,
			applyErrs:  []error{nil},
			opts:       []Option{WithUnknownFieldHints(map[string]string{"unknown": "Do not use it."})},

			assertErr:     require.NoError,
			wantSpawnedIn: []string{"### help\n\nname: one\n", "unknown: two\n"},
			wantApplied:   []config{{Name: "two"}},
			wantStdout:    "Press enter to open the editor again or ctrl+c to abort change\n",
			assertStderr: func(t *testing.T, stderr string) {
				t.Helper()

				require.True(t, strings.HasPrefix(stderr, "Error: Field \"unknown\" is not accepted"), "stderr starts with the error: %q", stderr)
				require.True(t, strings.HasSuffix(stderr, "\nHint: Do not use it.\n"), "stderr ends with the hint: %q", stderr)
			},
		},
		{
			name:       "success - apply fails, then succeeds",
			current:    config{Name: "one"},
			stdin:      "\n",
			spawned:    [][]byte{[]byte("name: two\n"), []byte("name: three\n")},
			spawnErrAt: -1,
			applyErrs:  []error{boom.Error, nil},

			assertErr:     require.NoError,
			wantSpawnedIn: []string{"### help\n\nname: one\n", "name: two\n"},
			wantApplied:   []config{{Name: "two"}, {Name: "three"}},
			wantStdout:    "Press enter to open the editor again or ctrl+c to abort change\n",
			assertStderr:  stderrEquals("Error: boom!\n"),
		},
		{
			name:       "success - custom error formatter",
			current:    config{Name: "one"},
			stdin:      "\n",
			spawned:    [][]byte{[]byte("name: two\n"), []byte("name: three\n")},
			spawnErrAt: -1,
			applyErrs:  []error{boom.Error, nil},
			opts: []Option{WithErrorFormatter(func(err error) string {
				return "custom: " + err.Error()
			})},

			assertErr:     require.NoError,
			wantSpawnedIn: []string{"### help\n\nname: one\n", "name: two\n"},
			wantApplied:   []config{{Name: "two"}, {Name: "three"}},
			wantStdout:    "Press enter to open the editor again or ctrl+c to abort change\n",
			assertStderr:  stderrEquals("custom: boom!\n"),
		},
		{
			name:       "error - encode",
			current:    func() {},
			spawnErrAt: -1,

			assertErr:     require.Error,
			wantSpawnedIn: nil,
			wantApplied:   nil,
			wantStdout:    "",
			assertStderr:  stderrEquals(""),
		},
		{
			name:       "error - spawn",
			current:    config{Name: "one"},
			spawnErrAt: 0,

			assertErr:     boom.ErrorIs,
			wantSpawnedIn: []string{"### help\n\nname: one\n"},
			wantApplied:   nil,
			wantStdout:    "",
			assertStderr:  stderrEquals(""),
		},
		{
			name:       "error - precondition failed does not open the editor again",
			current:    config{Name: "one"},
			spawned:    [][]byte{[]byte("name: two\n")},
			spawnErrAt: -1,
			applyErrs:  []error{domain.ErrPreconditionFailed},

			assertErr:     errassert.Is(domain.ErrPreconditionFailed),
			wantSpawnedIn: []string{"### help\n\nname: one\n"},
			wantApplied:   []config{{Name: "two"}},
			wantStdout:    "",
			assertStderr:  stderrEquals(""),
		},
		{
			name:       "error - read stdin",
			current:    config{Name: "one"},
			stdin:      "",
			spawned:    [][]byte{[]byte("name: two\n")},
			spawnErrAt: -1,
			applyErrs:  []error{boom.Error},

			assertErr:     errassert.Is(io.EOF),
			wantSpawnedIn: []string{"### help\n\nname: one\n"},
			wantApplied:   []config{{Name: "two"}},
			wantStdout:    "Press enter to open the editor again or ctrl+c to abort change\n",
			assertStderr:  stderrEquals("Error: boom!\n"),
		},
		{
			name:       "error - spawn again",
			current:    config{Name: "one"},
			stdin:      "\n",
			spawned:    [][]byte{[]byte("name: two\n")},
			spawnErrAt: 1,
			applyErrs:  []error{boom.Error},

			assertErr:     boom.ErrorIs,
			wantSpawnedIn: []string{"### help\n\nname: one\n", "name: two\n"},
			wantApplied:   []config{{Name: "two"}},
			wantStdout:    "Press enter to open the editor again or ctrl+c to abort change\n",
			assertStderr:  stderrEquals("Error: boom!\n"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var spawnedIn []string
			var applied []config
			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}

			term := terminal{
				spawn: func(content []byte) ([]byte, error) {
					spawnedIn = append(spawnedIn, string(content))
					if len(spawnedIn)-1 == tc.spawnErrAt {
						return nil, boom.Error
					}

					return tc.spawned[len(spawnedIn)-1], nil
				},
				stdin:  strings.NewReader(tc.stdin),
				stdout: stdout,
				stderr: stderr,
			}

			apply := func(c config) error {
				applied = append(applied, c)
				return tc.applyErrs[len(applied)-1]
			}

			// Run test
			err := edit(term, "### help", tc.current, apply, tc.opts...)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantSpawnedIn, spawnedIn, "content passed to the editor")
			require.Equal(t, tc.wantApplied, applied, "values passed to apply")
			require.Equal(t, tc.wantStdout, stdout.String())
			tc.assertStderr(t, stderr.String())
		})
	}
}

func stderrEquals(want string) func(t *testing.T, stderr string) {
	return func(t *testing.T, stderr string) {
		t.Helper()

		require.Equal(t, want, stderr, "stderr")
	}
}
