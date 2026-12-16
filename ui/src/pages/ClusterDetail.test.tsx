import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ClusterDetail from "pages/ClusterDetail";
import {
  apiError,
  Handler,
  mockFetch,
  ok,
  RecordedRequest,
  Routes,
} from "test/fetch";
import { stubDownloads } from "test/download";
import { expectToast, renderWithProviders, rowValue } from "test/render";

const cluster = (name: string) => ({
  name,
  connection_url: `https://${name}:8443`,
  channel: "stable",
  description: "Main cluster",
  properties: { env: "prod" },
  config: {
    rolling_restart: { post_restore_delay: "5m", restore_mode: "skip" },
  },
  certificate: "-----BEGIN CERTIFICATE-----",
  fingerprint: "abcdef123456",
  status: "ready",
  last_updated: "2026-11-18T09:05:07",
  update_status: {
    needs_reboot: [],
    needs_update: [],
    in_maintenance: [],
    in_progress_status: { in_progress: "", error: "", last_updated: "" },
  },
});

// Answers with the cluster named in the path, so a renamed cluster loads as well.
const clusterByPath: Handler = (request: RecordedRequest) =>
  ok(cluster(request.path.split("/").pop() ?? ""))(request);

const renderPage = (route: string, routes: Routes = {}) => {
  const api = mockFetch({
    "GET /1.0/provisioning/clusters/c1": clusterByPath,
    "GET /1.0/provisioning/clusters/c2": clusterByPath,
    "GET /1.0/provisioning/channels": ok([
      { name: "stable" },
      { name: "testing" },
    ]),
    ...routes,
  });
  const view = renderWithProviders(<ClusterDetail />, {
    path: [
      "/ui/provisioning/clusters/:name",
      "/ui/provisioning/clusters/:name/:activeTab",
    ],
    route,
  });

  return { ...view, api };
};

test("shows the overview of the cluster", async () => {
  renderPage("/ui/provisioning/clusters/c1");

  await screen.findByText("Fingerprint");

  expect(rowValue("Name")).toBe("c1");
  expect(rowValue("Description")).toBe("Main cluster");
  expect(rowValue("Properties")?.trim()).toBe("env:prod");
  expect(rowValue("Connection URL")).toBe("https://c1:8443");
  expect(rowValue("Channel")).toBe("stable");
  expect(rowValue("Restore mode")).toBe("Leave the instances where they are");
  expect(rowValue("Post restore delay")).toBe("5m");
  expect(rowValue("Fingerprint")).toBe("abcdef123456");
  expect(rowValue("Last updated")).toBe("2026-11-18 09:05");
});

test("reports failing to load the cluster", async () => {
  renderPage("/ui/provisioning/clusters/c1", {
    "GET /1.0/provisioning/clusters/c1": apiError(404, "Cluster not found"),
  });

  expect(
    await screen.findByText("Error while loading cluster"),
  ).toBeInTheDocument();
});

test("deletes the cluster in the selected mode", async () => {
  const route = "DELETE /1.0/provisioning/clusters/c1";
  const { user, api, queryClient, pathname } = renderPage(
    "/ui/provisioning/clusters/c1",
    { [route]: ok() },
  );
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  const dialog = screen.getByRole("dialog");
  await user.click(within(dialog).getByLabelText("Factory reset"));
  await user.click(within(dialog).getByRole("button", { name: "Delete" }));

  await expectToast("Cluster c1 deleted", "success");
  expect(pathname()).toBe("/ui/provisioning/clusters-view/clusters");
  expect(api.calls(route)[0].url).toBe(
    "/1.0/provisioning/clusters/c1?mode=factory-reset",
  );
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["clusters"] });
});

test("reports a failed deletion", async () => {
  const { user, pathname } = renderPage("/ui/provisioning/clusters/c1", {
    "DELETE /1.0/provisioning/clusters/c1": apiError(
      400,
      "Cluster has servers",
    ),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }),
  );

  await expectToast("Cluster has servers", "error");
  expect(pathname()).toBe("/ui/provisioning/clusters/c1");
});

test("updates the configuration", async () => {
  const route = "PUT /1.0/provisioning/clusters/c1";
  const { user, api } = renderPage(
    "/ui/provisioning/clusters/c1/configuration",
    {
      [route]: ok(),
    },
  );

  const description = await screen.findByLabelText("Description");
  expect(description).toHaveValue("Main cluster");

  await user.clear(description);
  await user.type(description, "Edge cluster");
  await user.clear(screen.getByLabelText("Post restore delay"));
  await user.type(screen.getByLabelText("Post restore delay"), "1m");
  // The label of the channel select is not associated with it.
  const testing = await screen.findByRole("option", { name: "testing" });
  await user.selectOptions(testing.closest("select")!, "testing");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Cluster c1 updated", "success");
  expect(JSON.parse(api.calls(route)[0].body ?? "")).toEqual({
    description: "Edge cluster",
    properties: { env: "prod" },
    connection_url: "https://c1:8443",
    channel: "testing",
    config: {
      rolling_restart: { post_restore_delay: "1m", restore_mode: "skip" },
    },
  });
});

test("requires a connection URL", async () => {
  const { user, api } = renderPage(
    "/ui/provisioning/clusters/c1/configuration",
  );

  await user.clear(await screen.findByLabelText("Connection URL"));
  await user.click(screen.getByRole("button", { name: "Submit" }));

  expect(
    await screen.findByText("Connection URL is required"),
  ).toBeInTheDocument();
  expect(api.calls("PUT /1.0/provisioning/clusters/c1")).toHaveLength(0);
});

test("reports a failed update", async () => {
  const { user } = renderPage("/ui/provisioning/clusters/c1/configuration", {
    "PUT /1.0/provisioning/clusters/c1": apiError(400, "Invalid channel"),
  });

  await screen.findByLabelText("Description");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Error during cluster update: Invalid channel", "error");
});

test("renames the cluster", async () => {
  const route = "POST /1.0/provisioning/clusters/c1";
  const { user, api, pathname } = renderPage(
    "/ui/provisioning/clusters/c1/configuration",
    { [route]: ok() },
  );

  // Renaming to the current name does nothing.
  await user.click(await screen.findByRole("button", { name: "Rename" }));
  expect(api.calls(route)).toHaveLength(0);

  const name = screen.getByLabelText("Name");
  await user.clear(name);
  await user.type(name, "c2");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Cluster c2 renamed", "success");
  expect(JSON.parse(api.calls(route)[0].body ?? "")).toEqual({ name: "c2" });
  expect(pathname()).toBe("/ui/provisioning/clusters/c2/configuration");
});

test("reports a failed rename", async () => {
  const { user } = renderPage("/ui/provisioning/clusters/c1/configuration", {
    "POST /1.0/provisioning/clusters/c1": apiError(409, "Name already in use"),
  });

  const name = await screen.findByLabelText("Name");
  await user.clear(name);
  await user.type(name, "c2");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Name already in use", "error");
});

test("lists and downloads the artifacts", async () => {
  const downloads = stubDownloads();
  const { user } = renderPage("/ui/provisioning/clusters/c1/artifacts", {
    "GET /1.0/provisioning/clusters/c1/artifacts": ok([
      {
        name: "terraform",
        description: "Terraform",
        last_updated: "2026-11-18T09:05:07",
      },
    ]),
    "GET /1.0/provisioning/clusters/c1/artifacts/terraform": ok(),
  });

  const link = await screen.findByText("terraform");
  expect(link.closest("a")).toHaveAttribute(
    "href",
    "/ui/provisioning/clusters/c1/artifacts/terraform/files",
  );

  const row = link.closest("tr") as HTMLElement;
  await user.click(within(row).getByTitle("Download artifact"));
  await waitFor(() => {
    expect(downloads).toEqual(["terraform.zip"]);
  });
});

test("reports failing to load the artifacts", async () => {
  renderPage("/ui/provisioning/clusters/c1/artifacts", {
    "GET /1.0/provisioning/clusters/c1/artifacts": apiError(
      500,
      "Database unavailable",
    ),
  });

  expect(
    await screen.findByText(
      "Error while loading artifacts: Database unavailable",
    ),
  ).toBeInTheDocument();
});
