import { useQuery } from "@tanstack/react-query";
import { fetchSystemCluster, updateSystemCluster } from "api/settings";
import QueryError from "components/QueryError";
import SystemClusterForm from "components/SystemClusterForm";
import { useNotification } from "context/notificationContext";
import { SystemCluster } from "types/settings";
import { errorMessage } from "util/response";

const SystemClusterConfiguration = () => {
  const { notify } = useNotification();

  const {
    data: result = undefined,
    error,
    isLoading,
    refetch,
  } = useQuery({
    queryKey: ["system_cluster"],
    queryFn: () => fetchSystemCluster(),
  });

  const onSubmit = (cluster: SystemCluster) => {
    return (
      updateSystemCluster(JSON.stringify(cluster, null, 2), result?.etag ?? "")
        .then((response) => {
          if (response.error_code == 0) {
            notify.success(`Cluster configuration updated`);
            return;
          }
          notify.error(errorMessage(response));
        })
        .catch((e) => {
          notify.error(`Error during cluster configuration update: ${e}`);
        })
        // The ETag changes with every update, after a refused one the current config is shown.
        .finally(() => refetch())
    );
  };

  if (isLoading) {
    return <div>Loading...</div>;
  }

  if (error) {
    return <QueryError error={error} label="the cluster configuration" />;
  }

  return <SystemClusterForm cluster={result?.data} onSubmit={onSubmit} />;
};

export default SystemClusterConfiguration;
