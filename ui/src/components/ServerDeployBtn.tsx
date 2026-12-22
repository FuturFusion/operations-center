import { FC, useState } from "react";
import { Form } from "react-bootstrap";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { MdStart } from "react-icons/md";
import { deployServer, fetchServer } from "api/server";
import { fetchTokens, fetchTokenSeeds } from "api/token";
import ArchSelect from "components/ArchSelect";
import ChannelSelect from "components/ChannelSelect";
import ImageTypeSelect from "components/ImageTypeSelect";
import LoadingButton from "components/LoadingButton";
import ModalWindow from "components/ModalWindow";
import { useNotification } from "context/notificationContext";
import { Server } from "types/server";

interface Props {
  server: Server;
}

const ServerDeployBtn: FC<Props> = ({ server }) => {
  const [showModal, setShowModal] = useState(false);
  const [opInProgress, setOpInProgress] = useState(false);
  const [tokenUUID, setTokenUUID] = useState("");
  const [seed, setSeed] = useState("");
  const [virtualMediaID, setVirtualMediaID] = useState("");
  const [imageType, setImageType] = useState("iso");
  const [architecture, setArchitecture] = useState("");
  const [channel, setChannel] = useState("");
  const [skipSecureBootCertificates, setSkipSecureBootCertificates] =
    useState(false);
  const [secureBootEnrollmentMedia, setSecureBootEnrollmentMedia] =
    useState(false);
  const [force, setForce] = useState(false);
  const { notify } = useNotification();
  const queryClient = useQueryClient();

  const actionStyle = {
    cursor: "pointer",
    color: "grey",
  };

  const { data: tokens = [] } = useQuery({
    queryKey: ["tokens"],
    queryFn: fetchTokens,
    enabled: showModal,
  });

  const { data: seeds = [] } = useQuery({
    queryKey: ["tokens", tokenUUID, "seeds"],
    queryFn: () => fetchTokenSeeds(tokenUUID),
    enabled: showModal && tokenUUID != "",
  });

  // Do not rely on BMC data in the server prop. Load the full server.
  const {
    data: serverDetails,
    isLoading: serverDetailsLoading,
    error: serverDetailsError,
  } = useQuery({
    queryKey: ["servers", "detail", server.name],
    queryFn: () => fetchServer(server.name),
    enabled: showModal,
  });

  const virtualMedia = Object.values(
    serverDetails?.bmc_data?.virtual_media ?? {},
  );

  const reset = () => {
    setTokenUUID("");
    setSeed("");
    setVirtualMediaID("");
    setImageType("iso");
    setArchitecture("");
    setChannel("");
    setSkipSecureBootCertificates(false);
    setSecureBootEnrollmentMedia(false);
    setForce(false);
  };

  const handleClose = () => {
    setShowModal(false);
    reset();
  };

  const onDeployServer = () => {
    setOpInProgress(true);
    deployServer(
      server.name,
      JSON.stringify(
        {
          token_uuid: tokenUUID,
          seed: seed,
          type: imageType,
          architecture: architecture,
          channel: channel,
          virtual_media_id: virtualMediaID,
          force: force,
          skip_secure_boot_certificates: skipSecureBootCertificates,
          secure_boot_enrollment_media: secureBootEnrollmentMedia,
        },
        null,
        2,
      ),
    )
      .then(() => {
        setOpInProgress(false);
        notify.success(`Deployment of server "${server.name}" triggered`);
        queryClient.invalidateQueries({ queryKey: ["servers"] });
        handleClose();
      })
      .catch((e) => {
        setOpInProgress(false);
        notify.error(`Error during server deployment: ${e}`);
      });
  };

  return (
    <>
      <MdStart
        size={25}
        title="Deploy Hypervisor OS"
        style={actionStyle}
        onClick={() => {
          setShowModal(true);
        }}
      />
      <ModalWindow
        show={showModal}
        scrollable
        handleClose={handleClose}
        title={`Deploy Hypervisor OS on "${server.name}"`}
        footer={
          <LoadingButton
            isLoading={opInProgress}
            variant="success"
            disabled={tokenUUID == "" || seed == ""}
            onClick={onDeployServer}
          >
            Deploy
          </LoadingButton>
        }
      >
        <Form>
          <Form.Group className="mb-3" controlId="token_uuid">
            <Form.Label>Token</Form.Label>
            <Form.Select
              value={tokenUUID}
              onChange={(e) => {
                setTokenUUID(e.target.value);
                setSeed("");
              }}
              disabled={opInProgress}
            >
              <option key="" value=""></option>
              {tokens.map((token) => (
                <option key={token.uuid} value={token.uuid}>
                  {token.uuid}
                  {token.description && `: ${token.description}`} (
                  {token.uses_remaining} remaining uses)
                </option>
              ))}
            </Form.Select>
          </Form.Group>
          <Form.Group className="mb-3" controlId="seed">
            <Form.Label>Token seed</Form.Label>
            <Form.Select
              value={seed}
              onChange={(e) => setSeed(e.target.value)}
              disabled={opInProgress || tokenUUID == ""}
            >
              <option key="" value=""></option>
              {seeds.map((tokenSeed) => (
                <option
                  key={tokenSeed.name}
                  value={tokenSeed.name}
                  disabled={!tokenSeed.public}
                >
                  {tokenSeed.name}
                  {tokenSeed.description && `: ${tokenSeed.description}`}
                  {!tokenSeed.public && " (not public)"}
                </option>
              ))}
            </Form.Select>
            <Form.Text>
              The BMC downloads the installation media without authentication.
              You can deploy only a public token seed.
            </Form.Text>
          </Form.Group>
          <Form.Group className="mb-3" controlId="virtual_media_id">
            <Form.Label>Virtual media</Form.Label>
            <Form.Text muted className="d-block mb-1">
              Virtual media device of the BMC for the installation media.
              &quot;Automatic&quot; picks the first device that supports the
              image type.
            </Form.Text>
            <Form.Select
              value={virtualMediaID}
              onChange={(e) => setVirtualMediaID(e.target.value)}
              disabled={opInProgress || serverDetailsLoading}
            >
              <option key="" value="">
                Automatic
              </option>
              {virtualMedia.map((media) => (
                <option key={media.id} value={media.id}>
                  {media.id}
                  {(media.media_types ?? []).length > 0 &&
                    ` (${(media.media_types ?? []).join(", ")})`}
                </option>
              ))}
            </Form.Select>
            {serverDetailsLoading && !serverDetailsError && (
              <Form.Text muted>Loading the virtual media ...</Form.Text>
            )}
            {serverDetailsError && (
              <Form.Text className="text-danger">
                Failed to load the virtual media: {serverDetailsError.message}
              </Form.Text>
            )}
          </Form.Group>
          <ImageTypeSelect value={imageType} onChange={setImageType} />
          <ArchSelect
            value={architecture}
            onChange={setArchitecture}
            emptyLabel="Detect from BMC"
          />
          <ChannelSelect
            value={channel}
            onChange={setChannel}
            disabled={opInProgress}
            formClasses="mb-3 mt-3"
            hint="Channel of the update that Operations Center uses to build the image. If it is empty, Operations Center uses the default channel for new updates."
          />
          <Form.Group className="mb-3" controlId="secure_boot_enrollment_media">
            <Form.Check
              type="checkbox"
              label="Enroll the Secure Boot certificates from an enrollment media"
              checked={secureBootEnrollmentMedia}
              onChange={(e) => setSecureBootEnrollmentMedia(e.target.checked)}
              disabled={opInProgress || skipSecureBootCertificates}
            />
            <Form.Text>
              Required if the Redfish API of the BMC cannot change the UEFI key
              databases. Operations Center then clears the key databases of the
              server. This puts the server into the Secure Boot setup mode. Then
              Operations Center boots an enrollment media that enrolls the
              certificates of Hypervisor OS.
            </Form.Text>
          </Form.Group>
          <Form.Group
            className="mb-3"
            controlId="skip_secure_boot_certificates"
          >
            <Form.Check
              type="checkbox"
              label="Skip the enrollment of the Secure Boot certificates"
              checked={skipSecureBootCertificates}
              onChange={(e) => setSkipSecureBootCertificates(e.target.checked)}
              disabled={opInProgress || secureBootEnrollmentMedia}
            />
            <Form.Text>
              Required if the BMC does not support Secure Boot at all. Enroll
              the certificates manually before the deployment.
            </Form.Text>
          </Form.Group>
          <Form.Group className="mb-3" controlId="force">
            <Form.Check
              type="checkbox"
              label="Accept a token seed without automatic reboot"
              checked={force}
              onChange={(e) => setForce(e.target.checked)}
              disabled={opInProgress}
            />
            <Form.Text>
              The token seed does not set <code>force_reboot</code>. Operations
              Center then decides from the read progress of the installation
              media when the installation is done.
            </Form.Text>
          </Form.Group>
        </Form>
      </ModalWindow>
    </>
  );
};

export default ServerDeployBtn;
