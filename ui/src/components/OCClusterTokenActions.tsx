import { FC, useState } from "react";
import { MdDeleteOutline, MdOutlineVisibility } from "react-icons/md";
import { useQueryClient } from "@tanstack/react-query";
import { deleteOCClusterToken, fetchOCClusterToken } from "api/oc_cluster";
import ActionGroup from "components/ActionGroup";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import OCClusterTokenModal from "components/OCClusterTokenModal";
import { useNotification } from "context/notificationContext";
import { OCClusterJoinToken } from "types/oc_cluster";
import { errorMessage } from "util/response";

interface Props {
  token: OCClusterJoinToken;
}

const OCClusterTokenActions: FC<Props> = ({ token }) => {
  const [shownToken, setShownToken] = useState("");
  const [showDelete, setShowDelete] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const { notify } = useNotification();
  const queryClient = useQueryClient();
  const style = { cursor: "pointer", color: "grey" };

  const onShow = () => {
    fetchOCClusterToken(token.server_name)
      .then(setShownToken)
      .catch((e) => notify.error(`Error during loading the join token: ${e}`));
  };

  const onDelete = () => {
    setOpInProgress(true);
    deleteOCClusterToken(token.server_name)
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`Join token for ${token.server_name} deleted`);
          setShowDelete(false);
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => notify.error(`Error during deleting the join token: ${e}`))
      .finally(() => {
        setOpInProgress(false);
        queryClient.invalidateQueries({ queryKey: ["oc_cluster_tokens"] });
      });
  };

  return (
    <>
      <ActionGroup
        groups={[
          [
            <MdOutlineVisibility
              size={25}
              title="Show token"
              style={style}
              onClick={onShow}
            />,
            <MdDeleteOutline
              size={25}
              title="Delete token"
              style={style}
              onClick={() => setShowDelete(true)}
            />,
          ],
        ]}
      />
      <OCClusterTokenModal
        serverName={token.server_name}
        token={shownToken}
        show={shownToken !== ""}
        handleClose={() => setShownToken("")}
      />
      <ModalWindow
        show={showDelete}
        handleClose={() => setShowDelete(false)}
        title="Delete join token"
        footer={
          <LoadingButton
            isLoading={opInProgress}
            variant="danger"
            onClick={onDelete}
          >
            Delete
          </LoadingButton>
        }
      >
        <p>
          Delete the join token for {token.server_name}? The server can not join
          with it anymore.
        </p>
      </ModalWindow>
    </>
  );
};

export default OCClusterTokenActions;
