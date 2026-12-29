import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import TokenCreate from "pages/TokenCreate";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const create = "POST /1.0/provisioning/tokens";

const renderCreate = (handler: Handler) => {
  const api = mockFetch({
    "GET /1.0/provisioning/channels": ok([{ name: "stable" }]),
    [create]: handler,
  });
  const view = renderWithProviders(<TokenCreate />, {
    path: "/ui/provisioning/tokens/create",
    route: "/ui/provisioning/tokens/create",
  });

  return { ...view, api };
};

test("creates a token, expiring in 30 days by default", async () => {
  const { user, api, pathname } = renderCreate(ok());

  await user.type(screen.getByLabelText("Description"), "Rack 3");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Token created", "success");
  expect(pathname()).toBe("/ui/provisioning/servers-view/tokens");

  const body = JSON.parse(api.calls(create)[0].body!);
  expect(body).toMatchObject({
    description: "Rack 3",
    channel: "",
    uses_remaining: 1,
  });
  const days = (Date.parse(body.expire_at) - Date.now()) / (24 * 3600 * 1000);
  expect(days).toBeGreaterThan(29.9);
  expect(days).toBeLessThanOrEqual(30);
});

test("reports a failed creation", async () => {
  const { user, pathname } = renderCreate(apiError(400, "Invalid token"));

  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Invalid token", "error");
  expect(pathname()).toBe("/ui/provisioning/tokens/create");
});
