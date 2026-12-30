package inventory

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"text/template"

	"github.com/spf13/cobra"

	"github.com/FuturFusion/operations-center/internal/cli/validate"
	"github.com/FuturFusion/operations-center/internal/client"
	"github.com/FuturFusion/operations-center/shared/api"
)

//go:embed templates/resource_tree.gotmpl
var templateResourceTree string

//go:embed templates/cluster_names.gotmpl
var templateClusterNames string

var embeddedTemplates = map[string]*string{
	"cluster_names": new(templateClusterNames),
	"resource_tree": new(templateResourceTree),
}

type CmdQuery struct {
	OCClient *client.OperationsCenterClient

	flagFilterKinds              []string
	flagFilterCluster            []string
	flagFilterServer             []string
	flagFilterServerIncludeNull  bool
	flagFilterProject            []string
	flagFilterProjectIncludeNull bool
	flagFilterParent             []string
	flagFilterParentIncludeNull  bool
	flagFilterExpression         string
	flagNoFilter                 bool

	flagOutputTemplate string
}

func (c *CmdQuery) Command() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Use = "query"
	cmd.Short = "Search the inventory across all kinds"
	cmd.Long = `Description:
  Search the inventory across all kinds

  Searches the resources of all kinds at once and groups them by cluster. The
  command needs at least one filter flag or --no-filter, because a query
  without a filter can cause a high load.

  The kinds are image, instance, network, network_acl, network_address_set,
  network_forward, network_integration, network_load_balancer, network_peer,
  network_zone, profile, project, storage_bucket, storage_pool and
  storage_volume.

  The parent is the network of a network forward, load balancer or peer, and
  the storage pool of a storage bucket or volume.

  The output is rendered with a Go template. The built-in templates are
  :resource_tree and :cluster_names.
`
	cmd.Example = `  operations-center inventory query --cluster cluster1 --kind instance --kind network
  operations-center inventory query --kind storage_volume --parent default --template :cluster_names`

	cmd.RunE = c.Run

	cmd.Flags().StringSliceVar(&c.flagFilterKinds, "kind", nil, "Show only resources of this kind. Can be repeated")
	cmd.Flags().StringSliceVar(&c.flagFilterCluster, "cluster", nil, "Show only resources of this cluster. Can be repeated")
	cmd.Flags().StringSliceVar(&c.flagFilterServer, "server", nil, "Show only resources of this server. Can be repeated")
	cmd.Flags().BoolVar(&c.flagFilterServerIncludeNull, "server-include-empty", false, "Also show resources without a server")
	cmd.Flags().StringSliceVar(&c.flagFilterProject, "project", nil, "Show only resources of this project. Can be repeated")
	cmd.Flags().BoolVar(&c.flagFilterProjectIncludeNull, "project-include-empty", false, "Also show resources without a project")
	cmd.Flags().StringSliceVar(&c.flagFilterParent, "parent", nil, "Show only resources with this parent. Can be repeated")
	cmd.Flags().BoolVar(&c.flagFilterParentIncludeNull, "parent-include-empty", false, "Also show resources without a parent")
	cmd.Flags().StringVar(&c.flagFilterExpression, "filter", "", "Filter expression")
	cmd.Flags().BoolVar(&c.flagNoFilter, "no-filter", false, "Allow a query without any filter. This can return a very large result")

	cmd.Flags().StringVar(&c.flagOutputTemplate, "template", ":resource_tree", `Go template file, or the name of a built-in template with the prefix ":"`)

	cmd.Args = cobra.NoArgs
	cmd.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Usage() }

	return cmd
}

func (c *CmdQuery) Run(cmd *cobra.Command, args []string) error {
	// Quick checks.
	exit, err := validate.Args(cmd, args, 0, 0)
	if exit {
		return err
	}

	if len(c.flagFilterKinds) == 0 &&
		len(c.flagFilterCluster) == 0 &&
		len(c.flagFilterProject) == 0 &&
		len(c.flagFilterServer) == 0 &&
		len(c.flagFilterParent) == 0 &&
		c.flagFilterExpression == "" &&
		!c.flagNoFilter {
		return fmt.Errorf("Using query without filter might cause serious load and produce huge responses. Please use some filters or provide --no-filter flag.")
	}

	var tmpl *template.Template
	name, ok := strings.CutPrefix(c.flagOutputTemplate, ":")
	if ok {
		tmplBody, ok := embeddedTemplates[name]
		if !ok {
			return fmt.Errorf("%q is not a valid embedded template", name)
		}

		tmpl, err = template.New("").Parse(*tmplBody)
	} else {
		tmpl, err = template.ParseFiles(c.flagOutputTemplate)
	}

	if err != nil {
		return err
	}

	var filter api.InventoryAggregateFilter

	filter.Kinds = c.flagFilterKinds

	filter.Clusters = c.flagFilterCluster

	filter.Servers = c.flagFilterServer

	if c.flagFilterServerIncludeNull {
		filter.ServerIncludeNull = true
	}

	filter.Projects = c.flagFilterProject

	if c.flagFilterProjectIncludeNull {
		filter.ProjectIncludeNull = true
	}

	filter.Parents = c.flagFilterParent

	if c.flagFilterParentIncludeNull {
		filter.ParentIncludeNull = true
	}

	if c.flagFilterExpression != "" {
		filter.Expression = new(c.flagFilterExpression)
	}

	inventoryAggregates, err := c.OCClient.GetWithFilterInventoryAggregates(cmd.Context(), filter)
	if err != nil {
		return err
	}

	err = tmpl.Execute(os.Stdout, inventoryAggregates)
	if err != nil {
		return err
	}

	return nil
}
