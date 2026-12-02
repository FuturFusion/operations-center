import { FC, useState } from "react";
import { Button, Form } from "react-bootstrap";
import { useQueryClient } from "@tanstack/react-query";
import { fetchOCClusterToken, issueOCClusterToken } from "api/oc_cluster";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import OCClusterTokenModal from "components/OCClusterTokenModal";
import { useNotification } from "context/notificationContext";
import { errorMessage } from "util/response";

const OCClusterIssueTokenBtn: FC = () => {
  const [showModal, setShowModal] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const [serverName, setServerName] = useState("");
  const [expiry, setExpiry] = useState("3h");
  const [token, setToken] = useState("");
  const { notify } = useNotification();
  const queryClient = useQueryClient();

  const onIssue = () => {
    setOpInProgress(true);
    issueOCClusterToken(serverName, expiry)
      .then((response) => {
        if (response.error_code != 0) {
          notify.error(errorMessage(response));
          return;
        }

        setShowModal(false);
        return fetchOCClusterToken(serverName)
          .then(setToken)
          .catch((e) => {
            closeToken();
            notify.error(
              `Join token issued, but loading it failed, show it from the list: ${e}`,
            );
          });
      })
      .catch((e) => {
        notify.error(`Error during issuing the join token: ${e}`);
      })
      .finally(() => {
        setOpInProgress(false);
        queryClient.invalidateQueries({ queryKey: ["oc_cluster_tokens"] });
      });
  };

  const closeToken = () => {
    setToken("");
    setServerName("");
    setExpiry("3h");
  };

  return (
    <>
      <Button variant="success" onClick={() => setShowModal(true)}>
        Issue token
      </Button>
      <ModalWindow
        show={showModal}
        handleClose={() => setShowModal(false)}
        title="Issue join token"
        footer={
          <LoadingButton
            isLoading={opInProgress}
            variant="success"
            disabled={serverName === "" || expiry === ""}
            onClick={onIssue}
          >
            Issue
          </LoadingButton>
        }
      >
        <Form.Group className="mb-3" controlId="serverName">
          <Form.Label>Server name</Form.Label>
          <Form.Control
            type="text"
            value={serverName}
            disabled={opInProgress}
            onChange={(e) => setServerName(e.target.value)}
          />
          <Form.Text>Name of the new member in the cluster.</Form.Text>
        </Form.Group>
        <Form.Group className="mb-3" controlId="expiry">
          <Form.Label>Expiry</Form.Label>
          <Form.Control
            type="text"
            value={expiry}
            disabled={opInProgress}
            onChange={(e) => setExpiry(e.target.value)}
          />
          <Form.Text>
            How long the token is valid, e.g. 30m, 3h or 24h.
          </Form.Text>
        </Form.Group>
      </ModalWindow>
      <OCClusterTokenModal
        serverName={serverName}
        token={token}
        show={token !== ""}
        handleClose={closeToken}
      />
    </>
  );
};

export default OCClusterIssueTokenBtn;
