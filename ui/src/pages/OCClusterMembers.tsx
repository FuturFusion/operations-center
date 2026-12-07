import { FC } from "react";
import { Badge } from "react-bootstrap";
import { useQuery } from "@tanstack/react-query";
import { fetchOCClusterMembers } from "api/oc_cluster";
import ActionGroup from "components/ActionGroup";
import DataTable from "components/DataTable";
import OCClusterMoveFilesBtn from "components/OCClusterMoveFilesBtn";
import OCClusterRemoveMemberBtn from "components/OCClusterRemoveMemberBtn";
import QueryError from "components/QueryError";
import { formatDateTime } from "util/date";

interface Props {
  // Cluster address of the member serving the UI. Its name might not be known.
  localAddress: string;
}

const OCClusterMembers: FC<Props> = ({ localAddress }) => {
  const {
    data: members = [],
    error,
    isLoading,
  } = useQuery({
    queryKey: ["oc_cluster_members"],
    queryFn: fetchOCClusterMembers,
    refetchInterval: 10000,
  });

  const headers = [
    "Name",
    "Address",
    "Role",
    "Status",
    "Last heartbeat",
    "File sets",
    "Actions",
  ];

  const rows = members.map((member) => {
    const roles = member.roles.join(", ");
    const status = member.offline ? "Offline" : "Online";

    return {
      cols: [
        {
          content: (
            <>
              {member.name}{" "}
              {member.address === localAddress && (
                <Badge bg="secondary" title="Member serving this page">
                  this member
                </Badge>
              )}
            </>
          ),
          sortKey: member.name,
        },
        {
          content: member.address,
          sortKey: member.address,
        },
        {
          content: (
            <>
              {roles} {member.leader && <Badge bg="primary">leader</Badge>}
            </>
          ),
          sortKey: `${member.leader ? 0 : 1} ${roles}`,
        },
        {
          content: (
            <span className={member.offline ? "text-danger" : ""}>
              {status}
            </span>
          ),
          sortKey: status,
        },
        {
          content: formatDateTime(member.last_heartbeat),
          sortKey: member.last_heartbeat,
        },
        {
          content: member.file_sets,
          sortKey: member.file_sets,
        },
        {
          content: (
            <ActionGroup
              groups={[
                [
                  <OCClusterMoveFilesBtn member={member} members={members} />,
                  <OCClusterRemoveMemberBtn
                    member={member}
                    isLocal={member.address === localAddress}
                  />,
                ],
              ]}
            />
          ),
        },
      ],
    };
  });

  if (isLoading) {
    return <div>Loading cluster members...</div>;
  }

  if (error) {
    return <QueryError error={error} label="the cluster members" />;
  }

  return <DataTable id="oc_cluster_members" headers={headers} rows={rows} />;
};

export default OCClusterMembers;
