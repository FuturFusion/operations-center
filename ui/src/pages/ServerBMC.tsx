import { useState } from "react";
import type { ReactNode } from "react";
import { Badge, Form } from "react-bootstrap";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useParams } from "react-router";
import { IoChevronDownOutline, IoChevronUpOutline } from "react-icons/io5";
import {
  fetchServer,
  fetchServerBMCLogEntries,
  fetchServerBMCLogSources,
  powerOffServerBMC,
  powerOnServerBMC,
  refreshServerBMC,
  restartServerBMC,
  setServerLocationIndicatorBMC,
  serverQueryKey,
} from "api/server";
import ExtendedDataTable from "components/ExtendedDataTable";
import LoadingButton from "components/LoadingButton";
import OSAction from "components/OSAction";
import type { OSActionField, OSActionValues } from "components/OSAction";
import { useNotification } from "context/notificationContext";
import { BMCBootProgress } from "types/server";
import { formatDate } from "util/date";
import { displaySecret } from "util/util";

const powerStateBadge = (state: string | undefined) => {
  if (!state) {
    return <Badge bg="secondary">Unknown</Badge>;
  }

  if (state == "On") {
    return <Badge bg="success">{state}</Badge>;
  }

  if (state == "Off") {
    return <Badge bg="secondary">{state}</Badge>;
  }

  return <Badge bg="warning">{state}</Badge>;
};

const locationIndicatorBadge = (active: boolean | undefined) => {
  if (active === undefined) {
    return <Badge bg="secondary">Unknown</Badge>;
  }

  return active ? (
    <Badge bg="success">On</Badge>
  ) : (
    <Badge bg="secondary">Off</Badge>
  );
};

const healthStatusBadge = (status: string | undefined) => {
  if (!status) {
    return "";
  }

  if (status == "OK") {
    return <Badge bg="success">{status}</Badge>;
  }

  if (status == "Warning") {
    return <Badge bg="warning">{status}</Badge>;
  }

  return <Badge bg="danger">{status}</Badge>;
};

const bootProgress = (progress: BMCBootProgress | undefined) => {
  if (!progress) {
    return "";
  }

  const state =
    progress.last_state == "OEM" && progress.oem_last_state
      ? progress.oem_last_state
      : progress.last_state;

  const details = [];

  const stateTime = formatDate(progress.last_state_time);
  if (stateTime != "") {
    details.push(`reached ${stateTime}`);
  }

  if (progress.last_boot_time_seconds > 0) {
    details.push(`last boot took ${progress.last_boot_time_seconds} s`);
  }

  if (details.length == 0) {
    return state;
  }

  return `${state} (${details.join(", ")})`;
};

const insertedBadge = (inserted: boolean | undefined) => {
  return inserted ? (
    <Badge bg="success">Inserted</Badge>
  ) : (
    <Badge bg="secondary">Not inserted</Badge>
  );
};

const writeProtectedBadge = (writeProtected: boolean | undefined) => {
  return writeProtected ? (
    <Badge bg="warning">Write protected</Badge>
  ) : (
    <Badge bg="secondary">Writable</Badge>
  );
};

const forceField = (hint: ReactNode): OSActionField[] => [
  { name: "force", label: "Force", hint, type: "checkbox" },
];

const ServerBMC = () => {
  const { name } = useParams() as { name: string };
  const { notify } = useNotification();
  const queryClient = useQueryClient();
  const [logSource, setLogSource] = useState("");
  const [isDataVisible, setIsDataVisible] = useState(false);
  const [isBiosAttributesVisible, setIsBiosAttributesVisible] = useState(false);
  const [refreshing, setRefreshing] = useState(false);

  const {
    data: server = null,
    error,
    isLoading,
  } = useQuery({
    queryKey: serverQueryKey(name),
    queryFn: () => fetchServer(name),
  });

  const hasBMC = !!server?.bmc_config?.api_type;

  const {
    data: logSources = [],
    error: logSourcesError,
    isLoading: isLogSourcesLoading,
  } = useQuery({
    queryKey: [...serverQueryKey(name), "bmc-log-sources"],
    queryFn: () => fetchServerBMCLogSources(name),
    enabled: hasBMC,
  });

  const {
    data: logEntries = [],
    error: logEntriesError,
    isLoading: isLogEntriesLoading,
  } = useQuery({
    queryKey: [...serverQueryKey(name), "bmc-log-entries", logSource],
    queryFn: () => fetchServerBMCLogEntries(name, logSource),
    enabled: hasBMC && logSource != "",
  });

  if (isLoading) {
    return <div>Loading...</div>;
  }

  if (error) {
    return <div>Error while loading servers</div>;
  }

  if (!hasBMC) {
    return (
      <div>
        No BMC is configured for this server. The BMC connection details can be
        set in the Configuration tab.
      </div>
    );
  }

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await refreshServerBMC(name);
      notify.success(`BMC data for ${name} refreshed`);
      queryClient.invalidateQueries({ queryKey: serverQueryKey(name) });
    } catch (e) {
      notify.error(`Error during BMC data refresh: ${e}`);
    }
    setRefreshing(false);
  };

  const bmcData = server?.bmc_data;

  const hasBMCData = formatDate(bmcData?.last_updated || "") !== "";

  const logRows = logEntries.map((entry) => {
    return {
      cols: [
        { content: formatDate(entry.timestamp), sortKey: entry.timestamp },
        { content: entry.severity, sortKey: entry.severity },
        { content: entry.entry_type, sortKey: entry.entry_type },
        { content: entry.entry_code, sortKey: entry.entry_code },
        { content: entry.message },
      ],
    };
  });

  // The list is what was last observed when the BMC could not report it, so
  // saying so keeps a stale list from reading as the state of the server now.
  const virtualMediaUnavailable = bmcData?.unavailable?.["virtual_media"];

  const virtualMediaRows = Object.values(bmcData?.virtual_media ?? {}).map(
    (vm) => {
      return {
        cols: [
          { content: vm.id, sortKey: vm.id },
          { content: insertedBadge(vm.inserted) },
          { content: vm.image_name || displaySecret(vm.image) },
          { content: vm.connected_via, sortKey: vm.connected_via },
          { content: healthStatusBadge(vm.status), sortKey: vm.status },
          { content: vm.media_types?.join(", ") },
          { content: vm.transfer_method },
          { content: vm.transfer_protocol_type },
          { content: writeProtectedBadge(vm.write_protected) },
        ],
      };
    },
  );

  return (
    <div className="container">
      <div className="d-flex justify-content-end gap-2 mb-3">
        <LoadingButton
          isLoading={refreshing}
          size="sm"
          variant="success"
          onClick={handleRefresh}
        >
          Refresh
        </LoadingButton>
        <OSAction
          label="LED on"
          mode="confirm"
          confirmMessage={`Turn on the indicator LED of the server "${name}" via its BMC?`}
          run={() => setServerLocationIndicatorBMC(name, true)}
          successMessage="Indicator LED turned on"
          invalidateKeys={[serverQueryKey(name)]}
        />
        <OSAction
          label="LED off"
          mode="confirm"
          confirmMessage={`Turn off the indicator LED of the server "${name}" via its BMC?`}
          run={() => setServerLocationIndicatorBMC(name, false)}
          successMessage="Indicator LED turned off"
          invalidateKeys={[serverQueryKey(name)]}
        />
        <OSAction
          label="Power on"
          mode="fields"
          confirmMessage={`Power on the server "${name}" via its BMC?`}
          fields={forceField(
            <>
              Use the Redfish reset type <code>ForceOn</code> instead of{" "}
              <code>On</code>.
            </>,
          )}
          run={(input) =>
            powerOnServerBMC(name, Boolean((input as OSActionValues).force))
          }
          successMessage="Server power on triggered"
          invalidateKeys={[serverQueryKey(name)]}
        />
        <OSAction
          label="Power off"
          mode="fields"
          variant="danger"
          confirmMessage={`Power off the server "${name}" via its BMC?`}
          fields={forceField(
            "Turn the power off at once instead of a graceful shutdown.",
          )}
          run={(input) =>
            powerOffServerBMC(name, Boolean((input as OSActionValues).force))
          }
          successMessage="Server power off triggered"
          invalidateKeys={[serverQueryKey(name)]}
        />
        <OSAction
          label="Restart"
          mode="fields"
          variant="danger"
          confirmMessage={`Restart the server "${name}" via its BMC?`}
          fields={forceField(
            "Reset the server at once instead of a graceful restart.",
          )}
          run={(input) =>
            restartServerBMC(name, Boolean((input as OSActionValues).force))
          }
          successMessage="Server restart triggered"
          invalidateKeys={[serverQueryKey(name)]}
        />
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Power state</div>
        <div className="col-10 detail-table-cell">
          {powerStateBadge(bmcData?.server_power_state)}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Indicator LED</div>
        <div className="col-10 detail-table-cell">
          {locationIndicatorBadge(
            hasBMCData ? bmcData?.server_location_indicator_active : undefined,
          )}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Health status</div>
        <div className="col-10 detail-table-cell">
          {healthStatusBadge(bmcData?.server_health_status)}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Last reset</div>
        <div className="col-10 detail-table-cell">
          {formatDate(bmcData?.server_last_reset_time || "")}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Boot progress</div>
        <div className="col-10 detail-table-cell">
          {bootProgress(bmcData?.server_boot_progress)}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">BMC vendor</div>
        <div className="col-10 detail-table-cell">{bmcData?.bmc_vendor}</div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">BMC model</div>
        <div className="col-10 detail-table-cell">{bmcData?.bmc_model}</div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">BMC firmware version</div>
        <div className="col-10 detail-table-cell">
          {bmcData?.bmc_firmware_version}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Protocol</div>
        <div className="col-10 detail-table-cell">
          {bmcData?.bmc_protocol} {bmcData?.bmc_protocol_version}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Server manufacturer</div>
        <div className="col-10 detail-table-cell">
          {bmcData?.server_manufacturer}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Server model</div>
        <div className="col-10 detail-table-cell">{bmcData?.server_model}</div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Serial number</div>
        <div className="col-10 detail-table-cell">
          {bmcData?.server_serial_number}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">BIOS version</div>
        <div className="col-10 detail-table-cell">
          {bmcData?.server_bios_version}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">
          BIOS attributes{" "}
          <span
            onClick={() => setIsBiosAttributesVisible(!isBiosAttributesVisible)}
            className="hide-field-switch"
          >
            {isBiosAttributesVisible ? (
              <>
                <IoChevronDownOutline /> Hide
              </>
            ) : (
              <>
                <IoChevronUpOutline /> Show
              </>
            )}
          </span>
        </div>
        <div className="col-10 detail-table-cell">
          {isBiosAttributesVisible && (
            <pre>
              {JSON.stringify(bmcData?.server_bios_attributes, null, 2)}
            </pre>
          )}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">Last updated</div>
        <div className="col-10 detail-table-cell">
          {formatDate(bmcData?.last_updated || "")}
        </div>
      </div>
      <div className="row">
        <div className="col-2 detail-table-header">
          BMC data{" "}
          <span
            onClick={() => setIsDataVisible(!isDataVisible)}
            className="hide-field-switch"
          >
            {isDataVisible ? (
              <>
                <IoChevronDownOutline /> Hide
              </>
            ) : (
              <>
                <IoChevronUpOutline /> Show
              </>
            )}
          </span>
        </div>
        <div className="col-10 detail-table-cell">
          {isDataVisible && <pre>{JSON.stringify(bmcData, null, 2)}</pre>}
        </div>
      </div>
      <h5 className="mt-4">Virtual media</h5>
      {virtualMediaUnavailable && (
        <div className="alert alert-warning py-2" role="alert">
          The BMC could not report its virtual media devices, so this shows what
          was last seen rather than what the server has now:{" "}
          {virtualMediaUnavailable}
        </div>
      )}
      <ExtendedDataTable
        headers={[
          "ID",
          "Inserted",
          "Image",
          "Connected via",
          "Status",
          "Media types",
          "Transfer method",
          "Transfer protocol",
          "Write protected",
        ]}
        rows={virtualMediaRows}
        isLoading={isLoading}
        error={error}
      />
      <h5 className="mt-4">Event logs</h5>
      {logSourcesError ? (
        <div>
          Error while loading log sources: <pre>{logSourcesError.message}</pre>
        </div>
      ) : !isLogSourcesLoading && logSources.length == 0 ? (
        <div>The BMC does not provide any log sources.</div>
      ) : (
        <>
          <Form.Select
            className="mb-3 w-auto"
            value={logSource}
            disabled={isLogSourcesLoading}
            onChange={(e) => setLogSource(e.target.value)}
          >
            <option value="">Select a log source</option>
            {logSources.map((source) => (
              <option key={source} value={source}>
                {source}
              </option>
            ))}
          </Form.Select>
          {logSource != "" && (
            <ExtendedDataTable
              headers={["Timestamp", "Severity", "Type", "Code", "Message"]}
              rows={logRows}
              isLoading={isLogEntriesLoading}
              error={logEntriesError}
            />
          )}
        </>
      )}
    </div>
  );
};

export default ServerBMC;
