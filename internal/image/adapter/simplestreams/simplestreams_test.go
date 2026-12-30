package simplestreams_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	incusSimplestreams "github.com/lxc/incus/v7/shared/simplestreams"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	"github.com/FuturFusion/operations-center/internal/image/adapter/simplestreams"
	"github.com/FuturFusion/operations-center/internal/util/testing/queue"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestSimplestreams_GetImageList(t *testing.T) {
	t.Parallel()

	type response struct {
		statuscode int
		body       []byte
	}

	tests := []struct {
		name      string
		statusCod int
		responses []queue.Item[response]

		assertErr  require.ErrorAssertionFunc
		wantImages image.IncusImages
	}{
		{
			name: "success - one image",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusOK,
						body: func() []byte {
							body, err := json.Marshal(incusSimplestreams.Stream{
								Index: map[string]incusSimplestreams.StreamIndex{
									"images": {
										DataType: "image-downloads",
										Path:     "streams/v1/images.json",
									},
								},
							})
							require.NoError(t, err)
							return body
						}(),
					},
				},
				{
					Value: response{
						statuscode: http.StatusOK,
						body: func() []byte {
							body, err := json.Marshal(incusSimplestreams.Products{
								Products: map[string]incusSimplestreams.Product{
									"alpine:edge:amd64:default": {
										Architecture:    "amd64",
										OperatingSystem: "alpine",
										Release:         "edge",
										Variant:         "default",
										Versions: map[string]incusSimplestreams.ProductVersion{
											"20260615": {
												Items: map[string]incusSimplestreams.ProductVersionItem{
													"incus.tar.xz": {
														Path: "images/alpine/edge/amd64/default/20260615/incus.tar.xz",
													},
												},
											},
										},
									},
								},
							})
							require.NoError(t, err)
							return body
						}(),
					},
				},
			},

			assertErr: require.NoError,
			wantImages: image.IncusImages{
				{
					Name:            "alpine:edge:amd64:default",
					Architecture:    "amd64",
					OperatingSystem: "alpine",
					Release:         "edge",
					Source:          new("one"),
					Variant:         "default",
					Versions: api.IncusImageVersions{
						"20260615": api.IncusImageVersion{
							Items: map[string]api.IncusImageVersionItem{
								"incus.tar.xz": {
									Path: "images/alpine/edge/amd64/default/20260615/incus.tar.xz",
								},
							},
						},
					},
				},
			},
		},

		{
			name: "error - index - unexpected status code",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusInternalServerError,
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Unexpected status code received for image stream index: 500")
			},
		},
		{
			name: "error - index - invalid JSON",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusOK,
						body:       []byte("invalid JSON"),
					},
				},
			},

			assertErr: require.Error,
		},
		{
			name: "error - index - without image-downloads",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusOK,
						body: func() []byte {
							body, err := json.Marshal(incusSimplestreams.Stream{
								Index: map[string]incusSimplestreams.StreamIndex{
									"images": {
										DataType: "some data type",
									},
								},
							})
							require.NoError(t, err)
							return body
						}(),
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, `Image source does not provide data type "image-downloads"`)
			},
		},
		{
			name: "error - images - unexpected status code",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusOK,
						body: func() []byte {
							body, err := json.Marshal(incusSimplestreams.Stream{
								Index: map[string]incusSimplestreams.StreamIndex{
									"images": {
										DataType: "image-downloads",
										Path:     "streams/v1/images.json",
									},
								},
							})
							require.NoError(t, err)
							return body
						}(),
					},
				},
				{
					Value: response{
						statuscode: http.StatusInternalServerError,
					},
				},
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Unexpected status code received for image stream image index: 500")
			},
		},
		{
			name: "error - images - unexpected status code",
			responses: []queue.Item[response]{
				{
					Value: response{
						statuscode: http.StatusOK,
						body: func() []byte {
							body, err := json.Marshal(incusSimplestreams.Stream{
								Index: map[string]incusSimplestreams.StreamIndex{
									"images": {
										DataType: "image-downloads",
										Path:     "streams/v1/images.json",
									},
								},
							})
							require.NoError(t, err)
							return body
						}(),
					},
				},
				{
					Value: response{
						statuscode: http.StatusOK,
						body:       []byte("invalid JSON"),
					},
				},
			},

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					response, _ := queue.Pop(t, &tc.responses)

					w.WriteHeader(response.statuscode)

					_, _ = w.Write(response.body)
				}),
			)
			defer svr.Close()

			simplestreamsAdapter := simplestreams.New()

			imgs, err := simplestreamsAdapter.GetImageList(t.Context(), image.IncusImageSource{
				Name: "one",
				URL:  svr.URL,
			})
			tc.assertErr(t, err)

			require.Equal(t, tc.wantImages, imgs)
			require.Empty(t, tc.responses)
		})
	}
}

func TestSimplestreams_GetFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		argFileName  string
		statusCode   int
		responseBody []byte

		assertErr        require.ErrorAssertionFunc
		wantFilePath     string
		wantResponseBody []byte
	}{
		{
			name:         "success - relative path",
			argFileName:  "some/dir/incus.tar.xz",
			statusCode:   http.StatusOK,
			responseBody: []byte(`some text`),

			assertErr:        require.NoError,
			wantFilePath:     "/streams/v1/some/dir/incus.tar.xz",
			wantResponseBody: []byte(`some text`),
		},
		{
			name:         "success - absolute path",
			argFileName:  "/some/dir/incus.tar.xz",
			statusCode:   http.StatusOK,
			responseBody: []byte(`some text`),

			assertErr:        require.NoError,
			wantFilePath:     "/some/dir/incus.tar.xz",
			wantResponseBody: []byte(`some text`),
		},
		{
			name:        "error - wrong status code",
			argFileName: "some/dir/incus.tar.xz",
			statusCode:  http.StatusInternalServerError,

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != tc.wantFilePath {
						w.WriteHeader(http.StatusNotFound)
						return
					}

					w.WriteHeader(tc.statusCode)
					_, _ = w.Write(tc.responseBody)
				}),
			)
			defer svr.Close()

			simplestreamsAdapter := simplestreams.New()

			rc, err := simplestreamsAdapter.GetFile(t.Context(), image.IncusImageSource{
				Name: "one",
				URL:  svr.URL + "/streams/v1",
			}, tc.argFileName)
			tc.assertErr(t, err)

			responseBody := readAll(t, rc)

			require.Equal(t, tc.wantResponseBody, responseBody)
		})
	}
}

func readAll(t *testing.T, r io.ReadCloser) []byte {
	t.Helper()

	if r == nil {
		return nil
	}

	body, err := io.ReadAll(r)
	require.NoError(t, err)

	return body
}

func TestSimplestreams_secretsInErrors(t *testing.T) {
	t.Parallel()

	svr := httptest.NewServer(http.NotFoundHandler())
	svr.Close()

	sourceURL := strings.Replace(svr.URL, "://", "://user:password@", 1) + "/streams?token=secret"

	tests := []struct {
		name string
		call func(source image.IncusImageSource) error

		wantErrContains string
	}{
		{
			name: "image list",
			call: func(source image.IncusImageSource) error {
				_, err := simplestreams.New().GetImageList(t.Context(), source)
				return err
			},

			wantErrContains: "[REDACTED]@",
		},
		{
			name: "file",
			call: func(source image.IncusImageSource) error {
				_, err := simplestreams.New().GetFile(t.Context(), source, "images/file.tar.xz")
				return err
			},

			wantErrContains: "[REDACTED]@",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			err := tc.call(image.IncusImageSource{Name: "one", URL: sourceURL})

			// Assert
			require.ErrorContains(t, err, tc.wantErrContains, "The error names the URL with the credentials hidden")
			require.NotContains(t, err.Error(), "password", "The error hides the password")
			require.NotContains(t, err.Error(), "user", "The error hides the user name")
			require.NotContains(t, err.Error(), "secret", "The error hides the query values")
		})
	}
}

func TestSimplestreams_contextCanceled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, source image.IncusImageSource) error
	}{
		{
			name: "image list",
			call: func(ctx context.Context, source image.IncusImageSource) error {
				_, err := simplestreams.New().GetImageList(ctx, source)
				return err
			},
		},
		{
			name: "file",
			call: func(ctx context.Context, source image.IncusImageSource) error {
				_, err := simplestreams.New().GetFile(ctx, source, "images/file.tar.xz")
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			svr := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				cancel()
				<-r.Context().Done()
			}))
			t.Cleanup(svr.Close)

			// Run test
			err := tc.call(ctx, image.IncusImageSource{Name: "one", URL: svr.URL})

			// Assert
			require.ErrorIs(t, err, context.Canceled, "The stalled request stops with the context")
		})
	}
}
