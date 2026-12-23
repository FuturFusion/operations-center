package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"

	"github.com/FuturFusion/operations-center/shared/api"
)

// DeployServerOption adds an optional query parameter to a deploy request.
type DeployServerOption func(query url.Values)

// WithBMCRecording records the BMC traffic of the deployment. It is a
// development feature and not part of the documented API.
func WithBMCRecording() DeployServerOption {
	return func(query url.Values) {
		query.Set("record_bmc", "true")
	}
}

// GetServerBMCRecordings returns the recordings on all cluster members.
func (c OperationsCenterClient) GetServerBMCRecordings(ctx context.Context, name string) (*api.BMCRecordings, error) {
	return c.getServerBMCRecordings(ctx, name, nil)
}

// GetMemberBMCRecordings returns only the recordings on the called cluster member.
func (c OperationsCenterClient) GetMemberBMCRecordings(ctx context.Context, name string) (*api.BMCRecordings, error) {
	query := url.Values{}
	query.Set("local", "true")

	return c.getServerBMCRecordings(ctx, name, query)
}

func (c OperationsCenterClient) getServerBMCRecordings(ctx context.Context, name string, query url.Values) (*api.BMCRecordings, error) {
	response, err := c.DoInternalRequest(ctx, http.MethodGet, path.Join("/bmc-recordings", name), query, nil)
	if err != nil {
		return nil, err
	}

	recordings := api.BMCRecordings{}
	err = json.Unmarshal(response.Metadata, &recordings)
	if err != nil {
		return nil, err
	}

	return &recordings, nil
}

func (c OperationsCenterClient) GetServerBMCRecording(ctx context.Context, name string, id string) (*api.BMCRecordingManifest, error) {
	response, err := c.DoInternalRequest(ctx, http.MethodGet, path.Join("/bmc-recordings", name, id), nil, nil)
	if err != nil {
		return nil, err
	}

	manifest := api.BMCRecordingManifest{}
	err = json.Unmarshal(response.Metadata, &manifest)
	if err != nil {
		return nil, err
	}

	return &manifest, nil
}

// GetServerBMCRecordingArchive returns the zip of a recording. The caller
// closes the returned reader.
func (c OperationsCenterClient) GetServerBMCRecordingArchive(ctx context.Context, name string, id string) (io.ReadCloser, error) {
	query := url.Values{}
	query.Set("archive", "zip")
	query.Set("anonymize", "false")

	return c.getServerBMCRecordingArchive(ctx, name, id, query)
}

// GetAnonymizedServerBMCRecordingArchive returns the zip of a recording. The
// identifying values of the server are replaced. The caller closes the
// returned reader.
func (c OperationsCenterClient) GetAnonymizedServerBMCRecordingArchive(ctx context.Context, name string, id string) (io.ReadCloser, error) {
	query := url.Values{}
	query.Set("archive", "zip")
	query.Set("anonymize", "true")

	return c.getServerBMCRecordingArchive(ctx, name, id, query)
}

func (c OperationsCenterClient) getServerBMCRecordingArchive(ctx context.Context, name string, id string, query url.Values) (io.ReadCloser, error) {
	resp, err := c.doInternalRequestRawResponse(ctx, http.MethodGet, path.Join("/bmc-recordings", name, id), query, nil)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, err = processResponse(resp)
		return nil, err
	}

	return resp.Body, nil
}

func (c OperationsCenterClient) DeleteServerBMCRecording(ctx context.Context, name string, id string) error {
	_, err := c.DoInternalRequest(ctx, http.MethodDelete, path.Join("/bmc-recordings", name, id), nil, nil)
	if err != nil {
		return err
	}

	return nil
}
