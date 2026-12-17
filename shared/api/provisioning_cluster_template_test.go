package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FuturFusion/operations-center/shared/api"
)

func TestClusterTemplatePut_Redacted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		template api.ClusterTemplatePut

		want api.ClusterTemplatePut
	}{
		{
			name: "templates and defaults set",
			template: api.ClusterTemplatePut{
				Description:               "description",
				ServiceConfigTemplate:     "tailscale:\n  auth_key: secret",
				ApplicationConfigTemplate: "config: @KEY@",
				Variables: api.ClusterTemplateVariables{
					"KEY":   {Description: "key", DefaultValue: "secret"},
					"EMPTY": {Description: "empty", DefaultValue: ""},
				},
			},

			want: api.ClusterTemplatePut{
				Description:               "description",
				ServiceConfigTemplate:     api.Redacted,
				ApplicationConfigTemplate: api.Redacted,
				Variables: api.ClusterTemplateVariables{
					"KEY":   {Description: "key", DefaultValue: api.Redacted},
					"EMPTY": {Description: "empty", DefaultValue: ""},
				},
			},
		},
		{
			name: "empty",
			template: api.ClusterTemplatePut{
				Description: "description",
			},

			want: api.ClusterTemplatePut{
				Description: "description",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got := tc.template.Redacted()

			// Assert
			require.Equal(t, tc.want, got, "Only the templates and the default values are replaced")
		})
	}
}

func TestClusterTemplatePut_Redacted_keepsOriginal(t *testing.T) {
	t.Parallel()

	// Setup
	template := api.ClusterTemplatePut{
		Variables: api.ClusterTemplateVariables{
			"KEY": {DefaultValue: "secret"},
		},
	}

	// Run test
	_ = template.Redacted()

	// Assert
	require.Equal(t, "secret", template.Variables["KEY"].DefaultValue, "The original keeps its secrets")
}
