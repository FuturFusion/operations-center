package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/image"
	imageAdapterMock "github.com/FuturFusion/operations-center/internal/image/adapter/mock"
	imageRepoMock "github.com/FuturFusion/operations-center/internal/image/repo/mock"
	"github.com/FuturFusion/operations-center/internal/security/authn"
	"github.com/FuturFusion/operations-center/internal/security/authz"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestImageSourceHandler_imageSourceRefreshPost_parallelRefresh(t *testing.T) {
	t.Parallel()

	// Setup
	refreshing := make(chan struct{})
	release := make(chan struct{})
	firstCall := make(chan struct{}, 1)
	firstCall <- struct{}{}

	simplestreams := &imageAdapterMock.SimplestreamsPortMock{
		GetImageListFunc: func(ctx context.Context, source image.IncusImageSource) (image.IncusImages, error) {
			// Block only the first refresh. A second refresh fails the assertion and does not hang.
			select {
			case <-firstCall:
				refreshing <- struct{}{}
				<-release

			default:
			}

			// The error ends the refresh before it uses the image repositories.
			return nil, boom.Error
		},
	}

	sourceRepo := &imageRepoMock.IncusImageSourceRepoMock{
		GetByNameFunc: func(ctx context.Context, name string) (*image.IncusImageSource, error) {
			return &image.IncusImageSource{Name: name, URL: "https://images.example.com"}, nil
		},
	}

	imageService := image.NewIncusImage(nil, nil, simplestreams, nil)
	sourceService := image.NewIncusSource(sourceRepo, imageService)

	authenticator := authn.New([]authn.Auther{dummyAuthenticator{}})
	serveMux := http.NewServeMux()
	router := newRouter(serveMux).AddMiddlewares(authenticator.Middleware())

	var authorizer authz.Authorizer = noopAuthorizer{}
	registerIncusImageSourcesAndImagesHandler(router, newRouter(http.NewServeMux()), &authorizer, sourceService, nil, forwarder{})

	refresh := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/source/:refresh", nil)
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		serveMux.ServeHTTP(rec, req)

		return rec
	}

	firstDone := make(chan *httptest.ResponseRecorder)
	go func() {
		firstDone <- refresh()
	}()

	select {
	case <-refreshing:
	case rec := <-firstDone:
		t.Fatalf("The first refresh ends before it reads the source: %d %s", rec.Code, rec.Body.String())
	}

	// Run test
	secondRec := refresh()

	close(release)
	firstRec := <-firstDone

	// Assert
	require.Equal(t, http.StatusBadRequest, secondRec.Code, secondRec.Body.String())

	var resp api.Response
	err := json.NewDecoder(secondRec.Body).Decode(&resp)
	require.NoError(t, err)

	var metadata api.ErrorMetadata
	err = resp.MetadataAsStruct(&metadata)
	require.NoError(t, err)
	require.Equal(t, api.ErrorReasonOperationNotPermitted, metadata.Reason, "The reason tells the client that the refresh is refused")
	require.Equal(t, "Wait for the running refresh to finish.", metadata.Hint, "The hint tells the client what to do")

	require.Equal(t, http.StatusInternalServerError, firstRec.Code, "The first refresh fails with the error of the source")
	require.Len(t, simplestreams.GetImageListCalls(), 1, "The second refresh does not read the source")
}
