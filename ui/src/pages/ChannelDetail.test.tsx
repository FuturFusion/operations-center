import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import ChannelDetail from "pages/ChannelDetail";
import { mockFetch, ok } from "test/fetch";
import { renderWithProviders } from "test/render";

const channel = {
  name: "legacy/name ?#%",
  description: "Legacy channel",
  last_updated: "2026-11-18T09:05:07",
};

const encodedName = "legacy%2Fname%20%3F%23%25";

test("keeps the channel name escaped when switching tabs", async () => {
  mockFetch({
    [`GET /1.0/provisioning/channels/${encodedName}`]: ok(channel),
    "GET /1.0/provisioning/servers": ok([]),
    "GET /1.0/provisioning/updates": ok([]),
  });
  const { user, pathname } = renderWithProviders(<ChannelDetail />, {
    path: [
      "/ui/provisioning/channels/:name",
      "/ui/provisioning/channels/:name/:activeTab",
    ],
    route: `/ui/provisioning/channels/${encodedName}`,
  });

  await user.click(await screen.findByRole("tab", { name: "Configuration" }));

  expect(pathname()).toBe(
    `/ui/provisioning/channels/${encodedName}/configuration`,
  );
});
