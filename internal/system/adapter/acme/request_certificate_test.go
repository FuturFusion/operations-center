package acme_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/system/adapter/acme"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// The fake lego writes the account and the certificate into the directory of
// the --path flag, like the real lego does.
const fakeLego = `#!/bin/sh
while [ $# -gt 0 ]; do
	if [ "$1" = "--path" ]; then
		dir="$2"
	fi
	shift
done

[ -n "$dir" ] || exit 0

mkdir -p "$dir/accounts/ca.example.com/admin@example.com" "$dir/certificates" || exit 1
printf account > "$dir/accounts/ca.example.com/admin@example.com/account.json"
printf certificate > "$dir/certificates/oc.example.com.crt"
printf issuer > "$dir/certificates/oc.example.com.issuer.crt"
printf key > "$dir/certificates/oc.example.com.key"
`

// The failing lego passes the version check and writes the account before it
// fails, like a failed challenge does.
const failingLego = `#!/bin/sh
while [ $# -gt 0 ]; do
	if [ "$1" = "--path" ]; then
		dir="$2"
	fi
	shift
done

[ -n "$dir" ] || exit 0

mkdir -p "$dir/accounts/ca.example.com/admin@example.com" || exit 1
printf account > "$dir/accounts/ca.example.com/admin@example.com/account.json"
exit 42
`

// Not parallel, since it changes the PATH and the TMPDIR environment variables.
func TestRequestCertificate(t *testing.T) {
	legoCfg := system.SecurityACME{
		Domain:   "oc.example.com",
		Email:    "admin@example.com",
		CAURL:    "https://ca.example.com/directory",
		AgreeTOS: true,
	}

	tests := []struct {
		name string
		lego string
		cfg  system.SecurityACME

		assertErr require.ErrorAssertionFunc
		want      *system.CertificatePost
	}{
		{
			name: "success",
			lego: fakeLego,
			cfg:  legoCfg,

			assertErr: require.NoError,
			want: &system.CertificatePost{
				Certificate: "certificate",
				Key:         "key",
			},
		},
		{
			name: "error - invalid CA URL",
			lego: fakeLego,
			cfg: system.SecurityACME{
				Domain:   "oc.example.com",
				Email:    "admin@example.com",
				CAURL:    "not a url",
				AgreeTOS: true,
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to parse CA URL", a...)
			},
			want: nil,
		},
		{
			name: "error - lego fails",
			lego: failingLego,
			cfg:  legoCfg,

			assertErr: func(tt require.TestingT, err error, a ...any) {
				var exitErr *exec.ExitError
				require.ErrorAs(tt, err, &exitErr, a...)
				require.Equal(tt, 42, exitErr.ExitCode(), a...)
			},
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup
			binDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "lego"), []byte(tc.lego), 0o700))
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			tmpDir := t.TempDir()
			t.Setenv("TMPDIR", tmpDir)

			// Run test
			got, err := acme.New().RequestCertificate(t.Context(), tc.cfg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)

			entries, err := os.ReadDir(tmpDir)
			require.NoError(t, err)
			require.Empty(t, entries, "the account and the private key must not stay on disk")
		})
	}
}
