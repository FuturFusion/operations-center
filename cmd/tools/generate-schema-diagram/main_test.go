package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRender(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		erd  string

		assertErr require.ErrorAssertionFunc
		want      string
	}{
		{
			name: "success",
			erd: `erDiagram
    updates {
        INTEGER id PK 
         url 
         status UK 
    }

    updates }o--|| cluster_members : "member_id"
    servers }o--o| clusters : "cluster_id"
`,

			assertErr: require.NoError,
			want: preamble + "```{mermaid}\n:zoom:\n" + `erDiagram
    direction LR
    updates {
        INTEGER id PK
        ANY url
        ANY status UK
    }

    updates }o--|| cluster_members : "member_id"
    servers }o--o| clusters : "cluster_id"
` + "```\n",
		},
		{
			name: "error - empty output",
			erd:  "",

			assertErr: require.Error,
			want:      "",
		},
		{
			name: "error - no tables",
			erd:  "erDiagram\n",

			assertErr: require.Error,
			want:      "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, err := render(tc.erd)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got, "the diagram should be a valid Mermaid directive")
		})
	}
}

func TestInventoryTables(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string

		assertErr require.ErrorAssertionFunc
		want      []string
	}{
		{
			name:   "success",
			config: "network:\n  project-source: direct\nimage:\n  plural: pictures\n",

			assertErr: require.NoError,
			want:      []string{"networks", "pictures"},
		},
		{
			name:   "error - invalid YAML",
			config: "[",

			assertErr: require.Error,
			want:      nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, err := inventoryTables([]byte(tc.config))

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSplitTables(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		tables    []string
		inventory []string

		assertErr     require.ErrorAssertionFunc
		wantInventory []string
		wantGeneral   []string
	}{
		{
			name:      "success",
			tables:    []string{"channels", "clusters", "images", "servers"},
			inventory: []string{"images"},

			assertErr:     require.NoError,
			wantInventory: []string{"clusters", "servers", "images"},
			wantGeneral:   []string{"channels", "clusters", "servers"},
		},
		{
			name:      "error - inventory table does not exist",
			tables:    []string{"clusters", "servers"},
			inventory: []string{"images"},

			assertErr:     require.Error,
			wantInventory: nil,
			wantGeneral:   nil,
		},
		{
			name:      "error - shared table does not exist",
			tables:    []string{"clusters", "images"},
			inventory: []string{"images"},

			assertErr:     require.Error,
			wantInventory: nil,
			wantGeneral:   nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			gotInventory, gotGeneral, err := splitTables(tc.tables, tc.inventory)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.wantInventory, gotInventory)
			require.Equal(t, tc.wantGeneral, gotGeneral)
		})
	}
}

func TestCreateDatabase(t *testing.T) {
	t.Parallel()

	// Setup
	dir := filepath.Join(t.TempDir(), "database")
	require.NoError(t, os.Mkdir(dir, 0o700))

	// Run test
	tables, err := createDatabase(t.Context(), dir)

	// Assert
	require.NoError(t, err)
	require.Subset(t, tables, []string{"clusters", "servers", "images", "channels"})
	require.NotContains(t, tables, "schema")
	require.NotContains(t, tables, "patches")
	require.NotContains(t, tables, "sqlite_sequence")
	require.NotContains(t, tables, "resources", "a view is not a table")
}
