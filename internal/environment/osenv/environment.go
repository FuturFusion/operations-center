package osenv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"

	"github.com/FuturFusion/operations-center/internal/environment"
	"github.com/FuturFusion/operations-center/internal/util/file"
	"github.com/FuturFusion/operations-center/shared/api"
)

const (
	logPathDefaultPrefix      = "/var"
	logPathSuffix             = "log"
	runPathDefaultPrefix      = "/run"
	varPathDefaultPrefix      = "/var/lib"
	cachePathDefaultPrefix    = "/var/cache"
	usrSharePathDefaultPrefix = "/usr/share"

	applicationDirEnvSuffix    = "_DIR"
	applicationSocketEnvSuffix = "_SOCKET"
	applicationConfEnvSuffix   = "_CONF"
)

type httpClient interface {
	Do(*http.Request) (*http.Response, error)
}

// osEnvironment is a high-level facade for accessing operating-system level functionalities.
type osEnvironment struct {
	applicationName      string
	applicationEnvPrefix string

	httpClient httpClient

	// platformKeyUpdatePath is the signed platform key update of IncusOS on the
	// EFI system partition of the host. It is a field, so a test can point it
	// somewhere else.
	platformKeyUpdatePath string

	// hasIncusOSStateDir reports whether the host provides the IncusOS API. Tests replace it.
	hasIncusOSStateDir func() bool

	// osReleasePath is the os-release file of the host. Tests replace it.
	osReleasePath string
}

var _ environment.Environment = osEnvironment{}

// New returns an environment.Environment with default values.
// It adds applicationName to directory paths where this makes sense.
// It uses applicationEnvPrefix to name the environment variables that
// override the default paths. For example, the prefix "APP" gives the
// variable APP_DIR.
func New(applicationName, applicationEnvPrefix string) environment.Environment {
	return osEnvironment{
		applicationName:       applicationName,
		applicationEnvPrefix:  applicationEnvPrefix,
		platformKeyUpdatePath: PlatformKeyUpdatePath,
		osReleasePath:         OSReleasePath,
		hasIncusOSStateDir:    HasIncusOSStateDir,

		httpClient: &http.Client{
			Transport: &http.Transport{
				DialContext: func(_ context.Context, _ string, _ string) (net.Conn, error) {
					raddr, err := net.ResolveUnixAddr("unix", IncusOSSocket)
					if err != nil {
						return nil, err
					}

					return net.DialUnix("unix", nil, raddr)
				},

				DisableKeepAlives: true,
			},
		},
	}
}

// LogDir returns the path to the log directory of the application (e.g. /var/log/).
// It respects <APP_PREFIX>_DIR environment variable.
func (e osEnvironment) LogDir() string {
	return e.pathWithEnvOverride(logPathDefaultPrefix, logPathSuffix)
}

// Clustered reports whether this server is a member of an Operations Center cluster.
func (e osEnvironment) Clustered() bool {
	return file.PathExists(filepath.Join(e.VarDir(), "cluster.crt"))
}

// RunDir returns the path to the runtime directory of the application (e.g. /run/<application-name>).
// It respects <APP_PREFIX>_DIR environment variable.
func (e osEnvironment) RunDir() string {
	return e.pathWithEnvOverride(runPathDefaultPrefix, e.applicationName)
}

// VarDir returns the path to the data directory of the application (e.g. /var/lib/<application-name>).
// It respects <APP_PREFIX>_DIR environment variable.
func (e osEnvironment) VarDir() string {
	return e.pathWithEnvOverride(varPathDefaultPrefix, e.applicationName)
}

// CacheDir returns the path to the cache directory of the application (e.g. /var/cache/<application-name>).
// It respects <APP_PREFIX>_DIR environment variable.
func (e osEnvironment) CacheDir() string {
	return e.pathWithEnvOverride(cachePathDefaultPrefix, e.applicationName)
}

// UsrShareDir returns the path to the static directory of the application (e.g. /usr/share/<application-name>).
// It respects <APP_PREFIX>_DIR environment variable.
func (e osEnvironment) UsrShareDir() string {
	return e.pathWithEnvOverride(usrSharePathDefaultPrefix, e.applicationName)
}

// GetUnixSocket returns the full file name of the unix socket.
func (e osEnvironment) GetUnixSocket() string {
	path := os.Getenv(e.applicationEnvPrefix + applicationSocketEnvSuffix)
	if path != "" {
		return path
	}

	return filepath.Join(e.RunDir(), "unix.socket")
}

func (e osEnvironment) UserConfigDir() (string, error) {
	applicationConfEnvVar := e.applicationEnvPrefix + applicationConfEnvSuffix
	if os.Getenv(applicationConfEnvVar) != "" {
		return os.ExpandEnv(os.Getenv(applicationConfEnvVar)), nil
	}

	configDir, err := os.UserConfigDir()
	if nil == err {
		return filepath.Join(configDir, e.applicationName), nil
	}

	if os.Getenv("HOME") != "" && file.PathExists(os.Getenv("HOME")) {
		return filepath.Join(os.Getenv("HOME"), ".config", e.applicationName), nil
	}

	currentUser, err := user.Current()
	if err != nil {
		return "", err
	}

	if file.PathExists(currentUser.HomeDir) {
		return filepath.Join(currentUser.HomeDir, ".config", e.applicationName), nil
	}

	return "", fmt.Errorf("Failed to determine user config directory")
}

// pathWithEnvOverride joins prefixDir and suffixDir.
// The environment variable <prefix>_DIR replaces the whole result if it is set.
func (e osEnvironment) pathWithEnvOverride(prefixDir, suffixDir string) string {
	dirEnvVar := e.applicationEnvPrefix + applicationDirEnvSuffix
	prefix := prefixDir
	if os.Getenv(dirEnvVar) != "" {
		return os.Getenv(dirEnvVar)
	}

	return filepath.Join(prefix, suffixDir)
}

const IncusOSSocket = "/run/incus-os/unix.socket"

// HasIncusOSStateDir reports whether the IncusOS state directory exists.
// This is true for IncusOS and for systems based on it, like HypervisorOS.
func (e osEnvironment) HasIncusOSStateDir() bool {
	if e.hasIncusOSStateDir != nil {
		return e.hasIncusOSStateDir()
	}

	return HasIncusOSStateDir()
}

// HasIncusOSStateDir reports whether the IncusOS state directory exists.
func HasIncusOSStateDir() bool {
	return file.PathExists("/var/lib/incus-os/")
}

// OSReleasePath is the file, that identifies the OS of the host.
const OSReleasePath = "/etc/os-release"

const (
	osIDIncusOS      = "IncusOS"
	osIDHypervisorOS = "HypervisorOS"
)

// IsIncusOS reports whether the host runs IncusOS, based on the ID in
// os-release.
func (e osEnvironment) IsIncusOS() bool {
	return osID(e.osReleasePath) == osIDIncusOS
}

// IsIncusOS reports whether the host runs IncusOS, based on the ID in
// os-release.
func IsIncusOS() bool {
	return osID(OSReleasePath) == osIDIncusOS
}

// IsHypervisorOS reports whether the host runs HypervisorOS, based on the ID
// in os-release.
func (e osEnvironment) IsHypervisorOS() bool {
	return osID(e.osReleasePath) == osIDHypervisorOS
}

// IsHypervisorOS reports whether the host runs HypervisorOS, based on the ID
// in os-release.
func IsHypervisorOS() bool {
	return osID(OSReleasePath) == osIDHypervisorOS
}

// osID returns the value of ID in the given os-release file. It returns an
// empty string, if the file can not be read or has no ID.
func osID(path string) string {
	content, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	for line := range strings.Lines(string(content)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || key != "ID" {
			continue
		}

		return strings.Trim(value, `"'`)
	}

	return ""
}

func (e osEnvironment) GetToken(ctx context.Context) (string, error) {
	if !e.HasIncusOSStateDir() {
		return "", fmt.Errorf("Not an IncusOS system")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/internal/auth/:generate-token", http.NoBody)
	if err != nil {
		return "", fmt.Errorf("Failed to create request to get IncusOS token: %w", err)
	}

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("Failed to get IncusOS token: %w", err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("Failed to read request body of IncusOS token response: %w", err)
	}

	response := api.Response{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("Failed to fetch IncusOS token: %s: %s", resp.Status, string(body))
		}

		return "", fmt.Errorf("Invalid response for IncusOS token: %w", err)
	}

	if response.Type == api.ErrorResponse {
		return "", api.StatusErrorf(resp.StatusCode, "%v", response.Error)
	}

	var token string
	err = json.Unmarshal(response.Metadata, &token)
	if err != nil {
		return "", fmt.Errorf("Invalid response for IncusOS token: %w", err)
	}

	return token, nil
}

// GetSecureBootCertificates returns the secure boot certificates of IncusOS,
// which are provided by the internal API of IncusOS.
func (e osEnvironment) GetSecureBootCertificates(ctx context.Context) (incusosapi.InternalSecureBootCertificates, error) {
	certificates := incusosapi.InternalSecureBootCertificates{}

	if !e.HasIncusOSStateDir() {
		return certificates, fmt.Errorf("Not an IncusOS system")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/internal/secureboot", http.NoBody)
	if err != nil {
		return certificates, fmt.Errorf("Failed to create request to get IncusOS secure boot certificates: %w", err)
	}

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return certificates, fmt.Errorf("Failed to get IncusOS secure boot certificates: %w", err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return certificates, fmt.Errorf("Failed to read request body of IncusOS secure boot certificates response: %w", err)
	}

	response := api.Response{}

	err = json.Unmarshal(body, &response)
	if err != nil {
		if resp.StatusCode != http.StatusOK {
			return certificates, fmt.Errorf("Failed to fetch IncusOS secure boot certificates: %s: %s", resp.Status, string(body))
		}

		return certificates, fmt.Errorf("Invalid response for IncusOS secure boot certificates: %w", err)
	}

	if response.Type == api.ErrorResponse {
		return certificates, api.StatusErrorf(resp.StatusCode, "%v", response.Error)
	}

	err = json.Unmarshal(response.Metadata, &certificates)
	if err != nil {
		return certificates, fmt.Errorf("Invalid response for IncusOS secure boot certificates: %w", err)
	}

	return certificates, nil
}

// PlatformKeyUpdatePath is where IncusOS keeps the signed update of the UEFI
// platform key on the EFI system partition.
const PlatformKeyUpdatePath = "/boot/loader/keys/auto/PK.auth"

// GetSecureBootPlatformKeyUpdate returns the signed update of the UEFI platform
// key of IncusOS, read from the EFI system partition of the host.
//
// The update is taken as it is rather than being built from the certificate,
// since firmware, that requires the platform key to be self signed, only accepts
// the one signed by the platform key of IncusOS itself, which Operations Center
// does not hold.
func (e osEnvironment) GetSecureBootPlatformKeyUpdate(_ context.Context) ([]byte, error) {
	if !e.HasIncusOSStateDir() {
		return nil, fmt.Errorf("Not an IncusOS system")
	}

	update, err := os.ReadFile(e.platformKeyUpdatePath)
	if err != nil {
		return nil, fmt.Errorf("Failed to read the IncusOS secure boot platform key update %q: %w", e.platformKeyUpdatePath, err)
	}

	if len(update) == 0 {
		return nil, fmt.Errorf("The IncusOS secure boot platform key update %q is empty", e.platformKeyUpdatePath)
	}

	return update, nil
}
