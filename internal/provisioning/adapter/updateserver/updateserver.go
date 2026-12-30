package updateserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/security/signature"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

var UpdateSourceSpaceUUID = uuid.MustParse(`00000000-0000-0000-0000-000000000002`)

type tokenProvider interface {
	GetToken(ctx context.Context) (string, error)
}

type updateServer struct {
	configUpdateMu              *sync.Mutex
	baseURL                     string
	signatureVerificationRootCA string
	authenticationByQueryParam  bool
	verifier                    signature.Verifier

	client        *http.Client
	tokenProvider tokenProvider
}

var _ provisioning.UpdateSourcePort = &updateServer{}

func New(baseURL string, signatureVerificationRootCA string, authenticationByQueryParam bool, tokenProvider tokenProvider) *updateServer {
	return &updateServer{
		configUpdateMu: &sync.Mutex{},

		// Normalize URL, remove trailing slash.
		baseURL:                     strings.TrimSuffix(baseURL, "/"),
		signatureVerificationRootCA: signatureVerificationRootCA,
		authenticationByQueryParam:  authenticationByQueryParam,
		client:                      http.DefaultClient,
		verifier:                    signature.NewVerifier([]byte(signatureVerificationRootCA)),

		tokenProvider: tokenProvider,
	}
}

type UpdatesIndex struct {
	Format  string   `json:"format"`
	Updates []Update `json:"updates"`
}

type Update struct {
	Format      string                              `json:"format"`
	Channels    provisioning.UpdateUpstreamChannels `json:"channels"`
	Files       provisioning.UpdateFiles            `json:"files"`
	Origin      string                              `json:"origin"`
	PublishedAt time.Time                           `json:"published_at"`
	Severity    images.UpdateSeverity               `json:"severity"`
	Version     string                              `json:"version"`
	URL         string                              `json:"url"`
}

func (u *updateServer) GetLatest(ctx context.Context, limit int) (provisioning.Updates, error) {
	u.configUpdateMu.Lock()
	baseURL := u.baseURL
	u.configUpdateMu.Unlock()

	if baseURL == "" {
		return nil, nil
	}

	contentVerified, err := u.fetchAndVerifyIndexSJSON(ctx)
	if err != nil {
		return nil, fmt.Errorf(`Failed to fetch index.sjson: %w`, err)
	}

	updates := UpdatesIndex{}
	err = json.Unmarshal(contentVerified, &updates)
	if err != nil {
		return nil, fmt.Errorf("GetLatest: %w", err)
	}

	if updates.Format != "1.0" {
		return nil, fmt.Errorf(`Unsupported update format %q, supported formats are: "1.0"`, updates.Format)
	}

	updatesList := make([]provisioning.Update, 0, len(updates.Updates))
	for _, indexUpdate := range updates.Updates {
		updatesList = append(updatesList, toProvisioningUpdate(indexUpdate))
	}

	sort.Slice(updatesList, func(i, j int) bool {
		return updatesList[i].PublishedAt.After(updatesList[j].PublishedAt)
	})

	limit = min(len(updatesList), limit)

	return provisioning.Updates(updatesList[:limit]), nil
}

func toProvisioningUpdate(indexUpdate Update) provisioning.Update {
	update := provisioning.Update{
		Format:      indexUpdate.Format,
		Origin:      indexUpdate.Origin,
		PublishedAt: indexUpdate.PublishedAt,
		Severity:    indexUpdate.Severity,
		Version:     indexUpdate.Version,
		URL:         indexUpdate.URL,

		UpstreamChannels: indexUpdate.Channels,
		Status:           api.UpdateStatusUnknown,
		UUID:             uuidFromUpdateServer(indexUpdate),
	}

	// Process files from update, same logic as in localfs.readUpdateJSONAndChangelog.
	files := make(provisioning.UpdateFiles, 0, len(indexUpdate.Files))
	for _, file := range indexUpdate.Files {
		_, ok := images.UpdateFileComponents[file.Component]
		if !ok {
			// Skip unknown file components.
			continue
		}

		files = append(files, file)
	}

	update.Files = files

	return update
}

// GetByVersion returns the update with the given version. The update server
// provides updates, which are no longer in its index, as long as it keeps
// their files.
func (u *updateServer) GetByVersion(ctx context.Context, version string) (provisioning.Update, error) {
	_, contentVerified, err := u.fetchAndVerify(ctx, path.Join("/", version, provisioning.UpdateManifestFilename))
	if errors.Is(err, errStatusNotFound) {
		return provisioning.Update{}, domain.NewErrorf(domain.ErrNotFound, "", "Update source does not provide version %q", version).
			WithHintf("The update source keeps only recent versions. Export the update from another Operations Center, which has it.").
			WithDetail("version", version).
			WithCause(err)
	}

	if err != nil {
		return provisioning.Update{}, fmt.Errorf("Failed to get update %q: %w", version, err)
	}

	manifest := Update{}
	err = json.Unmarshal(contentVerified, &manifest)
	if err != nil {
		return provisioning.Update{}, fmt.Errorf("Failed to read manifest of update %q: %w", version, err)
	}

	if manifest.Version != version {
		return provisioning.Update{}, fmt.Errorf("Manifest version %q does not match requested version %q", manifest.Version, version)
	}

	// The manifest does not contain the URL. The update server provides the
	// files of an update below its version.
	manifest.URL = "/" + version

	return toProvisioningUpdate(manifest), nil
}

var errStatusNotFound = errors.New("Not found on update server")

func (u *updateServer) fetchAndVerifyIndexSJSON(ctx context.Context) ([]byte, error) {
	_, contentVerified, err := u.fetchAndVerify(ctx, "/index.sjson")
	return contentVerified, err
}

// fetchAndVerify fetches the signed file at urlPath and verifies its
// signature. It returns the signed and the verified content.
func (u *updateServer) fetchAndVerify(ctx context.Context, urlPath string) (contentSig []byte, contentVerified []byte, _ error) {
	u.configUpdateMu.Lock()
	baseURL := u.baseURL
	authenticationByQueryParam := u.authenticationByQueryParam
	u.configUpdateMu.Unlock()

	fileURL := baseURL + urlPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, http.NoBody)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to create request for %q: %w", fileURL, err)
	}

	token, err := u.tokenProvider.GetToken(ctx)
	if err == nil {
		if authenticationByQueryParam {
			q := req.URL.Query()
			q.Set("token", token)
			req.URL.RawQuery = q.Encode()
		} else {
			req.Header.Add("X-IncusOS-Authentication", token)
		}
	} else {
		slog.WarnContext(ctx, "Failed to get token from IncusOS", logger.Err(err))
	}

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to query %q: %w", urlPath, redactURLError(err))
	}

	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, fmt.Errorf("Failed to query %q: %w", urlPath, errStatusNotFound)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("Failed to query %q: unexpected status code %d", urlPath, resp.StatusCode)
	}

	contentSig, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to read %q response: %w", urlPath, err)
	}

	u.configUpdateMu.Lock()
	contentVerified, err = u.verifier.Verify(contentSig)
	u.configUpdateMu.Unlock()
	if err != nil {
		return nil, nil, fmt.Errorf("Failed to verify signature of %q: %w", urlPath, err)
	}

	return contentSig, contentVerified, nil
}

// GetUpdateManifest returns the signed manifest of the update. It verifies
// the signature and that the manifest belongs to the update.
func (u *updateServer) GetUpdateManifest(ctx context.Context, update provisioning.Update) ([]byte, error) {
	// Without URL, the path is relative to the base URL and points to a wrong file.
	if update.URL == "" {
		return nil, domain.NewErrorf(domain.ErrNotFound, "", "Update %q has no source URL", update.Version)
	}

	contentSig, contentVerified, err := u.fetchAndVerify(ctx, path.Join(update.URL, provisioning.UpdateManifestFilename))
	if errors.Is(err, errStatusNotFound) {
		return nil, domain.NewErrorf(domain.ErrNotFound, "", "Update source does not provide manifest of update %q", update.Version).
			WithDetail("version", update.Version).
			WithCause(err)
	}

	if err != nil {
		return nil, err
	}

	manifest := Update{}
	err = json.Unmarshal(contentVerified, &manifest)
	if err != nil {
		return nil, fmt.Errorf("Failed to read manifest of update %q: %w", update.Version, err)
	}

	if manifest.Version != update.Version {
		return nil, fmt.Errorf("Manifest version %q does not match update version %q", manifest.Version, update.Version)
	}

	return contentSig, nil
}

// redactURLError removes the query from the URL in err. The query can contain
// the authentication token.
func redactURLError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}

	redacted := *urlErr
	parsed, parseErr := url.Parse(urlErr.URL)
	if parseErr != nil {
		redacted.URL = ""
		return &redacted
	}

	parsed.RawQuery = ""
	redacted.URL = parsed.String()

	return &redacted
}

const idSeparator = ":"

func uuidFromUpdateServer(update Update) uuid.UUID {
	upstreamChannels := update.Channels
	sort.Strings(upstreamChannels)

	identifier := strings.Join([]string{
		update.Origin,
		update.Version,
	}, idSeparator)

	return uuid.NewSHA1(UpdateSourceSpaceUUID, []byte(identifier))
}

// GetUpdateFileByFilenameUnverified downloads a file of an update.
//
// GetUpdateFileByFilenameUnverified returns an io.ReadCloser that reads the contents of the specified release asset.
// It is the caller's responsibility to close the ReadCloser.
// It is the caller's responsibility to verify the received data, e.g. using a hash.
func (u *updateServer) GetUpdateFileByFilenameUnverified(ctx context.Context, inUpdate provisioning.Update, filename string) (io.ReadCloser, int, error) {
	u.configUpdateMu.Lock()
	baseURL := u.baseURL
	authenticationByQueryParam := u.authenticationByQueryParam
	u.configUpdateMu.Unlock()

	updateURL := baseURL + path.Join(inUpdate.URL, filename)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, updateURL, http.NoBody)
	if err != nil {
		return nil, 0, fmt.Errorf("GetUpdateFileByFilename: %w", err)
	}

	token, err := u.tokenProvider.GetToken(ctx)
	if err == nil {
		if authenticationByQueryParam {
			q := req.URL.Query()
			q.Set("token", token)
			req.URL.RawQuery = q.Encode()
		} else {
			req.Header.Add("X-IncusOS-Authentication", token)
		}
	} else {
		slog.WarnContext(ctx, "Failed to get token from IncusOS", logger.Err(err))
	}

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("Failed to get %q of update %q: %w", filename, inUpdate.Version, redactURLError(err))
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()

		return nil, 0, fmt.Errorf("Unexpected status code received: %d", resp.StatusCode)
	}

	return resp.Body, int(resp.ContentLength), nil
}

func (u *updateServer) UpdateConfig(_ context.Context, baseURL string, signatureVerificationRootCA string, authenticationByQueryParam bool) {
	u.configUpdateMu.Lock()
	defer u.configUpdateMu.Unlock()

	u.baseURL = strings.TrimSuffix(baseURL, "/")
	u.signatureVerificationRootCA = signatureVerificationRootCA
	u.authenticationByQueryParam = authenticationByQueryParam
	u.verifier = signature.NewVerifier([]byte(signatureVerificationRootCA))
}

func (u *updateServer) SourceConnectionTest(ctx context.Context, newBaseURL string, newSignatureVerificationRootCA string, newAuthenticationByQueryParam bool) error {
	// An empty source disables the refresh from the update server. There is nothing to test.
	if newBaseURL == "" {
		return nil
	}

	u.configUpdateMu.Lock()
	baseURL, signatureVerificationRootCA, authenticationByQueryParam := u.baseURL, u.signatureVerificationRootCA, u.authenticationByQueryParam
	u.configUpdateMu.Unlock()

	if strings.TrimSuffix(baseURL, "/") == strings.TrimSuffix(newBaseURL, "/") && signatureVerificationRootCA == newSignatureVerificationRootCA && authenticationByQueryParam == newAuthenticationByQueryParam {
		return nil
	}

	// New instance of updateServer with provided baseURL and signatureVerificationCA
	// used temporarily for the verification only.
	updateSvr := New(newBaseURL, newSignatureVerificationRootCA, newAuthenticationByQueryParam, u.tokenProvider)
	timeoutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err := updateSvr.fetchAndVerifyIndexSJSON(timeoutCtx)
	if err != nil {
		return fmt.Errorf(`Failed to fetch index.sjson: %w`, err)
	}

	return nil
}
