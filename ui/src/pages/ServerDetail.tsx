import { useState } from "react";
import { Button } from "react-bootstrap";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "react-router";
import { deleteServer, fetchServer, serverQueryKey } from "api/server";
import Breadcrumbs from "components/Breadcrumbs";
import ModalWindow from "components/ModalWindow";
import SupportBundleBtn from "components/SupportBundleBtn";
import TabView from "components/TabView";
import { useNotification } from "context/notificationContext";
import ServerBMC from "pages/ServerBMC";
import ServerOverview from "pages/ServerOverview";
import ServerConfiguration from "pages/ServerConfiguration";
import { errorMessage } from "util/response";

const ServerDetail = () => {
  const [showDeleteModal, setShowDeleteModal] = useState(false);
  const queryClient = useQueryClient();
  const { notify } = useNotification();
  const navigate = useNavigate();
  const { name, activeTab } = useParams<{ name: string; activeTab: string }>();

  const {
    data: server = null,
    error,
    isLoading,
  } = useQuery({
    queryKey: serverQueryKey(name || ""),
    queryFn: () => fetchServer(name || ""),
  });

  if (isLoading) {
    return <div>Loading...</div>;
  }

  if (error || !server) {
    return <div>Error while loading server</div>;
  }

  const handleDelete = () => {
    deleteServer(name || "")
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`Server ${name} deleted`);
          queryClient.invalidateQueries({ queryKey: ["servers"] });
          navigate("/ui/provisioning/servers-view");
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        notify.error(`Error during server deletion: ${e}`);
      });
  };

  const tabs = [
    {
      key: "overview",
      title: "Overview",
      content: <ServerOverview />,
    },
    {
      key: "configuration",
      title: "Configuration",
      content: <ServerConfiguration />,
    },
    {
      key: "bmc",
      title: "BMC",
      content: <ServerBMC />,
    },
  ];

  return (
    <div className="d-flex flex-column">
      <Breadcrumbs />
      <div className="scroll-container flex-grow-1 p-3">
        <TabView
          defaultTab="overview"
          activeTab={activeTab}
          tabs={tabs}
          onSelect={(key) =>
            navigate(`/ui/provisioning/servers/${name}/${key}`)
          }
        />
      </div>
      <div className="fixed-footer p-3">
        {(!activeTab || activeTab == "overview") && (
          <div className="d-flex justify-content-end gap-2">
            <SupportBundleBtn
              target={{ type: "server", server: name }}
              asButton
            />
            <Button variant="danger" onClick={() => setShowDeleteModal(true)}>
              Delete
            </Button>
          </div>
        )}
      </div>
      <ModalWindow
        show={showDeleteModal}
        handleClose={() => setShowDeleteModal(false)}
        title="Delete server?"
        footer={
          <>
            <Button variant="danger" onClick={handleDelete}>
              Delete
            </Button>
          </>
        }
      >
        <p>
          Are you sure you want to delete the server "{name}"?
          <br />
          Operations Center removes the server record. It does not change the
          server itself. A member of a cluster cannot be deleted. This action
          cannot be undone.
        </p>
      </ModalWindow>
    </div>
  );
};

export default ServerDetail;
