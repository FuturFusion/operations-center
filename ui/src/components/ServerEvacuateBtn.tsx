import { FC, useState } from "react";
import { MdExitToApp } from "react-icons/md";
import { evacuateServer } from "api/server";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";
import { Server } from "types/server";
import { useQueryClient } from "@tanstack/react-query";
import { errorMessage } from "util/response";

interface Props {
  server: Server;
  recommended?: boolean;
}

const ServerEvacuateBtn: FC<Props> = ({ server, recommended }) => {
  const [showModal, setShowModal] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const { notify } = useNotification();
  const queryClient = useQueryClient();
  const actionStyle = {
    cursor: "pointer",
    color: recommended ? "red" : "grey",
  };

  const onEvacuateServer = () => {
    setOpInProgress(true);
    evacuateServer(server.name)
      .then((response) => {
        setOpInProgress(false);
        setShowModal(false);
        if (response.error_code == 0) {
          notify.success(`Server evacuate triggered`);
          queryClient.invalidateQueries({ queryKey: ["servers"] });
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        setOpInProgress(false);
        setShowModal(false);
        notify.error(`Error during server evacuate: ${e}`);
      });
  };

  return (
    <>
      <MdExitToApp
        size={25}
        title="Evacuate server"
        style={actionStyle}
        onClick={() => {
          setShowModal(true);
        }}
      />
      <ModalWindow
        show={showModal}
        scrollable
        handleClose={() => setShowModal(false)}
        title="Evacuate server"
        footer={
          <>
            <LoadingButton
              isLoading={opInProgress}
              variant="danger"
              onClick={onEvacuateServer}
            >
              Evacuate
            </LoadingButton>
          </>
        }
      >
        <p>
          Are you sure you want to evacuate the server "{server.name}"?
          <br />
          The server moves its instances to the other members of the cluster and
          goes into maintenance.
        </p>
      </ModalWindow>
    </>
  );
};

export default ServerEvacuateBtn;
