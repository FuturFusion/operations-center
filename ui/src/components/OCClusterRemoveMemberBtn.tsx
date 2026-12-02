import { FC, useState } from "react";
import { Alert, Form } from "react-bootstrap";
import { MdRemoveCircleOutline } from "react-icons/md";
import { useQueryClient } from "@tanstack/react-query";
import { removeOCClusterMember } from "api/oc_cluster";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";
import { OCClusterMember } from "types/oc_cluster";
import { errorMessage } from "util/response";

interface Props {
  member: OCClusterMember;
  // Whether the member serves this page.
  isLocal: boolean;
}

const OCClusterRemoveMemberBtn: FC<Props> = ({ member, isLocal }) => {
  const [showModal, setShowModal] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const [force, setForce] = useState(false);
  const [confirmName, setConfirmName] = useState("");
  const { notify } = useNotification();
  const queryClient = useQueryClient();

  const close = () => {
    setShowModal(false);
    setForce(false);
    setConfirmName("");
  };

  // Without force, the server refuses a member storing files no other member has.
  const canRemove = force ? confirmName === member.name : member.file_sets == 0;

  const onRemove = () => {
    setOpInProgress(true);
    removeOCClusterMember(member.name, force)
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`Cluster member ${member.name} removed`);
          close();
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        notify.error(`Error during cluster member removal: ${e}`);
      })
      .finally(() => {
        setOpInProgress(false);
        queryClient.invalidateQueries({ queryKey: ["oc_cluster_members"] });
      });
  };

  return (
    <>
      <MdRemoveCircleOutline
        size={25}
        title="Remove member"
        style={{ cursor: "pointer", color: "grey" }}
        onClick={() => setShowModal(true)}
      />
      <ModalWindow
        show={showModal}
        handleClose={close}
        title={`Remove cluster member ${member.name}`}
        footer={
          <LoadingButton
            isLoading={opInProgress}
            variant="danger"
            disabled={!canRemove}
            onClick={onRemove}
          >
            Remove
          </LoadingButton>
        }
      >
        <p>
          The member leaves the cluster and is reset to a standalone Operations
          Center. An unreachable member is removed without the reset.
        </p>
        {isLocal && (
          <Alert variant="warning">
            This member serves this page. After the removal, it restarts as a
            standalone server. Open Operations Center through another member or
            the load balancer to continue.
          </Alert>
        )}
        {member.file_sets > 0 && !force && (
          <Alert variant="warning">
            This member is the only one storing {member.file_sets} file sets of
            updates, images or cluster artifacts. Move them to another member
            first.
          </Alert>
        )}
        <Form.Group className="mb-3" controlId="force">
          <Form.Check
            type="checkbox"
            label="Force the removal"
            checked={force}
            disabled={opInProgress}
            onChange={(e) => setForce(e.target.checked)}
          />
          <Form.Text>
            Removes the member without any checks and without resetting it. The
            files only this member stores are lost.
          </Form.Text>
        </Form.Group>
        {force && (
          <Form.Group className="mb-3" controlId="confirmName">
            <Form.Label>
              Type <b>{member.name}</b> to confirm the forced removal
            </Form.Label>
            <Form.Control
              type="text"
              value={confirmName}
              disabled={opInProgress}
              onChange={(e) => setConfirmName(e.target.value)}
            />
          </Form.Group>
        )}
      </ModalWindow>
    </>
  );
};

export default OCClusterRemoveMemberBtn;
