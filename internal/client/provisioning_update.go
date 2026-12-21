package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"

	"github.com/FuturFusion/operations-center/shared/api"
)

func (c OperationsCenterClient) GetUpdates(ctx context.Context) ([]api.Update, error) {
	return c.GetWithFilterUpdates(ctx, api.UpdateFilter{})
}

func (c OperationsCenterClient) GetWithFilterUpdates(ctx context.Context, filter api.UpdateFilter) ([]api.Update, error) {
	query := url.Values{}
	query.Add("recursion", "1")
	query = filter.AppendToURLValues(query)

	response, err := c.DoRequest(ctx, http.MethodGet, "/provisioning/updates", query, nil)
	if err != nil {
		return nil, err
	}

	updates := []api.Update{}
	err = json.Unmarshal(response.Metadata, &updates)
	if err != nil {
		return nil, err
	}

	return updates, nil
}

func (c OperationsCenterClient) GetUpdate(ctx context.Context, id string) (api.Update, error) {
	response, err := c.DoRequest(ctx, http.MethodGet, path.Join("/provisioning/updates", id), nil, nil)
	if err != nil {
		return api.Update{}, err
	}

	update := api.Update{}
	err = json.Unmarshal(response.Metadata, &update)
	if err != nil {
		return api.Update{}, err
	}

	return update, nil
}

func (c OperationsCenterClient) GetUpdateChangelog(ctx context.Context, id string, channel string, upstream bool, architecture string) (api.UpdateChangelog, error) {
	query := url.Values{}
	query.Add("architecture", architecture)
	query.Add("channel", channel)
	query.Add("upstream", strconv.FormatBool(upstream))

	response, err := c.DoRequest(ctx, http.MethodGet, path.Join("/provisioning/updates", id, "changelog"), query, nil)
	if err != nil {
		return api.UpdateChangelog{}, err
	}

	changelog := api.UpdateChangelog{}
	err = json.Unmarshal(response.Metadata, &changelog)
	if err != nil {
		return api.UpdateChangelog{}, err
	}

	return changelog, nil
}

func (c OperationsCenterClient) CreateUpdate(ctx context.Context, updateStream io.ReadCloser) error {
	_, err := c.DoRequest(ctx, http.MethodPost, "/provisioning/updates", nil, updateStream)
	if err != nil {
		return err
	}

	return nil
}

func (c OperationsCenterClient) UpdateUpdate(ctx context.Context, id string, update api.UpdatePut) error {
	_, err := c.DoRequest(ctx, http.MethodPut, path.Join("/provisioning/updates", id), nil, update)
	if err != nil {
		return err
	}

	return nil
}

func (c OperationsCenterClient) GetUpdateFiles(ctx context.Context, id string) ([]api.UpdateFile, error) {
	response, err := c.DoRequest(ctx, http.MethodGet, path.Join("/provisioning/updates", id, "files"), nil, nil)
	if err != nil {
		return nil, err
	}

	updateFiles := []api.UpdateFile{}
	err = json.Unmarshal(response.Metadata, &updateFiles)
	if err != nil {
		return nil, err
	}

	return updateFiles, nil
}

// CleanupUpdates removes all updates that are not protected.
// Updates in use by a server or uploaded are protected.
// Recent pending updates are kept as well.
func (c OperationsCenterClient) CleanupUpdates(ctx context.Context) error {
	_, err := c.DoRequest(ctx, http.MethodDelete, "/provisioning/updates", nil, nil)
	if err != nil {
		return err
	}

	return nil
}

// CleanupAllUpdates removes all updates, including the protected and pending ones.
func (c OperationsCenterClient) CleanupAllUpdates(ctx context.Context) error {
	query := url.Values{}
	query.Add("force", "true")

	_, err := c.DoRequest(ctx, http.MethodDelete, "/provisioning/updates", query, nil)
	if err != nil {
		return err
	}

	return nil
}

// DownloadUpdate downloads an update with the given version from the update
// source.
func (c OperationsCenterClient) DownloadUpdate(ctx context.Context, request api.UpdateDownloadPost) error {
	_, err := c.DoRequest(ctx, http.MethodPost, "/provisioning/updates/:download", nil, request)
	if err != nil {
		return err
	}

	return nil
}

func (c OperationsCenterClient) RefreshUpdates(ctx context.Context, wait bool) error {
	query := url.Values{}
	query.Add("wait", strconv.FormatBool(wait))

	_, err := c.DoRequest(ctx, http.MethodPost, "/provisioning/updates/:refresh", query, nil)
	if err != nil {
		return err
	}

	return nil
}

// GetUpdateArchive returns the update as tar archive. CreateUpdate accepts
// this archive. The caller must close the returned reader.
func (c OperationsCenterClient) GetUpdateArchive(ctx context.Context, id string) (io.ReadCloser, error) {
	resp, err := c.doRequestRawResponse(ctx, http.MethodGet, path.Join("/provisioning/updates", id, "archive"), nil, nil)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		_, err = processResponse(resp)
		return nil, err
	}

	return resp.Body, nil
}

func (c OperationsCenterClient) GetUpdatesFile(ctx context.Context, id string, filename string) (io.ReadCloser, error) {
	resp, err := c.doRequestRawResponse(ctx, http.MethodGet, path.Join("/provisioning/updates", id, "files", filename), nil, nil)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		_, err = processResponse(resp)
		return nil, err
	}

	return resp.Body, nil
}
