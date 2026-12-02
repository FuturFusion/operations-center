import { APIResponse } from "types/response";
import { OCClusterJoinToken, OCClusterMember } from "types/oc_cluster";
import { processResponse } from "util/response";

export const fetchOCClusterMembers = (): Promise<OCClusterMember[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/membership/members`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

const send = (
  method: string,
  url: string,
  body?: unknown,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(url, {
      method: method,
      headers: { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const removeOCClusterMember = (
  name: string,
  force: boolean,
): Promise<APIResponse<null>> => {
  const query = force ? "?force=1" : "";
  return send(
    "DELETE",
    `/1.0/membership/members/${encodeURIComponent(name)}${query}`,
  );
};

export const moveOCClusterMemberFiles = (
  name: string,
  target: string,
): Promise<APIResponse<null>> => {
  return send(
    "POST",
    `/1.0/membership/members/${encodeURIComponent(name)}/:move-files`,
    { target: target },
  );
};

export const fetchOCClusterTokens = (): Promise<OCClusterJoinToken[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/membership/tokens`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

// fetchOCClusterToken returns the encoded join token of the server.
export const fetchOCClusterToken = (serverName: string): Promise<string> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/membership/tokens/${encodeURIComponent(serverName)}`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const issueOCClusterToken = (
  serverName: string,
  expiry: string,
): Promise<APIResponse<null>> => {
  return send("POST", `/1.0/membership/tokens`, {
    server_name: serverName,
    expiry: expiry,
  });
};

export const deleteOCClusterToken = (
  serverName: string,
): Promise<APIResponse<null>> => {
  return send(
    "DELETE",
    `/1.0/membership/tokens/${encodeURIComponent(serverName)}`,
  );
};

// enableOCCluster makes this server the first member of a cluster, the daemon restarts afterwards.
export const enableOCCluster = (
  serverName: string,
  clusterAddress: string,
): Promise<APIResponse<null>> => {
  return send("POST", `/1.0/membership/:enable`, {
    server_name: serverName,
    cluster_address: clusterAddress,
  });
};
