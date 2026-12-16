import type { Server } from "types/server";

export enum ServerType {
  Incus = "incus",
  IncusLTS70 = "incus-lts-7.0",
  MigrationManager = "migration-manager",
  OperationsCenter = "operations-center",
}

export const ServerTypeString = {
  "": "",
  incus: "Incus",
  "incus-lts-7.0": "Incus (7.0 LTS)",
  "migration-manager": "Migration Manager",
  "operations-center": "Operations Center",
};

export const IncusServerTypeString = {
  incus: "Incus",
  "incus-lts-7.0": "Incus (7.0 LTS)",
};

export type ServerTypeKey = keyof typeof ServerTypeString;

// Returns the options of the primary application select. The current value
// stays an option, so editing an existing seed does not change it silently.
export const primaryApplicationOptions = (
  deployable: string[],
  current: string,
): string[] => {
  const options = ["", ...deployable];
  if (!options.includes(current)) {
    options.push(current);
  }

  return options;
};

// Returns the label of a primary application option. It marks a value, that
// the server rejects, so the user knows to change it.
export const primaryApplicationLabel = (
  deployable: string[],
  option: string,
): string => {
  if (option === "") {
    return "Select an application";
  }

  const label = ServerTypeString[option as ServerTypeKey] ?? option;
  if (deployable.includes(option)) {
    return label;
  }

  return `${label} (not deployable)`;
};

// Returns the version of the primary application, preferring the friendly one.
export const primaryApplicationVersion = (server: Server): string => {
  const application = server.version_data?.applications?.find(
    (app) => app.name !== "" && app.name in ServerTypeString,
  );

  return application?.friendly_version || application?.version || "";
};

export enum ServerStatus {
  Unknown = "unknown",
  Unregistered = "unregistered",
  Deploying = "deploying",
  Pending = "pending",
  Ready = "ready",
  Offline = "offline",
}

export enum ServerAction {
  Evacuate = "evacuate",
  PowerOff = "poweroff",
  Reboot = "reboot",
  Restore = "restore",
  Update = "update",
}
