import { FC, useState } from "react";
import { Form } from "react-bootstrap";
import { MdDriveFileMoveOutline } from "react-icons/md";
import { useQueryClient } from "@tanstack/react-query";
import { moveOCClusterMemberFiles } from "api/oc_cluster";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";
import { OCClusterMember } from "types/oc_cluster";
import { errorMessage } from "util/response";

interface Props {
  member: OCClusterMember;
  members: OCClusterMember[];
}

const OCClusterMoveFilesBtn: FC<Props> = ({ member, members }) => {
  const [showModal, setShowModal] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const [target, setTarget] = useState("");
  const { notify } = useNotification();
  const queryClient = useQueryClient();

  // The server refuses the member itself and offline members as target.
  const targets = members.filter((m) => m.name !== member.name && !m.offline);

  const close = () => {
    setShowModal(false);
    setTarget("");
  };

  const onMove = () => {
    setOpInProgress(true);
    moveOCClusterMemberFiles(member.name, target)
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`Files of ${member.name} moved to ${target}`);
          close();
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        notify.error(`Error during moving the files: ${e}`);
      })
      .finally(() => {
        setOpInProgress(false);
        queryClient.invalidateQueries({ queryKey: ["oc_cluster_members"] });
      });
  };

  if (member.file_sets == 0) {
    return null;
  }

  return (
    <>
      <MdDriveFileMoveOutline
        size={25}
        title="Move files"
        style={{ cursor: "pointer", color: "grey" }}
        onClick={() => setShowModal(true)}
      />
      <ModalWindow
        show={showModal}
        handleClose={close}
        title={`Move the files of ${member.name}`}
        footer={
          <LoadingButton
            isLoading={opInProgress}
            variant="success"
            disabled={target === ""}
            onClick={onMove}
          >
            Move
          </LoadingButton>
        }
      >
        <p>
          Moves the {member.file_sets} file sets of updates, images and cluster
          artifacts, which only {member.name} stores, to another member.
        </p>
        <Form.Group className="mb-3" controlId="target">
          <Form.Label>Target member</Form.Label>
          <Form.Select
            value={target}
            disabled={opInProgress || targets.length == 0}
            onChange={(e) => setTarget(e.target.value)}
          >
            <option value="">
              {targets.length == 0 ? "No online member" : "Select a member"}
            </option>
            {targets.map((m) => (
              <option key={m.name} value={m.name}>
                {m.name}
              </option>
            ))}
          </Form.Select>
        </Form.Group>
      </ModalWindow>
    </>
  );
};

export default OCClusterMoveFilesBtn;
