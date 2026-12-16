import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "react-router";
import { fetchSettings } from "api/server";
import Breadcrumbs from "components/Breadcrumbs";
import QueryError from "components/QueryError";
import SystemClusterConfiguration from "components/SystemClusterConfiguration";
import TabView from "components/TabView";
import OCClusterMembers from "pages/OCClusterMembers";
import OCClusterTokens from "pages/OCClusterTokens";

// OCCluster manages the cluster of Operations Center itself.
const OCCluster = () => {
  const navigate = useNavigate();
  const { activeTab } = useParams<{ activeTab: string }>();

  const {
    data: settings,
    error,
    isLoading,
  } = useQuery({
    queryKey: ["settings"],
    queryFn: fetchSettings,
  });

  if (isLoading) {
    return <div>Loading...</div>;
  }

  if (error) {
    return <QueryError error={error} label="the server state" />;
  }

  const environment = settings?.environment;

  // The server returns the environment only to trusted clients.
  if (!environment) {
    return (
      <div className="p-3">
        The cluster state is not available. Log in again.
      </div>
    );
  }

  if (!environment.server_clustered) {
    return (
      <div className="p-3">
        This Operations Center is not clustered. To enable clustering, go to{" "}
        <Link to="/ui/settings/network">Settings, Network</Link>.
      </div>
    );
  }

  const tabs = [
    {
      key: "members",
      title: "Members",
      content: <OCClusterMembers localAddress={environment.server_address} />,
    },
    {
      key: "tokens",
      title: "Join tokens",
      content: <OCClusterTokens />,
    },
    {
      key: "configuration",
      title: "Configuration",
      content: <SystemClusterConfiguration />,
    },
  ];

  // An unknown tab shows the first one.
  const tab = tabs.some((t) => t.key === activeTab) ? activeTab : undefined;

  return (
    <div className="d-flex flex-column">
      <Breadcrumbs />
      <div className="scroll-container flex-grow-1 p-3">
        <TabView
          defaultTab={tabs[0].key}
          activeTab={tab}
          tabs={tabs}
          onSelect={(key) => navigate(`/ui/oc-cluster/${key}`)}
        />
      </div>
    </div>
  );
};

export default OCCluster;
