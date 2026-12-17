import { FC, useState } from "react";
import {
  MdOutlineFileDownload,
  MdOutlineSync,
  MdChecklist,
} from "react-icons/md";
import { PiCertificate } from "react-icons/pi";
import { downloadArtifact, resyncClusterInventory } from "api/cluster";
import ClusterBulkActionModal from "components/ClusterBulkActionModal";
import ClusterUpdateCertModal from "components/ClusterUpdateCertModal";
import { useNotification } from "context/notificationContext";
import { Cluster } from "types/cluster";
import { ClusterUpdateInProgress } from "util/cluster";
import { downloadFile } from "util/util";
import ClusterAddServerBtn from "components/ClusterAddServerBtn";
import ClusterCancelOperationBtn from "components/ClusterCancelOperationBtn";
import ClusterRebootBtn from "components/ClusterRebootBtn";
import ClusterRemoveServerBtn from "components/ClusterRemoveServerBtn";
import ClusterUpdateBtn from "components/ClusterUpdateBtn";
import SupportBundleBtn from "components/SupportBundleBtn";
import { errorMessage } from "util/response";

interface Props {
  cluster: Cluster;
}

const ClusterActions: FC<Props> = ({ cluster }) => {
  const { notify } = useNotification();
  const [showUpdateCertModal, setShowUpdateCertModal] = useState(false);
  const [showBulkActionModal, setShowBulkActionModal] = useState(false);
  const actionStyle = {
    cursor: "pointer",
    color: "grey",
  };

  const onCertUpdate = () => {
    setShowUpdateCertModal(true);
  };

  const onBulkAction = () => {
    setShowBulkActionModal(true);
  };

  const onDownloadTerraformData = async () => {
    try {
      const artifactName = "terraform-configuration";
      const url = await downloadArtifact(cluster.name || "", artifactName);

      const filename = `${cluster.name}-${artifactName}.zip`;

      downloadFile(url, filename);
    } catch (error) {
      notify.error(`Error during terraform data downloading: ${error}`);
    }
  };

  const onResyncClusterInventory = () => {
    resyncClusterInventory(cluster.name)
      .then((response) => {
        if (response.error_code == 0) {
          notify.success(`Cluster inventory resync triggered`);
          return;
        }
        notify.error(errorMessage(response));
      })
      .catch((e) => {
        notify.error(`Error during cluster inventory sync: ${e}`);
      });
  };

  return (
    <div>
      <MdChecklist
        size={25}
        title="Run a bulk update"
        style={actionStyle}
        onClick={() => {
          onBulkAction();
        }}
      />
      {(cluster.update_status?.needs_update?.length > 0 ||
        cluster.update_status?.needs_reboot?.length > 0) &&
        cluster.update_status?.in_progress_status?.in_progress ==
          ClusterUpdateInProgress.Inactive && (
          <ClusterUpdateBtn cluster={cluster} recommended={true} />
        )}
      {cluster.update_status?.in_progress_status?.in_progress ==
        ClusterUpdateInProgress.Inactive && (
        <ClusterRebootBtn cluster={cluster} />
      )}
      {cluster.update_status?.in_progress_status?.in_progress !=
        ClusterUpdateInProgress.Inactive && (
        <ClusterCancelOperationBtn cluster={cluster} />
      )}
      <PiCertificate
        size={25}
        title="Replace cluster certificate"
        style={actionStyle}
        onClick={() => {
          onCertUpdate();
        }}
      />
      <MdOutlineFileDownload
        size={25}
        title="Download Terraform data"
        style={actionStyle}
        onClick={() => {
          onDownloadTerraformData();
        }}
      />
      <MdOutlineSync
        size={25}
        title="Resync cluster inventory"
        style={actionStyle}
        onClick={() => {
          onResyncClusterInventory();
        }}
      />
      <ClusterUpdateCertModal
        cluster={cluster}
        show={showUpdateCertModal}
        handleClose={() => setShowUpdateCertModal(false)}
      />
      <ClusterBulkActionModal
        cluster={cluster}
        show={showBulkActionModal}
        handleClose={() => setShowBulkActionModal(false)}
      />
      <ClusterAddServerBtn cluster={cluster} />
      <ClusterRemoveServerBtn cluster={cluster} />
      <SupportBundleBtn target={{ type: "cluster", cluster: cluster.name }} />
    </div>
  );
};

export default ClusterActions;
