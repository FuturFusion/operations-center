import { ACMEChallengeValues } from "util/settings";

export interface SystemNetwork {
  address: string;
  rest_server_address: string;
  cluster_address: string;
}

export interface SystemSecurity {
  trusted_tls_client_cert_fingerprints: string[];
  trusted_tls_client_certificates: string[];
  trusted_tls_metrics_client_cert_fingerprints: string[];
  trusted_tls_metrics_client_certificates: string[];
  trusted_https_proxies: string[];
  oidc: SystemSecurityOIDC;
  openfga: SystemSecurityOpenFGA;
  acme: SystemSecurityACME;
}

export interface SystemSecurityOIDC {
  issuer: string;
  client_id: string;
  scopes: string;
  audience: string;
  claim: string;
}

export interface SystemSecurityOpenFGA {
  api_token: string;
  api_url: string;
  store_id: string;
}

export type ACMEChallengeType = (typeof ACMEChallengeValues)[number];

export interface SystemSecurityACME {
  agree_tos: boolean;
  ca_url: string;
  challenge: ACMEChallengeType;
  domain: string;
  email: string;
  http_challenge_address: string;
  provider: string;
  provider_environment: string[];
  provider_resolvers: string[];
}

export interface SystemCluster {
  offline_threshold_seconds: number;
}

export interface SystemSettings {
  log_level: string;
  log_levels: Record<string, string>;
  server_registration_scriptlet: string;
  pprof_enabled: boolean;
  metrics_enabled: boolean;
  metrics_components: string[];
}

export interface SystemCertificate {
  certificate: string;
  fingerprint: string;
  subject: string;
  issuer: string;
  not_before: string;
  not_after: string;
  dns_names: string[];
  ip_addresses: string[];
}

export interface SystemCertificatePost {
  certificate: string;
  key: string;
}

export interface SystemUpdates {
  source: string;
  signature_verification_root_ca: string;
  filter_expression: string;
  file_filter_expression: string;
  server_default_channel: string;
  updates_default_channel: string;
  image_server_authentication_by_query_param: boolean;
}
