import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ServerDetail from "pages/ServerDetail";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders, rowValue } from "test/render";
import { Server } from "types/server";

const server = {
  name: "server01",
  cluster: "cluster01",
  description: "Rack 3",
  properties: { rack: "3" },
  connection_url: "https://10.0.0.1:8443",
  public_connection_url: "",
  channel: "stable",
  server_type: "incus",
  server_status: "ready",
  certificate: "-----BEGIN CERTIFICATE-----",
  fingerprint: "abc123",
  last_updated: "2026-11-18T09:05:00",
  last_seen: "0001-01-01T00:00:00Z",
  hardware_data: '{"cpu":"x86"}',
  os_data: '{"kernel":"6.8"}',
  bmc_config: { api_type: "" },
  version_data: {
    os: { name: "incusos", version: "202611010000", version_next: "" },
    applications: [{ name: "incus", version: "6.18" }],
    needs_reboot: false,
    needs_update: false,
    in_maintenance: 0,
  },
} as unknown as Server;

const serverRoute = "GET /1.0/provisioning/servers/server01";
const deleteRoute = "DELETE /1.0/provisioning/servers/server01";

const renderDetail = (handlers: Record<string, Handler>) => {
  const api = mockFetch(handlers);
  const view = renderWithProviders(<ServerDetail />, {
    path: [
      "/ui/provisioning/servers/:name",
      "/ui/provisioning/servers/:name/:activeTab",
    ],
    route: "/ui/provisioning/servers/server01",
  });

  return { ...view, api };
};

test("shows the overview of the server", async () => {
  const { user } = renderDetail({ [serverRoute]: ok(server) });

  expect(await screen.findByText("Rack 3")).toBeInTheDocument();
  expect(rowValue("Cluster name")).toBe("cluster01");
  expect(rowValue("Properties")?.trim()).toBe("rack:3");
  expect(rowValue("Connection URL")).toBe("https://10.0.0.1:8443");
  expect(rowValue("OS version")).toBe("202611010000");
  expect(rowValue("Type")).toBe("Incus");
  expect(rowValue("Application version")).toBe("6.18");
  expect(rowValue("Fingerprint")).toBe("abc123");
  expect(rowValue("Last updated")).toBe("2026-11-18 09:05");
  expect(rowValue("Last seen")).toBe("");

  // The hardware and OS data are collapsed.
  expect(screen.queryByText(/"cpu/)).not.toBeInTheDocument();
  await user.click(screen.getAllByText("Show")[0]);
  expect(screen.getByText(/"cpu/)).toBeInTheDocument();
  await user.click(screen.getByText("Show"));
  expect(screen.getByText(/kernel/)).toBeInTheDocument();
  await user.click(screen.getAllByText("Hide")[0]);
  expect(screen.queryByText(/"cpu/)).not.toBeInTheDocument();
});

test("reports a server, which can not be loaded", async () => {
  renderDetail({ [serverRoute]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading server"),
  ).toBeInTheDocument();
});

test("switches the tab through the URL", async () => {
  const { user, pathname } = renderDetail({ [serverRoute]: ok(server) });

  await user.click(await screen.findByRole("tab", { name: "BMC" }));

  expect(pathname()).toBe("/ui/provisioning/servers/server01/bmc");
  // Deleting is offered on the overview only.
  expect(
    screen.queryByRole("button", { name: "Delete" }),
  ).not.toBeInTheDocument();
});

const confirmDelete = async (deleteHandler: Handler) => {
  const view = renderDetail({
    [serverRoute]: ok(server),
    [deleteRoute]: deleteHandler,
  });
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  await view.user.click(await screen.findByRole("button", { name: "Delete" }));
  const dialog = await screen.findByRole("dialog");
  expect(
    within(dialog).getByText(
      /Are you sure you want to delete the server "server01"\?/,
    ),
  ).toBeInTheDocument();
  await view.user.click(within(dialog).getByRole("button", { name: "Delete" }));

  return { ...view, invalidate };
};

test("deletes the server", async () => {
  const { api, invalidate, pathname } = await confirmDelete(ok());

  await expectToast("Server server01 deleted", "success");
  expect(api.calls(deleteRoute)).toHaveLength(1);
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["servers"] });
  expect(pathname()).toBe("/ui/provisioning/servers-view");
});

test("reports a failed deletion", async () => {
  const { pathname } = await confirmDelete(
    apiError(400, "Server is in a cluster"),
  );

  await expectToast("Server is in a cluster", "error");
  expect(pathname()).toBe("/ui/provisioning/servers/server01");
});
