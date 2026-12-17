import { useQuery } from "@tanstack/react-query";
import { fetchOCClusterTokens } from "api/oc_cluster";
import DataTable from "components/DataTable";
import OCClusterIssueTokenBtn from "components/OCClusterIssueTokenBtn";
import OCClusterTokenActions from "components/OCClusterTokenActions";
import QueryError from "components/QueryError";
import { formatDateTime } from "util/date";

const OCClusterTokens = () => {
  const {
    data: tokens = [],
    error,
    isLoading,
  } = useQuery({
    queryKey: ["oc_cluster_tokens"],
    queryFn: fetchOCClusterTokens,
  });

  const headers = ["Member name", "Expires at", "Actions"];
  const rows = tokens.map((token) => ({
    cols: [
      { content: token.server_name, sortKey: token.server_name },
      {
        content: formatDateTime(token.expiration_date),
        sortKey: token.expiration_date,
      },
      { content: <OCClusterTokenActions token={token} /> },
    ],
  }));

  if (isLoading) {
    return <div>Loading join tokens...</div>;
  }

  if (error) {
    return <QueryError error={error} label="the join tokens" />;
  }

  return (
    <>
      <div className="mb-3">
        <OCClusterIssueTokenBtn />
      </div>
      <DataTable id="oc_cluster_tokens" headers={headers} rows={rows} />
    </>
  );
};

export default OCClusterTokens;
