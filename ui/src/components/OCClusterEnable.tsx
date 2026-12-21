import { FC, useEffect, useRef, useState } from "react";
import { Alert, Button, Form } from "react-bootstrap";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { enableOCCluster } from "api/oc_cluster";
import { fetchSettings } from "api/server";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";

// How long to wait for the daemon to come back clustered.
const restartTimeoutMs = 90000;
const pollIntervalMs = 2000;

// defaultClusterAddress proposes the address the browser reaches the server on, if it is an IPv4 address.
const defaultClusterAddress = (): string => {
  const { hostname, port, protocol } = window.location;
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(hostname)) {
    return "";
  }

  return `${hostname}:${port || (protocol === "https:" ? "443" : "80")}`;
};

type Phase = "form" | "restarting" | "timeout";

// OCClusterEnable makes a standalone server the first member of an Operations Center cluster.
const OCClusterEnable: FC = () => {
  const [showModal, setShowModal] = useState(false);
  const [phase, setPhase] = useState<Phase>("form");
  const [opInProgress, setOpInProgress] = useState(false);
  const [serverName, setServerName] = useState("");
  const [clusterAddress, setClusterAddress] = useState(defaultClusterAddress);
  const canceled = useRef(false);
  const { notify } = useNotification();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { data: settings } = useQuery({
    queryKey: ["settings"],
    queryFn: fetchSettings,
  });

  useEffect(() => {
    canceled.current = false;
    return () => {
      canceled.current = true;
    };
  }, []);

  // waitClustered polls the server until it answers clustered after its restart.
  const waitClustered = async (): Promise<boolean> => {
    const deadline = Date.now() + restartTimeoutMs;
    while (Date.now() < deadline && !canceled.current) {
      await new Promise((r) => setTimeout(r, pollIntervalMs));
      try {
        const settings = await fetchSettings();
        if (settings.environment?.server_clustered) {
          return true;
        }
      } catch {
        // The daemon is restarting.
      }
    }

    return false;
  };

  const onEnable = () => {
    setOpInProgress(true);
    enableOCCluster(serverName, clusterAddress)
      .then(async () => {
        setPhase("restarting");
        const clustered = await waitClustered();
        if (canceled.current) {
          return;
        }

        if (!clustered) {
          setPhase("timeout");
          return;
        }

        setShowModal(false);
        notify.success(`Clustering enabled, ${serverName} is the first member`);
        await queryClient.invalidateQueries();
        navigate("/ui/oc-cluster/members");
      })
      .catch((e: Error) => {
        notify.error(`Error during enabling clustering: ${e.message}`);
      })
      .finally(() => setOpInProgress(false));
  };

  // A running enable stays mounted, even once a refetch shows the server clustered.
  const environment = settings?.environment;
  if (!environment || (environment.server_clustered && phase === "form")) {
    return null;
  }

  return (
    <div className="form-container border-top mt-3" style={{ clear: "both" }}>
      <h5>Clustering</h5>
      <p>
        This Operations Center is not clustered. Enable clustering to make it
        the first member of a cluster, then add members with join tokens.
      </p>
      <Button variant="primary" onClick={() => setShowModal(true)}>
        Enable clustering
      </Button>
      <ModalWindow
        show={showModal}
        handleClose={() =>
          phase === "form" && !opInProgress && setShowModal(false)
        }
        title="Enable clustering"
        footer={
          phase === "timeout" ? (
            <Button variant="primary" onClick={() => window.location.reload()}>
              Reload page
            </Button>
          ) : (
            <LoadingButton
              isLoading={opInProgress}
              variant="danger"
              disabled={serverName === "" || clusterAddress === ""}
              onClick={onEnable}
            >
              Enable clustering
            </LoadingButton>
          )
        }
      >
        {phase === "form" && (
          <>
            <Alert variant="warning">
              You cannot disable clustering again, and you cannot change the
              member address later. Operations Center restarts. Then it presents
              the cluster certificate. The browser can ask you to accept it.
            </Alert>
            <Form.Group className="mb-3" controlId="enableServerName">
              <Form.Label>Member name</Form.Label>
              <Form.Control
                type="text"
                value={serverName}
                disabled={opInProgress}
                onChange={(e) => setServerName(e.target.value)}
              />
              <Form.Text>
                Name of this Operations Center as a member of the cluster.
              </Form.Text>
            </Form.Group>
            <Form.Group className="mb-3" controlId="enableClusterAddress">
              <Form.Label>Member address</Form.Label>
              <Form.Control
                type="text"
                value={clusterAddress}
                placeholder="192.0.2.11:8443"
                disabled={opInProgress}
                onChange={(e) => setClusterAddress(e.target.value)}
              />
              <Form.Text>
                IP address and port on which the other members reach this
                member.
              </Form.Text>
            </Form.Group>
          </>
        )}
        {phase === "restarting" && (
          <p>Operations Center is restarting as a cluster member...</p>
        )}
        {phase === "timeout" && (
          <p>
            Operations Center did not answer as a cluster member yet. It now
            presents the cluster certificate. The browser can ask you to accept
            it. Reload the page to continue.
          </p>
        )}
      </ModalWindow>
    </div>
  );
};

export default OCClusterEnable;
