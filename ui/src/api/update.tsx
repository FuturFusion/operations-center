import { APIResponse } from "types/response";
import { Changelog } from "types/changelog";
import { Update, UpdateFile } from "types/update";
import { processResponse } from "util/response";

export const fetchUpdates = (): Promise<Update[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates?recursion=1`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const fetchUpdate = (uuid: string): Promise<Update> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/${uuid}`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const fetchUpdateFiles = (uuid: string): Promise<UpdateFile[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/${uuid}/files`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const updateArchiveURL = (uuid: string): string =>
  `/1.0/provisioning/updates/${uuid}/archive`;

// checkUpdateArchive fails with the error of the server if the export of the
// update fails. A HEAD request transfers no archive. Its response has no body,
// so a GET request fetches the error message after a failure.
export const checkUpdateArchive = async (uuid: string): Promise<void> => {
  const head = await fetch(updateArchiveURL(uuid), { method: "HEAD" });
  if (head.ok) {
    return;
  }

  const response = await fetch(updateArchiveURL(uuid));
  if (!response.ok) {
    await processResponse(response);
  }

  // The export works again, for example after a refresh.
  await response.body?.cancel();
};

export const fetchUpdateChangelog = (
  uuid: string,
  channel: string,
  upstream: boolean = false,
): Promise<Changelog> => {
  const params = new URLSearchParams({ channel });
  if (upstream) {
    params.set("upstream", "true");
  }

  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/${uuid}/changelog?${params.toString()}`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const downloadUpdateFile = (
  uuid: string,
  filename: string,
): Promise<string> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/${uuid}/files/${filename}`)
      .then(async (response) => {
        if (!response.ok) {
          const r = await response.json();
          throw Error(r.error);
        }

        return response.blob();
      })
      .then((data) => resolve(URL.createObjectURL(data)))
      .catch(reject);
  });
};

export const updateUpdate = (
  uuid: string,
  body: string,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/${uuid}`, {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
      },
      body: body,
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const importUpdates = (
  body: File | null,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates`, {
      method: "POST",
      headers: {
        "Content-Type": "application/octet-stream",
      },
      body: body,
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const refreshUpdates = (): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/:refresh`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const cleanupUpdates = (
  force: boolean,
): Promise<APIResponse<object>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates?force=${force}`, {
      method: "DELETE",
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const downloadUpdate = (
  version: string,
  channels: string[],
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/updates/:download`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ version, channels }),
    })
      .then(processResponse)
      .then((data) => resolve(data))
      .catch(reject);
  });
};
