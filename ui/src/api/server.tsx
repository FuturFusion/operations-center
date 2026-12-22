import { APIResponse } from "types/response";
import { BMCLogEvent, Server, ServerFull, Settings } from "types/server";
import { Changelog } from "types/changelog";
import { APIError, processResponse } from "util/response";

// The server answers 401 if it rejects the credentials, for example an ended
// OIDC session. The user must log in again, like an untrusted user.
const rejectedCredentials: Settings = {
  api_status: "",
  api_version: 0,
  auth: "untrusted",
  server_version: "",
};

export const fetchSettings = (): Promise<Settings> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch((error) => {
        if (error instanceof APIError && error.code === 401) {
          resolve(rejectedCredentials);
          return;
        }

        // Show other errors. A 503 means a problem with the OIDC issuer or the
        // configuration. A login fails then too.
        reject(error);
      });
  });
};

export const fetchServers = (filter: string): Promise<Server[]> => {
  let url = "/1.0/provisioning/servers?recursion=1";
  if (filter) {
    url += `&filter=${filter}`;
  }

  return new Promise((resolve, reject) => {
    fetch(url)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const fetchServer = (name: string): Promise<ServerFull> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

// The detail keys are separate from the list keys ["servers", filter]. A filter
// that matches a server name must not share the cache entry of the server.
export const serverQueryKey = (name: string): string[] => [
  "servers",
  "detail",
  name,
];

export const fetchServerChangelog = (name: string): Promise<Changelog> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/changelog`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const preRegisterServer = (body: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers`, {
      method: "POST",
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

export const deployServer = (name: string, body: string): Promise<void> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/:deploy`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: body,
    })
      .then(processResponse)
      .then(() => resolve())
      .catch(reject);
  });
};

export const cancelServerDeployment = (
  name: string,
  skipCleanup: boolean,
): Promise<void> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/:cancel-deploy`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ skip_cleanup: skipCleanup }),
    })
      .then(processResponse)
      .then(() => resolve())
      .catch(reject);
  });
};

export const deleteServer = (name: string): Promise<APIResponse<object>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}`, { method: "DELETE" })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const renameServer = (
  name: string,
  body: string,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}`, {
      method: "POST",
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

export const updateServer = (
  name: string,
  body: string,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}`, {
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

export const resyncServer = (name: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/:resync`, {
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

export const evacuateServer = (name: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/:evacuate`, {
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

export const poweroffServer = (name: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/:poweroff`, {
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

export const rebootServer = (name: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/:reboot`, {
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

export const restoreServer = (name: string): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/:restore`, {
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

export const updateSystemServer = (
  name: string,
  updateOS: boolean,
  applications: string[],
  osOnly = false,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/:update`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        os: { name: "os", trigger_update: updateOS },
        os_only: osOnly,
        applications: applications.map((name) => ({
          name: name,
          trigger_update: true,
        })),
      }),
    })
      .then((response) => response.json())
      .then((data) => resolve(data))
      .catch(reject);
  });
};

export const refreshServerBMC = (name: string): Promise<void> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/bmc/:refresh`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
    })
      .then(processResponse)
      .then(() => resolve())
      .catch(reject);
  });
};

const serverBMCPowerAction = (
  name: string,
  action: string,
  force: boolean,
): Promise<void> => {
  return new Promise((resolve, reject) => {
    fetch(
      `/1.0/provisioning/servers/${name}/bmc/:${action}${force ? "?force=1" : ""}`,
      {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
      },
    )
      .then(processResponse)
      .then(() => resolve())
      .catch(reject);
  });
};

export const powerOnServerBMC = (
  name: string,
  force: boolean,
): Promise<void> => {
  return serverBMCPowerAction(name, "server-power-on", force);
};

export const powerOffServerBMC = (
  name: string,
  force: boolean,
): Promise<void> => {
  return serverBMCPowerAction(name, "server-power-off", force);
};

export const restartServerBMC = (
  name: string,
  force: boolean,
): Promise<void> => {
  return serverBMCPowerAction(name, "server-restart", force);
};

export const setServerLocationIndicatorBMC = (
  name: string,
  active: boolean,
): Promise<void> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/bmc/:server-locate`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ active: active }),
    })
      .then(processResponse)
      .then(() => resolve())
      .catch(reject);
  });
};

export const fetchServerBMCLogSources = (name: string): Promise<string[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/bmc/logs`)
      .then(processResponse)
      .then((data) => resolve(data.metadata ?? []))
      .catch(reject);
  });
};

export const fetchServerBMCLogEntries = (
  name: string,
  logSource: string,
): Promise<BMCLogEvent[]> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/bmc/logs/${logSource}`)
      .then(processResponse)
      .then((data) => resolve(data.metadata ?? []))
      .catch(reject);
  });
};

export const fetchSystemNetwork = (name: string): Promise<object> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/network`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const updateSystemNetwork = (
  name: string,
  body: string,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/network`, {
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

export const fetchSystemStorage = (name: string): Promise<object> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/storage`)
      .then(processResponse)
      .then((data) => resolve(data.metadata))
      .catch(reject);
  });
};

export const updateSystemStorage = (
  name: string,
  body: string,
): Promise<APIResponse<null>> => {
  return new Promise((resolve, reject) => {
    fetch(`/1.0/provisioning/servers/${name}/system/storage`, {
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
