import { useQuery } from "@tanstack/react-query";
import { Badge, Button, Container } from "react-bootstrap";
import { Link, useNavigate, useSearchParams } from "react-router";
import { fetchServers } from "api/server";
import ExtendedDataTable from "components/ExtendedDataTable";
import InventorySearchBox from "components/InventorySearchBox";
import ServerActions from "components/ServerActions";
import ServerStatus from "components/ServerStatus";
import type { Server } from "types/server";
import type { DataTableHeader } from "util/dataTable";
import type { ServerTypeKey } from "util/server";
import { primaryApplicationVersion, ServerTypeString } from "util/server";
import { BsLink45Deg } from "react-icons/bs";

const Server = () => {
  const refetchInterval = 10000; // 10 seconds
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const filter = searchParams.get("filter");

  const sortData = (a: Server, b: Server) => {
    return a.cluster.localeCompare(b.cluster) || a.name.localeCompare(b.name);
  };

  const {
    data: servers = [],
    error,
    isLoading,
  } = useQuery({
    queryKey: ["servers", filter],
    queryFn: () => fetchServers(filter || ""),
    select: (items) => [...items].sort(sortData),
    retry: false,
    refetchInterval: refetchInterval,
  });

  const headers: DataTableHeader[] = [
    { name: "Name", width: 220 },
    {
      name: "Description / Properties",
      optional: true,
      priority: 3,
      width: 250,
    },
    { name: "Cluster", optional: true, priority: 5, width: 150 },
    { name: "OS version", optional: true, priority: 2, width: 130 },
    { name: "Type", optional: true, priority: 4, width: 120 },
    { name: "Application version", optional: true, priority: 1, width: 170 },
    { name: "Status", width: 140 },
    { name: "Actions", width: 230 },
  ];
  const rows = servers.map((item) => {
    const osVersion = item.version_data?.os?.version ?? "";
    const applicationVersion = primaryApplicationVersion(item);

    return {
      cols: [
        {
          content: [
            <Link
              to={`/ui/provisioning/servers/${item.name}`}
              className="data-table-link"
              title="Server details"
            >
              {item.name}
            </Link>,
            <Link
              to={item.public_connection_url || item.connection_url}
              target="_blank"
              className="data-table-link"
              title="Open the public connection URL of the server"
            >
              <BsLink45Deg color="grey" size={25} />
            </Link>,
          ],
          sortKey: item.name,
        },
        {
          content: (
            <>
              {item.description}
              <br />
              {item.properties &&
                Object.entries(item.properties).map(([key, value]) => [
                  <Badge bg="primary">
                    {key}:{value}
                  </Badge>,
                  <span> </span>,
                ])}
            </>
          ),
        },
        {
          content: (
            <>
              {item.cluster && [
                <Link
                  to={`/ui/provisioning/clusters/${item.cluster}`}
                  className="data-table-link"
                  title="Server details"
                >
                  {item.cluster}
                </Link>,
              ]}
            </>
          ),
          sortKey: item.cluster,
        },
        {
          content: osVersion,
          sortKey: osVersion,
        },
        {
          content: ServerTypeString[item.server_type as ServerTypeKey],
          sortKey: item.server_type,
        },
        {
          content: applicationVersion,
          sortKey: applicationVersion,
        },
        {
          content: <ServerStatus server={item} />,
          sortKey: item.server_status,
        },
        {
          content: <ServerActions server={item} />,
        },
      ],
    };
  });

  return (
    <>
      <Container className="d-flex justify-content-center">
        <InventorySearchBox />
      </Container>
      <div className="d-flex flex-column">
        <div className="mx-2 mx-md-4">
          <div className="row">
            <div className="col-12">
              <Button
                variant="success"
                className="float-end"
                onClick={() =>
                  navigate("/ui/provisioning/servers/pre-register")
                }
              >
                Pre register
              </Button>
            </div>
          </div>
        </div>
        <div className="flex-grow-1">
          <ExtendedDataTable
            id="servers"
            headers={headers}
            rows={rows}
            isLoading={isLoading}
            error={error}
          />
        </div>
      </div>
    </>
  );
};

export default Server;
