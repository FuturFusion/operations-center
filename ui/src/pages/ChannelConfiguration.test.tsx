import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import ChannelConfiguration from "pages/ChannelConfiguration";
import { mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const channel = {
  name: "legacy/name ?#%",
  description: "Legacy channel",
  last_updated: "2026-11-18T09:05:07",
};

const encodedName = "legacy%2Fname%20%3F%23%25";

test("keeps the channel name escaped when saving", async () => {
  const route = `PUT /1.0/provisioning/channels/${encodedName}`;
  const api = mockFetch({
    [`GET /1.0/provisioning/channels/${encodedName}`]: ok(channel),
    [route]: ok(),
  });
  const { user, pathname } = renderWithProviders(<ChannelConfiguration />, {
    path: "/ui/provisioning/channels/:name/configuration",
    route: `/ui/provisioning/channels/${encodedName}/configuration`,
  });

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Channel legacy/name ?#% updated", "success");
  expect(api.calls(route)).toHaveLength(1);
  expect(pathname()).toBe(
    `/ui/provisioning/channels/${encodedName}/configuration`,
  );
});
