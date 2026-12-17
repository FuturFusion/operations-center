# Install Operations Center

Operations Center runs as the primary application on Hypervisor OS. You install
it with a Hypervisor OS installation image that contains the
`operations-center` application. The
[tutorial](../tutorials/deploy-incusos-cluster.md) shows all steps in a virtual
machine.

## Get the installation image

Download the installation image for Operations Center from the FuturFusion
Customer Portal. See
[Downloading Hypervisor OS](https://docs.futurfusion.io/hypervisor-os/main/getting-started/download/).
For IncusOS, use the
[IncusOS image downloader](https://incusos-customizer.linuxcontainers.org/)
and select the application `Operations Center`.

The installation image contains seeds. A seed is a configuration file that
Hypervisor OS reads at the first start. Operations Center needs these seeds:

* `applications` with the application `operations-center`.
* `operations-center` with at least one trusted client certificate.

## The `operations-center` seed

The `operations-center` seed has these fields:

| Field                         | Description                                                                                                |
| :---                          | :---                                                                                                       |
| `version`                     | Version of the seed format, `1`                                                                            |
| `trusted_client_certificates` | List of client certificates in Privacy-Enhanced Mail (PEM) format that get full access                     |
| `preseed.system_network`      | Initial [network settings](../reference/settings.md#network-settings)                                      |
| `preseed.system_security`     | Initial [security settings](../reference/settings.md#security-settings), for example OpenID Connect (OIDC) |
| `preseed.system_settings`     | Initial [system settings](../reference/settings.md#system-settings)                                        |
| `preseed.system_updates`      | Initial [update settings](../reference/settings.md#update-settings)                                        |
| `preseed.system_certificate`  | Initial [server certificate](../reference/settings.md#server-certificate) with `certificate` and `key`     |

Hypervisor OS adds the fingerprint of each certificate in
`trusted_client_certificates` to `trusted_tls_client_cert_fingerprints`. Use
the certificate of the CLI or of an Incus client, see
[access Operations Center](access.md).

Example:

```yaml
version: "1"
trusted_client_certificates:
  - |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
preseed:
  system_security:
    oidc:
      issuer: https://sso.example.com
      client_id: operations-center
```

## Install and start

Boot the future Operations Center host from the installation image. Hypervisor
OS installs itself and the Operations Center application. After the
installation, remove the installation media and reboot.

At the first start, Hypervisor OS applies the `operations-center` seed. If the
seed sets no network settings, Hypervisor OS sets these defaults:

* `rest_server_address`: `[::]:8443`. Operations Center listens on all
  addresses on port 8443.
* `address`: `https://<ip>:8443`. `<ip>` is the address of the management
  interface.

Operations Center then registers its own host as a server of the type
`operations-center`. The host gets its updates from this Operations Center. See
[Operations Center host](../reference/operations-center-host.md).

The console of the host shows the IP address and the fingerprint of the
server certificate:

```text
INFO Application TLS certificate fingerprint fingerprint=d3e2f6e1... name=operations-center
```

Note the fingerprint. You compare it when you connect the first client.

## Next steps

1. Connect the CLI or the web UI, see [access Operations Center](access.md).
1. Check the [update settings](../reference/settings.md#update-settings).
1. Install Hypervisor OS servers, see the
   [tutorial](../tutorials/deploy-incusos-cluster.md).
