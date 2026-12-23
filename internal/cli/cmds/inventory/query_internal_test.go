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
