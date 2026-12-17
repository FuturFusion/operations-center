import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import { useFormik } from "formik";
import { SystemSecurity } from "types/settings";
import { ACMEChallengeValues } from "util/settings";

interface Props {
  security?: SystemSecurity;
  onSubmit: (values: SystemSecurity) => void;
}

const isLetsEncrypt = (caURL: string) =>
  !caURL || caURL.includes("letsencrypt.org");

const SystemCertForm: FC<Props> = ({ security, onSubmit }) => {
  const formikInitialValues: SystemSecurity = {
    trusted_tls_client_cert_fingerprints:
      security?.trusted_tls_client_cert_fingerprints ?? [],
    trusted_tls_client_certificates:
      security?.trusted_tls_client_certificates ?? [],
    trusted_tls_metrics_client_cert_fingerprints:
      security?.trusted_tls_metrics_client_cert_fingerprints ?? [],
    trusted_tls_metrics_client_certificates:
      security?.trusted_tls_metrics_client_certificates ?? [],
    trusted_https_proxies: security?.trusted_https_proxies ?? [],
    oidc: {
      issuer: security?.oidc.issuer ?? "",
      client_id: security?.oidc.client_id ?? "",
      scopes: security?.oidc.scopes ?? "",
      audience: security?.oidc.audience ?? "",
      claim: security?.oidc.claim ?? "",
    },
    openfga: {
      api_token: security?.openfga.api_token ?? "",
      api_url: security?.openfga.api_url ?? "",
      store_id: security?.openfga.store_id ?? "",
    },
    acme: {
      agree_tos: security?.acme.agree_tos ?? false,
      ca_url:
        security?.acme.ca_url ||
        "https://acme-v02.api.letsencrypt.org/directory",
      challenge: security?.acme.challenge || "HTTP-01",
      email: security?.acme.email ?? "",
      domain: security?.acme.domain ?? "",
      http_challenge_address: security?.acme.http_challenge_address || ":80",
      provider: security?.acme.provider ?? "",
      provider_environment: security?.acme.provider_environment ?? [],
      provider_resolvers: security?.acme.provider_resolvers ?? [],
    },
  };

  const formik = useFormik({
    initialValues: formikInitialValues,
    enableReinitialize: true,
    onSubmit: (values: SystemSecurity) => {
      onSubmit({
        ...values,
        trusted_https_proxies: values.trusted_https_proxies.filter(
          (s) => s.trim() !== "",
        ),
        trusted_tls_client_cert_fingerprints:
          values.trusted_tls_client_cert_fingerprints.filter(
            (s) => s.trim() !== "",
          ),
        trusted_tls_client_certificates: values.trusted_tls_client_certificates
          .map((s) => s.trim())
          .filter((s) => s !== ""),
        trusted_tls_metrics_client_cert_fingerprints:
          values.trusted_tls_metrics_client_cert_fingerprints
            .map((s) => s.trim())
            .filter((s) => s !== ""),
        trusted_tls_metrics_client_certificates:
          values.trusted_tls_metrics_client_certificates
            .map((s) => s.trim())
            .filter((s) => s !== ""),
        acme: {
          ...values.acme,
          provider_environment: values.acme.provider_environment.filter(
            (s) => s.trim() !== "",
          ),
        },
      });
    },
  });

  return (
    <div className="form-container">
      <div>
        <Form noValidate>
          <fieldset className="border p-3 mb-3 rounded">
            <legend className="fs-5">General</legend>
            <Form.Group className="mb-3" controlId="trusted_tls_cert">
              <Form.Label>
                Trusted TLS client certificate fingerprints
              </Form.Label>
              <Form.Text muted className="d-block mb-1">
                SHA256 fingerprints of the trusted client certificates, one per
                line. Upper case and lower case are both valid. Colons are
                optional.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={10}
                name="trusted_tls_client_cert_fingerprints"
                value={formik.values.trusted_tls_client_cert_fingerprints.join(
                  "\n",
                )}
                onChange={(e) => {
                  const lines = e.target.value.split("\n");
                  formik.setFieldValue(
                    "trusted_tls_client_cert_fingerprints",
                    lines,
                  );
                }}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="trusted_tls_certs">
              <Form.Label>Trusted TLS client certificates</Form.Label>
              <Form.Text className="d-block mb-2">
                PEM encoded X509 certificates, separated by an empty line. A
                certificate grants the same access as its fingerprint.
                Operations Center also passes the certificates on to the servers
                and clusters that it deploys.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={10}
                name="trusted_tls_client_certificates"
                value={formik.values.trusted_tls_client_certificates.join(
                  "\n\n",
                )}
                onChange={(e) => {
                  const certificates = e.target.value.split(/\n\s*\n/);
                  formik.setFieldValue(
                    "trusted_tls_client_certificates",
                    certificates,
                  );
                }}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="trusted_tls_metrics_cert">
              <Form.Label>Metrics only certificate fingerprints</Form.Label>
              <Form.Text className="d-block mb-2">
                SHA256 fingerprints of metrics only certificates, one per line.
                A metrics only certificate can only read the metrics.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={4}
                name="trusted_tls_metrics_client_cert_fingerprints"
                value={formik.values.trusted_tls_metrics_client_cert_fingerprints.join(
                  "\n",
                )}
                onChange={(e) => {
                  const lines = e.target.value.split("\n");
                  formik.setFieldValue(
                    "trusted_tls_metrics_client_cert_fingerprints",
                    lines,
                  );
                }}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="trusted_tls_metrics_certs">
              <Form.Label>Metrics only certificates</Form.Label>
              <Form.Text className="d-block mb-2">
                X509 PEM encoded metrics only certificates, separated by an
                empty line. A metrics only certificate can only read the
                metrics.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={10}
                name="trusted_tls_metrics_client_certificates"
                value={formik.values.trusted_tls_metrics_client_certificates.join(
                  "\n\n",
                )}
                onChange={(e) => {
                  const certificates = e.target.value.split(/\n\s*\n/);
                  formik.setFieldValue(
                    "trusted_tls_metrics_client_certificates",
                    certificates,
                  );
                }}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="trusted_https_proxies">
              <Form.Label>Trusted HTTPS proxies</Form.Label>
              <Form.Text muted className="d-block mb-1">
                IP addresses of the load balancers or proxies that forward the
                connections to Operations Center, one per line. The proxy must
                pass TLS through to Operations Center.
              </Form.Text>
              <Form.Control
                type="text"
                as="textarea"
                rows={4}
                name="trusted_https_proxies"
                value={formik.values.trusted_https_proxies.join("\n")}
                onChange={(e) => {
                  const lines = e.target.value.split("\n");
                  formik.setFieldValue("trusted_https_proxies", lines);
                }}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
          </fieldset>
          <fieldset className="border p-3 mb-3 rounded">
            <legend className="fs-5">OIDC</legend>
            <p className="text-muted small">
              OIDC is active if the issuer URL and the client ID are set.
            </p>
            <Form.Group className="mb-3" controlId="issuer">
              <Form.Label>Issuer URL</Form.Label>
              <Form.Text muted className="d-block mb-1">
                URL of the OIDC issuer.
              </Form.Text>
              <Form.Control
                type="text"
                name="oidc.issuer"
                value={formik.values.oidc.issuer}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="client_id">
              <Form.Label>Client ID</Form.Label>
              <Form.Text muted className="d-block mb-1">
                OIDC client ID of Operations Center at the issuer.
              </Form.Text>
              <Form.Control
                type="text"
                name="oidc.client_id"
                value={formik.values.oidc.client_id}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="scopes">
              <Form.Label>Scopes</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Comma separated list of the scopes to request. If it is empty,
                Operations Center requests <code>openid, offline_access</code>.
              </Form.Text>
              <Form.Control
                type="text"
                name="oidc.scopes"
                value={formik.values.oidc.scopes}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="audience">
              <Form.Label>Audience</Form.Label>
              <Form.Text muted className="d-block mb-1">
                If it is set, the <code>aud</code> claim of the OIDC tokens must
                contain this value.
              </Form.Text>
              <Form.Control
                type="text"
                name="oidc.audience"
                value={formik.values.oidc.audience}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="Claim">
              <Form.Label>Identity claim</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Claim that identifies the user. If it is empty, Operations
                Center uses the <code>email</code> claim, or the{" "}
                <code>sub</code> claim if the token has no <code>email</code>{" "}
                claim.
              </Form.Text>
              <Form.Control
                type="text"
                name="oidc.claim"
                value={formik.values.oidc.claim}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
          </fieldset>
          <fieldset className="border p-3 mb-3 rounded">
            <legend className="fs-5">OpenFGA</legend>
            <p className="text-muted small">
              OpenFGA is active if all three fields are set. If OIDC is active
              and all three fields are empty, every OIDC user has full access.
            </p>
            <Form.Group className="mb-3" controlId="api_url">
              <Form.Label>API URL</Form.Label>
              <Form.Text muted className="d-block mb-1">
                URL of the OpenFGA API.
              </Form.Text>
              <Form.Control
                type="text"
                name="openfga.api_url"
                value={formik.values.openfga.api_url}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="api_token">
              <Form.Label>API token</Form.Label>
              <Form.Text muted className="d-block mb-1">
                API token for the communication with OpenFGA. Operations Center
                writes its authorization model to the store, so the token needs
                write access.
              </Form.Text>
              <Form.Control
                type="text"
                name="openfga.api_token"
                value={formik.values.openfga.api_token}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="store_id">
              <Form.Label>Store ID</Form.Label>
              <Form.Control
                type="text"
                name="openfga.store_id"
                value={formik.values.openfga.store_id}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
          </fieldset>
          <fieldset className="border p-3 mb-3 rounded">
            <legend className="fs-5">ACME</legend>
            <p className="text-muted small">
              With ACME, Operations Center gets its server certificate from an
              ACME server, for example Let&apos;s Encrypt. ACME is active if the
              domain and the contact email are set and you agree to the terms of
              service.
            </p>
            <Form.Group
              className="mb-3 d-flex align-items-center gap-2"
              controlId="agree_tos"
            >
              <Form.Check
                type="checkbox"
                name="acme.agree_tos"
                checked={formik.values.acme.agree_tos}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
              <Form.Label className="me-2 mb-0">
                Agree to the terms of service of the ACME server
                {isLetsEncrypt(formik.values.acme.ca_url) && (
                  <>
                    {" ("}
                    <a
                      href="https://letsencrypt.org/repository/"
                      target="_blank"
                      rel="noopener noreferrer"
                      className="data-table-link"
                    >
                      Let&apos;s Encrypt
                    </a>
                    )
                  </>
                )}
              </Form.Label>
            </Form.Group>
            <Form.Group className="mb-3" controlId="ca_url">
              <Form.Label>ACME directory URL</Form.Label>
              <Form.Text muted className="d-block mb-1">
                URL of the directory resource of the ACME server. If it is
                empty, Operations Center uses Let&apos;s Encrypt.
              </Form.Text>
              <Form.Control
                type="text"
                name="acme.ca_url"
                value={formik.values.acme.ca_url}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="challenge">
              <Form.Label>Challenge type</Form.Label>
              <Form.Select
                name="acme.challenge"
                value={formik.values.acme.challenge}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              >
                {ACMEChallengeValues.map((option) => (
                  <option key={option} value={option}>
                    {option}
                  </option>
                ))}
              </Form.Select>
            </Form.Group>
            <Form.Group className="mb-3" controlId="domain">
              <Form.Label>Domain</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Domain for which the certificate is issued.
              </Form.Text>
              <Form.Control
                type="text"
                name="acme.domain"
                value={formik.values.acme.domain}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            <Form.Group className="mb-3" controlId="email">
              <Form.Label>Contact email</Form.Label>
              <Form.Text muted className="d-block mb-1">
                Email address for the account registration at the ACME server.
              </Form.Text>
              <Form.Control
                type="text"
                name="acme.email"
                value={formik.values.acme.email}
                onChange={formik.handleChange}
                onBlur={formik.handleBlur}
              />
            </Form.Group>
            {formik.values.acme.challenge == "HTTP-01" && (
              <Form.Group className="mb-3" controlId="http_challenge_address">
                <Form.Label>HTTP challenge address</Form.Label>
                <Form.Text muted className="d-block mb-1">
                  Address of the HTTP server for the HTTP-01 challenge. If it is
                  empty, Operations Center uses <code>:80</code>.
                </Form.Text>
                <Form.Control
                  type="text"
                  name="acme.http_challenge_address"
                  value={formik.values.acme.http_challenge_address}
                  onChange={formik.handleChange}
                  onBlur={formik.handleBlur}
                />
              </Form.Group>
            )}
            {formik.values.acme.challenge == "DNS-01" && (
              <>
                <Form.Group className="mb-3" controlId="provider">
                  <Form.Label>DNS provider</Form.Label>
                  <Form.Text muted className="d-block mb-1">
                    Name of the DNS provider in lego, for example{" "}
                    <code>cloudflare</code>.
                  </Form.Text>
                  <Form.Control
                    type="text"
                    name="acme.provider"
                    value={formik.values.acme.provider}
                    onChange={formik.handleChange}
                    onBlur={formik.handleBlur}
                  />
                </Form.Group>
                <Form.Group className="mb-3" controlId="provider_environment">
                  <Form.Label>DNS provider environment variables</Form.Label>
                  <Form.Text muted className="d-block mb-1">
                    Environment variables for the DNS provider, one{" "}
                    <code>KEY=VALUE</code> per line.
                  </Form.Text>
                  <Form.Control
                    type="text"
                    as="textarea"
                    rows={10}
                    name="acme.provider_environment"
                    value={formik.values.acme.provider_environment.join("\n")}
                    onChange={(e) => {
                      const lines = e.target.value.split("\n");
                      formik.setFieldValue("acme.provider_environment", lines);
                    }}
                    onBlur={formik.handleBlur}
                  />
                </Form.Group>
                <Form.Group className="mb-3" controlId="provider_resolvers">
                  <Form.Label>DNS resolvers</Form.Label>
                  <Form.Text muted className="d-block mb-1">
                    DNS resolvers that lego uses for the DNS-01 challenge, one
                    per line.
                  </Form.Text>
                  <Form.Control
                    type="text"
                    as="textarea"
                    rows={3}
                    name="acme.provider_resolvers"
                    value={formik.values.acme.provider_resolvers.join("\n")}
                    onChange={(e) => {
                      const lines = e.target.value.split("\n");
                      formik.setFieldValue("acme.provider_resolvers", lines);
                    }}
                    onBlur={formik.handleBlur}
                  />
                </Form.Group>
              </>
            )}
          </fieldset>
        </Form>
      </div>
      <div className="fixed-footer p-3">
        <Button
          className="float-end"
          variant="success"
          onClick={() => formik.handleSubmit()}
        >
          Submit
        </Button>
      </div>
    </div>
  );
};

export default SystemCertForm;
