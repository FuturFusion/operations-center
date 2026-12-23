package redfish_test

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/bmc/redfish"
	"github.com/FuturFusion/operations-center/internal/provisioning/adapter/securebootcerts"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/internal/util/testing/boom"
	"github.com/FuturFusion/operations-center/internal/util/testing/errassert"
	"github.com/FuturFusion/operations-center/internal/util/testing/log"
	"github.com/FuturFusion/operations-center/shared/api"
)

func TestRedfish_ConnectionTest(t *testing.T) {
	t.Parallel()

	responses := mockRedfishServer{
		serviceRootStatusCode: http.StatusOK,
	}

	noSANServer, noSANCertPEM := newTLSServerWithoutSAN(t, responses)

	tests := []struct {
		name string

		svr                *httptest.Server
		autoPinCertificate bool
		certificate        func(t *testing.T, serverCert *x509.Certificate) string

		assertErr       require.ErrorAssertionFunc
		wantCertificate func(t *testing.T, serverCert *x509.Certificate) string
	}{
		{
			name: "success - SAN certificate: no existing certificate fetches and trusts remote certificate",
			// The default httptest TLS certificate carries SAN DNS/IP entries.
			svr:                httptest.NewTLSServer(newMockRedfishHandler(responses, nil)),
			autoPinCertificate: true,
			certificate: func(_ *testing.T, _ *x509.Certificate) string {
				return ""
			},

			assertErr: require.NoError,
			wantCertificate: func(_ *testing.T, serverCert *x509.Certificate) string {
				return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCert.Raw}))
			},
		},
		{
			name:               "success - SAN certificate: existing trusted certificate skips fetching new certificate",
			svr:                httptest.NewTLSServer(newMockRedfishHandler(responses, nil)),
			autoPinCertificate: true,
			certificate: func(_ *testing.T, serverCert *x509.Certificate) string {
				return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCert.Raw}))
			},

			assertErr: require.NoError,
		},
		{
			name:               "success - certificate without SAN pinned: fingerprint matches presented certificate",
			svr:                noSANServer,
			autoPinCertificate: false,
			certificate: func(_ *testing.T, _ *x509.Certificate) string {
				return noSANCertPEM
			},

			assertErr: require.NoError,
		},
		{
			name:               "error - certificate without SAN pinned: fingerprint mismatch with presented certificate",
			svr:                httptest.NewTLSServer(newMockRedfishHandler(responses, nil)),
			autoPinCertificate: false,
			certificate: func(t *testing.T, _ *x509.Certificate) string {
				t.Helper()
				// Generate separate certificate without any SAN.
				certPEMByte, _, err := incustls.GenerateMemCert(true, false)
				require.NoError(t, err)

				return string(certPEMByte)
			},

			assertErr: errassert.Contains("Certificate fingerprint mismatch"),
		},
		{
			name:               "error - failed to get remote certificate during connection test",
			svr:                httptest.NewServer(newMockRedfishHandler(responses, nil)), // not https
			autoPinCertificate: true,
			certificate: func(_ *testing.T, _ *x509.Certificate) string {
				return ""
			},

			assertErr: errassert.Contains("Failed to get remote certificate from BMC during connection test"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			defer tc.svr.Close()

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			cert, err := client.ConnectionTest(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{
					Endpoint:           tc.svr.URL,
					Certificate:        tc.certificate(t, tc.svr.Certificate()),
					AutoPinCertificate: tc.autoPinCertificate,
				},
			})

			tc.assertErr(t, err)

			wantCert := ""
			if tc.wantCertificate != nil {
				wantCert = tc.wantCertificate(t, tc.svr.Certificate())
			}

			require.Equal(t, wantCert, cert)
		})
	}
}

func TestRedfish_ConnectionTest_timeout(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	// The subtests run in parallel. A defer runs before they start.
	t.Cleanup(func() {
		_ = listener.Close()
	})

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			t.Cleanup(func() {
				_ = conn.Close()
			})
		}
	}()

	tests := []struct {
		name string

		autoPinCertificate bool
		certificate        string
	}{
		{
			name:               "timeout while fetching the remote certificate",
			autoPinCertificate: true,
		},
		{
			name: "timeout while connecting to the Redfish API",
			certificate: func() string {
				certPEMByte, _, err := incustls.GenerateMemCert(true, false)
				require.NoError(t, err)

				return string(certPEMByte)
			}(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			client := redfish.New(redfish.WithConnectionTestTimeout(100 * time.Millisecond))

			start := time.Now()

			_, err := client.ConnectionTest(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{
					Endpoint:           "https://" + listener.Addr().String(),
					Certificate:        tc.certificate,
					AutoPinCertificate: tc.autoPinCertificate,
				},
			})

			require.Error(t, err)
			require.Less(t, time.Since(start), 5*time.Second)
		})
	}
}

const idracDataSourcesUnavailableBody = `{
  "error": {
    "@Message.ExtendedInfo": [
      {
        "Message": "iDRAC is currently unable to display any information because data sources are unavailable.",
        "MessageArgs": [],
        "MessageId": "IDRAC.2.8.SYS518",
        "Resolution": "Wait for the data to be available and retry the operation. If the issue persists, contact your service provider.",
        "Severity": "Informational"
      },
      {
        "Message": "The service is temporarily unavailable.  Retry in 30 seconds.",
        "MessageArgs": ["30"],
        "MessageId": "Base.1.12.ServiceTemporarilyUnavailable",
        "Resolution": "Wait for the indicated retry duration and retry the operation.",
        "Severity": "Critical"
      }
    ],
    "code": "Base.1.12.GeneralError",
    "message": "A general error has occurred. See ExtendedInfo for more information"
  }
}`

func TestRedfish_GetData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		responses mockRedfishServer

		assertErr               require.ErrorAssertionFunc
		want                    api.BMCData
		wantUnavailable         []api.BMCDataPart
		wantUnavailableContains string
	}{
		{
			name: "success",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Manufacturer": "Dell Inc.",
  "Model": "PowerEdge R770",
  "SubModel": "SubModel",
  "UUID": "e9de436e-b94e-4aef-8563-883aec84096e",
  "AssetTag": "AssetTag1",
  "HostName": "host1",
  "SKU": "SKU123",
  "SerialNumber": "Serial123",
  "BiosVersion": "1.7.5",
  "PowerState": "On",
  "LocationIndicatorActive": true,
  "Status": { "Health": "OK" },
  "ProcessorSummary": { "Count": 2 },
  "TrustedModules": [
    { "InterfaceType": "TPM2_0", "Status": { "State": "Enabled" } }
  ],
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" },
  "Bios": { "@odata.id": "/redfish/v1/Systems/1/Bios" },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "Model": "iDRAC9",
  "FirmwareVersion": "1.30.20.10",
  "ServiceIdentification": "ServiceID1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1",
  "Manufacturer": "Intel",
  "ProcessorArchitecture": "x86",
  "InstructionSet": "x86-64"
}`,
				biosStatusCode: http.StatusOK,
				biosBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {
    "BootMode": "Uefi",
    "NumLock": true
  }
}`,
				systemVirtualMediaStatusCode: http.StatusOK,
				systemVirtualMediaBody: `{
  "Members@odata.count": 2,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1" },
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/2" }
  ]
}`,
				systemVirtualMediaMemberStatusCode: http.StatusOK,
				systemVirtualMediaMemberBody: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/image.iso",
  "ImageName": "image.iso",
  "ConnectedVia": "URI",
  "Status": { "Health": "OK" },
  "MediaTypes": ["CD", "DVD"],
  "TransferMethod": "Stream",
  "TransferProtocolType": "HTTPS",
  "WriteProtected": true
}`,
				systemVirtualMediaMember2StatusCode: http.StatusOK,
				systemVirtualMediaMember2Body: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/2",
  "Id": "2",
  "Inserted": false,
  "ConnectedVia": "NotConnected",
  "Status": { "Health": "OK" },
  "MediaTypes": ["USBStick"]
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:              "Redfish",
				BMCProtocolVersion:       "1.16.0",
				BMCVendor:                "Dell",
				BMCModel:                 "iDRAC9",
				BMCFirmwareVersion:       "1.30.20.10",
				BMCServiceIdentification: "ServiceID1",
				ServerManufacturer:       "Dell Inc.",
				ServerModel:              "PowerEdge R770",
				ServerSubModel:           "SubModel",
				ServerUUID:               "e9de436e-b94e-4aef-8563-883aec84096e",
				ServerAssetTag:           "AssetTag1",
				ServerHostName:           "host1",
				ServerSKU:                "SKU123",
				ServerSerialNumber:       "Serial123",
				ServerBIOSVersion:        "1.7.5",
				ServerBIOSAttributes: map[string]any{
					"BootMode": "Uefi",
					"NumLock":  true,
				},
				ServerProcessorManufacturer:   "Intel",
				ServerProcessorArchitecture:   "x86",
				ServerProcessorInstructionSet: "x86-64",
				ServerCPUSockets:              2,
				ServerHasTPM:                  true,
				ServerPowerState:              "On",
				ServerLocationIndicatorActive: true,
				ServerHealthStatus:            "OK",
				VirtualMedia: map[string]api.BMCVirtualMedia{
					"system:1": {
						ID:                   "system:1",
						Inserted:             true,
						Image:                "http://example.com/image.iso",
						ImageName:            "image.iso",
						ConnectedVia:         "URI",
						Status:               "OK",
						MediaTypes:           []string{"CD", "DVD"},
						TransferMethod:       "Stream",
						TransferProtocolType: "HTTPS",
						WriteProtected:       true,
					},
					"system:2": {
						ID:           "system:2",
						Inserted:     false,
						ConnectedVia: "NotConnected",
						Status:       "OK",
						MediaTypes:   []string{"USBStick"},
					},
				},
			},
		},
		{
			name: "success - the BMC is temporarily unavailable for parts of the data",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Manufacturer": "Dell Inc.",
  "Model": "PowerEdge R770",
  "PowerState": "On",
  "Status": { "Health": "OK" },
  "ProcessorSummary": { "Count": 2 },
  "TrustedModules": [
    { "InterfaceType": "TPM2_0", "Status": { "State": "Enabled" } }
  ],
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" },
  "Bios": { "@odata.id": "/redfish/v1/Systems/1/Bios" },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "Model": "iDRAC9"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1",
  "Manufacturer": "Intel"
}`,
				biosStatusCode: http.StatusServiceUnavailable,
				biosBody:       idracDataSourcesUnavailableBody,

				systemVirtualMediaStatusCode: http.StatusOK,
				systemVirtualMediaBody: `{
  "Members@odata.count": 2,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1" },
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/2" }
  ]
}`,
				systemVirtualMediaMemberStatusCode: http.StatusOK,
				systemVirtualMediaMemberBody: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/image.iso",
  "ConnectedVia": "URI",
  "Status": { "Health": "OK" },
  "MediaTypes": ["CD", "DVD"]
}`,
				systemVirtualMediaMember2StatusCode: http.StatusServiceUnavailable,
				systemVirtualMediaMember2Body:       idracDataSourcesUnavailableBody,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:                 "Redfish",
				BMCProtocolVersion:          "1.16.0",
				BMCVendor:                   "Dell",
				BMCModel:                    "iDRAC9",
				ServerManufacturer:          "Dell Inc.",
				ServerModel:                 "PowerEdge R770",
				ServerProcessorManufacturer: "Intel",
				ServerCPUSockets:            2,
				ServerHasTPM:                true,
				ServerPowerState:            "On",
				ServerHealthStatus:          "OK",
				// The device, that answered, is kept: a device, that could not be
				// read, says nothing about the ones that could.
				VirtualMedia: map[string]api.BMCVirtualMedia{
					"system:1": {
						ID:           "system:1",
						Inserted:     true,
						Image:        "http://example.com/image.iso",
						ConnectedVia: "URI",
						Status:       "OK",
						MediaTypes:   []string{"CD", "DVD"},
					},
				},
			},

			wantUnavailable: []api.BMCDataPart{
				api.BMCDataPartBIOSAttributes,
				api.BMCDataPartVirtualMedia,
			},
			// The reason is the rendered Redfish error, not the raw response body,
			// so an operator reads what the BMC actually said.
			wantUnavailableContains: "BMC returned HTTP 503: IDRAC.2.8.SYS518: iDRAC is currently unable to display any information",
		},
		{
			name: "success - virtual media only on manager",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "TrustedModules": [
    { "Status": { "State": "Absent" } }
  ],
  "Links": {
    "TrustedComponents": [
      { "@odata.id": "/redfish/v1/Systems/1/TrustedComponents/1" }
    ]
  },
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				extraRoutes: map[string]mockRedfishRoute{
					"/redfish/v1/Systems/1/TrustedComponents/1": {
						statusCode: http.StatusOK,
						body: `{
  "@odata.id": "/redfish/v1/Systems/1/TrustedComponents/1",
  "Id": "1",
  "TrustedComponentType": "Discrete",
  "Status": { "State": "Enabled" },
  "TPM": { "CapabilitiesVendorID": "NTC" }
}`,
					},
				},
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "VirtualMedia": { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia" }
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
				managerVirtualMediaStatusCode: http.StatusOK,
				managerVirtualMediaBody: `{
  "Members@odata.count": 2,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1" },
    { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/2" }
  ]
}`,
				managerVirtualMediaMemberStatusCode: http.StatusOK,
				managerVirtualMediaMemberBody: `{
  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "ConnectedVia": "NotConnected",
  "Status": { "Health": "OK" }
}`,
				managerVirtualMediaMember2StatusCode: http.StatusOK,
				managerVirtualMediaMember2Body: `{
  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/2",
  "Id": "2",
  "Inserted": true,
  "Image": "http://example.com/image2.iso",
  "ImageName": "image2.iso",
  "ConnectedVia": "URI",
  "Status": { "Health": "OK" },
  "MediaTypes": ["CD"]
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
				// The trusted module slot is empty, but the system reports a
				// trusted component.
				ServerHasTPM: true,
				VirtualMedia: map[string]api.BMCVirtualMedia{
					"manager:1": {
						ID:           "manager:1",
						Inserted:     false,
						ConnectedVia: "NotConnected",
						Status:       "OK",
						MediaTypes:   []string{},
					},
					"manager:2": {
						ID:           "manager:2",
						Inserted:     true,
						Image:        "http://example.com/image2.iso",
						ImageName:    "image2.iso",
						ConnectedVia: "URI",
						Status:       "OK",
						MediaTypes:   []string{"CD"},
					},
				},
			},
		},
		{
			name: "success - virtual media on both system and manager returns a combined collection",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "VirtualMedia": { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia" }
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
				systemVirtualMediaStatusCode: http.StatusOK,
				systemVirtualMediaBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1" }
  ]
}`,
				systemVirtualMediaMemberStatusCode: http.StatusOK,
				systemVirtualMediaMemberBody: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "ConnectedVia": "URI",
  "Status": { "Health": "OK" },
  "MediaTypes": ["CD"]
}`,
				managerVirtualMediaStatusCode: http.StatusOK,
				managerVirtualMediaBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1" }
  ]
}`,
				managerVirtualMediaMemberStatusCode: http.StatusOK,
				managerVirtualMediaMemberBody: `{
  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "ConnectedVia": "NotConnected",
  "Status": { "Health": "OK" }
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
				VirtualMedia: map[string]api.BMCVirtualMedia{
					"manager:1": {
						ID:           "manager:1",
						Inserted:     false,
						ConnectedVia: "NotConnected",
						Status:       "OK",
						MediaTypes:   []string{},
					},
					"system:1": {
						ID:           "system:1",
						Inserted:     true,
						ConnectedVia: "URI",
						Status:       "OK",
						MediaTypes:   []string{"CD"},
					},
				},
			},
		},
		{
			name: "success - no BIOS or virtual media links present",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - BIOS fetch fails, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" },
  "Bios": { "@odata.id": "/redfish/v1/Systems/1/Bios" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
				biosStatusCode: http.StatusInternalServerError,
			},

			assertErr:       require.NoError,
			wantUnavailable: []api.BMCDataPart{api.BMCDataPartBIOSAttributes},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - virtual media of BMC system fetch fails, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
				systemVirtualMediaStatusCode: http.StatusInternalServerError,
			},

			assertErr:       require.NoError,
			wantUnavailable: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - virtual media of BMC manager fetch fails, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "VirtualMedia": { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia" }
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusOK,
				processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
				managerVirtualMediaStatusCode: http.StatusInternalServerError,
			},

			assertErr:       require.NoError,
			wantUnavailable: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "error - failed to connect to BMC",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusInternalServerError,
			},

			assertErr: require.Error,
		},
		{
			name: "success - BMC systems fetch fails, manager data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusInternalServerError,
				managersStatusCode:    http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "Model": "iDRAC9",
  "FirmwareVersion": "1.30.20.10",
  "ServiceIdentification": "ServiceID1"
}`,
			},

			assertErr: require.NoError,
			wantUnavailable: []api.BMCDataPart{
				api.BMCDataPartSystem,
				// Everything read off the system goes with it.
				api.BMCDataPartProcessor,
				api.BMCDataPartTrustedModules,
				api.BMCDataPartBIOSAttributes,
				api.BMCDataPartVirtualMedia,
			},
			want: api.BMCData{
				BMCProtocol:              "Redfish",
				BMCProtocolVersion:       "1.16.0",
				BMCVendor:                "Dell",
				BMCModel:                 "iDRAC9",
				BMCFirmwareVersion:       "1.30.20.10",
				BMCServiceIdentification: "ServiceID1",
			},
		},
		{
			name: "success - no BMC systems found, manager data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 0,
  "Members": []
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "Model": "iDRAC9",
  "FirmwareVersion": "1.30.20.10",
  "ServiceIdentification": "ServiceID1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:              "Redfish",
				BMCProtocolVersion:       "1.16.0",
				BMCVendor:                "Dell",
				BMCModel:                 "iDRAC9",
				BMCFirmwareVersion:       "1.30.20.10",
				BMCServiceIdentification: "ServiceID1",
			},
		},
		{
			name: "success - individual BMC system fetch fails, manager data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode:   http.StatusInternalServerError,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "Model": "iDRAC9",
  "FirmwareVersion": "1.30.20.10",
  "ServiceIdentification": "ServiceID1"
}`,
			},

			assertErr: require.NoError,
			wantUnavailable: []api.BMCDataPart{
				api.BMCDataPartSystem,
				// Everything read off the system goes with it.
				api.BMCDataPartProcessor,
				api.BMCDataPartTrustedModules,
				api.BMCDataPartBIOSAttributes,
				api.BMCDataPartVirtualMedia,
			},
			want: api.BMCData{
				BMCProtocol:              "Redfish",
				BMCProtocolVersion:       "1.16.0",
				BMCVendor:                "Dell",
				BMCModel:                 "iDRAC9",
				BMCFirmwareVersion:       "1.30.20.10",
				BMCServiceIdentification: "ServiceID1",
			},
		},
		{
			name: "success - BMC managers fetch fails, system data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`,
				managersStatusCode: http.StatusInternalServerError,
			},

			assertErr: require.NoError,
			wantUnavailable: []api.BMCDataPart{
				api.BMCDataPartManager,
				// The manager half of the virtual media goes with it.
				api.BMCDataPartVirtualMedia,
			},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - no BMC managers found, system data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 0,
  "Members": []
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - individual BMC manager fetch fails, system data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusInternalServerError,
			},

			assertErr: require.NoError,
			wantUnavailable: []api.BMCDataPart{
				api.BMCDataPartManager,
				// The manager half of the virtual media goes with it.
				api.BMCDataPartVirtualMedia,
			},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - processors of BMC system fetch fails, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusInternalServerError,
			},

			assertErr:       require.NoError,
			wantUnavailable: []api.BMCDataPart{api.BMCDataPartProcessor},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - no processors found for the BMC system, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 0,
  "Members": []
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - individual processor of BMC system fetch fails, rest of data still collected",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
				processorsStatusCode: http.StatusOK,
				processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
				processorStatusCode: http.StatusInternalServerError,
			},

			assertErr:       require.NoError,
			wantUnavailable: []api.BMCDataPart{api.BMCDataPartProcessor},
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
			},
		},
		{
			name: "success - boot progress and last reset time reported by the BMC",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LastResetTime": "2026-08-26T09:00:00Z",
  "BootProgress": {
    "LastState": "OSRunning",
    "LastStateTime": "2026-08-26T09:05:30Z",
    "LastBootTimeSeconds": 330.5
  }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:         "Redfish",
				BMCProtocolVersion:  "1.16.0",
				BMCVendor:           "Dell",
				ServerLastResetTime: time.Date(2026, 8, 26, 9, 0, 0, 0, time.UTC),
				ServerBootProgress: api.BMCBootProgress{
					LastState:           "OSRunning",
					LastStateTime:       time.Date(2026, 8, 26, 9, 5, 30, 0, time.UTC),
					LastBootTimeSeconds: 330.5,
				},
			},
		},
		{
			name: "success - BMC reporting neither boot progress nor last reset time",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Manufacturer": "AMI"
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
				ServerManufacturer: "AMI",
			},
		},
		{
			name: "success - malformed boot progress and last reset timestamps are ignored",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LastResetTime": "not a timestamp",
  "BootProgress": {
    "LastState": "OEM",
    "LastStateTime": "26.08.2026 09:05:30",
    "OEMLastState": "VendorSpecificState"
  }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
				ServerBootProgress: api.BMCBootProgress{
					LastState:    "OEM",
					OEMLastState: "VendorSpecificState",
				},
			},
		},
		{
			name: "success - all zero boot progress and last reset timestamps are ignored",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
				systemStatusCode: http.StatusOK,
				systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LastResetTime": "0000-00-00T00:00:00+00:00",
  "BootProgress": {
    "LastState": "OSRunning",
    "LastStateTime": "0000-00-00T00:00:00+00:00"
  }
}`,
				managersStatusCode: http.StatusOK,
				managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
				managerStatusCode: http.StatusOK,
				managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
			},

			assertErr: require.NoError,
			want: api.BMCData{
				BMCProtocol:        "Redfish",
				BMCProtocolVersion: "1.16.0",
				BMCVendor:          "Dell",
				ServerBootProgress: api.BMCBootProgress{
					LastState: "OSRunning",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, tc.responses, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			before := time.Now()
			details, err := client.GetData(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{
					Endpoint: svr.URL,
				},
			})
			after := time.Now()

			tc.assertErr(t, err)

			if err == nil {
				require.WithinRange(t, details.LastUpdated, before, after)
			}

			details.LastUpdated = time.Time{}

			require.ElementsMatch(t, tc.wantUnavailable, slices.Collect(maps.Keys(details.Unavailable)))

			for _, part := range tc.wantUnavailable {
				require.Contains(t, details.Unavailable[part], tc.wantUnavailableContains)
			}

			// The parts, that could not be collected, are asserted above, so the
			// rest of the data is compared without the reasons, which carry the
			// rendered Redfish error.
			details.Unavailable = nil
			require.Equal(t, tc.want, details)
		})
	}
}

func TestRedfish_GetData_WithTrustedCertificate(t *testing.T) {
	t.Parallel()

	responses := mockRedfishServer{
		serviceRootStatusCode: http.StatusOK,
		systemsStatusCode:     http.StatusOK,
		systemsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`,
		systemStatusCode: http.StatusOK,
		systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Processors": { "@odata.id": "/redfish/v1/Systems/1/Processors" }
}`,
		managersStatusCode: http.StatusOK,
		managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
		managerStatusCode: http.StatusOK,
		managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,
		processorsStatusCode: http.StatusOK,
		processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
		processorStatusCode: http.StatusOK,
		processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,
	}

	tests := []struct {
		name string

		certificate func(t *testing.T, serverCert *x509.Certificate) string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - SAN certificate pinned and matches presented certificate",
			certificate: func(_ *testing.T, serverCert *x509.Certificate) string {
				return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverCert.Raw}))
			},

			assertErr: require.NoError,
		},
		{
			name: "error - invalid PEM certificate",
			certificate: func(_ *testing.T, _ *x509.Certificate) string {
				return "not a valid certificate"
			},

			assertErr: errassert.Contains("Invalid remote certificate"),
		},
		{
			name: "error - certificate PEM decodes but is not a valid X.509 certificate",
			certificate: func(_ *testing.T, _ *x509.Certificate) string {
				return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not-a-real-der-certificate")}))
			},

			assertErr: errassert.Contains("x509: malformed certificate"),
		},
		{
			name: "error - certificate without SAN pinned: fingerprint mismatch with presented certificate",
			certificate: func(t *testing.T, _ *x509.Certificate) string {
				t.Helper()

				// Generate separate certificate without any SAN.
				certPEMByte, _, err := incustls.GenerateMemCert(true, false)
				require.NoError(t, err)

				return string(certPEMByte)
			},

			assertErr: errassert.Contains("Certificate fingerprint mismatch"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svr := httptest.NewTLSServer(newMockRedfishHandler(responses, nil))
			defer svr.Close()

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			_, err := client.GetData(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{
					Endpoint:    svr.URL,
					Certificate: tt.certificate(t, svr.Certificate()),
				},
			})

			tt.assertErr(t, err)
		})
	}
}

const (
	resetSystemsBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`

	resetSystemBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/ResetActionInfo"
    }
  }
}`

	resetSystemPoweredOnBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "PowerState": "On",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/ResetActionInfo"
    }
  }
}`

	resetInvalidForSystemStateBody = `{"error":{"@Message.ExtendedInfo":[{"MessageArgs":["Power is off"],"MessageId":"iLO.2.25.InvalidOperationForSystemState"}],"code":"iLO.0.10.ExtendedInfo","message":"See @Message.ExtendedInfo for more information."}}`

	resetSystemPoweredOffBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "PowerState": "Off",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/ResetActionInfo"
    }
  }
}`

	resetSystemInlineBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
      "ResetType@Redfish.AllowableValues": ["On", "ForceOn", "ForceOff", "GracefulShutdown", "GracefulRestart", "ForceRestart"]
    }
  }
}`

	resetSystemInlineUnsupportedBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
      "ResetType@Redfish.AllowableValues": ["foobar"]
    }
  }
}`

	resetSystemNoResetTypesBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Actions": {
    "#ComputerSystem.Reset": {
      "Target": "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset"
    }
  }
}`

	// resetActionInfoUnsupportedBody advertises an unused reset type, so the reset type check fails.
	resetActionInfoUnsupportedBody = `{
  "@odata.id": "/redfish/v1/Systems/1/ResetActionInfo",
  "Parameters": [
    {
      "Name": "ResetType",
      "DataType": "String",
      "AllowableValues": ["foobar"]
    }
  ]
}`

	resetEmptySystemsBody = `{
  "Members@odata.count": 0,
  "Members": []
}`

	locationIndicatorSystemBodyInactive = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LocationIndicatorActive": false
}`

	locationIndicatorSystemBodyActive = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LocationIndicatorActive": true
}`

	locationIndicatorSystemBodyLEDOff = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "IndicatorLED": "Off"
}`

	locationIndicatorSystemBodyLEDLit = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "IndicatorLED": "Lit"
}`

	locationIndicatorSystemBodyUnsupported = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`
)

func TestRedfish_ServerPowerOn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		force bool

		serviceRootStatusCode     int
		systemsStatusCode         int
		systemsBody               string
		systemStatusCode          int
		systemBody                string
		systemBodies              []string
		resetActionInfoStatusCode int
		resetActionInfoBody       string
		resetStatusCode           int
		resetBody                 string
		resetLocation             string

		wantResetType   string
		wantTaskMonitor *provisioning.BMCTaskMonitor
		assertErr       require.ErrorAssertionFunc
	}{
		{
			name:  "success - not forced",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "success - forced",
			force: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "ForceOn",
			assertErr:     require.NoError,
		},
		{
			name:  "success - task monitor returned",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusAccepted,
			resetLocation:         "/redfish/v1/TaskMonitor/1",

			wantResetType: "On",
			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name:  "success - reset types advertised inline without action info",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "success - no reset types advertised",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemNoResetTypesBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "success - reset is issued although the server looks powered on already",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemPoweredOnBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "no-op - reset turned down, the server is powered on already",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemPoweredOnBody,
			resetStatusCode:       http.StatusConflict,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "no-op - reset turned down and the server is powered on",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOnBody},
			resetStatusCode:       http.StatusConflict,

			wantResetType: "On",
			assertErr:     require.NoError,
		},
		{
			name:  "error - reset turned down and the server is not powered on",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOffBody},
			resetStatusCode:       http.StatusConflict,

			wantResetType: "On",
			assertErr:     errassert.Contains("Failed to perform BMC reset operation"),
		},
		{
			name:  "error - reset turned down as invalid for the system state and the server is not powered on",
			force: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOffBody},
			resetStatusCode:       http.StatusBadRequest,
			resetBody:             resetInvalidForSystemStateBody,

			wantResetType: "ForceOn",
			assertErr: func(tt require.TestingT, err error, msgAndArgs ...any) {
				require.ErrorContains(tt, err, "Failed to perform BMC reset operation", msgAndArgs...)
				require.True(tt, domain.IsRetryableError(err), "the reset is worth issuing again, since the power state changed underneath it")
			},
		},
		{
			name: "error - failed to connect to BMC",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get BMC systems",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetEmptySystemsBody,

			assertErr: require.Error,
		},
		{
			name: "error - reset action failed",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get reset action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusInternalServerError,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type parameter missing from action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody: `{
  "@odata.id": "/redfish/v1/Systems/1/ResetActionInfo",
  "Parameters": []
}`,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type not supported by BMC",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody:       resetActionInfoUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
		{
			name: "error - reset type not supported by BMC advertised inline",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:     tc.serviceRootStatusCode,
				systemsStatusCode:         tc.systemsStatusCode,
				systemsBody:               tc.systemsBody,
				systemStatusCode:          tc.systemStatusCode,
				systemBody:                tc.systemBody,
				systemBodies:              tc.systemBodies,
				resetActionInfoStatusCode: tc.resetActionInfoStatusCode,
				resetActionInfoBody:       tc.resetActionInfoBody,
				resetStatusCode:           tc.resetStatusCode,
				resetBody:                 tc.resetBody,
				resetLocation:             tc.resetLocation,
			}, &gotRequests)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.ServerPowerOn(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.force)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if tc.wantResetType != "" {
				require.Len(t, gotRequests, 1)
				require.JSONEq(t, fmt.Sprintf(`{"ResetType":%q}`, tc.wantResetType), gotRequests[0].body)
			}
		})
	}
}

func TestRedfish_ServerPowerOff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		force bool

		serviceRootStatusCode     int
		systemsStatusCode         int
		systemsBody               string
		systemStatusCode          int
		systemBody                string
		systemBodies              []string
		resetActionInfoStatusCode int
		resetActionInfoBody       string
		resetStatusCode           int
		resetBody                 string
		resetLocation             string

		wantResetType   string
		wantTaskMonitor *provisioning.BMCTaskMonitor
		assertErr       require.ErrorAssertionFunc
	}{
		{
			name:  "success - not forced",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "success - forced",
			force: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "ForceOff",
			assertErr:     require.NoError,
		},
		{
			name:  "success - task monitor returned",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusAccepted,
			resetLocation:         "/redfish/v1/TaskMonitor/1",

			wantResetType: "GracefulShutdown",
			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name:  "success - reset types advertised inline without action info",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "success - no reset types advertised",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemNoResetTypesBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "success - reset is issued although the server looks powered off already",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemPoweredOffBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "no-op - reset turned down, the server is powered off already",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemPoweredOffBody,
			resetStatusCode:       http.StatusConflict,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "no-op - reset turned down and the server is powered off",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOffBody},
			resetStatusCode:       http.StatusConflict,

			wantResetType: "GracefulShutdown",
			assertErr:     require.NoError,
		},
		{
			name:  "error - reset turned down and the server is not powered off",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOnBody},
			resetStatusCode:       http.StatusConflict,

			wantResetType: "GracefulShutdown",
			assertErr:     errassert.Contains("Failed to perform BMC reset operation"),
		},
		{
			name:  "error - reset turned down as invalid for the system state and the server is not powered off",
			force: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemBody, resetSystemPoweredOnBody},
			resetStatusCode:       http.StatusBadRequest,
			resetBody:             resetInvalidForSystemStateBody,

			wantResetType: "ForceOff",
			assertErr: func(tt require.TestingT, err error, msgAndArgs ...any) {
				require.ErrorContains(tt, err, "Failed to perform BMC reset operation", msgAndArgs...)
				require.True(tt, domain.IsRetryableError(err), "the reset is worth issuing again, since the power state changed underneath it")
			},
		},
		{
			name: "error - failed to connect to BMC",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get BMC systems",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetEmptySystemsBody,

			assertErr: require.Error,
		},
		{
			name: "error - reset action failed",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get reset action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusInternalServerError,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type parameter missing from action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody: `{
  "@odata.id": "/redfish/v1/Systems/1/ResetActionInfo",
  "Parameters": []
}`,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type not supported by BMC",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody:       resetActionInfoUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
		{
			name: "error - reset type not supported by BMC advertised inline",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:     tc.serviceRootStatusCode,
				systemsStatusCode:         tc.systemsStatusCode,
				systemsBody:               tc.systemsBody,
				systemStatusCode:          tc.systemStatusCode,
				systemBody:                tc.systemBody,
				systemBodies:              tc.systemBodies,
				resetActionInfoStatusCode: tc.resetActionInfoStatusCode,
				resetActionInfoBody:       tc.resetActionInfoBody,
				resetStatusCode:           tc.resetStatusCode,
				resetBody:                 tc.resetBody,
				resetLocation:             tc.resetLocation,
			}, &gotRequests)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.ServerPowerOff(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.force)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if tc.wantResetType != "" {
				require.Len(t, gotRequests, 1)
				require.JSONEq(t, fmt.Sprintf(`{"ResetType":%q}`, tc.wantResetType), gotRequests[0].body)
			}
		})
	}
}

func TestRedfish_ServerRestart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		force bool

		serviceRootStatusCode     int
		systemsStatusCode         int
		systemsBody               string
		systemStatusCode          int
		systemBody                string
		systemBodies              []string
		resetActionInfoStatusCode int
		resetActionInfoBody       string
		resetStatusCode           int
		resetLocation             string

		wantResetType   string
		wantTaskMonitor *provisioning.BMCTaskMonitor
		assertErr       require.ErrorAssertionFunc
	}{
		{
			name:  "success - not forced",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulRestart",
			assertErr:     require.NoError,
		},
		{
			name:  "success - forced",
			force: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "ForceRestart",
			assertErr:     require.NoError,
		},
		{
			name:  "success - task monitor returned",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusAccepted,
			resetLocation:         "/redfish/v1/TaskMonitor/1",

			wantResetType: "GracefulRestart",
			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name:  "success - reset types advertised inline without action info",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulRestart",
			assertErr:     require.NoError,
		},
		{
			name:  "success - no reset types advertised",
			force: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemNoResetTypesBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulRestart",
			assertErr:     require.NoError,
		},
		{
			name: "success - restart is issued although the server is running",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemPoweredOnBody,
			resetStatusCode:       http.StatusNoContent,

			wantResetType: "GracefulRestart",
			assertErr:     require.NoError,
		},
		{
			name: "error - reset turned down, a restart has no power state to settle into",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBodies:          []string{resetSystemPoweredOnBody, resetSystemPoweredOnBody},
			resetStatusCode:       http.StatusConflict,

			wantResetType: "GracefulRestart",
			assertErr:     errassert.Contains("Failed to perform BMC reset operation"),
		},
		{
			name: "error - failed to connect to BMC",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get BMC systems",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetEmptySystemsBody,

			assertErr: require.Error,
		},
		{
			name: "error - reset action failed",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemBody,
			resetStatusCode:       http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get reset action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusInternalServerError,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type parameter missing from action info",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody: `{
  "@odata.id": "/redfish/v1/Systems/1/ResetActionInfo",
  "Parameters": []
}`,

			assertErr: errassert.Contains("Failed to get supported reset types from BMC"),
		},
		{
			name: "error - reset type not supported by BMC",

			serviceRootStatusCode:     http.StatusOK,
			systemsStatusCode:         http.StatusOK,
			systemsBody:               resetSystemsBody,
			systemStatusCode:          http.StatusOK,
			systemBody:                resetSystemBody,
			resetActionInfoStatusCode: http.StatusOK,
			resetActionInfoBody:       resetActionInfoUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
		{
			name: "error - reset type not supported by BMC advertised inline",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            resetSystemInlineUnsupportedBody,

			assertErr: errassert.Contains("is not supported by the BMC"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:     tc.serviceRootStatusCode,
				systemsStatusCode:         tc.systemsStatusCode,
				systemsBody:               tc.systemsBody,
				systemStatusCode:          tc.systemStatusCode,
				systemBody:                tc.systemBody,
				systemBodies:              tc.systemBodies,
				resetActionInfoStatusCode: tc.resetActionInfoStatusCode,
				resetActionInfoBody:       tc.resetActionInfoBody,
				resetStatusCode:           tc.resetStatusCode,
				resetLocation:             tc.resetLocation,
			}, &gotRequests)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.ServerRestart(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.force)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if tc.wantResetType != "" {
				require.Len(t, gotRequests, 1)
				require.JSONEq(t, fmt.Sprintf(`{"ResetType":%q}`, tc.wantResetType), gotRequests[0].body)
			}
		})
	}
}

func TestRedfish_ServerSetLocationIndicator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		active bool

		serviceRootStatusCode int
		systemsStatusCode     int
		systemsBody           string
		systemStatusCode      int
		systemBody            string
		systemPatchStatusCode int

		wantPatchBody string
		assertErr     require.ErrorAssertionFunc
	}{
		{
			name:   "success - turn on",
			active: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyInactive,
			systemPatchStatusCode: http.StatusNoContent,

			wantPatchBody: `{"LocationIndicatorActive":true}`,
			assertErr:     require.NoError,
		},
		{
			name:   "success - turn off",
			active: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyActive,
			systemPatchStatusCode: http.StatusNoContent,

			wantPatchBody: `{"LocationIndicatorActive":false}`,
			assertErr:     require.NoError,
		},
		{
			name:   "success - turn on using deprecated IndicatorLED",
			active: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyLEDOff,
			systemPatchStatusCode: http.StatusNoContent,

			wantPatchBody: `{"IndicatorLED":"Lit"}`,
			assertErr:     require.NoError,
		},
		{
			name:   "success - turn off using deprecated IndicatorLED",
			active: false,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyLEDLit,
			systemPatchStatusCode: http.StatusNoContent,

			wantPatchBody: `{"IndicatorLED":"Off"}`,
			assertErr:     require.NoError,
		},
		{
			name:   "success - already in the requested state, no update performed",
			active: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyActive,
			systemPatchStatusCode: http.StatusInternalServerError, // Would fail, if a patch was performed.

			assertErr: require.NoError,
		},
		{
			name: "error - failed to connect to BMC",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get BMC systems",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetEmptySystemsBody,

			assertErr: require.Error,
		},
		{
			name:   "error - location indicator LED not supported by BMC",
			active: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyUnsupported,

			assertErr: errassert.Contains("The BMC does not support the location indicator LED"),
		},
		{
			name:   "error - update failed",
			active: true,

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            locationIndicatorSystemBodyInactive,
			systemPatchStatusCode: http.StatusInternalServerError,

			wantPatchBody: `{"LocationIndicatorActive":true}`,
			assertErr:     errassert.Contains("Failed to set location indicator LED via BMC"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotPatchBody []byte

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode: tc.serviceRootStatusCode,
				systemsStatusCode:     tc.systemsStatusCode,
				systemsBody:           tc.systemsBody,
				systemStatusCode:      tc.systemStatusCode,
				systemBody:            tc.systemBody,
				systemPatchStatusCode: tc.systemPatchStatusCode,
				gotSystemPatchBody:    &gotPatchBody,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			err := client.ServerSetLocationIndicator(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.active)

			tc.assertErr(t, err)

			if tc.wantPatchBody != "" {
				require.JSONEq(t, tc.wantPatchBody, string(gotPatchBody))
			} else {
				require.Empty(t, gotPatchBody)
			}
		})
	}
}

func TestRedfish_WaitForTask(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		argCtx         func(t *testing.T) context.Context
		argTaskMonitor *provisioning.BMCTaskMonitor

		serviceRootStatusCode  int
		taskMonitorStatusCodes []int
		taskMonitorRetryAfter  string

		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - nil TaskMonitor",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: nil,

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusOK},

			assertErr: require.NoError,
		},
		{
			name: "success - already finished",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusOK},

			assertErr: require.NoError,
		},
		{
			name: "success - finished with created status",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusCreated},

			assertErr: require.NoError,
		},
		{
			name: "success - polls until finished",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusAccepted, http.StatusAccepted, http.StatusOK},
			taskMonitorRetryAfter:  "0",

			assertErr: require.NoError,
		},
		{
			name: "success - polls through a transient failure",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode: http.StatusOK,
			taskMonitorStatusCodes: []int{
				http.StatusAccepted,
				http.StatusServiceUnavailable,
				http.StatusOK,
			},
			taskMonitorRetryAfter: "0",

			assertErr: require.NoError,
		},
		{
			name: "error - the BMC stays unable to report the state of the task",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode: http.StatusOK,
			taskMonitorStatusCodes: []int{
				http.StatusAccepted,
				http.StatusServiceUnavailable,
			},
			taskMonitorRetryAfter: "0",

			assertErr: require.Error,
		},
		{
			name: "error - failed to connect to BMC",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - unexpected status code polling task",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusNotFound},

			assertErr: require.Error,
		},
		{
			name: "error - task monitor gone",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()
				return t.Context()
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusGone},

			assertErr: require.Error,
		},
		{
			name: "error - context already canceled",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()

				ctx, cancel := context.WithCancel(t.Context())
				cancel()

				return ctx
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusOK},

			assertErr: require.Error,
		},
		{
			name: "error - context canceled while waiting",
			argCtx: func(t *testing.T) context.Context {
				t.Helper()

				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				t.Cleanup(cancel)

				return ctx
			},
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusAccepted},
			taskMonitorRetryAfter:  "5",

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:  tc.serviceRootStatusCode,
				taskMonitorStatusCodes: tc.taskMonitorStatusCodes,
				taskMonitorRetryAfter:  tc.taskMonitorRetryAfter,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			err := client.WaitForTask(tc.argCtx(t), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.argTaskMonitor)

			tc.assertErr(t, err)
		})
	}
}

func TestRedfish_TaskState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		argTaskMonitor *provisioning.BMCTaskMonitor

		serviceRootStatusCode  int
		taskMonitorStatusCodes []int

		wantState api.BMCTaskState
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:           "success - nil task monitor",
			argTaskMonitor: nil,

			// The BMC is never contacted, so the service root is not served.
			serviceRootStatusCode: http.StatusInternalServerError,

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.NoError,
		},
		{
			name:           "success - empty task monitor URI",
			argTaskMonitor: &provisioning.BMCTaskMonitor{},

			serviceRootStatusCode: http.StatusInternalServerError,

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.NoError,
		},
		{
			name: "success - running",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusAccepted},

			wantState: api.BMCTaskStateRunning,
			assertErr: require.NoError,
		},
		{
			name: "success - completed",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusOK},

			wantState: api.BMCTaskStateCompleted,
			assertErr: require.NoError,
		},
		{
			name: "success - completed with created status",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusCreated},

			wantState: api.BMCTaskStateCompleted,
			assertErr: require.NoError,
		},
		{
			name: "success - task monitor not found",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusNotFound},

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.NoError,
		},
		{
			name: "success - task monitor gone",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusGone},

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.NoError,
		},
		{
			name: "error - failed to connect to BMC",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode: http.StatusInternalServerError,

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.Error,
		},
		{
			name: "error - unexpected status code polling task",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusInternalServerError},

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.Error,
		},
		{
			name: "error - unexpected success status code polling task",
			argTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},

			serviceRootStatusCode:  http.StatusOK,
			taskMonitorStatusCodes: []int{http.StatusNoContent},

			wantState: api.BMCTaskStateUnknown,
			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:  tc.serviceRootStatusCode,
				taskMonitorStatusCodes: tc.taskMonitorStatusCodes,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			state, err := client.TaskState(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.argTaskMonitor)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantState, state)
		})
	}
}

const (
	logEmptyCollectionBody = `{
  "Members@odata.count": 0,
  "Members": []
}`

	logChassisCollectionBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Chassis/1" }
  ]
}`

	logChassisMemberBody = `{
  "@odata.id": "/redfish/v1/Chassis/1",
  "Id": "1",
  "LogServices": { "@odata.id": "/redfish/v1/Chassis/1/LogServices" }
}`

	logSystemsCollectionBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`

	logSystemMemberBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "LogServices": { "@odata.id": "/redfish/v1/Systems/1/LogServices" }
}`

	logServiceRootWithoutChassisBody = `{
  "Id": "RootService",
  "Name": "Root Service",
  "RedfishVersion": "1.21.0",
  "Systems": { "@odata.id": "/redfish/v1/Systems" },
  "Managers": { "@odata.id": "/redfish/v1/Managers" }
}`

	logSystemMemberWithoutLogServicesBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`

	logManagerMemberWithoutLogServicesBody = `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`

	logManagersCollectionBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`

	logManagerMemberBody = `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "LogServices": { "@odata.id": "/redfish/v1/Managers/1/LogServices" }
}`

	logServicesBody = `{
  "Members@odata.count": 2,
  "Members": [
    {
      "@odata.id": "/redfish/v1/LogServices/Other",
      "Id": "Other",
      "Entries": { "@odata.id": "/redfish/v1/OtherEntries" }
    },
    {
      "@odata.id": "/redfish/v1/LogServices/Logs",
      "Id": "Logs",
      "Entries": { "@odata.id": "/redfish/v1/LogEntries" }
    }
  ]
}`

	logEntriesBody = `{
  "Members@odata.count": 4,
  "Members": [
    {
      "@odata.id": "/redfish/v1/LogEntries/4",
      "Id": "4",
      "EntryType": "Event",
      "Message": "Fourth log message, no timestamp at all",
      "Severity": "OK"
    },
    {
      "@odata.id": "/redfish/v1/LogEntries/1",
      "Id": "1",
      "EntryCode": "Assert",
      "EntryType": "SEL",
      "Message": "First log message",
      "Severity": "OK",
      "EventTimestamp": "2026-07-30T08:04:00Z"
    },
    {
      "@odata.id": "/redfish/v1/LogEntries/3",
      "Id": "3",
      "EntryType": "Event",
      "Message": "Third log message, EventTimestamp missing, fallback to Created",
      "Severity": "Warning",
      "Created": "2026-07-30T07:00:00Z"
    },
    {
      "@odata.id": "/redfish/v1/LogEntries/2",
      "Id": "2",
      "EntryType": "Event",
      "Message": "Second log message, with both timestamps, Created is respected",
      "Severity": "Critical",
      "Created": "2026-07-30T09:00:00Z",
      "EventTimestamp": "2026-07-30T06:00:00Z"
    }
  ]
}`
)

func TestRedfish_LogEntriesBySource(t *testing.T) {
	t.Parallel()

	wantLogEntries := []api.BMCLogEvent{
		{
			EntryType: "Event",
			Message:   "Second log message, with both timestamps, Created is respected",
			Severity:  "Critical",
			Timestamp: time.Date(2026, 7, 30, 9, 0, 0, 0, time.UTC),
		},
		{
			EntryCode: "Assert",
			EntryType: "SEL",
			Message:   "First log message",
			Severity:  "OK",
			Timestamp: time.Date(2026, 7, 30, 8, 4, 0, 0, time.UTC),
		},
		{
			EntryType: "Event",
			Message:   "Third log message, EventTimestamp missing, fallback to Created",
			Severity:  "Warning",
			Timestamp: time.Date(2026, 7, 30, 7, 0, 0, 0, time.UTC),
		},
		{
			EntryType: "Event",
			Message:   "Fourth log message, no timestamp at all",
			Severity:  "OK",
			Timestamp: time.Time{},
		},
	}

	tests := []struct {
		name      string
		logSource string
		responses mockRedfishServer

		assertErr require.ErrorAssertionFunc
		want      []api.BMCLogEvent
	}{
		{
			name:      "success - chassis log source",
			logSource: "chassis/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				logServicesStatusCode:   http.StatusOK,
				logServicesBody:         logServicesBody,
				logEntriesStatusCode:    http.StatusOK,
				logEntriesBody:          logEntriesBody,
			},

			assertErr: require.NoError,
			want:      wantLogEntries,
		},
		{
			name:      "success - system log source",
			logSource: "system/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody:           logSystemsCollectionBody,
				systemStatusCode:      http.StatusOK,
				systemBody:            logSystemMemberBody,
				logServicesStatusCode: http.StatusOK,
				logServicesBody:       logServicesBody,
				logEntriesStatusCode:  http.StatusOK,
				logEntriesBody:        logEntriesBody,
			},

			assertErr: require.NoError,
			want:      wantLogEntries,
		},
		{
			name:      "success - manager log source",
			logSource: "manager/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				managersStatusCode:    http.StatusOK,
				managersBody:          logManagersCollectionBody,
				managerStatusCode:     http.StatusOK,
				managerBody:           logManagerMemberBody,
				logServicesStatusCode: http.StatusOK,
				logServicesBody:       logServicesBody,
				logEntriesStatusCode:  http.StatusOK,
				logEntriesBody:        logEntriesBody,
			},

			assertErr: require.NoError,
			want:      wantLogEntries,
		},
		{
			name:      "error - invalid log source format",
			logSource: "invalid",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
			},

			assertErr: errassert.Contains("Invalid log source"),
		},
		{
			name:      "error - unknown log source service",
			logSource: "foobar/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
			},

			assertErr: errassert.Contains("Invalid log source service"),
		},
		{
			name:      "error - failed to connect to BMC",
			logSource: "chassis/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to connect to BMC"),
		},
		{
			name:      "error - failed to get BMC chassis",
			logSource: "chassis/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				chassisStatusCode:     http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get BMC chassis"),
		},
		{
			name:      "error - failed to get BMC system",
			logSource: "system/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get BMC system"),
		},
		{
			name:      "error - failed to get BMC manager",
			logSource: "manager/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				managersStatusCode:    http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get BMC manager"),
		},
		{
			name:      "error - failed to get log services",
			logSource: "chassis/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				logServicesStatusCode:   http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get log services"),
		},
		{
			name:      "error - log type not found",
			logSource: "chassis/DoesNotExist",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				logServicesStatusCode:   http.StatusOK,
				logServicesBody:         logServicesBody,
			},

			assertErr: errassert.Contains("Failed to find log type"),
		},
		{
			name:      "error - failed to get log entries",
			logSource: "chassis/Logs",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				logServicesStatusCode:   http.StatusOK,
				logServicesBody:         logServicesBody,
				logEntriesStatusCode:    http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get log entries"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, tc.responses, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			events, err := client.LogEntriesBySource(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{Endpoint: svr.URL},
			}, tc.logSource)

			tc.assertErr(t, err)

			require.Equal(t, tc.want, events)
		})
	}
}

func TestRedfish_LogSources(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		responses mockRedfishServer

		assertErr require.ErrorAssertionFunc
		want      []string
	}{
		{
			name: "success - log sources from chassis, system and manager",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				systemsStatusCode:       http.StatusOK,
				systemsBody:             logSystemsCollectionBody,
				systemStatusCode:        http.StatusOK,
				systemBody:              logSystemMemberBody,
				managersStatusCode:      http.StatusOK,
				managersBody:            logManagersCollectionBody,
				managerStatusCode:       http.StatusOK,
				managerBody:             logManagerMemberBody,
				logServicesStatusCode:   http.StatusOK,
				logServicesBody:         logServicesBody,
			},

			assertErr: require.NoError,
			want: []string{
				"chassis/Logs",
				"chassis/Other",
				"manager/Logs",
				"manager/Other",
				"system/Logs",
				"system/Other",
			},
		},
		{
			name: "error - failed to connect to BMC",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to connect to BMC"),
		},
		{
			name: "success - not found entity is skipped",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				chassisStatusCode:     http.StatusOK,
				chassisBody:           logEmptyCollectionBody,
				systemsStatusCode:     http.StatusOK,
				systemsBody:           logSystemsCollectionBody,
				systemStatusCode:      http.StatusOK,
				systemBody:            logSystemMemberBody,
				managersStatusCode:    http.StatusOK,
				managersBody:          logManagersCollectionBody,
				managerStatusCode:     http.StatusOK,
				managerBody:           logManagerMemberBody,
				logServicesStatusCode: http.StatusOK,
				logServicesBody:       logServicesBody,
			},

			assertErr: require.NoError,
			want: []string{
				"manager/Logs",
				"manager/Other",
				"system/Logs",
				"system/Other",
			},
		},
		{
			name: "success - no entities",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				chassisStatusCode:     http.StatusOK,
				chassisBody:           logEmptyCollectionBody,
				systemsStatusCode:     http.StatusOK,
				systemsBody:           logEmptyCollectionBody,
				managersStatusCode:    http.StatusOK,
				managersBody:          logEmptyCollectionBody,
			},

			assertErr: require.NoError,
			want:      []string{},
		},
		{
			name: "success - no chassis and no log services",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody:           logSystemsCollectionBody,
				systemStatusCode:      http.StatusOK,
				systemBody:            logSystemMemberWithoutLogServicesBody,
				managersStatusCode:    http.StatusOK,
				managersBody:          logManagersCollectionBody,
				managerStatusCode:     http.StatusOK,
				managerBody:           logManagerMemberWithoutLogServicesBody,
				extraRoutes: map[string]mockRedfishRoute{
					"/redfish/v1/": {
						statusCode: http.StatusOK,
						body:       logServiceRootWithoutChassisBody,
					},
				},
			},

			assertErr: require.NoError,
			want:      []string{},
		},
		{
			name: "error - failed to get BMC chassis",

			responses: mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				chassisStatusCode:     http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get BMC chassis"),
		},
		{
			name: "error - failed to get log services",

			responses: mockRedfishServer{
				serviceRootStatusCode:   http.StatusOK,
				chassisStatusCode:       http.StatusOK,
				chassisBody:             logChassisCollectionBody,
				chassisMemberStatusCode: http.StatusOK,
				chassisMemberBody:       logChassisMemberBody,
				systemsStatusCode:       http.StatusOK,
				systemsBody:             logSystemsCollectionBody,
				systemStatusCode:        http.StatusOK,
				systemBody:              logSystemMemberBody,
				managersStatusCode:      http.StatusOK,
				managersBody:            logManagersCollectionBody,
				managerStatusCode:       http.StatusOK,
				managerBody:             logManagerMemberBody,
				logServicesStatusCode:   http.StatusInternalServerError,
			},

			assertErr: errassert.Contains("Failed to get log services"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, tc.responses, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			logSources, err := client.LogSources(t.Context(), provisioning.Server{
				BMCConfig: api.BMCConfig{Endpoint: svr.URL},
			})

			tc.assertErr(t, err)

			require.Equal(t, tc.want, logSources)
		})
	}
}

func TestRedfish_Dump(t *testing.T) {
	t.Parallel()

	responses := mockRedfishServer{
		serviceRootStatusCode: http.StatusOK,

		systemsStatusCode: http.StatusOK,
		systemsBody: `{
  "Members@odata.count": 2,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" },
    { "@odata.id": "/redfish/v1/Systems/2" }
  ]
}`,
		systemStatusCode: http.StatusOK,
		systemBody: `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1"
}`,

		managersStatusCode: http.StatusOK,
		managersBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`,
		managerStatusCode: http.StatusOK,
		managerBody: `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1"
}`,

		chassisStatusCode: http.StatusOK,
		chassisBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Chassis/1" }
  ]
}`,
		chassisMemberStatusCode: http.StatusOK,
		chassisMemberBody: `{
  "@odata.id": "/redfish/v1/Chassis/1",
  "Id": "1"
}`,

		processorsStatusCode: http.StatusOK,
		processorsBody: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/Processors/1" }
  ]
}`,
		processorStatusCode: http.StatusOK,
		processorBody: `{
  "@odata.id": "/redfish/v1/Systems/1/Processors/1",
  "Id": "1"
}`,

		logServicesStatusCode: http.StatusOK,
		logServicesBody: `{
  "Members@odata.count": 0,
  "Members": []
}`,

		extraRoutes: map[string]mockRedfishRoute{
			"/redfish/v1/Systems/1/Bios": {
				statusCode: http.StatusNotFound,
				body: `{
		  "error": {
		    "code": "Base.1.0.GeneralError",
		    "message": "Resource not found"
		  }
		}`,
			},
			"/redfish/v1/Systems/1/BootOptions": {
				statusCode: http.StatusOK,
				body: `{
		  "Members@odata.count": 0,
		  "Members": []
		}`,
			},
			"/redfish/v1/Systems/1/Oem/Vendor": {
				statusCode: http.StatusOK,
				body: `{
		  "@odata.id": "/redfish/v1/Systems/1/Oem/Vendor"
		}`,
			},
			"/redfish/v1/Managers/1/VirtualMedia": {
				statusCode: http.StatusOK,
				body: `{
		  "Members@odata.count": 1,
		  "Members": [
		    { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1" }
		  ]
		}`,
			},
			"/redfish/v1/Managers/1/VirtualMedia/1": {
				statusCode: http.StatusOK,
				header: map[string]string{
					"Allow": "GET, HEAD, PATCH",
				},
				body: `{
		  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1",
		  "Id": "1",
		  "Actions": {
		    "#VirtualMedia.InsertMedia": {
		      "@Redfish.ActionInfo": "/redfish/v1/Managers/1/VirtualMedia/1/InsertMediaActionInfo",
		      "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia"
		    },
		    "#VirtualMedia.EjectMedia": {
		      "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia"
		    },
		    "Oem": {
		      "#VendorMedia.DoSomething": {
		        "@Redfish.ActionInfo": "/redfish/v1/Managers/1/VirtualMedia/1/OemActionInfo"
		      }
		    }
		  }
		}`,
			},
			"/redfish/v1/Managers/1/VirtualMedia/1/InsertMediaActionInfo": {
				statusCode: http.StatusOK,
				body: `{
		  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1/InsertMediaActionInfo",
		  "Parameters": [
		    { "Name": "Image", "Required": true, "DataType": "String" },
		    { "Name": "TransferProtocolType", "Required": true, "DataType": "String", "AllowableValues": ["NFS", "CIFS"] }
		  ]
		}`,
			},
		},
	}

	svr := newMockRedfishServer(t, responses, nil)

	client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

	server := provisioning.Server{
		BMCConfig: api.BMCConfig{
			Endpoint: svr.URL,
			Username: "admin",
			Password: "admin",
		},
	}

	t.Run("collections only fetch their first member", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		require.Contains(t, dump, "/redfish/v1/Systems/1")
		require.NotContains(t, dump, "/redfish/v1/Systems/2")
	})

	t.Run("failing endpoints are recorded as errors without stopping the dump", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		// Unmapped endpoint falls through to the mock's default 404 handler.
		odata, ok := dump["/redfish/v1/odata"]
		require.True(t, ok)
		require.Nil(t, odata.Response)
		require.NotNil(t, odata.Error)
		require.Equal(t, http.StatusNotFound, odata.Error.StatusCode)

		// Explicit Redfish error body.
		bios, ok := dump["/redfish/v1/Systems/1/Bios"]
		require.True(t, ok)
		require.Nil(t, bios.Response)
		require.NotNil(t, bios.Error)
		require.Equal(t, http.StatusNotFound, bios.Error.StatusCode)
		require.Equal(t, "Base.1.0.GeneralError", bios.Error.Code)

		// Sibling endpoints still succeed.
		serviceRoot, ok := dump["/redfish/v1/"]
		require.True(t, ok)
		require.NotNil(t, serviceRoot.Response)
		require.Nil(t, serviceRoot.Error)
	})

	t.Run("empty collections do not yield a member entry", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		require.Contains(t, dump, "/redfish/v1/Systems/1/BootOptions")

		for uri := range dump {
			require.False(t, strings.HasPrefix(uri, "/redfish/v1/Systems/1/BootOptions/"), "unexpected member fetched for empty collection: %s", uri)
		}
	})

	t.Run("trace is empty unless requested", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		require.Empty(t, dump["/redfish/v1/"].Trace)
	})

	t.Run("trace contains only redacted headers", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, true)
		require.NoError(t, err)

		trace := dump["/redfish/v1/"].Trace
		require.NotEmpty(t, trace)
		require.Contains(t, trace, "GET /redfish/v1/ HTTP/1.1")
		require.Contains(t, trace, "HTTP/1.1 200 OK")
		require.Contains(t, trace, "Authorization: <redacted>")
		require.NotContains(t, trace, "RedfishVersion")
		require.NotContains(t, trace, base64.StdEncoding.EncodeToString([]byte("admin:admin")))
	})

	t.Run("additional endpoints are dumped alongside the predefined set", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, []string{"/redfish/v1/Systems/1/Oem/Vendor", "/redfish/v1/Systems/1/Bios"}, false, false)
		require.NoError(t, err)

		vendor, ok := dump["/redfish/v1/Systems/1/Oem/Vendor"]
		require.True(t, ok)
		require.NotNil(t, vendor.Response)
		require.Nil(t, vendor.Error)

		// An additional endpoint that duplicates a predefined one still
		// yields exactly one dump entry.
		require.Contains(t, dump, "/redfish/v1/Systems/1/Bios")
	})

	t.Run("action info resources referenced by dumped responses are dumped", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		actionInfo, ok := dump["/redfish/v1/Managers/1/VirtualMedia/1/InsertMediaActionInfo"]
		require.True(t, ok)
		require.Nil(t, actionInfo.Error)
		require.Contains(t, string(actionInfo.Response), "TransferProtocolType")

		// "Oem" is not an action itself, so it is not descended into.
		require.NotContains(t, dump, "/redfish/v1/Managers/1/VirtualMedia/1/OemActionInfo")

		// Actions without an action info do not yield an entry of their own.
		require.NotContains(t, dump, "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia")
	})

	t.Run("allowed methods are recorded", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, nil, false, false)
		require.NoError(t, err)

		require.Equal(t, "GET, HEAD, PATCH", dump["/redfish/v1/Managers/1/VirtualMedia/1"].Allow)
		require.Empty(t, dump["/redfish/v1/"].Allow)
	})

	t.Run("skip predefined dumps only additional endpoints", func(t *testing.T) {
		dump, err := client.Dump(t.Context(), server, []string{"/redfish/v1/Systems/1/Oem/Vendor"}, true, false)
		require.NoError(t, err)

		require.Len(t, dump, 1)

		vendor, ok := dump["/redfish/v1/Systems/1/Oem/Vendor"]
		require.True(t, ok)
		require.NotNil(t, vendor.Response)
		require.Nil(t, vendor.Error)
	})
}

const biosSystemBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Bios": { "@odata.id": "/redfish/v1/Systems/1/Bios" }
}`

const biosBody = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {},
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] }
}`

const biosBodyApplyTimeNotDeclared = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {}
}`

const biosBodyApplyTimeNotSupported = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {},
  "@Redfish.Settings": { "SupportedApplyTimes": ["Immediate"] }
}`

const wantBiosPatchBody = `{
  "Attributes": {
    "NumaNodesPerSocket": "4",
    "SecureBoot": "Enabled",
    "SecureBootMode": "UserMode",
    "SecureBootPolicy": "Custom",
    "TpmSecurity": "On"
  },
  "@Redfish.SettingsApplyTime": { "ApplyTime": "OnReset" }
}`

const wantBiosPatchBodyApplyTimeNotSupported = `{
  "Attributes": {
    "NumaNodesPerSocket": "4",
    "SecureBoot": "Enabled",
    "SecureBootMode": "UserMode",
    "SecureBootPolicy": "Custom",
    "TpmSecurity": "On"
  }
}`

const biosBodyWithAttributeRegistry = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {},
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] },
  "AttributeRegistry": "BiosAttributeRegistryP89.v1_0_0"
}`

const biosPatchErrorBodyPropertyValueNotInList = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "message": "The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueNotInList",
        "Message": "The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values.",
        "MessageArgs": ["auto", "CbsDfCmnAcpiSratL3Numa"],
        "RelatedProperties": ["CbsDfCmnAcpiSratL3Numa"],
        "Resolution": "Choose a value from the enumeration list that the implementation can support and resubmit the request if the operation failed.",
        "Severity": "Warning"
      }
    ]
  }
}`

// A Lenovo XCC declares OnReset among the supported apply times of its BIOS
// resource, but does not know the annotation asking for it.
const biosPatchErrorBodyApplyTimeUnknown = `{
  "error": {
    "code": "Base.1.8.GeneralError",
    "message": "A general error has occurred. See ExtendedInfo for more information.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.8.PropertyUnknown",
        "Message": "The property @Redfish.SettingsApplyTime is not in the list of valid properties for the resource.",
        "MessageArgs": ["@Redfish.SettingsApplyTime"],
        "Resolution": "Remove the unknown property from the request body and resubmit the request if the operation failed.",
        "Severity": "Warning"
      },
      {
        "MessageId": "Base.1.8.PropertyUnknown",
        "Message": "The property ApplyTime is not in the list of valid properties for the resource.",
        "MessageArgs": ["ApplyTime"],
        "Resolution": "Remove the unknown property from the request body and resubmit the request if the operation failed.",
        "Severity": "Warning"
      }
    ]
  }
}`

// Message is optional in Redfish, a BMC might only report the message registry
// identifier of the extended info.
const biosPatchErrorBodyWithoutMessage = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueNotInList",
        "MessageArgs": ["auto", "CbsDfCmnAcpiSratL3Numa"],
        "RelatedProperties": ["CbsDfCmnAcpiSratL3Numa"],
        "Severity": "Warning"
      }
    ]
  }
}`

const biosPatchErrorBodyWithoutAnyMessage = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "@Message.ExtendedInfo": [
      {
        "RelatedProperties": ["CbsDfCmnAcpiSratL3Numa"],
        "Resolution": "Choose a value from the enumeration list.",
        "Severity": "Warning"
      }
    ]
  }
}`

const registriesCollectionBody = `{
  "@odata.id": "/redfish/v1/Registries",
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Registries/BiosAttributeRegistry" }
  ]
}`

const biosAttributeRegistryFileBody = `{
  "@odata.id": "/redfish/v1/Registries/BiosAttributeRegistry",
  "Id": "BiosAttributeRegistry",
  "Registry": "BiosAttributeRegistryP89.v1_0_0",
  "Location": [
    { "Language": "en", "Uri": "/redfish/v1/Registries/BiosAttributeRegistry/File" }
  ]
}`

const biosAttributeRegistryBody = `{
  "@odata.id": "/redfish/v1/Registries/BiosAttributeRegistry/File",
  "Id": "BiosAttributeRegistryP89.v1_0_0",
  "RegistryEntries": {
    "Attributes": [
      {
        "AttributeName": "CbsDfCmnAcpiSratL3Numa",
        "Type": "Enumeration",
        "Value": [
          { "ValueName": "Enabled" },
          { "ValueName": "Disabled" }
        ]
      },
      {
        "AttributeName": "CustomIntegerAttr",
        "Type": "Integer",
        "LowerBound": 0,
        "UpperBound": 20
      },
      {
        "AttributeName": "NumaNodesPerSocket",
        "Type": "String",
        "MinLength": 1,
        "MaxLength": 2
      }
    ]
  }
}`

const biosBodyWithAttributeRegistryAndCurrentValues = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {
    "CbsDfCmnAcpiSratL3Numa": "Enabled",
    "CustomIntegerAttr": 5,
    "NumaNodesPerSocket": "4"
  },
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] },
  "AttributeRegistry": "BiosAttributeRegistryP89.v1_0_0"
}`

const biosBodyWithAttributeRegistryAndExtraCurrentValue = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {
    "CbsDfCmnAcpiSratL3Numa": "Enabled",
    "CustomIntegerAttr": 5,
    "NumaNodesPerSocket": "4",
    "UndocumentedAttr": "SomeValue"
  },
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] },
  "AttributeRegistry": "BiosAttributeRegistryP89.v1_0_0"
}`

const biosBodyWithAttributeRegistryAndMissingCurrentValue = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {
    "CbsDfCmnAcpiSratL3Numa": "Enabled"
  },
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] },
  "AttributeRegistry": "BiosAttributeRegistryP89.v1_0_0"
}`

const biosBodyWithCurrentValuesNoAttributeRegistry = `{
  "@odata.id": "/redfish/v1/Systems/1/Bios",
  "Id": "Bios",
  "Attributes": {
    "NumaNodesPerSocket": "4",
    "SecureBoot": "Enabled"
  },
  "@Redfish.Settings": { "SupportedApplyTimes": ["OnReset"] }
}`

var biosAttributeRegistryExtraRoutes = map[string]mockRedfishRoute{
	"/redfish/v1/Registries":                            {statusCode: http.StatusOK, body: registriesCollectionBody},
	"/redfish/v1/Registries/BiosAttributeRegistry":      {statusCode: http.StatusOK, body: biosAttributeRegistryFileBody},
	"/redfish/v1/Registries/BiosAttributeRegistry/File": {statusCode: http.StatusOK, body: biosAttributeRegistryBody},
}

func TestRedfish_BIOSAttributes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		serviceRootStatusCode int
		systemsStatusCode     int
		systemsBody           string
		systemStatusCode      int
		systemBody            string
		biosStatusCode        int
		biosBody              string
		extraRoutes           map[string]mockRedfishRoute

		want      []api.BIOSAttribute
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes:           biosAttributeRegistryExtraRoutes,

			want: []api.BIOSAttribute{
				{Name: "CbsDfCmnAcpiSratL3Numa", Type: "Enumeration", CurrentValue: "Enabled", AcceptableValues: []string{"Enabled", "Disabled"}},
				{Name: "CustomIntegerAttr", Type: "Integer", CurrentValue: float64(5), LowerBound: new(int64(0)), UpperBound: new(int64(20)), AcceptableValues: []string{}},
				{Name: "NumaNodesPerSocket", Type: "String", CurrentValue: "4", MinLength: new(int64(1)), MaxLength: new(int64(2)), AcceptableValues: []string{}},
			},
			assertErr: require.NoError,
		},
		{
			name:                  "error - failed to connect to BMC",
			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get bios information",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "success - no attribute registry published by BMC, falls back to current values",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithCurrentValuesNoAttributeRegistry,

			want: []api.BIOSAttribute{
				{Name: "NumaNodesPerSocket", CurrentValue: "4"},
				{Name: "SecureBoot", CurrentValue: "Enabled"},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - empty attribute registry name and no current values",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,

			want:      []api.BIOSAttribute{},
			assertErr: require.NoError,
		},
		{
			name: "success - attribute registry fetch fails, falls back to current values",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Registries": {statusCode: http.StatusInternalServerError},
			},

			want: []api.BIOSAttribute{
				{Name: "CbsDfCmnAcpiSratL3Numa", CurrentValue: "Enabled"},
				{Name: "CustomIntegerAttr", CurrentValue: float64(5)},
				{Name: "NumaNodesPerSocket", CurrentValue: "4"},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - attribute not described by the attribute registry is reported as well",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndExtraCurrentValue,
			extraRoutes:           biosAttributeRegistryExtraRoutes,

			want: []api.BIOSAttribute{
				{Name: "CbsDfCmnAcpiSratL3Numa", Type: "Enumeration", CurrentValue: "Enabled", AcceptableValues: []string{"Enabled", "Disabled"}},
				{Name: "CustomIntegerAttr", Type: "Integer", CurrentValue: float64(5), LowerBound: new(int64(0)), UpperBound: new(int64(20)), AcceptableValues: []string{}},
				{Name: "NumaNodesPerSocket", Type: "String", CurrentValue: "4", MinLength: new(int64(1)), MaxLength: new(int64(2)), AcceptableValues: []string{}},
				{Name: "UndocumentedAttr", CurrentValue: "SomeValue"},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - attribute described by the attribute registry but not reported by the BMC is omitted",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndMissingCurrentValue,
			extraRoutes:           biosAttributeRegistryExtraRoutes,

			want: []api.BIOSAttribute{
				{Name: "CbsDfCmnAcpiSratL3Numa", Type: "Enumeration", CurrentValue: "Enabled", AcceptableValues: []string{"Enabled", "Disabled"}},
			},
			assertErr: require.NoError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode: tc.serviceRootStatusCode,
				systemsStatusCode:     tc.systemsStatusCode,
				systemsBody:           tc.systemsBody,
				systemStatusCode:      tc.systemStatusCode,
				systemBody:            tc.systemBody,
				biosStatusCode:        tc.biosStatusCode,
				biosBody:              tc.biosBody,
				extraRoutes:           tc.extraRoutes,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			got, err := client.BIOSAttributes(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}})

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRedfish_BIOSAttributes_systemUnavailable(t *testing.T) {
	t.Parallel()

	svr := newMockRedfishServer(t, mockRedfishServer{
		serviceRootStatusCode: http.StatusOK,
		systemsStatusCode:     http.StatusOK,
		systemsBody:           resetSystemsBody,
		systemStatusCode:      http.StatusServiceUnavailable,
		systemBody:            `{"error":{"@Message.ExtendedInfo":[{"Message":"iDRAC is currently unable to display any information because data sources are unavailable.","MessageId":"IDRAC.2.8.SYS518","Resolution":"Wait for the data to be available and retry the operation.","Severity":"Informational"}],"code":"Base.1.12.GeneralError","message":"A general error has occurred. See ExtendedInfo for more information"}}`,
	}, nil)

	client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

	_, err := client.BIOSAttributes(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}})

	require.ErrorContains(t, err, "/redfish/v1/Systems/1: BMC returned HTTP 503: IDRAC.2.8.SYS518: iDRAC is currently unable to display any information because data sources are unavailable. (severity: Informational) Resolution: Wait for the data to be available and retry the operation.", "The Redfish error response the BMC reported for the system is rendered")

	require.True(t, domain.IsRetryableError(redfish.ErrorWrapper()(err)), "A BMC which is temporarily unable to serve the system makes the request worth repeating")
}

func TestRedfish_BIOSAttribute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		serviceRootStatusCode int
		systemsStatusCode     int
		systemsBody           string
		systemStatusCode      int
		systemBody            string
		biosStatusCode        int
		biosBody              string
		extraRoutes           map[string]mockRedfishRoute

		attributeName string

		want      api.BIOSAttribute
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "success - enumeration attribute",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "CbsDfCmnAcpiSratL3Numa",

			want: api.BIOSAttribute{
				Name:             "CbsDfCmnAcpiSratL3Numa",
				Type:             "Enumeration",
				CurrentValue:     "Enabled",
				AcceptableValues: []string{"Enabled", "Disabled"},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - non-enumeration attribute has no acceptable values",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "NumaNodesPerSocket",

			want: api.BIOSAttribute{
				Name:             "NumaNodesPerSocket",
				Type:             "String",
				CurrentValue:     "4",
				AcceptableValues: []string{},
				MinLength:        new(int64(1)),
				MaxLength:        new(int64(2)),
			},
			assertErr: require.NoError,
		},
		{
			name: "success - integer attribute with bounds",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "CustomIntegerAttr",

			want: api.BIOSAttribute{
				Name:             "CustomIntegerAttr",
				Type:             "Integer",
				CurrentValue:     float64(5),
				AcceptableValues: []string{},
				LowerBound:       new(int64(0)),
				UpperBound:       new(int64(20)),
			},
			assertErr: require.NoError,
		},
		{
			name:                  "error - failed to connect to BMC",
			serviceRootStatusCode: http.StatusInternalServerError,
			attributeName:         "CbsDfCmnAcpiSratL3Numa",

			assertErr: require.Error,
		},
		{
			name: "error - no attribute registry published by BMC and attribute unknown to BMC",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			attributeName:         "CbsDfCmnAcpiSratL3Numa",

			assertErr: errassert.NotFoundError,
		},
		{
			name: "success - no attribute registry published by BMC, falls back to current value",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithCurrentValuesNoAttributeRegistry,
			attributeName:         "NumaNodesPerSocket",

			want:      api.BIOSAttribute{Name: "NumaNodesPerSocket", CurrentValue: "4"},
			assertErr: require.NoError,
		},
		{
			name: "success - attribute registry fetch fails, falls back to current value",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Registries": {statusCode: http.StatusInternalServerError},
			},
			attributeName: "CbsDfCmnAcpiSratL3Numa",

			want:      api.BIOSAttribute{Name: "CbsDfCmnAcpiSratL3Numa", CurrentValue: "Enabled"},
			assertErr: require.NoError,
		},
		{
			name: "error - attribute not found in registry",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndCurrentValues,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "DoesNotExist",

			assertErr: errassert.NotFoundError,
		},
		{
			name: "success - attribute not in registry but reported as current value by BMC",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndExtraCurrentValue,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "UndocumentedAttr",

			want:      api.BIOSAttribute{Name: "UndocumentedAttr", CurrentValue: "SomeValue"},
			assertErr: require.NoError,
		},
		{
			name: "error - attribute in registry but not reported as current value by BMC",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistryAndMissingCurrentValue,
			extraRoutes:           biosAttributeRegistryExtraRoutes,
			attributeName:         "NumaNodesPerSocket",

			assertErr: errassert.NotFoundError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode: tc.serviceRootStatusCode,
				systemsStatusCode:     tc.systemsStatusCode,
				systemsBody:           tc.systemsBody,
				systemStatusCode:      tc.systemStatusCode,
				systemBody:            tc.systemBody,
				biosStatusCode:        tc.biosStatusCode,
				biosBody:              tc.biosBody,
				extraRoutes:           tc.extraRoutes,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			got, err := client.BIOSAttribute(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.attributeName)

			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

var defaultBiosAttributes = map[string]any{
	"NumaNodesPerSocket": "4",
	"SecureBoot":         "Enabled",
	"SecureBootMode":     "UserMode",
	"SecureBootPolicy":   "Custom",
	"TpmSecurity":        "On",
}

func TestRedfish_ApplyBIOSAttributes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		serviceRootStatusCode        int
		systemsStatusCode            int
		systemsBody                  string
		systemStatusCode             int
		systemBody                   string
		biosStatusCode               int
		biosBody                     string
		biosPatchStatusCode          int
		biosPatchBody                string
		biosPatchTaskMonitorLocation string
		biosPatch                    mockResponses
		extraRoutes                  map[string]mockRedfishRoute

		attributes         map[string]any
		wantPatchBodies    []string
		wantTaskMonitor    *provisioning.BMCTaskMonitor
		wantErrContains    string
		wantErrNotContains string
		assertErr          require.ErrorAssertionFunc
	}{
		{
			name: "success - completed synchronously",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatchStatusCode:   http.StatusOK,

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBody},
			assertErr:       require.NoError,
		},
		{
			name: "success - task monitor returned",

			serviceRootStatusCode:        http.StatusOK,
			systemsStatusCode:            http.StatusOK,
			systemsBody:                  resetSystemsBody,
			systemStatusCode:             http.StatusOK,
			systemBody:                   biosSystemBody,
			biosStatusCode:               http.StatusOK,
			biosBody:                     biosBody,
			biosPatchStatusCode:          http.StatusAccepted,
			biosPatchTaskMonitorLocation: "/redfish/v1/TaskMonitor/1",

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBody},
			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name: "success - caller supplied custom attribute set",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatchStatusCode:   http.StatusOK,

			attributes: map[string]any{"SecureBoot": "Enabled"},
			wantPatchBodies: []string{`{
  "Attributes": { "SecureBoot": "Enabled" },
  "@Redfish.SettingsApplyTime": { "ApplyTime": "OnReset" }
}`},
			assertErr: require.NoError,
		},
		{
			name: "success - apply time not declared by BMC, falls back to UpdateBiosAttributes",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyApplyTimeNotDeclared,
			biosPatchStatusCode:   http.StatusOK,

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBodyApplyTimeNotSupported},
			assertErr:       require.NoError,
		},
		{
			name: "success - apply time explicitly not supported, falls back to UpdateBiosAttributes",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyApplyTimeNotSupported,
			biosPatchStatusCode:   http.StatusOK,

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBodyApplyTimeNotSupported},
			assertErr:       require.NoError,
		},
		{
			name: "success - apply time declared but annotation rejected, retried without it",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusOK},
				bodies:      []string{biosPatchErrorBodyApplyTimeUnknown},
			},

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBody, wantBiosPatchBodyApplyTimeNotSupported},
			assertErr:       require.NoError,
		},
		{
			name: "success - annotation rejected, the retry returns a task monitor",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusAccepted},
				bodies:      []string{biosPatchErrorBodyApplyTimeUnknown},
				location:    "/redfish/v1/TaskMonitor/1",
			},

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBody, wantBiosPatchBodyApplyTimeNotSupported},
			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name: "error - annotation rejected and the retry fails too",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusBadRequest},
				bodies:      []string{biosPatchErrorBodyApplyTimeUnknown, biosPatchErrorBodyPropertyValueNotInList},
			},

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBody, wantBiosPatchBodyApplyTimeNotSupported},
			assertErr:       errassert.ValidationError,
			wantErrContains: "The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values.",
		},
		{
			name: "error - apply time not declared, the rejection is not retried",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyApplyTimeNotDeclared,
			biosPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusOK},
				bodies:      []string{biosPatchErrorBodyApplyTimeUnknown},
			},

			attributes:      defaultBiosAttributes,
			wantPatchBodies: []string{wantBiosPatchBodyApplyTimeNotSupported},
			assertErr:       require.Error,
		},
		{
			name:                  "error - failed to connect to BMC",
			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get BMC systems",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetEmptySystemsBody,

			assertErr: require.Error,
		},
		{
			name: "error - failed to get bios information",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusInternalServerError,

			assertErr: require.Error,
		},
		{
			name: "error - failed to apply bios attributes",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatchStatusCode:   http.StatusInternalServerError,

			attributes: defaultBiosAttributes,
			assertErr:  require.Error,
		},
		{
			name: "error - invalid bios attribute value, enriched with acceptable values from attribute registry",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistry,
			biosPatchStatusCode:   http.StatusBadRequest,
			biosPatchBody:         biosPatchErrorBodyPropertyValueNotInList,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Registries":                            {statusCode: http.StatusOK, body: registriesCollectionBody},
				"/redfish/v1/Registries/BiosAttributeRegistry":      {statusCode: http.StatusOK, body: biosAttributeRegistryFileBody},
				"/redfish/v1/Registries/BiosAttributeRegistry/File": {statusCode: http.StatusOK, body: biosAttributeRegistryBody},
			},

			attributes:      defaultBiosAttributes,
			assertErr:       require.Error,
			wantErrContains: `The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values. Acceptable values: Enabled, Disabled.`,
		},
		{
			name: "error - invalid bios attribute value, no attribute registry declared, falls back to clean message",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBody,
			biosPatchStatusCode:   http.StatusBadRequest,
			biosPatchBody:         biosPatchErrorBodyPropertyValueNotInList,

			attributes:         defaultBiosAttributes,
			assertErr:          require.Error,
			wantErrContains:    `The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values.`,
			wantErrNotContains: `Acceptable values`,
		},
		{
			name: "error - invalid bios attribute value, attribute registry lookup fails, falls back to clean message",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistry,
			biosPatchStatusCode:   http.StatusBadRequest,
			biosPatchBody:         biosPatchErrorBodyPropertyValueNotInList,
			// No extraRoutes configured for /redfish/v1/Registries, so the
			// registry lookup itself fails (404).

			attributes:         defaultBiosAttributes,
			assertErr:          require.Error,
			wantErrContains:    `The value auto for the property CbsDfCmnAcpiSratL3Numa is not in the list of acceptable values.`,
			wantErrNotContains: `Acceptable values`,
		},
		{
			name: "error - invalid bios attribute value without message, falls back to the message registry identifier",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistry,
			biosPatchStatusCode:   http.StatusBadRequest,
			biosPatchBody:         biosPatchErrorBodyWithoutMessage,
			extraRoutes:           biosAttributeRegistryExtraRoutes,

			attributes:      defaultBiosAttributes,
			assertErr:       require.Error,
			wantErrContains: `Base.1.5.PropertyValueNotInList Acceptable values: Enabled, Disabled.`,
		},
		{
			name: "error - invalid bios attribute value without any human readable message, original error is returned",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistry,
			biosPatchStatusCode:   http.StatusBadRequest,
			biosPatchBody:         biosPatchErrorBodyWithoutAnyMessage,
			extraRoutes:           biosAttributeRegistryExtraRoutes,

			attributes:      defaultBiosAttributes,
			assertErr:       require.Error,
			wantErrContains: `Choose a value from the enumeration list.`,
		},
		{
			name: "error - server error with structured message is not treated as invalid attribute value",

			serviceRootStatusCode: http.StatusOK,
			systemsStatusCode:     http.StatusOK,
			systemsBody:           resetSystemsBody,
			systemStatusCode:      http.StatusOK,
			systemBody:            biosSystemBody,
			biosStatusCode:        http.StatusOK,
			biosBody:              biosBodyWithAttributeRegistry,
			biosPatchStatusCode:   http.StatusInternalServerError,
			biosPatchBody:         biosPatchErrorBodyPropertyValueNotInList,

			attributes:         defaultBiosAttributes,
			assertErr:          require.Error,
			wantErrNotContains: `Acceptable values`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotPatchBodies [][]byte

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:        tc.serviceRootStatusCode,
				systemsStatusCode:            tc.systemsStatusCode,
				systemsBody:                  tc.systemsBody,
				systemStatusCode:             tc.systemStatusCode,
				systemBody:                   tc.systemBody,
				biosStatusCode:               tc.biosStatusCode,
				biosBody:                     tc.biosBody,
				biosPatchStatusCode:          tc.biosPatchStatusCode,
				biosPatchBody:                tc.biosPatchBody,
				biosPatchTaskMonitorLocation: tc.biosPatchTaskMonitorLocation,
				biosPatch:                    tc.biosPatch,
				extraRoutes:                  tc.extraRoutes,
				gotBiosPatchBodies:           &gotPatchBodies,
			}, nil)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.ApplyBIOSAttributes(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.attributes)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if len(tc.wantPatchBodies) > 0 {
				require.Len(t, gotPatchBodies, len(tc.wantPatchBodies), "BMC received exactly the expected BIOS patches")

				for i, wantPatchBody := range tc.wantPatchBodies {
					require.JSONEq(t, wantPatchBody, string(gotPatchBodies[i]), "BIOS patch %d", i)
				}
			}

			if tc.wantErrContains != "" {
				require.ErrorContains(t, err, tc.wantErrContains)
			}

			if tc.wantErrNotContains != "" {
				require.NotContains(t, err.Error(), tc.wantErrNotContains)
			}
		})
	}
}

const (
	mediaAttachURL = "http://example.com/install.iso"

	mediaSystemsBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1" }
  ]
}`

	mediaSystemBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootUndeclaredBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideTarget": "None"
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootDeclaredBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideEnabled@Redfish.AllowableValues": ["Disabled", "Once", "Continuous"],
    "BootSourceOverrideTarget": "None",
    "BootSourceOverrideTarget@Redfish.AllowableValues": ["None", "Pxe", "Cd", "Usb", "Hdd"]
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootRemovableDeclaredBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideEnabled@Redfish.AllowableValues": ["Disabled", "Once", "Continuous"],
    "BootSourceOverrideTarget": "None",
    "BootSourceOverrideTarget@Redfish.AllowableValues": ["None", "Pxe", "Cd", "Usb", "Floppy", "Hdd"]
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootContinuousOnlyBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideEnabled@Redfish.AllowableValues": ["Disabled", "Continuous"],
    "BootSourceOverrideTarget": "None",
    "BootSourceOverrideTarget@Redfish.AllowableValues": ["None", "Pxe", "Cd"]
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootNoOverrideBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideEnabled@Redfish.AllowableValues": ["Disabled"],
    "BootSourceOverrideTarget": "None"
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootNoCdTargetBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Disabled",
    "BootSourceOverrideTarget": "None",
    "BootSourceOverrideTarget@Redfish.AllowableValues": ["None", "Pxe", "Hdd"]
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootCdOnceBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Once",
    "BootSourceOverrideTarget": "Cd"
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaSystemBootPxeOnceBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "Boot": {
    "BootSourceOverrideEnabled": "Once",
    "BootSourceOverrideTarget": "Pxe"
  },
  "VirtualMedia": { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia" }
}`

	mediaManagersBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1" }
  ]
}`

	mediaManagerBody = `{
  "@odata.id": "/redfish/v1/Managers/1",
  "Id": "1",
  "VirtualMedia": { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia" }
}`

	mediaSystemVMCollectionBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1" }
  ]
}`

	mediaManagerVMCollectionBody = `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1" }
  ]
}`

	mediaSystemVMFreeBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMFreeWithActionInfoBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": {
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo",
      "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia"
    },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMFreeAllTypesBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD", "Floppy", "USBStick"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMFreeAllTypesWithActionInfoBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD", "Floppy", "USBStick"],
  "Actions": {
    "#VirtualMedia.InsertMedia": {
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo",
      "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia"
    },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMFreeRemovableWithActionInfoBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["USBStick", "Floppy"],
  "Actions": {
    "#VirtualMedia.InsertMedia": {
      "@Redfish.ActionInfo": "/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo",
      "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia"
    },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMFreeAllTypesWithoutActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD", "Floppy", "USBStick"]
}`

	mediaSystemVMFreeWithoutActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"]
}`

	mediaSystemVMInsertedWithoutActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/existing.iso",
  "MediaTypes": ["CD", "DVD"]
}`

	mediaSystemVMFreeWithoutActionsWithETagBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "@odata.etag": "W/\"1234567890\"",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"]
}`

	mediaSystemVMFreeWithOEMActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "Oem": {
      "Hpe": {
        "#HpeiLOVirtualMedia.InsertVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.InsertVirtualMedia" },
        "#HpeiLOVirtualMedia.EjectVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.EjectVirtualMedia" }
      }
    }
  }
}`

	mediaSystemVMFreeWithFlatOEMActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "Oem": {
      "#HpiLOVirtualMedia.InsertVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hp/HpiLOVirtualMedia.InsertVirtualMedia" },
      "#HpiLOVirtualMedia.EjectVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hp/HpiLOVirtualMedia.EjectVirtualMedia" }
    }
  }
}`

	mediaSystemVMInsertedWithOEMActionsBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/existing.iso",
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "Oem": {
      "Hpe": {
        "#HpeiLOVirtualMedia.InsertVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.InsertVirtualMedia" },
        "#HpeiLOVirtualMedia.EjectVirtualMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.EjectVirtualMedia" }
      }
    }
  }
}`

	mediaSystemVMFreeFloppyBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["Floppy", "USBStick"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMStaleImageBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "Image": "/mnt/tank/iso",
  "MediaTypes": ["CD", "DVD"],
  "TransferProtocolType": "NFS",
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMInsertedWithoutImageBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMInsertedBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/existing.iso",
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaSystemVMSameImageInsertedBody = `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "` + mediaAttachURL + `",
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaManagerVMFreeBody = `{
  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": false,
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaManagerVMInsertedBody = `{
  "@odata.id": "/redfish/v1/Managers/1/VirtualMedia/1",
  "Id": "1",
  "Inserted": true,
  "Image": "http://example.com/existing.iso",
  "MediaTypes": ["CD", "DVD"],
  "Actions": {
    "#VirtualMedia.InsertMedia": { "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia" },
    "#VirtualMedia.EjectMedia": { "target": "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia" }
  }
}`

	mediaTransferProtocolMissingBody = `{
  "error": {
    "code": "Base.1.5.ActionParameterMissing",
    "message": "The action VirtualMedia.InsertMedia requires the parameter TransferProtocolType to be present in the request body.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.ActionParameterMissing",
        "MessageArgs": ["VirtualMedia.InsertMedia", "TransferProtocolType"],
        "RelatedProperties": ["/TransferProtocolType"]
      }
    ]
  }
}`

	mediaBootOnceRejectedBody = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "message": "The value Once for the property BootSourceOverrideEnabled is not in the list of acceptable values.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueNotInList",
        "MessageArgs": ["Once", "BootSourceOverrideEnabled"],
        "RelatedProperties": ["#/Boot/BootSourceOverrideEnabled"]
      }
    ]
  }
}`

	mediaBootNoneTargetRejectedBody = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "message": "The value None for the property BootSourceOverrideTarget is not in the list of acceptable values.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueNotInList",
        "MessageArgs": ["None", "BootSourceOverrideTarget"],
        "RelatedProperties": ["#/Boot/BootSourceOverrideTarget"]
      }
    ]
  }
}`

	mediaBootRefusedBody = `{
  "error": {
    "code": "Base.1.5.InsufficientPrivilege",
    "message": "There are insufficient privileges for the account or credentials associated with the current session to perform the requested operation.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.InsufficientPrivilege"
      }
    ]
  }
}`

	mediaImageFormatErrorBody = `{
  "error": {
    "code": "Base.1.5.PropertyValueFormatError",
    "message": "The value for the property Image is of a different format than the property can accept.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueFormatError",
        "MessageArgs": ["http://example.com/install.iso", "Image"],
        "RelatedProperties": ["#/Image"]
      }
    ]
  }
}`

	mediaPreconditionFailedBody = `{
  "error": {
    "code": "Base.1.5.PreconditionFailed",
    "message": "The ETag supplied did not match the ETag required to change this resource.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PreconditionFailed",
        "Resolution": "Try the operation again using the appropriate ETag."
      }
    ]
  }
}`

	mediaMediaTypeUnknownBody = `{
  "error": {
    "code": "Base.1.5.ActionParameterUnknown",
    "message": "The action VirtualMedia.InsertMedia was submitted with the invalid parameter MediaType.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.ActionParameterUnknown",
        "MessageArgs": ["VirtualMedia.InsertMedia", "MediaType"],
        "RelatedProperties": ["/MediaType"]
      }
    ]
  }
}`

	mediaMediaTypeUnknownPropertyBody = `{
  "error": {
    "code": "Base.1.5.PropertyUnknown",
    "message": "The property MediaType is not in the list of valid properties for the resource.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyUnknown",
        "MessageArgs": ["MediaType"],
        "RelatedProperties": ["#/MediaType"]
      }
    ]
  }
}`

	mediaMediaTypeValueNotInListBody = `{
  "error": {
    "code": "Base.1.5.PropertyValueNotInList",
    "message": "The value USBStick for the property MediaType is not in the list of acceptable values.",
    "@Message.ExtendedInfo": [
      {
        "MessageId": "Base.1.5.PropertyValueNotInList",
        "MessageArgs": ["USBStick", "MediaType"],
        "RelatedProperties": ["#/MediaType"]
      }
    ]
  }
}`

	mediaInsertedUnknownBody = `{
  "error": {
    "code": "iLO.0.10.ExtendedInfo",
    "message": "See @Message.ExtendedInfo for more information.",
    "@Message.ExtendedInfo": [
      {
        "MessageID": "Base.0.10.PropertyUnknown",
        "MessageArgs": ["Inserted"]
      }
    ]
  }
}`
)

// baseRegistryRoutes serves the Base message registry the way a BMC publishes
// it, so that messages reported by their registry ID alone can be expanded.
var baseRegistryRoutes = map[string]mockRedfishRoute{
	"/redfish/v1/Registries": {
		statusCode: http.StatusOK,
		body: `{
  "Members@odata.count": 1,
  "Members": [
    { "@odata.id": "/redfish/v1/Registries/Base" }
  ]
}`,
	},
	"/redfish/v1/Registries/Base": {
		statusCode: http.StatusOK,
		body: `{
  "@odata.id": "/redfish/v1/Registries/Base",
  "Id": "Base",
  "Registry": "Base.1.0.0",
  "Languages": ["en"],
  "Location": [
    {
      "Language": "en",
      "Uri": "/redfish/v1/registrystore/registries/en/base.json",
      "PublicationUri": "https://redfish.dmtf.org/registries/Base.1.0.0.json"
    }
  ]
}`,
	},
	"/redfish/v1/registrystore/registries/en/base.json": {
		statusCode: http.StatusOK,
		body: `{
  "@odata.id": "/redfish/v1/registrystore/registries/en/base.json",
  "Id": "Base.1.0.0",
  "RegistryPrefix": "Base",
  "RegistryVersion": "1.0.0",
  "Language": "en",
  "Messages": {
    "PropertyUnknown": {
      "Description": "Indicates that an unknown property was included in the request body.",
      "Message": "The property %1 is not in the list of valid properties for the resource.",
      "NumberOfArgs": 1,
      "Resolution": "Remove the unknown property from the request body and resubmit the request.",
      "Severity": "Warning"
    }
  }
}`,
	},
}

func insertMediaActionInfoRoute(allowableValues string) mockRedfishRoute {
	return mockRedfishRoute{
		statusCode: http.StatusOK,
		body: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo",
  "Parameters": [
    { "Name": "Image", "Required": true, "DataType": "String" },
    { "Name": "TransferProtocolType", "Required": true, "DataType": "String", "AllowableValues": [` + allowableValues + `] }
  ]
}`,
	}
}

func insertMediaActionInfoMediaTypeRoute(allowableValues string) mockRedfishRoute {
	return mockRedfishRoute{
		statusCode: http.StatusOK,
		body: `{
  "@odata.id": "/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo",
  "Parameters": [
    { "Name": "Image", "Required": true, "DataType": "String" },
    { "Name": "MediaType", "Required": false, "DataType": "String", "AllowableValues": [` + allowableValues + `] }
  ]
}`,
	}
}

func TestRedfish_AttachMedia(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		virtualMediaID string
		mediaURL       string
		setBootDevice  bool

		serviceRootStatusCode int

		systemsBody         string
		systemBody          string
		systemVMBody        string
		systemVMMemberBody  string
		managersBody        string
		managerBody         string
		managerVMBody       string
		managerVMMemberBody string
		extraRoutes         map[string]mockRedfishRoute

		insertMedia       mockResponses
		ejectMedia        mockResponses
		virtualMediaPatch mockResponses
		systemPatch       mockResponses

		systemBodyAfterPatch string

		wantRequests    []mockRequest
		wantTaskMonitor *provisioning.BMCTaskMonitor
		assertErr       require.ErrorAssertionFunc
	}{
		{
			name:           "success - system slot",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - manager slot (abstraction)",
			virtualMediaID: "manager:1",

			managersBody:        mediaManagersBody,
			managerBody:         mediaManagerBody,
			managerVMBody:       mediaManagerVMCollectionBody,
			managerVMMemberBody: mediaManagerVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - task monitor returned",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{
				statusCodes: []int{http.StatusAccepted},
				location:    "/redfish/v1/TaskMonitor/1",
			},

			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - action info adds the transfer protocol",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoRoute(`"HTTP", "HTTPS", "NFS", "CIFS"`),
			},

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","TransferProtocolType":"HTTP"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - missing transfer protocol is added and the request retried",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaTransferProtocolMissingBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD","TransferProtocolType":"HTTP"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - raw image on a slot taking every media type is attached as a USB stick",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw","MediaType":"USBStick"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - action info narrows the media type down",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoMediaTypeRoute(`"CD", "DVD", "Floppy"`),
			},

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw","MediaType":"Floppy"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - action info offering no media type the image fits leaves the choice to the BMC",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoMediaTypeRoute(`"CD", "DVD"`),
			},

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - rejected media type is dropped and the request retried",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaMediaTypeUnknownBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - no media type is asked for an image of an unrecognized kind",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch fallback drops the rejected media type property",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesWithoutActionsBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaMediaTypeUnknownPropertyBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.raw","Inserted":true,"MediaType":"USBStick","WriteProtected":true}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.raw","Inserted":true,"WriteProtected":true}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch fallback without insert action",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsBody,

			virtualMediaPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - vendor specific action grouped by vendor",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithOEMActionsBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.InsertVirtualMedia": {statusCode: http.StatusOK},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.InsertVirtualMedia",
					body:   `{"Image":"http://example.com/install.iso"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - vendor specific action directly below oem",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithFlatOEMActionsBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hp/HpiLOVirtualMedia.InsertVirtualMedia": {statusCode: http.StatusOK},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hp/HpiLOVirtualMedia.InsertVirtualMedia",
					body:   `{"Image":"http://example.com/install.iso"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch repeated unconditionally after the precondition was rejected",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsWithETagBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed, http.StatusNoContent},
				bodies:      []string{mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1/VirtualMedia/1",
					body:    `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
					ifMatch: `W/"1234567890"`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "error - names the request and expands the message from the registry",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsBody,
			extraRoutes:        baseRegistryRoutes,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest},
				bodies:      []string{mediaInsertedUnknownBody, mediaInsertedUnknownBody, mediaInsertedUnknownBody},
			},

			assertErr: func(t require.TestingT, err error, _ ...any) {
				require.EqualError(t, err,
					`Failed to attach media to BMC: PATCH /redfish/v1/Systems/1/VirtualMedia/1 {"Image":"[REDACTED]","WriteProtected":true}: `+
						`BMC returned HTTP 400: Base.0.10.PropertyUnknown: The property Inserted is not in the list of valid properties for the resource. `+
						`Resolution: Remove the unknown property from the request body and resubmit the request.`)
			},
		},
		{
			// The rejection names Image, which is never dropped, so the only
			// thing left to give up is the media type hint.
			name:           "error - patch gives the media type hint up and is then not repeated",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsWithETagBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest},
				bodies:      []string{mediaImageFormatErrorBody, mediaImageFormatErrorBody},
			},

			wantRequests: []mockRequest{
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1/VirtualMedia/1",
					body:    `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
					ifMatch: `W/"1234567890"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1/VirtualMedia/1",
					body:    `{"Image":"http://example.com/install.iso","Inserted":true,"WriteProtected":true}`,
					ifMatch: `W/"1234567890"`,
				},
			},
			assertErr: require.Error,
		},
		{
			name:           "error - patch failed",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsBody,

			virtualMediaPatch: mockResponses{statusCodes: []int{http.StatusInternalServerError}},

			// A server error leaves open whether the BMC attached the media, so
			// the media type hint is kept and the request is not repeated.
			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
				},
			},
			assertErr: errassert.Contains("Failed to attach media"),
		},
		{
			name:           "success - patch fallback drops the rejected inserted property",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithoutActionsBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaInsertedUnknownBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.iso","Inserted":true,"MediaType":"CD","WriteProtected":true}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD","WriteProtected":true}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - stale image without inserted does not block the attach",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMStaleImageBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			assertErr: require.NoError,
		},
		{
			name:           "success - inserted without image does not block the attach",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedWithoutImageBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			assertErr: require.NoError,
		},
		{
			name:           "success - boot device set to the virtual CD",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device set with the current ETag after the precondition was rejected",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootDeclaredBody, `W/"1"`),
			systemBodyAfterPatch: withETag(mediaSystemBootDeclaredBody, `W/"2"`),
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed, http.StatusNoContent},
				bodies:      []string{mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"2"`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "error - precondition rejected again with the current ETag",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootDeclaredBody, `W/"1"`),
			systemBodyAfterPatch: withETag(mediaSystemBootDeclaredBody, `W/"2"`),
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed},
				bodies:      []string{mediaPreconditionFailedBody, mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"2"`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: func(t require.TestingT, err error, _ ...any) {
				require.ErrorContains(t, err, `Failed to set boot device on BMC: PATCH /redfish/v1/Systems/1 {"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}: BMC returned HTTP 412`)
				require.True(t, domain.IsRetryableError(redfish.ErrorWrapper()(err)), "A stale ETag is left to the caller to retry")
			},
		},
		{
			name:           "error - current ETag can not be read after the precondition was rejected",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootDeclaredBody, `W/"1"`),
			systemBodyAfterPatch: "not json",
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed},
				bodies:      []string{mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: func(t require.TestingT, err error, _ ...any) {
				require.ErrorContains(t, err, "BMC returned HTTP 412")
				require.ErrorContains(t, err, "reading the current ETag: ")
			},
		},
		{
			name:           "error - precondition rejected without an ETag is not repeated",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed},
				bodies:      []string{mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: errassert.Contains("BMC returned HTTP 412"),
		},
		{
			name:           "error - rejected If-Match header is not repeated",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootDeclaredBody, `W/"1"`),
			systemBodyAfterPatch: withETag(mediaSystemBootDeclaredBody, `W/"2"`),
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest},
				bodies:      []string{`{"error":{"code":"Base.1.0.GeneralError","@Message.ExtendedInfo":[{"MessageId":"Base.1.0.HeaderInvalid","MessageArgs":["If-Match"]}]}}`},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: errassert.Contains("BMC returned HTTP 400"),
		},
		{
			name:           "success - current ETag is kept for the continuous override",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootDeclaredBody, `W/"1"`),
			systemBodyAfterPatch: withETag(mediaSystemBootDeclaredBody, `W/"2"`),
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed, http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaPreconditionFailedBody, mediaBootOnceRejectedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"2"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Continuous","BootSourceOverrideTarget":"Cd"}}`,
					ifMatch: `W/"2"`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device follows the media type the action info narrowed down to",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootRemovableDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeRemovableWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoMediaTypeRoute(`"Floppy"`),
			},

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw","MediaType":"Floppy"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Floppy"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - media type the server cannot boot from is never asked for",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeRemovableWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoMediaTypeRoute(`"Floppy"`),
			},

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Usb"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch fallback drops the media type rejected by value",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeAllTypesWithoutActionsBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaMediaTypeValueNotInListBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.raw","Inserted":true,"MediaType":"USBStick","WriteProtected":true}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":"http://example.com/install.raw","Inserted":true,"WriteProtected":true}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - media type is dropped for a rejection in no readable form",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{"<html><body>Bad Request</body></html>"},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device set for a manager slot",
			virtualMediaID: "manager:1",
			setBootDevice:  true,

			systemsBody:         mediaSystemsBody,
			systemBody:          mediaSystemBootDeclaredBody,
			managersBody:        mediaManagersBody,
			managerBody:         mediaManagerBody,
			managerVMBody:       mediaManagerVMCollectionBody,
			managerVMMemberBody: mediaManagerVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Managers/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device set to the virtual USB stick",
			virtualMediaID: "system:1",
			mediaURL:       "http://example.com/install.raw",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeFloppyBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.raw","MediaType":"USBStick"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Usb"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - continuous override for a BMC declaring no one-time one",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootContinuousOnlyBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Continuous","BootSourceOverrideTarget":"Cd"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - continuous override after the one-time one is turned down",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootUndeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaBootOnceRejectedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Continuous","BootSourceOverrideTarget":"Cd"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device is left alone without the flag",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "error - server cannot boot from the virtual media",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootNoCdTargetBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			wantRequests: []mockRequest{},
			assertErr:    errassert.Contains(`Server cannot be set to boot from virtual media "system:1", it boots from: None, Pxe, Hdd`),
		},
		{
			name:           "error - BMC offers no boot device override",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootNoOverrideBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: errassert.Contains("BMC offers neither a one-time nor a continuous boot device override, it offers: Disabled"),
		},
		{
			name:           "error - setting the boot device failed",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusForbidden},
				bodies:      []string{mediaBootRefusedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: errassert.Contains("Failed to set boot device on BMC"),
		},
		{
			name:           "error - transfer protocol not supported by the BMC",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoRoute(`"NFS", "CIFS"`),
			},

			wantRequests: []mockRequest{},
			assertErr:    errassert.Contains(`The BMC does not support transfer protocol "HTTP" for virtual media, it supports: NFS, CIFS`),
		},
		{
			name:           "error - media type not supported by the slot",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeFloppyBody,

			wantRequests: []mockRequest{},
			assertErr:    errassert.Contains(`Virtual media "system:1" does not accept the media, it supports Floppy, USBStick`),
		},
		{
			name:           "error - invalid virtual media ID format",
			virtualMediaID: "system-1",

			assertErr: errassert.Contains("Invalid virtual media ID"),
		},
		{
			name:           "error - unknown virtual media service",
			virtualMediaID: "chassis:1",

			assertErr: errassert.Contains("Unknown virtual media service"),
		},
		{
			name:           "error - virtual media not found",
			virtualMediaID: "system:9",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			assertErr: errassert.Contains("The BMC reports no virtual media device"),
		},
		{
			name:           "no-op - the same image is already attached",
			virtualMediaID: "system:1",
			setBootDevice:  true,

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootDeclaredBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMSameImageInsertedBody,

			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "error - media already attached",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			assertErr: errassert.Contains("already has media attached"),
		},
		{
			name:           "error - insert action failed",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			insertMedia: mockResponses{statusCodes: []int{http.StatusInternalServerError}},

			// A server error leaves open whether the BMC attached the media, so
			// the media type hint is kept and the action is not repeated.
			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.InsertMedia",
					body:   `{"Image":"http://example.com/install.iso","MediaType":"CD"}`,
				},
			},
			assertErr: errassert.Contains("Failed to attach media"),
		},
		{
			name:           "error - insert action rejection is reported in readable form",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeWithActionInfoBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/InsertMediaActionInfo": insertMediaActionInfoRoute(`"HTTP", "HTTPS"`),
			},

			insertMedia: mockResponses{
				statusCodes: []int{http.StatusBadRequest},
				bodies:      []string{mediaTransferProtocolMissingBody},
			},

			assertErr: errassert.Contains("BMC returned HTTP 400: Base.1.5.ActionParameterMissing [VirtualMedia.InsertMedia, TransferProtocolType] (related properties: /TransferProtocolType)"),
		},
		{
			name:           "error - failed to connect to BMC",
			virtualMediaID: "system:1",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			serviceRootStatusCode := tc.serviceRootStatusCode
			if serviceRootStatusCode == 0 {
				serviceRootStatusCode = http.StatusOK
			}

			mediaURL := tc.mediaURL
			if mediaURL == "" {
				mediaURL = mediaAttachURL
			}

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:               serviceRootStatusCode,
				systemsStatusCode:                   http.StatusOK,
				systemsBody:                         tc.systemsBody,
				systemStatusCode:                    http.StatusOK,
				systemBody:                          tc.systemBody,
				systemVirtualMediaStatusCode:        http.StatusOK,
				systemVirtualMediaBody:              tc.systemVMBody,
				systemVirtualMediaMemberStatusCode:  http.StatusOK,
				systemVirtualMediaMemberBody:        tc.systemVMMemberBody,
				managersStatusCode:                  http.StatusOK,
				managersBody:                        tc.managersBody,
				managerStatusCode:                   http.StatusOK,
				managerBody:                         tc.managerBody,
				managerVirtualMediaStatusCode:       http.StatusOK,
				managerVirtualMediaBody:             tc.managerVMBody,
				managerVirtualMediaMemberStatusCode: http.StatusOK,
				managerVirtualMediaMemberBody:       tc.managerVMMemberBody,
				extraRoutes:                         tc.extraRoutes,
				insertMedia:                         tc.insertMedia,
				ejectMedia:                          tc.ejectMedia,
				virtualMediaPatch:                   tc.virtualMediaPatch,
				systemPatch:                         tc.systemPatch,
				systemBodyAfterPatch:                tc.systemBodyAfterPatch,
			}, &gotRequests)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.AttachMedia(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.virtualMediaID, mediaURL, tc.setBootDevice)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if tc.wantRequests != nil {
				requireRequestsEqual(t, tc.wantRequests, gotRequests)
			}
		})
	}
}

func TestRedfish_AttachMedia_logsNoToken(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	mediaURL := "https://localhost/1.0/provisioning/tokens/" + token + "/seeds/default/install.iso"

	tests := []struct {
		name          string
		setBootDevice bool

		systemBody         string
		systemVMMemberBody string
		insertMedia        mockResponses
		ejectMedia         mockResponses
		systemPatch        mockResponses

		wantLog   string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name:          "media already attached",
			setBootDevice: false,

			systemBody:         mediaSystemBody,
			systemVMMemberBody: strings.ReplaceAll(mediaSystemVMSameImageInsertedBody, mediaAttachURL, mediaURL),
			insertMedia:        mockResponses{},
			ejectMedia:         mockResponses{},
			systemPatch:        mockResponses{},

			wantLog:   "Virtual media already holds the image to attach",
			assertErr: require.NoError,
		},
		{
			name:          "insert failed",
			setBootDevice: false,

			systemBody:         mediaSystemBody,
			systemVMMemberBody: mediaSystemVMFreeBody,
			insertMedia:        mockResponses{statusCodes: []int{http.StatusInternalServerError}},
			ejectMedia:         mockResponses{},
			systemPatch:        mockResponses{},

			wantLog:   "Attaching virtual media to BMC failed",
			assertErr: errassert.Contains("Failed to attach media"),
		},
		{
			name:          "setting the boot device failed",
			setBootDevice: true,

			systemBody:         mediaSystemBootDeclaredBody,
			systemVMMemberBody: mediaSystemVMFreeBody,
			insertMedia:        mockResponses{statusCodes: []int{http.StatusNoContent}},
			ejectMedia:         mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch:        mockResponses{statusCodes: []int{http.StatusInternalServerError}},

			wantLog:   "Setting the boot device of the BMC to the attached virtual media failed",
			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotRequests []mockRequest
			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:              http.StatusOK,
				systemsStatusCode:                  http.StatusOK,
				systemsBody:                        mediaSystemsBody,
				systemStatusCode:                   http.StatusOK,
				systemBody:                         tc.systemBody,
				systemVirtualMediaStatusCode:       http.StatusOK,
				systemVirtualMediaBody:             mediaSystemVMCollectionBody,
				systemVirtualMediaMemberStatusCode: http.StatusOK,
				systemVirtualMediaMemberBody:       tc.systemVMMemberBody,
				insertMedia:                        tc.insertMedia,
				ejectMedia:                         tc.ejectMedia,
				systemPatch:                        tc.systemPatch,
			}, &gotRequests)

			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			// Run test
			_, err := client.AttachMedia(ctx, provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, "system:1", mediaURL, tc.setBootDevice)

			// Assert
			tc.assertErr(t, err)
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.Contains(t, logBuf.String(), "/provisioning/tokens/[REDACTED]/seeds/default/install.iso")
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

func TestRedfish_DetachMedia(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		virtualMediaID string

		serviceRootStatusCode int

		systemsBody         string
		systemBody          string
		systemVMBody        string
		systemVMMemberBody  string
		managersBody        string
		managerBody         string
		managerVMBody       string
		managerVMMemberBody string

		extraRoutes map[string]mockRedfishRoute

		ejectMedia        mockResponses
		virtualMediaPatch mockResponses
		systemPatch       mockResponses

		systemBodyAfterPatch string

		wantRequests    []mockRequest
		wantTaskMonitor *provisioning.BMCTaskMonitor
		assertErr       require.ErrorAssertionFunc
	}{
		{
			name:           "success - system slot",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - manager slot (abstraction)",
			virtualMediaID: "manager:1",

			systemsBody:         mediaSystemsBody,
			systemBody:          mediaSystemBody,
			managersBody:        mediaManagersBody,
			managerBody:         mediaManagerBody,
			managerVMBody:       mediaManagerVMCollectionBody,
			managerVMMemberBody: mediaManagerVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			assertErr: require.NoError,
		},
		{
			name:           "success - default boot device restored",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootCdOnceBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideTarget":"None"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - default boot device restored with the current ETag after the precondition was rejected",
			virtualMediaID: "system:1",

			systemsBody:          mediaSystemsBody,
			systemBody:           withETag(mediaSystemBootCdOnceBody, `W/"1"`),
			systemBodyAfterPatch: withETag(mediaSystemBootCdOnceBody, `W/"2"`),
			systemVMBody:         mediaSystemVMCollectionBody,
			systemVMMemberBody:   mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusPreconditionFailed, http.StatusNoContent},
				bodies:      []string{mediaPreconditionFailedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideTarget":"None"}}`,
					ifMatch: `W/"1"`,
				},
				{
					method:  http.MethodPatch,
					path:    "/redfish/v1/Systems/1",
					body:    `{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideTarget":"None"}}`,
					ifMatch: `W/"2"`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - default boot device restored without the None target",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootCdOnceBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaBootNoneTargetRejectedBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideTarget":"None"}}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Disabled"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - unrelated boot device override is left alone",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootPxeOnceBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/VirtualMedia.EjectMedia",
					body:   `{}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "error - restoring the default boot device failed",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootCdOnceBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{
				statusCodes: []int{http.StatusForbidden},
				bodies:      []string{mediaBootRefusedBody},
			},

			assertErr: errassert.Contains("Failed to restore the default boot device on BMC"),
		},
		{
			name:           "success - task monitor returned",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{
				statusCodes: []int{http.StatusAccepted},
				location:    "/redfish/v1/TaskMonitor/1",
			},

			wantTaskMonitor: &provisioning.BMCTaskMonitor{
				URI: "/redfish/v1/TaskMonitor/1",
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch fallback without eject action",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedWithoutActionsBody,

			virtualMediaPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":null,"Inserted":false}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - patch fallback drops the rejected inserted property",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedWithoutActionsBody,

			virtualMediaPatch: mockResponses{
				statusCodes: []int{http.StatusBadRequest, http.StatusNoContent},
				bodies:      []string{mediaInsertedUnknownBody},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":null,"Inserted":false}`,
				},
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1",
					body:   `{"Image":null}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - vendor specific action",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedWithOEMActionsBody,
			extraRoutes: map[string]mockRedfishRoute{
				"/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.EjectVirtualMedia": {statusCode: http.StatusOK},
			},

			wantRequests: []mockRequest{
				{
					method: http.MethodPost,
					path:   "/redfish/v1/Systems/1/VirtualMedia/1/Actions/Oem/Hpe/HpeiLOVirtualMedia.EjectVirtualMedia",
					body:   `{}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "success - boot device restored although nothing is attached",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBootCdOnceBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			systemPatch: mockResponses{statusCodes: []int{http.StatusNoContent}},

			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1",
					body:   `{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideTarget":"None"}}`,
				},
			},
			assertErr: require.NoError,
		},
		{
			name:           "no-op - nothing attached",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMFreeBody,

			wantRequests: []mockRequest{},
			assertErr:    require.NoError,
		},
		{
			name:           "error - virtual media not found",
			virtualMediaID: "system:9",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			assertErr: errassert.Contains("The BMC reports no virtual media device"),
		},
		{
			name:           "error - eject action failed",
			virtualMediaID: "system:1",

			systemsBody:        mediaSystemsBody,
			systemBody:         mediaSystemBody,
			systemVMBody:       mediaSystemVMCollectionBody,
			systemVMMemberBody: mediaSystemVMInsertedBody,

			ejectMedia: mockResponses{statusCodes: []int{http.StatusInternalServerError}},

			assertErr: errassert.Contains("Failed to detach media"),
		},
		{
			name:           "error - failed to connect to BMC",
			virtualMediaID: "system:1",

			serviceRootStatusCode: http.StatusInternalServerError,

			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			serviceRootStatusCode := tc.serviceRootStatusCode
			if serviceRootStatusCode == 0 {
				serviceRootStatusCode = http.StatusOK
			}

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:               serviceRootStatusCode,
				systemsStatusCode:                   http.StatusOK,
				systemsBody:                         tc.systemsBody,
				systemStatusCode:                    http.StatusOK,
				systemBody:                          tc.systemBody,
				systemVirtualMediaStatusCode:        http.StatusOK,
				systemVirtualMediaBody:              tc.systemVMBody,
				systemVirtualMediaMemberStatusCode:  http.StatusOK,
				systemVirtualMediaMemberBody:        tc.systemVMMemberBody,
				managersStatusCode:                  http.StatusOK,
				managersBody:                        tc.managersBody,
				managerStatusCode:                   http.StatusOK,
				managerBody:                         tc.managerBody,
				managerVirtualMediaStatusCode:       http.StatusOK,
				managerVirtualMediaBody:             tc.managerVMBody,
				managerVirtualMediaMemberStatusCode: http.StatusOK,
				managerVirtualMediaMemberBody:       tc.managerVMMemberBody,
				ejectMedia:                          tc.ejectMedia,
				virtualMediaPatch:                   tc.virtualMediaPatch,
				systemPatch:                         tc.systemPatch,
				systemBodyAfterPatch:                tc.systemBodyAfterPatch,
				extraRoutes:                         tc.extraRoutes,
			}, &gotRequests)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
			taskMonitor, err := client.DetachMedia(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.virtualMediaID)

			tc.assertErr(t, err)
			require.Equal(t, tc.wantTaskMonitor, taskMonitor)

			if tc.wantRequests != nil {
				requireRequestsEqual(t, tc.wantRequests, gotRequests)
			}
		})
	}
}

func TestRedfish_DetachMedia_logsNoToken(t *testing.T) {
	t.Parallel()

	const token = "b5e2c1a4-6f0d-4c39-9a53-0f1f6f3e7a11"

	errorBody := `{"error": {"code": "Base.1.0.GeneralError", "message": "Failed for https://localhost/1.0/provisioning/tokens/` + token + `/seeds/default/install.iso"}}`

	tests := []struct {
		name string

		systemBody  string
		ejectMedia  mockResponses
		systemPatch mockResponses

		wantLog   string
		assertErr require.ErrorAssertionFunc
	}{
		{
			name: "eject failed",

			systemBody:  mediaSystemBody,
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusForbidden}, bodies: []string{errorBody}},
			systemPatch: mockResponses{},

			wantLog:   "Detaching virtual media from BMC failed",
			assertErr: errassert.Contains("Failed to detach media"),
		},
		{
			name: "restoring the boot device failed",

			systemBody:  mediaSystemBootCdOnceBody,
			ejectMedia:  mockResponses{statusCodes: []int{http.StatusNoContent}},
			systemPatch: mockResponses{statusCodes: []int{http.StatusForbidden}, bodies: []string{errorBody}},

			wantLog:   "Restoring the default boot device of the BMC after detaching virtual media failed",
			assertErr: errassert.Contains("Failed to restore the default boot device on BMC"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			var gotRequests []mockRequest
			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:              http.StatusOK,
				systemsStatusCode:                  http.StatusOK,
				systemsBody:                        mediaSystemsBody,
				systemStatusCode:                   http.StatusOK,
				systemBody:                         tc.systemBody,
				systemVirtualMediaStatusCode:       http.StatusOK,
				systemVirtualMediaBody:             mediaSystemVMCollectionBody,
				systemVirtualMediaMemberStatusCode: http.StatusOK,
				systemVirtualMediaMemberBody:       mediaSystemVMInsertedBody,
				ejectMedia:                         tc.ejectMedia,
				systemPatch:                        tc.systemPatch,
			}, &gotRequests)

			logBuf := &log.SyncBuffer{}
			ctx := logger.ContextWithTestLogger(t, logBuf, true, true)

			client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))

			// Run test
			_, err := client.DetachMedia(ctx, provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, "system:1")

			// Assert
			tc.assertErr(t, err)
			require.Contains(t, logBuf.String(), tc.wantLog)
			require.Contains(t, logBuf.String(), "/provisioning/tokens/[REDACTED]/seeds/default/install.iso")
			require.NotContains(t, logBuf.String(), token)
		})
	}
}

func withETag(body string, etag string) string {
	return strings.Replace(body, "{", `{"@odata.etag": `+strconv.Quote(etag)+",", 1)
}

func requireRequestsEqual(t *testing.T, want []mockRequest, got []mockRequest) {
	t.Helper()

	require.Len(t, got, len(want))

	for i, wantRequest := range want {
		require.Equal(t, wantRequest.method, got[i].method, "request %d", i)
		require.Equal(t, wantRequest.path, got[i].path, "request %d", i)
		require.JSONEq(t, wantRequest.body, got[i].body, "request %d", i)
		require.Equal(t, wantRequest.ifMatch, got[i].ifMatch, "request %d", i)
	}
}

const secureBootSystemBody = `{
  "@odata.id": "/redfish/v1/Systems/1",
  "Id": "1",
  "SecureBoot": { "@odata.id": "/redfish/v1/Systems/1/SecureBoot" }
}`

const secureBootBody = `{
  "@odata.id": "/redfish/v1/Systems/1/SecureBoot",
  "Id": "SecureBoot",
  "SecureBootDatabases": { "@odata.id": "/redfish/v1/Systems/1/SecureBoot/SecureBootDatabases" }
}`

func TestRedfish_ApplySecureBootCertificates(t *testing.T) {
	t.Parallel()

	// A valid certificate, which is not part of any allow list.
	notAllowListedCertPEM, _, err := incustls.GenerateMemCert(false, false)
	require.NoError(t, err)

	tests := []struct {
		name string

		serviceRootStatusCode         int
		systemsStatusCode             int
		systemsBody                   string
		systemStatusCode              int
		systemBody                    string
		secureBootStatusCode          int
		secureBootBody                string
		secureBootDatabasesStatusCode int
		secureBootDatabasesBody       string
		secureBootDatabases           map[string]mockSecureBootDatabase
		oemSecureBootDatabases        map[string]mockOEMSecureBootDatabase
		secureBootCertificates        incusosapi.InternalSecureBootCertificates
		secureBootCertificatesErr     error
		secureBootAllowList           api.BIOSSecureBoot

		wantDeletedCertPaths []string
		wantPostedCerts      map[string][]postedCertificate
		wantUploadedCerts    map[string][]mockUpload
		assertErr            require.ErrorAssertionFunc
	}{
		{
			name: "success",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("PK", "KEK", "db", "dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"PK":  newSecureBootDatabaseFixture("PK", http.StatusOK, http.StatusCreated, "1"), // PK is not touched
				"KEK": newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"),
				"db":  newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1", "2"),
				"dbx": newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "KEK/Certificates/1",
				secureBootDatabasesPathPrefix + "db/Certificates/1",
				secureBootDatabasesPathPrefix + "db/Certificates/2",
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: testSecureBootPEM("kekCert"), CertificateType: "PEM"}},
				"db": {
					{CertificateString: testSecureBootPEM("dbCert1"), CertificateType: "PEM"},
					{CertificateString: testSecureBootPEM("dbCert2"), CertificateType: "PEM"},
				},
				"dbx": {{CertificateString: testSecureBootPEM("dbxCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - databases are identified by their database ID",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootDatabaseName(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"), "KEK", "UEFI Key Exchange Key Database"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "KEK/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: testSecureBootPEM("kekCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - signatures are wiped alongside the certificates",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"dbx": withSecureBootSignatures(newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"), "dbx", http.StatusOK, "hash1", "hash2"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "dbx/Signatures/hash1",
				secureBootDatabasesPathPrefix + "dbx/Signatures/hash2",
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"dbx": {{CertificateString: testSecureBootPEM("dbxCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a signature, that is gone already, counts as wiped",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"dbx": withSecureBootSignatures(newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"), "dbx", http.StatusNotFound, "hash1", "hash2"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "dbx/Signatures/hash1",
				secureBootDatabasesPathPrefix + "dbx/Signatures/hash2",
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"dbx": {{CertificateString: testSecureBootPEM("dbxCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a database without certificates to enrol is only wiped",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK", "dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"),
				"dbx": newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"),
			},
			secureBootCertificates: incusosapi.InternalSecureBootCertificates{
				KEK: []string{testSecureBootPEM("kekCert")},
			},

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "KEK/Certificates/1",
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: testSecureBootPEM("kekCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - allow listed certificates survive the wipe",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("db"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"db": withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1", "2", "3"), "db", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftCorporationUEFICA2011)},
					"2": {pemCertificate: string(notAllowListedCertPEM)},
					"3": {pemCertificate: catalogCertificate(t, microsoftOptionROMUEFICA2023)},
				}),
			},
			secureBootCertificates: testSecureBootCertificates(),
			secureBootAllowList: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{
						microsoftCorporationUEFICA2011: true,
						microsoftOptionROMUEFICA2023:   true,
					},
				},
			},

			// The two Microsoft CAs the BIOS profile keeps survive, the option
			// ROMs of the hardware stop being trusted otherwise.
			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "db/Certificates/2",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"db": {
					{CertificateString: testSecureBootPEM("dbCert1"), CertificateType: "PEM"},
					{CertificateString: testSecureBootPEM("dbCert2"), CertificateType: "PEM"},
				},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a certificate is only kept in the database it is allow listed for",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK", "dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootCertificateContents(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"), "KEK", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftCorporationUEFICA2011)},
				}),
				"dbx": withSecureBootCertificateContents(newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"), "dbx", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftOptionROMUEFICA2023)},
				}),
			},
			secureBootCertificates: testSecureBootCertificates(),
			secureBootAllowList: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{
						microsoftCorporationUEFICA2011: true,
						microsoftOptionROMUEFICA2023:   true,
					},
				},
			},

			// The allow list names the "db" database only, so the very same
			// certificates are wiped from every other key database.
			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "KEK/Certificates/1",
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: testSecureBootPEM("kekCert"), CertificateType: "PEM"}},
				"dbx": {{CertificateString: testSecureBootPEM("dbxCert"), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a certificate is identified by its content, not by the metadata reported by the BMC",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("db"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"db": withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1"), "db", map[string]secureBootCertificateContent{
					// The serial number and the fingerprint reported by the BMC
					// are the ones of an allow listed certificate, while the
					// certificate itself is a different one.
					"1": {
						pemCertificate: string(notAllowListedCertPEM),
						serialNumber:   "6108D3C4000000000004",
						fingerprint:    "48e99b991f57fc52f76149599bff0a58c47154229b9f8d603ac40d3500248507",
					},
				}),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "db/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"db": {
					{CertificateString: testSecureBootPEM("dbCert1"), CertificateType: "PEM"},
					{CertificateString: testSecureBootPEM("dbCert2"), CertificateType: "PEM"},
				},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a certificate which can not be identified is wiped",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("db"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"db": withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1", "2"), "db", map[string]secureBootCertificateContent{
					// A BMC not reporting the certificate itself leaves no way
					// to tell whether it is allow listed, so it is wiped.
					"1": {pemCertificate: ""},
					"2": {pemCertificate: catalogCertificate(t, microsoftUEFICA2023)},
				}),
			},
			secureBootCertificates: testSecureBootCertificates(),
			secureBootAllowList: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{microsoftUEFICA2023: true},
				},
			},

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "db/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"db": {
					{CertificateString: testSecureBootPEM("dbCert1"), CertificateType: "PEM"},
					{CertificateString: testSecureBootPEM("dbCert2"), CertificateType: "PEM"},
				},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a key database, that holds the certificates of IncusOS already, is left untouched",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("db"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"db": withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1", "2"), "db", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftUEFICA2023)},
					"2": {pemCertificate: catalogCertificate(t, microsoftCorporationUEFICA2011)},
				}),
			},
			secureBootCertificates: incusosapi.InternalSecureBootCertificates{
				DB: []string{catalogCertificate(t, microsoftUEFICA2023)},
			},
			// The database holds the certificate of IncusOS plus one, that the
			// BIOS profile keeps, so there is nothing left to do for it.
			secureBootAllowList: api.BIOSSecureBoot{
				DB: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{microsoftCorporationUEFICA2011: true},
				},
			},

			assertErr: require.NoError,
		},
		{
			name: "success - only the key databases, that differ, are reinitialized",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK", "dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootCertificateContents(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"), "KEK", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftUEFICA2023)},
				}),
				"dbx": withSecureBootCertificateContents(newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"), "dbx", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftOptionROMUEFICA2023)},
				}),
			},
			secureBootCertificates: incusosapi.InternalSecureBootCertificates{
				KEK: []string{catalogCertificate(t, microsoftUEFICA2023)},
				DBX: []string{catalogCertificate(t, microsoftUEFICA2023)},
			},

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "dbx/Certificates/1",
			},
			wantPostedCerts: map[string][]postedCertificate{
				"dbx": {{CertificateString: catalogCertificate(t, microsoftUEFICA2023), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "success - a BIOS profile keeps a certificate in a database it is not enrolled in",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootCertificateContents(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"), "KEK", map[string]secureBootCertificateContent{
					"1": {pemCertificate: catalogCertificate(t, microsoftCorporationUEFICA2011)},
				}),
			},
			secureBootCertificates: incusosapi.InternalSecureBootCertificates{
				KEK: []string{catalogCertificate(t, microsoftUEFICA2023)},
			},
			secureBootAllowList: api.BIOSSecureBoot{
				KEK: api.BIOSSecureBootDatabase{
					Certificates: map[string]bool{microsoftCorporationUEFICA2011: true},
				},
			},

			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: catalogCertificate(t, microsoftUEFICA2023), CertificateType: "PEM"}},
			},
			assertErr: require.NoError,
		},
		{
			name: "error - failed to get secure boot certificates from IncusOS",

			secureBootCertificatesErr: boom.Error,

			assertErr: boom.ErrorIs,
		},
		{
			name: "error - IncusOS did not provide any certificates",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"),
			},
			secureBootCertificates: incusosapi.InternalSecureBootCertificates{PK: testSecureBootPEM("pkCert")},

			// Wiping the databases without anything to enrol would leave the
			// server without any secure boot certificates.
			assertErr: errassert.OperationNotPermittedError,
		},
		{
			name: "error - failed to connect to BMC",

			serviceRootStatusCode:  http.StatusInternalServerError,
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - no BMC systems found",

			serviceRootStatusCode:  http.StatusOK,
			systemsStatusCode:      http.StatusOK,
			systemsBody:            resetEmptySystemsBody,
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - failed to get secure boot information",

			serviceRootStatusCode:  http.StatusOK,
			systemsStatusCode:      http.StatusOK,
			systemsBody:            resetSystemsBody,
			systemStatusCode:       http.StatusOK,
			systemBody:             secureBootSystemBody,
			secureBootStatusCode:   http.StatusInternalServerError,
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - the BMC does not expose secure boot",

			serviceRootStatusCode:  http.StatusOK,
			systemsStatusCode:      http.StatusOK,
			systemsBody:            resetSystemsBody,
			systemStatusCode:       http.StatusOK,
			systemBody:             resetSystemBody,
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: errassert.OperationNotPermittedError,
		},
		{
			name: "error - failed to get secure boot databases",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusInternalServerError,
			secureBootCertificates:        testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - the BMC publishes no usable secure boot database",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("PK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"PK": newSecureBootDatabaseFixture("PK", http.StatusOK, http.StatusCreated, "1"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: errassert.Contains(secureBootDatabasesPathPrefix + "PK"),
		},
		{
			name: "error - failed to get secure boot database certificates",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": {
					statusCode:             http.StatusOK,
					body:                   secureBootDatabaseBody("KEK", "KEK", true),
					certificatesStatusCode: http.StatusInternalServerError,
					signaturesStatusCode:   http.StatusOK,
					signaturesBody:         secureBootEntriesCollectionBody("KEK", "Signatures"),
				},
			},
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - failed to get secure boot database signatures",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootSignaturesStatusCode(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"), http.StatusInternalServerError),
			},
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - failed to delete secure boot signature",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("dbx"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"dbx": withSecureBootSignatures(newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"), "dbx", http.StatusInternalServerError, "hash1", "hash2"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			// The wipe stops at the first signature it fails to delete.
			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "dbx/Signatures/hash1",
			},
			assertErr: require.Error,
		},
		{
			name: "error - failed to delete secure boot certificate",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": newSecureBootDatabaseFixture("KEK", http.StatusInternalServerError, http.StatusCreated, "1"),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantDeletedCertPaths: []string{
				secureBootDatabasesPathPrefix + "KEK/Certificates/1",
			},
			assertErr: require.Error,
		},
		{
			name: "error - secure boot database does not provide a certificate collection",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": withSecureBootDatabaseBody(newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated), secureBootDatabaseBody("KEK", "KEK", false)),
			},
			secureBootCertificates: testSecureBootCertificates(),

			assertErr: require.Error,
		},
		{
			name: "error - certificate rejected by the secure boot database",

			serviceRootStatusCode:         http.StatusOK,
			systemsStatusCode:             http.StatusOK,
			systemsBody:                   resetSystemsBody,
			systemStatusCode:              http.StatusOK,
			systemBody:                    secureBootSystemBody,
			secureBootStatusCode:          http.StatusOK,
			secureBootBody:                secureBootBody,
			secureBootDatabasesStatusCode: http.StatusOK,
			secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK"),
			secureBootDatabases: map[string]mockSecureBootDatabase{
				"KEK": newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusBadRequest),
			},
			secureBootCertificates: testSecureBootCertificates(),

			wantPostedCerts: map[string][]postedCertificate{
				"KEK": {{CertificateString: testSecureBootPEM("kekCert"), CertificateType: "PEM"}},
			},
			assertErr: require.Error,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotDeletedCertPaths []string

			gotPostedCerts := map[string][]string{}
			gotUploadedCerts := map[string][]mockUpload{}

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:         tc.serviceRootStatusCode,
				systemsStatusCode:             tc.systemsStatusCode,
				systemsBody:                   tc.systemsBody,
				systemStatusCode:              tc.systemStatusCode,
				systemBody:                    tc.systemBody,
				secureBootStatusCode:          tc.secureBootStatusCode,
				secureBootBody:                tc.secureBootBody,
				secureBootDatabasesStatusCode: tc.secureBootDatabasesStatusCode,
				secureBootDatabasesBody:       tc.secureBootDatabasesBody,
				secureBootDatabases:           tc.secureBootDatabases,
				oemSecureBootDatabases:        tc.oemSecureBootDatabases,
				gotDeletedCertPaths:           &gotDeletedCertPaths,
				gotPostedCerts:                &gotPostedCerts,
				gotUploadedCerts:              &gotUploadedCerts,
			}, nil)

			client := redfish.New(redfish.WithSecureBootCertificates(secureBootCertificatesEnvStub{
				certificates: tc.secureBootCertificates,
				err:          tc.secureBootCertificatesErr,
			}))
			enrolled, err := client.ApplySecureBootCertificates(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, tc.secureBootAllowList)

			tc.assertErr(t, err)

			if err == nil {
				wrote := len(gotDeletedCertPaths) > 0 || len(gotPostedCerts) > 0 || len(gotUploadedCerts) > 0
				require.Equal(t, wrote, enrolled, "the enrollment reports, whether it wrote to a key database")
			}

			// The order matters, a database has its hashes removed before its
			// certificates and the databases are processed KEK, DB, dbx.
			require.Equal(t, tc.wantDeletedCertPaths, gotDeletedCertPaths)

			require.Len(t, gotPostedCerts, len(tc.wantPostedCerts))

			for dbID, want := range tc.wantPostedCerts {
				require.Equal(t, want, parsePostedCertificates(t, gotPostedCerts[dbID]))
			}

			require.Len(t, gotUploadedCerts, len(tc.wantUploadedCerts))

			for dbID, want := range tc.wantUploadedCerts {
				require.Equal(t, want, gotUploadedCerts[dbID])
			}
		})
	}
}

func TestRedfish_SecureBootCertificatesApplied(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string

		database mockSecureBootDatabase
		withKEK  bool

		want bool
	}{
		{
			name: "the key database holds the certificates of IncusOS",

			database: withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1"), "db", map[string]secureBootCertificateContent{
				"1": {pemCertificate: catalogCertificate(t, microsoftUEFICA2023)},
			}),

			want: true,
		},
		{
			name: "the key database lacks the certificates of IncusOS",

			database: newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated),

			want: false,
		},
		{
			name: "the BMC does not provide a key database, IncusOS has certificates for",

			database: withSecureBootCertificateContents(newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1"), "db", map[string]secureBootCertificateContent{
				"1": {pemCertificate: catalogCertificate(t, microsoftUEFICA2023)},
			}),
			withKEK: true,

			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotDeletedCertPaths []string

			gotPostedCerts := map[string][]string{}

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode:         http.StatusOK,
				systemsStatusCode:             http.StatusOK,
				systemsBody:                   resetSystemsBody,
				systemStatusCode:              http.StatusOK,
				systemBody:                    secureBootSystemBody,
				secureBootStatusCode:          http.StatusOK,
				secureBootBody:                secureBootBody,
				secureBootDatabasesStatusCode: http.StatusOK,
				secureBootDatabasesBody:       secureBootDatabasesCollectionBody("db"),
				secureBootDatabases:           map[string]mockSecureBootDatabase{"db": tc.database},
				gotDeletedCertPaths:           &gotDeletedCertPaths,
				gotPostedCerts:                &gotPostedCerts,
			}, nil)

			certificates := incusosapi.InternalSecureBootCertificates{
				DB: []string{catalogCertificate(t, microsoftUEFICA2023)},
			}

			if tc.withKEK {
				certificates.KEK = []string{catalogCertificate(t, microsoftUEFICA2023)}
			}

			client := redfish.New(redfish.WithSecureBootCertificates(secureBootCertificatesEnvStub{certificates: certificates}))
			applied, err := client.SecureBootCertificatesApplied(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, api.BIOSSecureBoot{})
			require.NoError(t, err)

			require.Equal(t, tc.want, applied)

			// The verification only reads.
			require.Empty(t, gotDeletedCertPaths)
			require.Empty(t, gotPostedCerts)
		})
	}
}

func TestRedfish_ApplySecureBootCertificates_noCertificateSourceConfigured(t *testing.T) {
	t.Parallel()

	var gotDeletedCertPaths []string

	gotPostedCerts := map[string][]string{}

	svr := newMockRedfishServer(t, mockRedfishServer{
		serviceRootStatusCode:         http.StatusOK,
		systemsStatusCode:             http.StatusOK,
		systemsBody:                   resetSystemsBody,
		systemStatusCode:              http.StatusOK,
		systemBody:                    secureBootSystemBody,
		secureBootStatusCode:          http.StatusOK,
		secureBootBody:                secureBootBody,
		secureBootDatabasesStatusCode: http.StatusOK,
		secureBootDatabasesBody:       secureBootDatabasesCollectionBody("KEK", "db", "dbx"),
		secureBootDatabases: map[string]mockSecureBootDatabase{
			"KEK": newSecureBootDatabaseFixture("KEK", http.StatusOK, http.StatusCreated, "1"),
			"db":  newSecureBootDatabaseFixture("db", http.StatusOK, http.StatusCreated, "1"),
			"dbx": newSecureBootDatabaseFixture("dbx", http.StatusOK, http.StatusCreated, "1"),
		},
		gotDeletedCertPaths: &gotDeletedCertPaths,
		gotPostedCerts:      &gotPostedCerts,
	}, nil)

	client := redfish.New(redfish.WithRequestRetryDelay(time.Millisecond))
	_, err := client.ApplySecureBootCertificates(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}}, api.BIOSSecureBoot{})

	errassert.OperationNotPermittedError(t, err)

	// The secure boot databases must be left untouched.
	require.Empty(t, gotDeletedCertPaths)
	require.Empty(t, gotPostedCerts)
}

// secureBootCertificatesEnvStub provides the secure boot certificates, which
// are otherwise fetched from the internal API of IncusOS.
type secureBootCertificatesEnvStub struct {
	certificates incusosapi.InternalSecureBootCertificates
	err          error
}

func (s secureBootCertificatesEnvStub) GetSecureBootCertificates(_ context.Context) (incusosapi.InternalSecureBootCertificates, error) {
	return s.certificates, s.err
}

func testSecureBootCertificates() incusosapi.InternalSecureBootCertificates {
	return incusosapi.InternalSecureBootCertificates{
		PK:  testSecureBootPEM("pkCert"),
		KEK: []string{testSecureBootPEM("kekCert")},
		DB:  []string{testSecureBootPEM("dbCert1"), testSecureBootPEM("dbCert2")},
		DBX: []string{testSecureBootPEM("dbxCert")},
	}
}

func testSecureBootPEM(der string) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte(der)}))
}

func secureBootDatabasesCollectionBody(dbIDs ...string) string {
	members := make([]string, 0, len(dbIDs))
	for _, dbID := range dbIDs {
		members = append(members, fmt.Sprintf(`{"@odata.id": %q}`, secureBootDatabasesPathPrefix+dbID))
	}

	return fmt.Sprintf(`{"Members@odata.count": %d, "Members": [%s]}`, len(members), strings.Join(members, ","))
}

func secureBootDatabaseBody(dbID string, name string, withCertificatesLink bool) string {
	links := fmt.Sprintf(`, "Signatures": {"@odata.id": %q}`, secureBootDatabasesPathPrefix+dbID+"/Signatures")
	if withCertificatesLink {
		links = fmt.Sprintf(`, "Certificates": {"@odata.id": %q}`, secureBootDatabasesPathPrefix+dbID+"/Certificates") + links
	}

	return fmt.Sprintf(`{"@odata.id": %q, "Id": %q, "Name": %q, "DatabaseId": %q%s}`,
		secureBootDatabasesPathPrefix+dbID, dbID, name, dbID, links)
}

func secureBootEntriesCollectionBody(dbID string, collection string, entryIDs ...string) string {
	members := make([]string, 0, len(entryIDs))
	for _, entryID := range entryIDs {
		members = append(members, fmt.Sprintf(`{"@odata.id": %q}`, secureBootDatabasesPathPrefix+dbID+"/"+collection+"/"+entryID))
	}

	return fmt.Sprintf(`{"Members@odata.count": %d, "Members": [%s]}`, len(members), strings.Join(members, ","))
}

func secureBootEntryBody(dbID string, collection string, entryID string) string {
	return fmt.Sprintf(`{"@odata.id": %q, "Id": %q}`, secureBootDatabasesPathPrefix+dbID+"/"+collection+"/"+entryID, entryID)
}

func newSecureBootEntryFixtures(dbID string, collection string, deleteStatusCode int, entryIDs ...string) map[string]mockCertificate {
	entries := make(map[string]mockCertificate, len(entryIDs))
	for _, entryID := range entryIDs {
		entries[entryID] = mockCertificate{
			statusCode:       http.StatusOK,
			body:             secureBootEntryBody(dbID, collection, entryID),
			deleteStatusCode: deleteStatusCode,
		}
	}

	return entries
}

func newSecureBootDatabaseFixture(dbID string, certDeleteStatusCode, postStatusCode int, certIDs ...string) mockSecureBootDatabase {
	return mockSecureBootDatabase{
		statusCode:                 http.StatusOK,
		body:                       secureBootDatabaseBody(dbID, dbID, true),
		certificatesStatusCode:     http.StatusOK,
		certificatesBody:           secureBootEntriesCollectionBody(dbID, "Certificates", certIDs...),
		certificatesPostStatusCode: postStatusCode,
		certificates:               newSecureBootEntryFixtures(dbID, "Certificates", certDeleteStatusCode, certIDs...),
		signaturesStatusCode:       http.StatusOK,
		signaturesBody:             secureBootEntriesCollectionBody(dbID, "Signatures"),
	}
}

func withSecureBootDatabaseBody(db mockSecureBootDatabase, body string) mockSecureBootDatabase {
	db.body = body

	return db
}

func withSecureBootDatabaseName(db mockSecureBootDatabase, dbID string, name string) mockSecureBootDatabase {
	db.body = secureBootDatabaseBody(dbID, name, true)

	return db
}

func withSecureBootSignaturesStatusCode(db mockSecureBootDatabase, statusCode int) mockSecureBootDatabase {
	db.signaturesStatusCode = statusCode
	db.signaturesBody = ""

	return db
}

func withSecureBootSignatures(db mockSecureBootDatabase, dbID string, deleteStatusCode int, signatureIDs ...string) mockSecureBootDatabase {
	db.signaturesBody = secureBootEntriesCollectionBody(dbID, "Signatures", signatureIDs...)
	db.signatures = newSecureBootEntryFixtures(dbID, "Signatures", deleteStatusCode, signatureIDs...)

	return db
}

type postedCertificate struct {
	CertificateString string
	CertificateType   string
}

// parsePostedCertificates decodes the certificates posted to a secure boot
// database. Unknown properties are rejected, a BMC turns down a request
// carrying any property beyond the ones which make up a new certificate.
func parsePostedCertificates(t *testing.T, raw []string) []postedCertificate {
	t.Helper()

	certs := make([]postedCertificate, 0, len(raw))
	for _, body := range raw {
		var cert postedCertificate

		decoder := json.NewDecoder(strings.NewReader(body))
		decoder.DisallowUnknownFields()

		require.NoError(t, decoder.Decode(&cert), "unexpected properties in posted certificate %s", body)

		certs = append(certs, cert)
	}

	return certs
}

// secureBootCertificateContent is what a BMC reports about a certificate
// enrolled in one of its key databases.
type secureBootCertificateContent struct {
	pemCertificate string
	serialNumber   string
	fingerprint    string
}

// withSecureBootCertificateContents makes the mock BMC report the given content
// for the certificates enrolled in a key database, keyed by certificate ID.
func withSecureBootCertificateContents(db mockSecureBootDatabase, dbID string, contents map[string]secureBootCertificateContent) mockSecureBootDatabase {
	for certID, content := range contents {
		cert := db.certificates[certID]
		cert.body = secureBootCertificateBody(dbID, certID, content)
		db.certificates[certID] = cert
	}

	return db
}

func secureBootCertificateBody(dbID string, certID string, content secureBootCertificateContent) string {
	return fmt.Sprintf(`{"@odata.id": %q, "Id": %q, "CertificateType": "PEM", "CertificateString": %q, "SerialNumber": %q, "Fingerprint": %q, "FingerprintHashAlgorithm": "SHA256"}`,
		secureBootDatabasesPathPrefix+dbID+"/Certificates/"+certID, certID, content.pemCertificate, content.serialNumber, content.fingerprint)
}

// The fingerprints of the shipped certificates, as a BIOS profile names them to
// keep them across the wipe of a key database.
const (
	microsoftCorporationUEFICA2011 = "48e99b991f57fc52f76149599bff0a58c47154229b9f8d603ac40d3500248507"
	microsoftUEFICA2023            = "f6124e34125bee3fe6d79a574eaa7b91c0e7bd9d929c1a321178efd611dad901"
	microsoftOptionROMUEFICA2023   = "e5be3e64c6e66a281457ecdece0d6d0787577aad2a3a0144262c10c14ba8d8f1"
)

func catalogCertificate(t *testing.T, fingerprint string) string {
	t.Helper()

	catalog, err := securebootcerts.New()
	require.NoError(t, err)

	certificates, unknown := catalog.CertificatesByFingerprint([]string{fingerprint})
	require.Empty(t, unknown, "The certificate %q has to be shipped in the catalog", fingerprint)
	require.Len(t, certificates, 1)

	return certificates[0]
}

func TestRedfish_EnableSecureBoot(t *testing.T) {
	t.Parallel()

	secureBootBodyWithEnable := func(enabled bool) string {
		return fmt.Sprintf(`{
  "@odata.id": "/redfish/v1/Systems/1/SecureBoot",
  "Id": "SecureBoot",
  "SecureBootEnable": %t,
  "SecureBootMode": "SetupMode"
}`, enabled)
	}

	tests := []struct {
		name string

		secureBootEnable bool

		wantEnabled  bool
		wantRequests []mockRequest
	}{
		{
			// Secure boot is switched on only once the certificates are
			// enrolled, since a server in the setup mode has nothing to enforce.
			name: "success - secure boot is switched on",

			secureBootEnable: false,

			wantEnabled: true,
			wantRequests: []mockRequest{
				{
					method: http.MethodPatch,
					path:   "/redfish/v1/Systems/1/SecureBoot",
					body:   `{"SecureBootEnable": true}`,
				},
			},
		},
		{
			name: "success - secure boot is on already",

			secureBootEnable: true,

			wantEnabled:  false,
			wantRequests: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotRequests []mockRequest

			svr := newMockRedfishServer(t, mockRedfishServer{
				serviceRootStatusCode: http.StatusOK,
				systemsStatusCode:     http.StatusOK,
				systemsBody:           resetSystemsBody,
				systemStatusCode:      http.StatusOK,
				systemBody:            secureBootSystemBody,
				secureBootStatusCode:  http.StatusOK,
				secureBootBody:        secureBootBodyWithEnable(tc.secureBootEnable),
			}, &gotRequests)

			client := redfish.New()

			enabled, err := client.EnableSecureBoot(t.Context(), provisioning.Server{BMCConfig: api.BMCConfig{Endpoint: svr.URL}})

			require.NoError(t, err)
			require.Equal(t, tc.wantEnabled, enabled)

			require.Len(t, gotRequests, len(tc.wantRequests))

			for i, want := range tc.wantRequests {
				require.Equal(t, want.method, gotRequests[i].method, "request %d", i)
				require.Equal(t, want.path, gotRequests[i].path, "request %d", i)
				require.JSONEq(t, want.body, gotRequests[i].body, "request %d, only the one writable property may be sent", i)
			}
		})
	}
}
