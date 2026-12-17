import { KeyboardEvent } from "react";

export function bytesToHumanReadable(
  bytes: number,
  decimalPlaces: number = 2,
): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB", "YiB"];
  if (bytes === 0) return "0 B";

  const k = 1024;
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  const size = bytes / Math.pow(k, i);

  return `${size.toFixed(decimalPlaces)} ${units[i]}`;
}

export function humanReadableToBytes(input: string): number {
  const binaryUnits = [
    "B",
    "KiB",
    "MiB",
    "GiB",
    "TiB",
    "PiB",
    "EiB",
    "ZiB",
    "YiB",
  ];
  const decimalUnits = ["B", "KB", "MB", "GB", "TB", "PB", "EB", "ZB", "YB"];
  const regex =
    /^([\d.]+)\s*(B|KiB|MiB|GiB|TiB|PiB|EiB|ZiB|YiB|KB|MB|GB|TB|PB|EB|ZB|YB)$/i;

  const match = input.match(regex);
  if (!match) {
    throw new Error(
      "Invalid format. Example of valid formats: 1 KiB, 100 MiB, 1.5 GiB, 1.5 GB",
    );
  }

  const value = parseFloat(match[1]);
  const unit = match[2];

  // Check if the unit is in the binary (base-1024) or decimal (base-1000) system
  let index = binaryUnits.findIndex(
    (u) => u.toLowerCase() === unit.toLowerCase(),
  );
  let base = 1024; // Default to binary

  if (index === -1) {
    index = decimalUnits.findIndex(
      (u) => u.toLowerCase() === unit.toLowerCase(),
    );
    base = 1000;
  }

  if (index === -1) {
    throw new Error(
      `Invalid unit: ${unit}. Allowed units are: ${binaryUnits.join(", ")}, ${decimalUnits.join(", ")}`,
    );
  }

  return Math.round(value * Math.pow(base, index));
}

export const secondaryIncusAppOptions = {
  "incus-ceph": "Ceph",
  "incus-linstor": "LINSTOR",
};

export function downloadFile(url: string, filename: string) {
  const a = document.createElement("a");
  a.href = url;
  a.download = `${filename}`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.URL.revokeObjectURL(url);
}

// Explicit handler for Ctrl+A, since Firefox does not handle this shortcut properly.
export const handleCtrlA = (
  handler: (e: KeyboardEvent<HTMLSelectElement>) => void,
) => {
  return (e: KeyboardEvent<HTMLSelectElement>) => {
    if (e.ctrlKey && e.key === "a") {
      handler(e);
    }
  };
};

// The user information of a URL ends at the last "@" before the path.
// The user name cannot contain ":", so the password starts after the first ":".
const urlPasswordPattern = /^([a-z][a-z0-9+.-]*:\/\/[^:/?#@]*:)[^/?#]*@/i;

// redactURLPassword replaces the password in url, so the UI does not show it.
export function redactURLPassword(url: string): string {
  return url.replace(urlPasswordPattern, "$1****@");
}

// The API replaces a secret with this placeholder for a caller that must not see it.
export const redactedPlaceholder = "[REDACTED]";

// displaySecret returns the value to show for a secret that the API might have hidden.
export function displaySecret(value: string): string {
  return value === redactedPlaceholder ? "***" : value;
}

// displaySecrets replaces every placeholder of a hidden secret in value, for
// example in a URL.
export function displaySecrets(value: string): string {
  return value.split(redactedPlaceholder).join("***");
}
