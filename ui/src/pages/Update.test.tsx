import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import Update from "pages/Update";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const update = {
  uuid: "6e0e6d4b-30a1-4c4c-b0d6-3d5ba6d6bdd4",
  version: "202611100000",
  published_at: "2026-11-10T12:00:00",
  severity: "low",
  origin: "images.linuxcontainers.org",
  channels: ["testing"],
  upstream_channels: ["stable", "testing"],
  changelog: "",
  update_status: "ready",
};

const updatePath = `/1.0/provisioning/updates/${update.uuid}`;

const renderUpdates = (routes: Record<string, Handler> = {}, tab = "") => {
  const api = mockFetch({
    "GET /1.0/provisioning/updates": ok([update]),
    "GET /1.0/provisioning/channels": ok([
      { name: "stable", description: "", last_updated: "" },
      { name: "testing", description: "", last_updated: "" },
    ]),
    ...routes,
  });
  const view = renderWithProviders(<Update />, {
    path: [
      "/ui/provisioning/updates-view",
      "/ui/provisioning/updates-view/:activeTab",
    ],
    route: `/ui/provisioning/updates-view${tab}`,
  });

  return { ...view, api };
};

test("lists the updates", async () => {
  renderUpdates();

  const link = await screen.findByText("202611100000");
  const row = link.closest("tr")!;
  expect(link).toHaveAttribute(
    "href",
    `/ui/provisioning/updates/${update.uuid}`,
  );
  expect(
    within(row)
      .getAllByRole("cell")
      .map((c) => c.textContent),
  ).toEqual([
    "202611100000",
    "2026-11-10 12:00",
    "low",
    "stable, testing",
    "testing",
    "ready",
    expect.any(String),
  ]);
});

test("reports a failure to load the updates", async () => {
  renderUpdates({
    "GET /1.0/provisioning/updates": apiError(500, "Database down"),
  });

  expect(
    await screen.findByText("Error while loading updates: Database down"),
  ).toBeInTheDocument();
});

test("switches to the channels", async () => {
  // Every channel row loads its changelog.
  const { user } = renderUpdates({
    "GET /1.0/provisioning/channels/stable/changelog": ok([]),
    "GET /1.0/provisioning/channels/testing/changelog": ok([]),
  });

  await user.click(await screen.findByRole("tab", { name: "Channels" }));

  expect(
    await screen.findByRole("button", { name: "Create channel" }),
  ).toBeInTheDocument();
});

test.each([
  {
    name: "success",
    handler: ok(),
    type: "success" as const,
    want: "Updates refresh triggered successfully",
  },
  {
    name: "API error",
    handler: apiError(503, "Upstream unreachable"),
    type: "error" as const,
    want: "Upstream unreachable",
  },
])("refreshes the updates ($name)", async ({ handler, type, want }) => {
  const { user, api } = renderUpdates({
    "POST /1.0/provisioning/updates/:refresh": handler,
  });

  await user.click(await screen.findByRole("button", { name: "Refresh" }));

  await expectToast(want, type);
  expect(api.calls("POST /1.0/provisioning/updates/:refresh")).toHaveLength(1);
});

test("imports updates from a file", async () => {
  const { user, api, queryClient } = renderUpdates({
    "POST /1.0/provisioning/updates": ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Import" }));
  const dialog = await screen.findByRole("dialog");
  const upload = within(dialog).getByRole("button", { name: "Upload" });
  expect(upload).toBeDisabled();

  const file = new File(["data"], "updates.tar.gz");
  await user.upload(dialog.querySelector('input[type="file"]')!, file);
  await user.click(upload);

  await expectToast("Updates imported", "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["updates"] });
  expect(api.calls("POST /1.0/provisioning/updates")).toHaveLength(1);
  // Compare by identity, equality ignores the content of files.
  const post = vi
    .mocked(fetch)
    .mock.calls.find(([, init]) => init?.method == "POST");
  expect(post?.[1]?.body).toBe(file);
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

test("keeps the import open, if it fails", async () => {
  const { user } = renderUpdates({
    "POST /1.0/provisioning/updates": apiError(400, "Invalid archive"),
  });

  await user.click(await screen.findByRole("button", { name: "Import" }));
  const dialog = await screen.findByRole("dialog");
  const input = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
  await user.upload(input, new File(["data"], "updates.tar.gz"));
  await user.click(within(dialog).getByRole("button", { name: "Upload" }));

  await expectToast("Invalid archive", "error");
  // A closing dialog stays in the document until its transition ends.
  expect(dialog).toHaveClass("show");
  // The file stays selected for another attempt.
  expect(input.files?.[0]?.name).toBe("updates.tar.gz");
  expect(within(dialog).getByRole("button", { name: "Upload" })).toBeEnabled();
});

test("assigns an update to channels", async () => {
  const { user, api, queryClient } = renderUpdates({
    [`PUT ${updatePath}`]: ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByTitle("Assign channels"));
  const dialog = await screen.findByRole("dialog");
  const select = within(dialog).getByRole("listbox");
  expect(
    within(select).getByRole<HTMLOptionElement>("option", { name: "testing" })
      .selected,
  ).toBe(true);

  await user.selectOptions(select, "stable");
  await user.click(within(dialog).getByRole("button", { name: "Save" }));

  await expectToast(`Update ${update.uuid} updated`, "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["updates"] });
  expect(JSON.parse(api.calls(`PUT ${updatePath}`)[0].body!)).toEqual({
    channels: ["stable", "testing"],
  });
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

test("selects all channels with Ctrl+A", async () => {
  const { user, api } = renderUpdates({ [`PUT ${updatePath}`]: ok() });

  await user.click(await screen.findByTitle("Assign channels"));
  const dialog = await screen.findByRole("dialog");
  await user.deselectOptions(within(dialog).getByRole("listbox"), "testing");
  await user.click(within(dialog).getByRole("listbox"));
  await user.keyboard("{Control>}a{/Control}");
  await user.click(within(dialog).getByRole("button", { name: "Save" }));

  await expectToast(`Update ${update.uuid} updated`, "success");
  expect(JSON.parse(api.calls(`PUT ${updatePath}`)[0].body!)).toEqual({
    channels: ["stable", "testing"],
  });
});

test("reports a failed channel assignment", async () => {
  const { user } = renderUpdates({
    [`PUT ${updatePath}`]: apiError(400, "Unknown channel"),
  });

  await user.click(await screen.findByTitle("Assign channels"));
  await user.click(
    within(await screen.findByRole("dialog")).getByRole("button", {
      name: "Save",
    }),
  );

  await expectToast("Unknown channel", "error");
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
