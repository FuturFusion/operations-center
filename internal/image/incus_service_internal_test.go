package image

import (
	"archive/tar"
	"bytes"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image/adapter/xz"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

func Test_filterImageVersionFilesByFilterExpression(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		in               IncusImages
		filterExpression string

		assertErr require.ErrorAssertionFunc
		want      IncusImages
	}{
		{
			name: "success - no filter expression",
			in: IncusImages{
				IncusImage{
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"file": {},
							},
						},
					},
				},
			},
			filterExpression: "", // empty filter expression

			assertErr: require.NoError,
			want:      IncusImages{},
		},
		{
			name:             "success - empty",
			filterExpression: "true",

			assertErr: require.NoError,
		},
		{
			name: "success - without filtering",
			in: IncusImages{
				IncusImage{
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"file": {},
							},
						},
					},
				},
			},
			filterExpression: "true",

			assertErr: require.NoError,
			want: IncusImages{
				IncusImage{
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"file": {},
							},
						},
					},
				},
			},
		},
		{
			name: "success - with filtering for architecture, version and file_type",
			in: IncusImages{
				IncusImage{
					Architecture: "amd64",
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"root.squashfs": {
									FileType: "squashfs",
								},
								// filtered, since file_type != "squashfs"
								"disk.qcow2": {
									FileType: "disk-kvm.img",
								},
							},
						},
						// filtered, since version != "1"
						"2": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"root.squashfs": {
									FileType: "squashfs",
								},
							},
						},
					},
				},
				// filtered, since architecture != "amd64"
				IncusImage{
					Architecture: "aarch64",
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"root.squashfs": {
									FileType: "squashfs",
								},
							},
						},
					},
				},
			},
			filterExpression: `architecture == "amd64" and version == "1" and file_type == "squashfs"`,

			assertErr: require.NoError,
			want: IncusImages{
				IncusImage{
					Architecture: "amd64",
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"root.squashfs": {
									FileType: "squashfs",
								},
							},
						},
					},
				},
			},
		},

		{
			name:             "error - invalid filter expression",
			filterExpression: `"string"`, // invalid, does not return boolean result

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "expected bool, but got string")
			},
		},
		{
			name: "error - filter expression run",
			in: IncusImages{
				IncusImage{
					Versions: api.IncusImageVersions{
						"1": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"file": {},
							},
						},
					},
				},
			},
			filterExpression: `fromBase64("~invalid") == ""`, // invalid, returns runtime error during evauluation of the expression.

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "illegal base64 data")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := filterImageVersionFilesByFilterExpression(tc.in, tc.filterExpression)
			tc.assertErr(t, err)

			require.Equal(t, tc.want, got)
		})
	}
}

func Test_metadataFromRequestJSON(t *testing.T) {
	t.Parallel()

	const successRequestJSON = `{"os": "ubuntu", "release": "24.04", "arch": "amd64", "variant": "cloud", "version": "20260303"}`

	tests := []struct {
		name            string
		multipartReader *multipart.Reader

		assertErr      require.ErrorAssertionFunc
		wantProperties map[string]string
	}{
		{
			name:            "success",
			multipartReader: multipartReaderRequestJSON(t, successRequestJSON),

			assertErr: require.NoError,
			wantProperties: map[string]string{
				"os":           "ubuntu",
				"release":      "24.04",
				"architecture": "amd64",
				"variant":      "cloud",
				"serial":       "20260303",
				"description":  "ubuntu 24.04 (cloud) (amd64)",
			},
		},
		{
			name:            "success - request_json at size limit",
			multipartReader: multipartReaderRequestJSON(t, successRequestJSON+strings.Repeat(" ", incusMetadataSizeLimit-len(successRequestJSON))),

			assertErr: require.NoError,
			wantProperties: map[string]string{
				"os":           "ubuntu",
				"release":      "24.04",
				"architecture": "amd64",
				"variant":      "cloud",
				"serial":       "20260303",
				"description":  "ubuntu 24.04 (cloud) (amd64)",
			},
		},
		{
			name:            "error - exceeds size limit",
			multipartReader: multipartReaderRequestJSON(t, `{"os": "`+strings.Repeat("x", incusMetadataSizeLimit)+`"}`),

			assertErr: errassert.ValidationErrorContains(`The "request_json" exceeds the size limit of 1048576 bytes`),
		},
		{
			name:            "error - read request_json",
			multipartReader: multipartReaderTruncatedRequestJSON(t, successRequestJSON),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Failed to read "request_json"`)
			},
		},
		{
			name:            "error - invalid JSON",
			multipartReader: multipartReaderRequestJSON(t, "{"),

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Failed to decode metadata from "request_json"`)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc := &imageIncusService{xz: xz.New()}

			part, err := tc.multipartReader.NextPart()
			require.NoError(t, err)

			metadata, incusTarXZ, err := svc.metadataFromRequestJSON(t.Context(), part)

			tc.assertErr(t, err)

			if tc.wantProperties == nil {
				return
			}

			require.Equal(t, tc.wantProperties, metadata.Properties)

			// The generated incus.tar.xz has to be a complete xz archive. The
			// compressed content is only available after the xz writer has been
			// closed, so an incomplete flush shows up as an empty or truncated
			// archive here.
			require.NotEmpty(t, incusTarXZ)
			require.Equal(t, []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}, incusTarXZ[:6], "expect the xz magic bytes")

			// The archive has to round trip, which proves it contains a
			// readable "metadata.yaml".
			roundTripPart, err := multipartReaderRawIncusTarXZ(t, incusTarXZ).NextPart()
			require.NoError(t, err)

			roundTripMetadata, roundTripIncusTarXZ, err := svc.metadataFromIncusTarXZ(t.Context(), roundTripPart)
			require.NoError(t, err)
			require.Equal(t, metadata.Architecture, roundTripMetadata.Architecture)
			require.Equal(t, metadata.Properties, roundTripMetadata.Properties)
			require.Equal(t, incusTarXZ, roundTripIncusTarXZ)
		})
	}
}

// multipartReaderRawIncusTarXZ wraps an already built incus.tar.xz into a
// multipart body.
func multipartReaderRawIncusTarXZ(t *testing.T, incusTarXZ []byte) *multipart.Reader {
	t.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition",
		`form-data; name="file"; filename="incus.tar.xz"`)
	header.Set("Content-Type", "application/octet-stream")

	part, err := writer.CreatePart(header)
	require.NoError(t, err)

	_, err = part.Write(incusTarXZ)
	require.NoError(t, err)

	err = writer.Close()
	require.NoError(t, err)

	return multipart.NewReader(&body, writer.Boundary())
}

func multipartReaderRequestJSON(t *testing.T, jsonBody string) *multipart.Reader {
	t.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)

	// incus.tar.xz
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition",
		`form-data; name="request_json"`)
	header.Set("Content-Type", "application/json")

	part, err := writer.CreatePart(header)
	require.NoError(t, err)

	_, err = part.Write([]byte(jsonBody))
	require.NoError(t, err)

	err = writer.Close()
	require.NoError(t, err)

	return multipart.NewReader(&body, writer.Boundary())
}

// multipartReaderTruncatedRequestJSON returns a multipart body without the
// closing boundary, so reading the "request_json" part fails.
func multipartReaderTruncatedRequestJSON(t *testing.T, jsonBody string) *multipart.Reader {
	t.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition",
		`form-data; name="request_json"`)
	header.Set("Content-Type", "application/json")

	part, err := writer.CreatePart(header)
	require.NoError(t, err)

	_, err = part.Write([]byte(jsonBody))
	require.NoError(t, err)

	return multipart.NewReader(&body, writer.Boundary())
}

func Test_metadataFromIncusTarXZ(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		multipartReader *multipart.Reader

		assertErr        require.ErrorAssertionFunc
		wantArchitecture string
	}{
		{
			name:            "success",
			multipartReader: multipartReaderIncusTarXZ(t, "metadata.yaml", "architecture: amd64"),

			assertErr:        require.NoError,
			wantArchitecture: "amd64",
		},
		{
			name:            "error - not metadata.yaml",
			multipartReader: multipartReaderIncusTarXZ(t, "invalid", "architecture: amd64"),

			assertErr:        errassert.ValidationErrorContains(`The first part of the multipart request "almalinux-10" is not a valid metadata tarball, it does not contain a "metadata.yaml"`),
			wantArchitecture: "",
		},
		{
			name:            "error - invalid XZ compression",
			multipartReader: multipartReaderRawPart(t, "rootfs.squashfs", []byte("invalid")),

			assertErr:        errassert.ValidationErrorContains(`The first part of the multipart request "rootfs.squashfs" is not a valid metadata tarball`),
			wantArchitecture: "",
		},
		{
			name:            "error - exceeds size limit",
			multipartReader: multipartReaderRawPart(t, "disk.qcow2", bytes.Repeat([]byte("x"), 64*1024+1)),

			assertErr:        errassert.ValidationErrorContains("it exceeds the size limit of 65536 bytes"),
			wantArchitecture: "",
		},
		{
			name:            "success - metadata.yaml at size limit",
			multipartReader: multipartReaderIncusTarXZ(t, "metadata.yaml", "architecture: amd64\n#"+strings.Repeat("x", incusMetadataSizeLimit-len("architecture: amd64\n#"))),

			assertErr:        require.NoError,
			wantArchitecture: "amd64",
		},
		{
			// The xz compressed tarball is far below its own size limit.
			name:            "error - metadata.yaml exceeds size limit",
			multipartReader: multipartReaderIncusTarXZ(t, "metadata.yaml", "description: "+strings.Repeat("x", incusMetadataSizeLimit)),

			assertErr:        errassert.ValidationErrorContains(`The "metadata.yaml" of the metadata tarball "almalinux-10" exceeds the size limit of 1048576 bytes`),
			wantArchitecture: "",
		},
		{
			name:            "error - truncated metadata.yaml",
			multipartReader: multipartReaderTruncatedIncusTarXZ(t, "architecture: amd64\n#"+strings.Repeat("x", 2000)),

			assertErr:        errassert.ValidationErrorContains(`Failed to read the "metadata.yaml" of the metadata tarball "almalinux-10"`),
			wantArchitecture: "",
		},
		{
			name:            "error - invalid metadata body",
			multipartReader: multipartReaderIncusTarXZ(t, "metadata.yaml", "{"),

			assertErr:        errassert.ValidationErrorContains(`Failed to decode the "metadata.yaml" of the metadata tarball "almalinux-10"`),
			wantArchitecture: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc := &imageIncusService{xz: xz.New()}

			part, err := tc.multipartReader.NextPart()
			require.NoError(t, err)

			metadata, _, err := svc.metadataFromIncusTarXZ(t.Context(), part)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantArchitecture, metadata.Architecture)
		})
	}
}

func multipartReaderIncusTarXZ(t *testing.T, metadataFilename string, metadataBody string) *multipart.Reader {
	t.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition",
		`form-data; name="file"; filename="almalinux-10"`)
	header.Set("Content-Type", "application/octet-stream")

	part, err := writer.CreatePart(header)
	require.NoError(t, err)

	buf := bytes.NewBuffer(nil)
	xzw, err := xz.New().NewWriter(t.Context(), buf)
	require.NoError(t, err)
	tw := tar.NewWriter(xzw)
	err = tw.WriteHeader(&tar.Header{
		Name: metadataFilename,
		Size: int64(len(metadataBody)),
		Mode: 0o600,
	})
	require.NoError(t, err)
	_, err = tw.Write([]byte(metadataBody))
	require.NoError(t, err)
	err = tw.Close()
	require.NoError(t, err)
	err = xzw.Close()
	require.NoError(t, err)

	_, err = part.Write(buf.Bytes())
	require.NoError(t, err)

	err = writer.Close()
	require.NoError(t, err)

	return multipart.NewReader(&body, writer.Boundary())
}

// multipartReaderTruncatedIncusTarXZ returns a complete xz stream with a tar
// archive, which ends in the middle of the "metadata.yaml" entry.
func multipartReaderTruncatedIncusTarXZ(t *testing.T, metadataBody string) *multipart.Reader {
	t.Helper()

	tarBuf := bytes.NewBuffer(nil)
	tw := tar.NewWriter(tarBuf)
	err := tw.WriteHeader(&tar.Header{
		Name: "metadata.yaml",
		Size: int64(len(metadataBody)),
		Mode: 0o600,
	})
	require.NoError(t, err)
	_, err = tw.Write([]byte(metadataBody))
	require.NoError(t, err)
	err = tw.Close()
	require.NoError(t, err)

	// Keep the tar header and half of the "metadata.yaml" content.
	truncatedTar := tarBuf.Bytes()[:512+len(metadataBody)/2]

	xzBuf := bytes.NewBuffer(nil)
	xzw, err := xz.New().NewWriter(t.Context(), xzBuf)
	require.NoError(t, err)
	_, err = xzw.Write(truncatedTar)
	require.NoError(t, err)
	err = xzw.Close()
	require.NoError(t, err)

	return multipartReaderRawPart(t, "almalinux-10", xzBuf.Bytes())
}

func multipartReaderRawPart(t *testing.T, filename string, content []byte) *multipart.Reader {
	t.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	header.Set("Content-Type", "application/octet-stream")

	part, err := writer.CreatePart(header)
	require.NoError(t, err)

	_, err = part.Write(content)
	require.NoError(t, err)

	err = writer.Close()
	require.NoError(t, err)

	return multipart.NewReader(&body, writer.Boundary())
}

func Test_fixArchitectureMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		architecture string

		want string
	}{
		{
			name:         "x86_64 - amd64",
			architecture: "x86_64",

			want: "amd64",
		},
		{
			name:         "aarch64 - arm64",
			architecture: "aarch64",

			want: "arm64",
		},
		{
			name:         "loongarch64 - loong64",
			architecture: "loongarch64",

			want: "loong64",
		},
		{
			name:         "other",
			architecture: "other",

			want: "other",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := fixArchitectureMapping(tc.architecture)

			require.Equal(t, tc.want, got)
		})
	}
}

func Test_incusImageName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		operatingSystem string
		release         string
		variant         string

		want string
	}{
		{
			name:            "all properties in lowercase",
			operatingSystem: "almalinux",
			release:         "10",
			variant:         "cloud",

			want: "almalinux:10:amd64:cloud",
		},
		{
			name:            "all properties in mixed case",
			operatingSystem: "AlmaLinux",
			release:         "10-Beta",
			variant:         "Cloud",

			want: "almalinux:10-beta:amd64:cloud",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := incusImageName(tc.operatingSystem, tc.release, "amd64", tc.variant)

			require.Equal(t, tc.want, got, "name of the incus image")
		})
	}
}
