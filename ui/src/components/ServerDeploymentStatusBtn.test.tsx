import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import ServerDeploymentStatusBtn from "components/ServerDeploymentStatusBtn";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { renderWithProviders, rowValue } from "test/render";
import { Server, ServerDeploymentStatus } from "types/server";

const getServer = "GET /1.0/provisioning/servers/server01";

const deployment: ServerDeploymentStatus = {
  state: "waiting-for-install",
  request: {
    token_uuid: "token-1",
    seed: "seed-1",
    type: "iso",
    architecture: "",
    channel: "",
    virtual_media_id: "cd",
    force: false,
    skip_secure_boot_certificates: false,
    secure_boot_enrollment_media: true,
  },
  force_reboot: true,
  bios_profiles: ["default", "hpe"],
  bios_attributes: { BootMode: "Uefi" },
  bios_deferred_attributes: {},
  deployment_settings: { timeout: 30 },
  media_url: "https://oc/media.iso",
  secure_boot_media_url: "",
  media_bytes_read: 1536,
  retries: 2,
  last_error: "BMC timeout",
  failed_state: "",
  started_at: "2026-11-18T09:00:00",
  state_entered_at: "2026-11-18T09:05:00",
  finished_at: "0001-01-01T00:00:00Z",
  history: [
    {
      state: "started",
      entered_at: "2026-11-18T09:00:00",
      retries: 0,
      error: "",
    },
    {
      state: "inserting-media",
      entered_at: "2026-11-18T09:01:00",
      retries: 2,
      error: "BMC timeout",
    },
  ],
};

const openStatus = async (status: ServerDeploymentStatus) => {
  mockFetch({ [getServer]: ok({ name: "server01", deployment: status }) });
  const view = renderWithProviders(
    <ServerDeploymentStatusBtn
      server={{ name: "server01", deployment_state: status.state } as Server}
    />,
  );

  await view.user.click(screen.getByTitle("Show deployment status"));

  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByText(status.state);

  return dialog;
};

const openDialogWith = async (serverHandler: Handler) => {
  const api = mockFetch({ [getServer]: serverHandler });
  const listEntry = {
    name: "server01",
    deployment_state: "waiting-for-install",
  } as Server;
  const view = renderWithProviders(
    <ServerDeploymentStatusBtn server={listEntry} />,
  );

  expect(api.calls(getServer)).toHaveLength(0);

  await view.user.click(screen.getByTitle("Show deployment status"));

  return api;
};

test("no icon without a deployment", () => {
  const api = mockFetch({});
  const listEntry = { name: "server01", deployment_state: "" } as Server;

  renderWithProviders(<ServerDeploymentStatusBtn server={listEntry} />);

  expect(screen.queryByTitle("Show deployment status")).not.toBeInTheDocument();
  expect(api.calls()).toHaveLength(0);
});

test("dialog loads the deployment status of the server", async () => {
  const api = await openDialogWith(ok({ name: "server01", deployment }));

  expect(await screen.findByText("waiting-for-install")).toBeInTheDocument();
  expect(screen.getByText("token-1")).toBeInTheDocument();
  expect(api.calls(getServer)).toHaveLength(1);
});

test("dialog shows an error if the server can not be loaded", async () => {
  const api = await openDialogWith(apiError(500, "Database is down"));

  expect(
    await screen.findByText(
      /Failed to load the deployment status:.*Database is down/,
    ),
  ).toBeInTheDocument();
  expect(api.calls(getServer)).toHaveLength(1);
});

test("dialog explains a server without a deployment status", async () => {
  const api = await openDialogWith(ok({ name: "server01" }));

  expect(
    await screen.findByText(
      "No deployment status is available for this server.",
    ),
  ).toBeInTheDocument();
  expect(api.calls(getServer)).toHaveLength(1);
});

test("shows the deployment status", async () => {
  const dialog = await openStatus(deployment);

  expect(
    within(dialog).getByText('Deployment status of "server01"'),
  ).toBeInTheDocument();
  expect(rowValue("State", dialog)).toBe("waiting-for-install");
  expect(rowValue("Last error", dialog)).toBe("BMC timeout");
  expect(rowValue("Started at", dialog)).toBe("2026-11-18 09:00:00");
  expect(rowValue("Media read", dialog)).toBe("1.50 KiB");
  expect(rowValue("BIOS profiles", dialog)).toBe("default, hpe");
  expect(
    within(dialog).getByText(/inserting-media \(2 retries\): BMC timeout/),
  ).toBeInTheDocument();

  // Empty and unset values are left out.
  expect(within(dialog).queryByText("Failed in")).not.toBeInTheDocument();
  expect(within(dialog).queryByText("Finished at")).not.toBeInTheDocument();
  expect(
    within(dialog).queryByText("Secure Boot media URL"),
  ).not.toBeInTheDocument();
  expect(
    within(dialog).queryByText("BIOS deferred attributes"),
  ).not.toBeInTheDocument();
});

test("shows a failed and finished deployment", async () => {
  const dialog = await openStatus({
    ...deployment,
    failed_state: "inserting-media",
    finished_at: "2026-11-18T10:00:00",
    secure_boot_media_url: "https://oc/sb.iso",
    bios_deferred_attributes: { Pending: true },
    history: null,
  });

  expect(rowValue("Failed in", dialog)).toBe("inserting-media");
  expect(rowValue("Finished at", dialog)).toBe("2026-11-18 10:00:00");
  expect(rowValue("Secure Boot media URL", dialog)).toBe("https://oc/sb.iso");
  expect(
    within(dialog).getByText("BIOS deferred attributes"),
  ).toBeInTheDocument();
  expect(within(dialog).queryByText("History")).not.toBeInTheDocument();
});

test("shows hidden secrets as stars", async () => {
  const dialog = await openStatus({
    ...deployment,
    request: { ...deployment.request, token_uuid: "[REDACTED]" },
    media_url: "[REDACTED]",
  });

  expect(rowValue("Token", dialog)).toBe("***");
  expect(rowValue("Media URL", dialog)).toBe("***");
});
