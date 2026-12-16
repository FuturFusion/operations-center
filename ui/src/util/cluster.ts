export const RestoreModeValues = {
  "": "Move the evacuated instances back (default)",
  skip: "Leave the instances where they are",
} as const;

export const ClusterUpdateInProgress = {
  Inactive: "",
  ApplyUpdate: "applying updates",
  ApplyUpdateWithReboot: "applying updates with reboot",
  RollingRestart: "restarting servers",
  RollingReboot: "rolling reboot",
  Error: "error",
} as const;

export const validateConnectionURL = (value: string): string | undefined => {
  if (!value.trim()) {
    return "Connection URL is required";
  }

  return undefined;
};
