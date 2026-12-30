package inventory

import (
	"bytes"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func TestTemplateResourceTree(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		aggregates []api.InventoryAggregate

		want string
	}{
		{
			name: "network address sets grouped by project",
			aggregates: []api.InventoryAggregate{
				{
					Cluster: "one",
					NetworkAddressSets: []api.NetworkAddressSet{
						{ProjectName: "default", Name: "db"},
						{ProjectName: "default", Name: "web"},
						{ProjectName: "tenant", Name: "web"},
					},
				},
			},

			want: `Resource Tree:

- Cluster Name: one

  Network Address Sets:
    default:
      - db
      - web
    tenant:
      - web
`,
		},
		{
			name: "network forwards grouped by project and network",
			aggregates: []api.InventoryAggregate{
				{
					Cluster: "one",
					NetworkForwards: []api.NetworkForward{
						{ProjectName: "default", NetworkName: "ovn0", Name: "10.0.0.1"},
						{ProjectName: "default", NetworkName: "ovn0", Name: "10.0.0.2"},
						{ProjectName: "default", NetworkName: "ovn1", Name: "10.0.0.1"},
						{ProjectName: "tenant", NetworkName: "ovn1", Name: "10.0.0.1"},
					},
				},
			},

			want: `Resource Tree:

- Cluster Name: one

  Network Forwards:
    default:
      ovn0:
        - 10.0.0.1
        - 10.0.0.2
      ovn1:
        - 10.0.0.1
    tenant:
      ovn1:
        - 10.0.0.1
`,
		},
		{
			name: "network load balancers grouped by project and network",
			aggregates: []api.InventoryAggregate{
				{
					Cluster: "one",
					NetworkLoadBalancers: []api.NetworkLoadBalancer{
						{ProjectName: "default", NetworkName: "ovn0", Name: "10.0.0.1"},
						{ProjectName: "default", NetworkName: "ovn0", Name: "10.0.0.2"},
						{ProjectName: "default", NetworkName: "ovn1", Name: "10.0.0.1"},
						{ProjectName: "tenant", NetworkName: "ovn1", Name: "10.0.0.1"},
					},
				},
			},

			want: `Resource Tree:

- Cluster Name: one

  Network Load Balancers:
    default:
      ovn0:
        - 10.0.0.1
        - 10.0.0.2
      ovn1:
        - 10.0.0.1
    tenant:
      ovn1:
        - 10.0.0.1
`,
		},
		{
			name: "network peers grouped by project and network",
			aggregates: []api.InventoryAggregate{
				{
					Cluster: "one",
					NetworkPeers: []api.NetworkPeer{
						{ProjectName: "default", NetworkName: "ovn0", Name: "peer1"},
						{ProjectName: "default", NetworkName: "ovn0", Name: "peer2"},
						{ProjectName: "default", NetworkName: "ovn1", Name: "peer1"},
						{ProjectName: "tenant", NetworkName: "ovn1", Name: "peer1"},
					},
				},
			},

			want: `Resource Tree:

- Cluster Name: one

  Network Peers:
    default:
      ovn0:
        - peer1
        - peer2
      ovn1:
        - peer1
    tenant:
      ovn1:
        - peer1
`,
		},
		{
			name: "no network address sets",
			aggregates: []api.InventoryAggregate{
				{
					Cluster:            "one",
					NetworkAddressSets: nil,
				},
			},

			want: `Resource Tree:

- Cluster Name: one
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			tmpl, err := template.New("").Parse(templateResourceTree)
			require.NoError(t, err)

			var got bytes.Buffer

			// Run test
			err = tmpl.Execute(&got, tc.aggregates)

			// Assert
			require.NoError(t, err)
			require.Equal(t, tc.want, got.String())
		})
	}
}
