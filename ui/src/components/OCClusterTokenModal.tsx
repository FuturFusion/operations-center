import { FC } from "react";
import { Button, Form } from "react-bootstrap";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";

interface Props {
  serverName: string;
  token: string;
  show: boolean;
  handleClose: () => void;
}

// OCClusterTokenModal shows a join token and how to join with it.
const OCClusterTokenModal: FC<Props> = ({
  serverName,
  token,
  show,
  handleClose,
}) => {
  const { notify } = useNotification();

  const onCopy = () => {
    navigator.clipboard
      .writeText(token)
      .then(() => notify.success("Join token copied"))
      .catch((e) => notify.error(`Failed to copy the join token: ${e}`));
  };

  return (
    <ModalWindow
      show={show}
      handleClose={handleClose}
      title={`Join token for ${serverName}`}
      footer={
        <>
          <Button variant="success" onClick={onCopy}>
            Copy
          </Button>
          <Button variant="secondary" onClick={handleClose}>
            Close
          </Button>
        </>
      }
    >
      <Form.Control
        as="textarea"
        rows={6}
        readOnly
        value={token}
        aria-label="Join token"
        className="font-monospace"
      />
      <p className="mt-3 mb-0">
        On the server joining the cluster, run{" "}
        <code>
          operations-center cluster join &lt;token&gt; --server-name{" "}
          {serverName} --server-address &lt;address&gt;
        </code>
        . The join replaces the data of that server with the data of the
        cluster.
      </p>
    </ModalWindow>
  );
};

export default OCClusterTokenModal;
