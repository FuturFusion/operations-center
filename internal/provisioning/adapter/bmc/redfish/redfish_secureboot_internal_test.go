package redfish

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/stmcginnis/gofish"
	"github.com/stmcginnis/gofish/schemas"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/securebootcerts"
	"github.com/FuturFusion/operations-center/internal/util/certificate"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/shared/api"
)

// The fingerprints of the shipped certificates, as a BIOS profile names them to
// keep them across the wipe of a key database.
const (
	microsoftCorporationUEFICA2011 = "48e99b991f57fc52f76149599bff0a58c47154229b9f8d603ac40d3500248507"
	microsoftUEFICA2023            = "f6124e34125bee3fe6d79a574eaa7b91c0e7bd9d929c1a321178efd611dad901"
	microsoftOptionROMUEFICA2023   = "e5be3e64c6e66a281457ecdece0d6d0787577aad2a3a0144262c10c14ba8d8f1"
	lenovoSupplierExecutableCA2017 = "89942cabd60392f5817bbde1ab7be34483ecb3ef2d282737dd266b6b30dfcce1"
)

func TestSecureBootCertificateFingerprint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		certificateString string

		want      string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:              "success",
			certificateString: catalogCertificate(t, microsoftCorporationUEFICA2011),

			want:      microsoftCorporationUEFICA2011,
			assertErr: require.NoError,
		},
		{
			name: "success - a chain is identified by its leaf certificate",
			certificateString: catalogCertificate(t, microsoftUEFICA2023) +
				catalogCertificate(t, microsoftOptionROMUEFICA2023),

			want:      microsoftUEFICA2023,
			assertErr: require.NoError,
		},
		{
			name:              "error - no certificate reported by the BMC",
			certificateString: "",

			assertErr: errassert.Contains("does not contain a PEM encoded certificate"),
		},
		{
			name:              "error - not PEM encoded",
			certificateString: "not a PEM encoded certificate",

			assertErr: errassert.Contains("does not contain a PEM encoded certificate"),
		},
		{
			name:              "error - PEM block is not a certificate",
			certificateString: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("public key")})),

			assertErr: errassert.Contains("does not contain a PEM encoded certificate"),
		},
		{
			// Lenovo enrolls this one with the key usage extension carried
			// twice, which x509.ParseCertificate rejects. It still has to be
			// fingerprinted, or the allow list can not keep it and the option
			// ROMs it signs stop being trusted.
			name:              "success - a certificate, that can not be parsed, still has a fingerprint",
			certificateString: catalogCertificate(t, lenovoSupplierExecutableCA2017),

			want:      lenovoSupplierExecutableCA2017,
			assertErr: require.NoError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cert := &schemas.Certificate{
				CertificateString: tc.certificateString,
			}

			cert.ODataID = "/redfish/v1/Systems/1/SecureBoot/SecureBootDatabases/db/Certificates/1"

			got, err := secureBootCertificateFingerprint(cert)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSecureBootCertificatesByDatabase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		incusOSCertificates incusosapi.InternalSecureBootCertificates

		want      map[string][]string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",
			incusOSCertificates: incusosapi.InternalSecureBootCertificates{
				PK:  "pkCert",
				KEK: []string{"kekCert"},
				DB:  []string{"dbCert1", "dbCert2"},
				DBX: []string{"dbxCert"},
			},

			want: map[string][]string{
				secureBootDatabaseKEK: {"kekCert"},
				secureBootDatabaseDB:  {"dbCert1", "dbCert2"},
				secureBootDatabaseDBX: {"dbxCert"},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - empty certificates are dropped",
			incusOSCertificates: incusosapi.InternalSecureBootCertificates{
				KEK: []string{"", "kekCert", ""},
			},

			want: map[string][]string{
				secureBootDatabaseKEK: {"kekCert"},
				secureBootDatabaseDB:  {},
				secureBootDatabaseDBX: {},
			},
			assertErr: require.NoError,
		},
		{
			name: "error - IncusOS did not provide any certificates",
			// The PK is never enrolled, so it does not count towards the
			// certificates to be applied.
			incusOSCertificates: incusosapi.InternalSecureBootCertificates{
				PK:  "pkCert",
				KEK: []string{""},
			},

			assertErr: errassert.OperationNotPermittedError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := secureBootCertificatesByDatabase(tc.incusOSCertificates, "Applying")

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSecureBootDatabaseName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		secureBootDB *schemas.SecureBootDatabase

		want string
	}{
		{
			name:         "database ID",
			secureBootDB: newSecureBootDatabase("db", "Certificates", "UEFI Signature Database"),

			want: secureBootDatabaseDB,
		},
		{
			name:         "resource ID",
			secureBootDB: newSecureBootDatabase("", "KEK", "UEFI Key Exchange Key Database"),

			want: secureBootDatabaseKEK,
		},
		{
			name:         "resource name",
			secureBootDB: newSecureBootDatabase("", "1", "dbx"),

			want: secureBootDatabaseDBX,
		},
		{
			name:         "surrounding whitespace is ignored",
			secureBootDB: newSecureBootDatabase(" db ", "", ""),

			want: secureBootDatabaseDB,
		},
		{
			name: "database not to be touched",
			// The platform key is never wiped, losing it would take the server
			// out of user mode.
			secureBootDB: newSecureBootDatabase("PK", "PK", "UEFI Platform Key"),

			want: "",
		},
		{
			name:         "the match is case sensitive, DB is not db",
			secureBootDB: newSecureBootDatabase("DB", "DB", "DB"),

			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, secureBootDatabaseName(tc.secureBootDB))
		})
	}
}

func TestSecureBootDatabasesByName(t *testing.T) {
	t.Parallel()

	kek := newSecureBootDatabase("KEK", "KEK", "UEFI Key Exchange Key Database")
	db := newSecureBootDatabase("db", "db", "UEFI Signature Database")
	pk := newSecureBootDatabase("PK", "PK", "UEFI Platform Key")

	got := secureBootDatabasesByName([]*schemas.SecureBootDatabase{kek, db, pk})

	require.Equal(t, map[string]*schemas.SecureBootDatabase{
		secureBootDatabaseKEK: kek,
		secureBootDatabaseDB:  db,
	}, got)
}

func TestDescribeSecureBootDatabases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		secureBootDatabases []*schemas.SecureBootDatabase

		want string
	}{
		{
			name:                "no databases at all",
			secureBootDatabases: nil,

			want: "any secure boot databases",
		},
		{
			name: "only databases which are not to be touched",
			secureBootDatabases: []*schemas.SecureBootDatabase{
				newSecureBootDatabaseWithODataID("/redfish/v1/Systems/1/SecureBoot/SecureBootDatabases/PK"),
			},

			want: "a usable secure boot database among [/redfish/v1/Systems/1/SecureBoot/SecureBootDatabases/PK]",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, describeSecureBootDatabases(tc.secureBootDatabases))
		})
	}
}

func newSecureBootDatabase(databaseID string, id string, name string) *schemas.SecureBootDatabase {
	secureBootDB := &schemas.SecureBootDatabase{
		DatabaseID: databaseID,
	}

	secureBootDB.ID = id
	secureBootDB.Name = name

	return secureBootDB
}

func newSecureBootDatabaseWithODataID(odataID string) *schemas.SecureBootDatabase {
	secureBootDB := &schemas.SecureBootDatabase{}
	secureBootDB.ODataID = odataID

	return secureBootDB
}

func catalogCertificate(t *testing.T, fingerprint string) string {
	t.Helper()

	catalog, err := securebootcerts.New()
	require.NoError(t, err)

	certificates, unknown := catalog.CertificatesByFingerprint([]string{fingerprint})
	require.Empty(t, unknown, "The certificate %q has to be shipped in the catalog", fingerprint)
	require.Len(t, certificates, 1)

	return certificates[0]
}

func keys[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}

	return names
}

func TestSecureBootAllowList(t *testing.T) {
	t.Parallel()

	const microsoft2011 = "48e99b991f57fc52f76149599bff0a58c47154229b9f8d603ac40d3500248507"

	tests := []struct {
		name       string
		dbName     string
		secureBoot api.BIOSSecureBoot

		wantCertificates []string
		wantSignatures   []string
	}{
		{
			name:   "a database, that no BIOS profile names, allows nothing",
			dbName: secureBootDatabaseDBX,
		},
		{
			name:   "a BIOS profile keeps a certificate",
			dbName: secureBootDatabaseKEK,
			secureBoot: api.BIOSSecureBoot{
				KEK: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{"aa": true},
				},
			},

			wantCertificates: []string{"aa"},
		},
		{
			name:   "a certificate, that a BIOS profile does not keep, is not allow listed",
			dbName: secureBootDatabaseDB,
			secureBoot: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{microsoft2011: false, "aa": true},
				},
			},

			wantCertificates: []string{"aa"},
		},
		{
			name:   "a fingerprint is matched case insensitively",
			dbName: secureBootDatabaseDB,
			secureBoot: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{strings.ToUpper(microsoft2011): true},
				},
			},

			wantCertificates: []string{microsoft2011},
		},
		{
			name:   "a BIOS profile keeps a signature, which is otherwise wiped",
			dbName: secureBootDatabaseDBX,
			secureBoot: api.BIOSSecureBoot{
				DBX: api.BIOSSecureBootDatabase{
					Signatures: map[string]bool{"80B4D9": true, "AC7D2F": false},
				},
			},

			wantSignatures: []string{"80B4D9"},
		},
		{
			name:   "the allow list of another database is not applied",
			dbName: secureBootDatabaseKEK,
			secureBoot: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{"aa": true},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			allowList := secureBootAllowList(tc.dbName, tc.secureBoot)

			require.ElementsMatch(t, tc.wantCertificates, keys(allowList.certificates))
			require.ElementsMatch(t, tc.wantSignatures, keys(allowList.signatures))
		})
	}
}

func TestSecureBootDatabaseApplied(t *testing.T) {
	t.Parallel()

	microsoft2011 := catalogCertificate(t, microsoftCorporationUEFICA2011)
	incusOS := catalogCertificate(t, microsoftUEFICA2023)
	optionROM := catalogCertificate(t, microsoftOptionROMUEFICA2023)

	tests := []struct {
		name            string
		enrolled        []string
		signatures      []string
		allowList       secureBootAllowListEntries
		pemCertificates []string

		want bool
	}{
		{
			name:            "applied - the enrolled certificates are exactly the ones of IncusOS",
			enrolled:        []string{incusOS},
			pemCertificates: []string{incusOS},

			want: true,
		},
		{
			name:            "applied - an allow listed certificate is kept alongside",
			enrolled:        []string{microsoft2011, incusOS},
			allowList:       testSecureBootAllowList(t, []string{microsoft2011}, nil),
			pemCertificates: []string{incusOS},

			want: true,
		},
		{
			name:            "applied - an allow listed certificate does not have to be enrolled",
			enrolled:        []string{incusOS},
			allowList:       testSecureBootAllowList(t, []string{microsoft2011}, nil),
			pemCertificates: []string{incusOS},

			want: true,
		},
		{
			name:            "applied - an allow listed signature is kept",
			enrolled:        []string{incusOS},
			signatures:      []string{"80B4D9"},
			allowList:       testSecureBootAllowList(t, nil, []string{"80B4D9"}),
			pemCertificates: []string{incusOS},

			want: true,
		},
		{
			name: "applied - an empty database, IncusOS provides nothing for",

			want: true,
		},
		{
			name:            "applied - a chain is identified by its leaf certificate",
			enrolled:        []string{incusOS},
			pemCertificates: []string{incusOS + optionROM},

			want: true,
		},
		{
			name:            "not applied - a certificate of IncusOS is missing",
			enrolled:        []string{},
			pemCertificates: []string{incusOS},
		},
		{
			name:            "not applied - a certificate, that is neither wanted nor allow listed, is enrolled",
			enrolled:        []string{optionROM, incusOS},
			pemCertificates: []string{incusOS},
		},
		{
			name:       "not applied - a signature is enrolled, that is not allow listed",
			enrolled:   []string{incusOS},
			signatures: []string{"80B4D9"},

			pemCertificates: []string{incusOS},
		},
		{
			name:            "not applied - the same certificate is enrolled twice",
			enrolled:        []string{incusOS, incusOS},
			pemCertificates: []string{incusOS},
		},
		{
			name:            "not applied - the BMC does not report the certificate itself",
			enrolled:        []string{""},
			pemCertificates: []string{},
		},
		{
			name:            "not applied - a certificate of IncusOS can not be parsed",
			enrolled:        []string{incusOS},
			pemCertificates: []string{incusOS, "not a PEM encoded certificate"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			state := secureBootDatabaseState{}

			for i, pemCertificate := range tc.enrolled {
				cert := &schemas.Certificate{CertificateString: pemCertificate}
				cert.ODataID = fmt.Sprintf("/redfish/v1/Systems/1/SecureBoot/SecureBootDatabases/db/Certificates/%d", i)

				state.certificates = append(state.certificates, cert)
			}

			for _, signature := range tc.signatures {
				state.signatures = append(state.signatures, &schemas.Signature{SignatureString: signature})
			}

			require.Equal(t, tc.want, secureBootDatabaseApplied(state, tc.allowList, tc.pemCertificates))
		})
	}
}

func testSecureBootAllowList(t *testing.T, pemCertificates []string, signatures []string) secureBootAllowListEntries {
	t.Helper()

	allowList := secureBootAllowListEntries{
		certificates: map[string]struct{}{},
		signatures:   map[string]struct{}{},
	}

	for _, pemCertificate := range pemCertificates {
		fingerprint, err := certificate.DERFingerprint("allow list", []byte(pemCertificate))
		require.NoError(t, err)

		allowList.certificates[fingerprint] = struct{}{}
	}

	for _, signature := range signatures {
		allowList.signatures[signature] = struct{}{}
	}

	return allowList
}

func TestSecureBootDatabasesOfSystem_retryable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		secureBootHandler http.HandlerFunc

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "timeout",
			secureBootHandler: func(_ http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			},

			assertErr: errassert.RetryableErrorContains("Failed to get secure boot information"),
		},
		{
			name: "not found",
			secureBootHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},

			assertErr: func(tt require.TestingT, err error, a ...any) {
				require.ErrorContains(tt, err, "Failed to get secure boot information", a...)
				require.False(tt, domain.IsRetryableError(err), a...)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/redfish/v1/":
					_, _ = w.Write([]byte(`{"@odata.id": "/redfish/v1/", "Systems": {"@odata.id": "/redfish/v1/Systems"}}`))

				case "/redfish/v1/Systems":
					_, _ = w.Write([]byte(`{"@odata.id": "/redfish/v1/Systems", "Members": [{"@odata.id": "/redfish/v1/Systems/1"}]}`))

				case "/redfish/v1/Systems/1":
					_, _ = w.Write([]byte(`{"@odata.id": "/redfish/v1/Systems/1", "Id": "1", "SecureBoot": {"@odata.id": "/redfish/v1/Systems/1/SecureBoot"}}`))

				case "/redfish/v1/Systems/1/SecureBoot":
					tc.secureBootHandler(w, r)

				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer svr.Close()

			client, err := gofish.ConnectContext(t.Context(), gofish.ClientConfig{
				Endpoint:   svr.URL,
				HTTPClient: &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 100 * time.Millisecond}},
				BasicAuth:  true,
			})
			require.NoError(t, err)

			// Run test
			_, err = secureBootDatabasesOfSystem(client, "Applying")

			// Assert
			tc.assertErr(t, err, "only a read that timed out is retryable")
		})
	}
}
