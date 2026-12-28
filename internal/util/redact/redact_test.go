package redact_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/util/redact"
)

func TestJSON(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{
			name: "nested secrets",
			value: map[string]any{
				"bmc_config": map[string]any{
					"username": "admin",
					"password": "secret",
				},
				"registration_token": "f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f",
				"security": map[string]any{
					"encryption_recovery_keys":           []any{"abcd-efgh"},
					"encryption_recovery_keys_retrieved": true,
				},
				"config": map[string]any{
					"core.https_address":            ":8443",
					"loki.auth.password":            "secret",
					"cloud-init.user-data":          "#cloud-config",
					"environment.API_KEY":           "secret",
					"limits.cpu":                    "2",
					"acme.eab.hmac":                 "secret",
					"acme.provider.environment":     "CF_DNS_API_TOKEN=secret",
					"instances.tpm.platform_key":    "secret",
					"truenas.api_key":               "secret",
					"peers.ns1.key":                 "secret",
					"systemd.credential.foo":        "secret",
					"systemd.credential-binary.foo": "c2VjcmV0",
					"core.remote_token_expiry":      "1d",
					"user.ssh":                      "-----BEGIN OPENSSH PRIVATE KEY-----\n...",
				},
				"peers": []any{
					map[string]any{"public_key": "pub", "private_key": "priv", "port": 51820},
				},
				"storage": map[string]any{"key": "secret", "empty_password": ""},
			},
			want: `{
  "bmc_config": {
    "password": "[REDACTED]",
    "username": "admin"
  },
  "config": {
    "acme.eab.hmac": "[REDACTED]",
    "acme.provider.environment": "[REDACTED]",
    "cloud-init.user-data": "[REDACTED]",
    "core.https_address": ":8443",
    "core.remote_token_expiry": "1d",
    "environment.API_KEY": "[REDACTED]",
    "instances.tpm.platform_key": "[REDACTED]",
    "limits.cpu": "2",
    "loki.auth.password": "[REDACTED]",
    "peers.ns1.key": "[REDACTED]",
    "systemd.credential-binary.foo": "[REDACTED]",
    "systemd.credential.foo": "[REDACTED]",
    "truenas.api_key": "[REDACTED]",
    "user.ssh": "[REDACTED]"
  },
  "peers": [
    {
      "port": 51820,
      "private_key": "[REDACTED]",
      "public_key": "pub"
    }
  ],
  "registration_token": "[REDACTED]",
  "security": {
    "encryption_recovery_keys": "[REDACTED]",
    "encryption_recovery_keys_retrieved": true
  },
  "storage": {
    "empty_password": "",
    "key": "[REDACTED]"
  }
}`,
		},
		{
			name: "token URL",
			value: []any{
				"https://localhost:8443/1.0/provisioning/tokens/f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f/seeds/default",
				"/1.0/provisioning/tokens/image/f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f",
				"/1.0/provisioning/servers?token=f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f",
				"/1.0/provisioning/servers?a=b&token=f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f&tokenSeedName=default",
			},
			want: `[
  "https://localhost:8443/1.0/provisioning/tokens/[REDACTED]/seeds/default",
  "/1.0/provisioning/tokens/image/f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f",
  "/1.0/provisioning/servers?token=[REDACTED]",
  "/1.0/provisioning/servers?a=b\u0026token=[REDACTED]\u0026tokenSeedName=default"
]`,
		},
		{
			name:  "list",
			value: []any{map[string]any{"token": "secret"}},
			want: `[
  {
    "token": "[REDACTED]"
  }
]`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := redact.JSON(tc.value)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

func TestValue_keys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		key   string
		value any
		want  any
	}{
		{name: "password", key: "core.trust_password", value: "secret", want: "[REDACTED]"},
		{name: "secret", key: "oidc.client.secret", value: "secret", want: "[REDACTED]"},
		{name: "token", key: "registration_token", value: "secret", want: "[REDACTED]"},
		{name: "hmac", key: "acme.eab.hmac", value: "secret", want: "[REDACTED]"},
		{name: "private key", key: "private_key", value: "secret", want: "[REDACTED]"},
		{name: "client key", key: "client_key", value: "secret", want: "[REDACTED]"},
		{name: "server key", key: "server_key", value: "secret", want: "[REDACTED]"},
		{name: "platform key", key: "instances.tpm.platform_key", value: "secret", want: "[REDACTED]"},
		{name: "API key", key: "truenas.api_key", value: "secret", want: "[REDACTED]"},
		{name: "access key", key: "s3.access_key", value: "secret", want: "[REDACTED]"},
		{name: "TLS key", key: "tls_client_key", value: "secret", want: "[REDACTED]"},
		{name: "recovery keys", key: "encryption_recovery_keys", value: "secret", want: "[REDACTED]"},
		{name: "encryption key", key: "encryption_key", value: "secret", want: "[REDACTED]"},
		{name: "auth key", key: "tailscale.auth_key", value: "secret", want: "[REDACTED]"},
		{name: "setup key", key: "netbird.setup_key", value: "secret", want: "[REDACTED]"},
		{name: "preshared key", key: "wireguard.preshared_key", value: "secret", want: "[REDACTED]"},
		{name: "keyring", key: "ceph.keyring", value: "secret", want: "[REDACTED]"},
		{name: "key", key: "key", value: "secret", want: "[REDACTED]"},
		{name: "dotted key", key: "peers.ns1.key", value: "secret", want: "[REDACTED]"},
		{name: "cloud-init user data", key: "cloud-init.user-data", value: "#cloud-config", want: "[REDACTED]"},
		{name: "cloud-init vendor data", key: "cloud-init.vendor-data", value: "#cloud-config", want: "[REDACTED]"},
		{name: "user user data", key: "user.user-data", value: "#cloud-config", want: "[REDACTED]"},
		{name: "user vendor data", key: "user.vendor-data", value: "#cloud-config", want: "[REDACTED]"},
		{name: "environment", key: "environment.API_KEY", value: "secret", want: "[REDACTED]"},
		{name: "ACME provider environment", key: "acme.provider.environment", value: "CF_DNS_API_TOKEN=secret", want: "[REDACTED]"},
		{name: "ACME provider environment of the config", key: "provider_environment", value: []any{"CF_DNS_API_TOKEN=secret"}, want: "[REDACTED]"},
		{name: "systemd credential", key: "systemd.credential.foo", value: "secret", want: "[REDACTED]"},
		{name: "systemd binary credential", key: "systemd.credential-binary.foo", value: "c2VjcmV0", want: "[REDACTED]"},
		{name: "case insensitive", key: "PASSWORD", value: "secret", want: "[REDACTED]"},
		{name: "key in word", key: "monkey", value: "value", want: "value"},
		{name: "key prefix", key: "keyboard.layout", value: "value", want: "value"},
		{name: "user data in other namespace", key: "boot.user-data", value: "value", want: "value"},
		{name: "public expiry", key: "core.remote_token_expiry", value: "1d", want: "1d"},
		{name: "public status", key: "tls_key_status", value: "ok", want: "ok"},
		{name: "public status with private key", key: "tls_key_status", value: "-----BEGIN PRIVATE KEY-----", want: "[REDACTED]"},
		{name: "empty value", key: "password", value: "", want: ""},
		{name: "object value", key: "secret", value: map[string]any{"a": "b"}, want: "[REDACTED]"},
		{name: "empty object value", key: "secret", value: map[string]any{}, want: map[string]any{}},
		{name: "list value", key: "token", value: []any{"a"}, want: "[REDACTED]"},
		{name: "empty list value", key: "token", value: []any{}, want: []any{}},
		{name: "flag value", key: "encryption_recovery_keys", value: true, want: true},
		{name: "number value", key: "token", value: 1, want: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := redact.Value(map[string]any{tc.key: tc.value})

			require.Equal(t, map[string]any{tc.key: tc.want}, got, "the value of key %q", tc.key)
		})
	}
}

func TestConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config map[string]string

		want map[string]string
	}{
		{
			name: "secrets",
			config: map[string]string{
				"bgp.peers.a.password": "secret",
				"user.cert":            "-----BEGIN PRIVATE KEY-----",
				"user.token":           "",
				"limits.cpu":           "2",
			},

			want: map[string]string{
				"bgp.peers.a.password": redact.Placeholder,
				"user.cert":            redact.Placeholder,
				"user.token":           "",
				"limits.cpu":           "2",
			},
		},
		{
			name:   "nil",
			config: nil,

			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := redact.Config(tc.config)

			// Assert
			require.Equal(t, tc.want, got, "Only the non empty secret values are replaced")
		})
	}
}

func TestConfig_keepsOriginal(t *testing.T) {
	t.Parallel()

	// Setup
	config := map[string]string{"user.password": "secret"}

	// Run test
	_ = redact.Config(config)

	// Assert
	require.Equal(t, "secret", config["user.password"], "The original keeps its secrets")
}

func TestConfigValue_tokenURL(t *testing.T) {
	t.Parallel()

	const token = "f9f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f"

	tests := []struct {
		name  string
		value string

		want string
	}{
		{name: "path", value: "/1.0/provisioning/tokens/" + token, want: "/1.0/provisioning/tokens/[REDACTED]"},
		{name: "path without dashes", value: "/1.0/provisioning/tokens/f9f8bd9f6cb44d4ba0c01d4a4d2c0d4f/seeds", want: "/1.0/provisioning/tokens/[REDACTED]/seeds"},
		{name: "path with URN", value: "/1.0/provisioning/tokens/urn:uuid:" + token + "/seeds", want: "/1.0/provisioning/tokens/[REDACTED]/seeds"},
		{name: "path with braces", value: "/1.0/provisioning/tokens/{" + token + "}/seeds", want: "/1.0/provisioning/tokens/[REDACTED]}/seeds"},
		{name: "path with percent-encoded token", value: "/1.0/provisioning/tokens/%669f8bd9f-6cb4-4d4b-a0c0-1d4a4d2c0d4f/seeds", want: "/1.0/provisioning/tokens/[REDACTED]/seeds"},
		{name: "path with percent-encoded segments", value: "/1.0/provision%69ng/%74oken%73/" + token + "/seeds", want: "/1.0/provision%69ng/%74oken%73/[REDACTED]/seeds"},
		{name: "path with percent-encoded segment in upper case", value: "/1.0/provisi%6Fning/tokens/" + token, want: "/1.0/provisi%6Fning/tokens/[REDACTED]"},
		{name: "path with repeated slashes", value: "/1.0//provisioning//tokens//" + token, want: "/1.0//provisioning//tokens//[REDACTED]"},
		{name: "path with escaped slashes", value: `https:\/\/oc\/1.0\/provisioning\/tokens\/` + token + `\/seeds`, want: `https:\/\/oc\/1.0\/provisioning\/tokens\/[REDACTED]\/seeds`},
		{name: "query with escaped ampersand", value: `/1.0/provisioning/servers?a=b\u0026token=` + token, want: `/1.0/provisioning/servers?a=b\u0026token=[REDACTED]`},
		{name: "path with question mark after decoding", value: "/1.0/provisioning/tokens/?" + token + "?/seeds", want: "/1.0/provisioning/tokens/[REDACTED]?/seeds"},
		{name: "query without dashes", value: "/1.0/provisioning/servers?token=f9f8bd9f6cb44d4ba0c01d4a4d2c0d4f&a=b", want: "/1.0/provisioning/servers?token=[REDACTED]&a=b"},
		{name: "query with quotes", value: `/1.0/provisioning/servers?token="` + token + `"`, want: `/1.0/provisioning/servers?token=[REDACTED]"`},
		{name: "query with percent-encoded key", value: "/1.0/provisioning/servers?a=b&t%6Fken=" + token, want: "/1.0/provisioning/servers?a=b&t%6Fken=[REDACTED]"},
		{name: "query with percent-encoded token", value: "/1.0/provisioning/servers?token=%7B" + token + "%7D", want: "/1.0/provisioning/servers?token=[REDACTED]"},
		{name: "query with slash", value: "/1.0/provisioning/servers?token=ab/cd&a=b", want: "/1.0/provisioning/servers?token=[REDACTED]&a=b"},
		{name: "query with leading slash", value: "/1.0/provisioning/servers?token=/abc", want: "/1.0/provisioning/servers?token=[REDACTED]"},
		{name: "query with question mark", value: "/1.0/provisioning/servers?token=ab?cd", want: "/1.0/provisioning/servers?token=[REDACTED]"},
		{name: "query with token image", value: "/1.0/provisioning/servers?token=image", want: "/1.0/provisioning/servers?token=[REDACTED]"},
		{name: "quoted URL in text", value: `Get "https://localhost/1.0/provisioning/tokens/` + token + `": EOF`, want: `Get "https://localhost/1.0/provisioning/tokens/[REDACTED]": EOF`},
		{name: "pre-seeded image", value: "/1.0/provisioning/tokens/image/" + token, want: "/1.0/provisioning/tokens/image/" + token},
		{name: "list of tokens", value: "/1.0/provisioning/tokens/?recursion=1", want: "/1.0/provisioning/tokens/?recursion=1"},
		{name: "raw query", value: "token=" + token + "&a=b", want: "token=[REDACTED]&a=b"},
		{name: "message with quoted token", value: `Failed to get token "` + token + `": Not found`, want: `Failed to get token "[REDACTED]": Not found`},
		{name: "message with escaped quotes", value: `Failed to get token \"` + token + `\": Not found`, want: `Failed to get token \"[REDACTED]\": Not found`},
		{name: "message with unquoted token", value: "Unable to get token " + token + ": Not found", want: "Unable to get token [REDACTED]: Not found"},
		{name: "message with capitalized token", value: `Token "` + token + `" has no uses remaining`, want: `Token "[REDACTED]" has no uses remaining`},
		{name: "message with token seed config", value: `Failed to get token seed config "` + token + `/default"`, want: `Failed to get token seed config "[REDACTED]/default"`},
		{name: "message with other UUID", value: `Failed to get update "` + token + `"`, want: `Failed to get update "` + token + `"`},
		{name: "filename of a pre-seeded image", value: "pre-seed-" + token + ".iso", want: "pre-seed-[REDACTED].iso"},
		{name: "filename of a token seed image", value: "pre-seed-default.iso", want: "pre-seed-default.iso"},
		{name: "other query key", value: "/1.0/provisioning/servers?tokenSeedName=default", want: "/1.0/provisioning/servers?tokenSeedName=default"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := redact.ConfigValue("url", tc.value)

			// Assert
			require.Equal(t, tc.want, got)
		})
	}
}
