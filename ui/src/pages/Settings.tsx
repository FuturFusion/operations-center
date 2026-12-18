import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "react-router";
import { fetchSettings } from "api/server";
import TabView from "components/TabView";
import SystemBackupConfiguration from "components/SystemBackupConfiguration";
import SystemCertConfiguration from "components/SystemCertConfiguration";
import SystemNetworkConfiguration from "components/SystemNetworkConfiguration";
import SystemSecurityConfiguration from "components/SystemSecurityConfiguration";
import SystemSettingsConfiguration from "components/SystemSettingsConfiguration";
import SystemUpdatesConfiguration from "components/SystemUpdatesConfiguration";

const Settings = () => {
  const { activeTab } = useParams<{ activeTab: string }>();
  const navigate = useNavigate();
  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: fetchSettings,
  });

  // Only trusted clients know the environment. A cluster restores its backups on a standalone Operations Center.
  const clustered = settings?.environment?.server_clustered;

  const tabs = [
    {
      key: "network",
      title: "Network",
      content: <SystemNetworkConfiguration />,
    },
    {
      key: "security",
      title: "Security",
      content: <SystemSecurityConfiguration />,
    },
    {
      key: "settings",
      title: "Settings",
      content: <SystemSettingsConfiguration />,
    },
    {
      key: "certificate",
      title: "Certificate",
      content: <SystemCertConfiguration />,
    },
    {
      key: "updates",
      title: "Updates",
      content: <SystemUpdatesConfiguration />,
    },
    ...(clustered !== undefined
      ? [
          {
            key: "backup",
            title: "Backup",
            content: <SystemBackupConfiguration clustered={clustered} />,
          },
        ]
      : []),
  ];

  return (
    <div className="d-flex flex-column">
      <div className="scroll-container flex-grow-1 p-3">
        <TabView
          defaultTab="network"
          activeTab={activeTab}
          tabs={tabs}
          onSelect={(key) => navigate(`/ui/settings/${key}`)}
        />
      </div>
    </div>
  );
};

export default Settings;
