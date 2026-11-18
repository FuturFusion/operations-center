import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import ChannelCreate from "pages/ChannelCreate";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const create = "POST /1.0/provisioning/channels";

const renderCreate = (handler: Handler) => {
  const api = mockFetch({ [create]: handler });
  const view = renderWithProviders(<ChannelCreate />, {
    path: "/ui/provisioning/channels/create",
    route: "/ui/provisioning/channels/create",
  });

  return { ...view, api };
};

test("creates a channel", async () => {
  const { user, api, pathname } = renderCreate(ok());

  await user.type(screen.getByLabelText("Name"), "edge");
  await user.type(screen.getByLabelText("Description"), "Daily builds");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Channel created", "success");
  expect(pathname()).toBe("/ui/provisioning/updates-view/channels");
  expect(JSON.parse(api.calls(create)[0].body!)).toEqual({
    name: "edge",
    description: "Daily builds",
    last_updated: "",
  });
});

test("reports a failed creation", async () => {
  const { user, pathname } = renderCreate(apiError(409, "Channel exists"));

  await user.type(screen.getByLabelText("Name"), "edge");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Channel exists", "error");
  expect(pathname()).toBe("/ui/provisioning/channels/create");
});
