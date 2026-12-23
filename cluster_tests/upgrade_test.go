package clustertests

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// lastSQLiteRelease is the last release storing its data in SQLite only.
const lastSQLiteRelease = "0.11.0"

// legacyBinary returns the daemon of a release before cowsql, skipping the test without one.
func legacyBinary(t *testing.T) string {
	t.Helper()

	binary := os.Getenv("OPERATIONS_CENTER_CLUSTER_TEST_LEGACY_BINARY")
	if binary == "" {
		t.Skipf("Set OPERATIONS_CENTER_CLUSTER_TEST_LEGACY_BINARY to the daemon of a release up to %s to run the upgrade test", lastSQLiteRelease)
	}

	binary, err := filepath.Abs(binary)
	require.NoError(t, err)

	out, err := exec.Command(binary, "--version").Output()
	require.NoError(t, err)

	version := strings.TrimSpace(string(out))
	require.True(t, releaseAtMost(t, version, lastSQLiteRelease), "The legacy daemon %q reports version %s, a release up to %s is required", binary, version, lastSQLiteRelease)

	return binary
}

// releaseAtMost reports whether the release version is not newer than limit.
func releaseAtMost(t *testing.T, version string, limit string) bool {
	t.Helper()

	parse := func(s string) [3]int {
		var v [3]int
		_, err := fmt.Sscanf(s, "%d.%d.%d", &v[0], &v[1], &v[2])
		require.NoError(t, err, "Invalid release version %q", s)
		return v
	}

	v, l := parse(version), parse(limit)
	for i := range v {
		if v[i] != l[i] {
			return v[i] < l[i]
		}
	}

	return true
}

// metadata returns the decoded metadata of a GET on m, so it can be compared across versions.
func metadata(t *testing.T, m *member, path string) any {
	t.Helper()

	var value any
	err := m.mustGet(t, path, &value)
	require.NoError(t, err)

	return value
}

// field returns the named field of the metadata of a GET on m.
func field(t *testing.T, m *member, path string, name string) any {
	t.Helper()

	object, ok := metadata(t, m, path).(map[string]any)
	require.True(t, ok, "%s is not an object", path)

	return object[name]
}

// putField changes one field of the config returned by a GET on path.
func putField(t *testing.T, m *member, path string, name string, value any) {
	t.Helper()

	object, ok := metadata(t, m, path).(map[string]any)
	require.True(t, ok, "%s is not an object", path)

	object[name] = value
	m.mustAPI(t, http.MethodPut, path, object)
}

// lowerCaseLoadKeys returns value with the keys of all "load" objects in lower case.
func lowerCaseLoadKeys(value any) any {
	switch v := value.(type) {
	case []any:
		for i := range v {
			v[i] = lowerCaseLoadKeys(v[i])
		}

	case map[string]any:
		for key, item := range v {
			load, ok := item.(map[string]any)
			if key != "load" || !ok {
				v[key] = lowerCaseLoadKeys(item)
				continue
			}

			lowered := make(map[string]any, len(load))
			for loadKey, loadValue := range load {
				lowered[strings.ToLower(loadKey)] = loadValue
			}

			v[key] = lowered
		}
	}

	return value
}

// checksum returns the SHA-256 of the file name below the var dir of m.
func checksum(t *testing.T, m *member, name string) string {
	t.Helper()

	sum := sha256.Sum256([]byte(m.readFile(t, name)))

	return hex.EncodeToString(sum[:])
}

// withField returns a copy of the list of objects with name set to value in each object.
func withField(t *testing.T, list any, name string, value any) []any {
	t.Helper()

	objects, ok := list.([]any)
	require.True(t, ok, "%v is not a list", list)

	result := make([]any, 0, len(objects))
	for _, object := range objects {
		fields, ok := object.(map[string]any)
		require.True(t, ok, "%v is not an object", object)

		updated := maps.Clone(fields)
		updated[name] = value
		result = append(result, updated)
	}

	return result
}

// sourcesWithoutLocal returns the image sources of m at path without the source "local", which the upgrade adds.
func sourcesWithoutLocal(t *testing.T, m *member, path string) []any {
	t.Helper()

	sources, ok := metadata(t, m, path).([]any)
	require.True(t, ok, "The image sources are not a list")

	result := make([]any, 0, len(sources))
	for _, source := range sources {
		fields, ok := source.(map[string]any)
		require.True(t, ok, "%v is not an object", source)

		if fields["name"] == "local" {
			require.Empty(t, fields["url"], "The source local has no URL")
			continue
		}

		result = append(result, source)
	}

	require.Len(t, result, len(sources)-1, "The upgrade is expected to add the source local")

	return result
}

func TestUpgradeFromSQLite(t *testing.T) {
	binary, ip, basePort := testEnvironment(t)
	legacy := legacyBinary(t)

	c := newTestCluster(t)
	m := c.newMember(t, legacy, "m1", net.JoinHostPort(ip, strconv.Itoa(basePort)))
	c.members = []*member{m}
	m.start(t)

	// A standalone server of the old release is configured and filled with data through its API.
	trusted, _ := newClientCertificate(t)
	fingerprint := sha256.Sum256(trusted.Certificate[0])
	scriptlet := "def server_registration(candidate):\n    return True\n"

	m.mustAPI(t, http.MethodPut, "/1.0/system/network", map[string]string{"address": "https://" + m.address, "rest_server_address": m.address})
	putField(t, m, "/1.0/system/settings", "server_registration_scriptlet", scriptlet)
	putField(t, m, "/1.0/system/security", "trusted_tls_client_cert_fingerprints", []string{hex.EncodeToString(fingerprint[:])})
	putField(t, m, "/1.0/system/updates", "filter_expression", `version == "none"`)
	m.mustAPI(t, http.MethodPut, "/1.0/provisioning/channels/stable", map[string]string{"description": "before the upgrade"})
	m.mustAPI(t, http.MethodPost, "/1.0/provisioning/tokens", map[string]any{"uses_remaining": 3, "expire_at": "2030-01-01T00:00:00Z", "description": "before the upgrade"})
	m.mustAPI(t, http.MethodPost, "/1.0/provisioning/servers", map[string]string{"name": "server-before", "connection_url": "https://192.0.2.10:8443", "channel": "stable"})
	m.mustAPI(t, http.MethodPost, "/1.0/images/incus/sources", map[string]string{"name": "source-before", "url": "https://192.0.2.11", "filter_expression": "false"})

	// The old release stores and serves the images without a source.
	postImage(t, m, "/1.0/images/incus", "before", "20260101")
	filePath := "images/before/1/amd64/default/20260101/incus.tar.xz"
	apiPath := "/1.0/images/incus/before:1:amd64:default/20260101/incus.tar.xz"

	images := metadata(t, m, "/1.0/images/incus?recursion=1")
	sources := metadata(t, m, "/1.0/images/incus/sources?recursion=1")

	lists := []string{
		"/1.0/provisioning/channels?recursion=1",
		"/1.0/provisioning/servers?recursion=1",
		"/1.0/provisioning/tokens?recursion=1",
	}

	before := map[string]any{}
	for _, path := range lists {
		before[path] = metadata(t, m, path)
	}

	_, imageContent := m.request(t, http.MethodGet, apiPath, nil, "")
	configSum := checksum(t, m, "config.yml")
	databaseSum := checksum(t, m, "local.db")

	status, body := m.httpsRequest(t, &trusted, http.MethodGet, "/1.0/images/incus", nil, nil)
	require.Equal(t, http.StatusOK, status, body)

	require.False(t, m.hasFile("database"), "The legacy daemon is expected to store its data in local.db only")
	m.stop()

	// The new release starts on the same directory.
	m.binary = binary
	m.start(t)

	// Incus v7.7 added JSON tags to the load of the server resources.
	// The values stay the same. Only the keys in the API response are now in lower case.
	before["/1.0/provisioning/servers?recursion=1"] = lowerCaseLoadKeys(before["/1.0/provisioning/servers?recursion=1"])

	for _, path := range lists {
		require.Equal(t, before[path], metadata(t, m, path), path)
	}

	// The images move below the source "local". Sources move up to "/1.0/images/incus".
	require.Equal(t, withField(t, images, "source", "local"), metadata(t, m, "/1.0/images/incus/local/images?recursion=1"))
	require.Equal(t, withField(t, sources, "name", "source_before"), sourcesWithoutLocal(t, m, "/1.0/images/incus?recursion=1"), "Invalid source names are expected to be sanitized")

	require.Equal(t, "https://"+m.address, field(t, m, "/1.0/system/network", "address"))
	require.Equal(t, m.address, field(t, m, "/1.0/system/network", "rest_server_address"))
	require.Equal(t, scriptlet, field(t, m, "/1.0/system/settings", "server_registration_scriptlet"))
	require.Equal(t, []any{hex.EncodeToString(fingerprint[:])}, field(t, m, "/1.0/system/security", "trusted_tls_client_cert_fingerprints"))
	require.Equal(t, `version == "none"`, field(t, m, "/1.0/system/updates", "filter_expression"))

	status, content := m.request(t, http.MethodGet, "/1.0/images/incus/local/images"+strings.TrimPrefix(apiPath, "/1.0/images/incus"), nil, "")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, imageContent, content)
	require.True(t, m.hasFile(filepath.Join("images", "local", strings.TrimPrefix(filePath, "images/"))), "The image file is expected below the source directory")
	require.False(t, m.hasFile(filePath), "The image file is expected to be moved")

	// The trusted client of the shared config keeps its access.
	status, body = m.httpsRequest(t, &trusted, http.MethodGet, "/1.0/images/incus", nil, nil)
	require.Equal(t, http.StatusOK, status, body)

	// The old database and config are kept unchanged next to the new ones.
	require.Equal(t, databaseSum, checksum(t, m, "local.db.migrated"))
	require.Equal(t, configSum, checksum(t, m, "migrated_config.yml"))
	require.False(t, m.hasFile("local.db"))
	require.True(t, m.hasFile("database/global"))
	require.Empty(t, m.members(t), "The upgraded server is standalone")
}
