import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ChannelDetail from "pages/ChannelDetail";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const channelPath = "/1.0/provisioning/channels/testing";
const channel = {
  name: "testing",
  description: "Testing releases",
  last_updated: "2026-11-10T12:00:00",
};

const paths = [
  "/ui/provisioning/channels/:name",
  "/ui/provisioning/channels/:name/:activeTab",
];

const renderDetail = (tab: string, routes: Record<string, Handler> = {}) => {
  const api = mockFetch({
    [`GET ${channelPath}`]: ok(channel),
    "GET /1.0/provisioning/servers": ok([
      { name: "server01", channel: "testing" },
      { name: "server02", channel: "stable" },
    ]),
    "GET /1.0/provisioning/updates": ok([
      { uuid: "u1", version: "202611100000", channels: ["testing"] },
      { uuid: "u2", version: "202610010000", channels: ["stable"] },
      { uuid: "u3", version: "202609010000", channels: null },
    ]),
    ...routes,
  });
  const view = renderWithProviders(<ChannelDetail />, {
    path: paths,
    route: `/ui/provisioning/channels/testing${tab}`,
  });

  return { ...view, api };
};

test("shows the channel with its servers and updates", async () => {
  renderDetail("");

  expect(await screen.findByText("Testing releases")).toBeInTheDocument();
  expect(screen.getByText("2026-11-10 12:00")).toBeInTheDocument();
  expect(await screen.findByText("server01")).toHaveAttribute(
    "href",
    "/ui/provisioning/servers/server01",
  );
  expect(screen.queryByText("server02")).not.toBeInTheDocument();
  expect(await screen.findByText("202611100000")).toHaveAttribute(
    "href",
    "/ui/provisioning/updates/u1",
  );
  expect(screen.queryByText("202610010000")).not.toBeInTheDocument();
});

test("reports a channel that can not be loaded", async () => {
  renderDetail("", { [`GET ${channelPath}`]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading channel"),
  ).toBeInTheDocument();
});

test("deletes the channel", async () => {
  const { user, pathname, queryClient } = renderDetail("", {
    [`DELETE ${channelPath}`]: ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  const dialog = await screen.findByRole("dialog");
  expect(
    within(dialog).getByText(/delete the channel "testing"/),
  ).toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Delete" }));

  await expectToast("Channel testing deleted", "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["channels"] });
  expect(pathname()).toBe("/ui/provisioning/updates-view/channels");
});

test("reports a failed deletion", async () => {
  const { user } = renderDetail("", {
    [`DELETE ${channelPath}`]: apiError(400, "Channel in use"),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(await screen.findByRole("dialog")).getByRole("button", {
      name: "Delete",
    }),
  );

  await expectToast("Channel in use", "error");
});

test("updates the channel description, its name is fixed", async () => {
  const { user, api } = renderDetail("/configuration", {
    [`PUT ${channelPath}`]: ok(),
  });

  expect(await screen.findByLabelText("Name")).toBeDisabled();
  const description = screen.getByLabelText("Description");
  await user.clear(description);
  await user.type(description, "Candidates");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Channel testing updated", "success");
  expect(JSON.parse(api.calls(`PUT ${channelPath}`)[0].body!)).toEqual({
    name: "testing",
    description: "Candidates",
    last_updated: "",
  });
});

test("reports a failed update", async () => {
  const { user } = renderDetail("/configuration", {
    [`PUT ${channelPath}`]: apiError(400, "Invalid channel"),
  });

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Invalid channel", "error");
});

test("keeps the channel name escaped when switching tabs", async () => {
  const encodedName = "legacy%2Fname%20%3F%23%25";
  mockFetch({
    [`GET /1.0/provisioning/channels/${encodedName}`]: ok({
      ...channel,
      name: "legacy/name ?#%",
    }),
    "GET /1.0/provisioning/servers": ok([]),
    "GET /1.0/provisioning/updates": ok([]),
  });
  const { user, pathname } = renderWithProviders(<ChannelDetail />, {
    path: paths,
    route: `/ui/provisioning/channels/${encodedName}`,
  });

  await user.click(await screen.findByRole("tab", { name: "Configuration" }));

  expect(pathname()).toBe(
    `/ui/provisioning/channels/${encodedName}/configuration`,
  );
});
