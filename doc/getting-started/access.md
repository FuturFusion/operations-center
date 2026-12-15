# Access Operations Center

Operations Center runs as an application on Hypervisor OS. Hypervisor OS does
not provide a local shell. You manage Operations Center over the network with
the `operations-center` CLI or with the web UI.

Operations Center accepts only trusted clients. A client is trusted if
Operations Center knows its TLS client certificate, or if the user logs in with
OIDC (OpenID Connect).

## Trust the first client

You set the first trusted client certificate when you install Operations
Center. Add the certificate to `trusted_client_certificates` in the
`operations-center` seed of the installation image. See
[Deploy an IncusOS cluster](../tutorials/deploy-incusos-cluster.md) for an
example.

A trusted client can then trust more clients. See
[Trust more clients](#trust-more-clients).

## Remote access (command line)

The CLI connects to Operations Center through a remote. On its first run, the
CLI creates a client certificate and key in its configuration directory:

* Linux: `~/.config/operations-center/`
* macOS: `~/Library/Application Support/operations-center/`
* Windows: `%AppData%\operations-center\`

The environment variable `OPERATIONS_CENTER_CONF` overrides this directory.

To add a remote named `m1` at the address `https://192.0.2.100:8443`:

```shell
$ operations-center remote add "m1" "https://192.0.2.100:8443" --auth-type "tls"
Server presented an untrusted TLS certificate with SHA256 fingerprint 80d569e9244a421f3a3d60d46631eb717f8a0a480f2f23ee729a4c1c016875f7. Is this the correct fingerprint? (yes/no) [default=no]: yes

$ operations-center remote switch "m1"
```

Compare the fingerprint with the server certificate of Operations Center before
you answer `yes`.

`remote add` checks that Operations Center trusts the client certificate. If it
does not, `remote add` fails and does not save the remote:

```text
Error: Received authentication mismatch: got "untrusted", expected "tls". Ensure the server trusts the client fingerprint "653f014cbd7a7135c21414884283a50f2dd8e117943e4593638d72824596b268"
```

In this case, trust the fingerprint from the error message as described in
[Trust more clients](#trust-more-clients). Then run `remote add` again.

To log in with OIDC instead, use `--auth-type "oidc"`. This requires OIDC to be
configured in the [security settings](#security-settings-command-line).

## Trust more clients

A trusted client can trust more clients. Run
`operations-center system security edit` and add one of these:

* The SHA-256 fingerprint of the client certificate to
  `trusted_tls_client_cert_fingerprints`.
* The full certificate in the Privacy-Enhanced Mail (PEM) format, for example
  the content of `client.crt`, to `trusted_tls_client_certificates`.

Operations Center derives the fingerprint from each certificate in
`trusted_tls_client_certificates`. It also passes these certificates to the
Hypervisor OS servers and clusters that it deploys, so the client gets access
to them too.

If you remove a certificate from the list, the client loses access to
Operations Center. The client keeps its access to the servers and clusters
that got the certificate. Remove the certificate there as well.

See [security settings](../reference/settings.md#security-settings) for
details.

A client that only collects metrics does not need full access. Add the SHA-256
fingerprint of its certificate to `trusted_tls_metrics_client_cert_fingerprints`
instead. Or add the certificate to `trusted_tls_metrics_client_certificates`.
See [metrics](../reference/metrics.md#access) for details.

## Network settings (command line)

To change the network settings of Operations Center, run
`operations-center system network edit`:

```yaml
rest_server_address: 192.0.2.100:8443
cluster_address: ""
address: https://192.0.2.100:8443
```

`rest_server_address`
: The address and port that the REST API listens on. If you leave out the
  port, Operations Center uses port `8443`.

`cluster_address`
: The address and port for the communication between the members of an
  Operations Center cluster. Operations Center sets it when you enable
  clustering. You cannot change it afterward.

`address`
: The URL that the managed servers and the BMCs use to reach Operations
  Center. It is required if `rest_server_address` is set or if Operations
  Center is clustered.

## Security settings (command line)

To change the authentication and authorization settings, run
`operations-center system security edit`:

```yaml
oidc:
    issuer: ""
    client_id: ""
    scopes: ""
    audience: ""
    claim: ""
openfga:
    api_token: ""
    api_url: ""
    store_id: ""
acme:
    agree_tos: false
    ca_url: ""
    challenge: ""
    domain: ""
    email: ""
    http_challenge_address: ""
    provider: ""
    provider_environment: []
    provider_resolvers: []
trusted_tls_client_cert_fingerprints:
    - e385d0e91509d33f0a3ff2d5993bd1fc6e6265140b5f11b7e3d20801480e3fbf
trusted_tls_client_certificates:
    - |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
trusted_tls_metrics_client_cert_fingerprints: []
trusted_tls_metrics_client_certificates: []
trusted_https_proxies: []
```

For OIDC, register Operations Center with your identity provider. Use
`https://<address>/oidc/callback` as the callback URL, where `<address>` is the
address of Operations Center. See
[security settings](../reference/settings.md#security-settings) for all fields.

## Web UI

Operations Center serves the web UI at `https://<address>/ui/`, for example
`https://192.0.2.100:8443/ui/`.

To log in with a client certificate, import a trusted client certificate into
your web browser. You can use the certificate and key that the CLI created.
Most browsers need the certificate and the key in one PKCS#12 file. See
[Certificate based authentication](../tutorials/setup-operations-center-ui.md#certificate-based-authentication)
for the steps.

If OIDC is configured, you can log in with OIDC instead.
