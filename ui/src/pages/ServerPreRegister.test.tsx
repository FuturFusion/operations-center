import { screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ServerPreRegister from "pages/ServerPreRegister";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const preRegister = "POST /1.0/provisioning/servers";
const path = "/ui/provisioning/servers/pre-register";

const submit = async (handler: Handler, bmcEndpoint: string) => {
  const api = mockFetch({
    "GET /1.0/provisioning/channels": ok([{ name: "stable" }]),
    [preRegister]: handler,
  });
  const view = renderWithProviders(<ServerPreRegister />, {
    path,
    route: path,
  });
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  await view.user.type(screen.getByLabelText("Name"), "server01");
  if (bmcEndpoint) {
    await view.user.type(screen.getByLabelText("URL"), bmcEndpoint);
  }

  await view.user.click(screen.getByRole("button", { name: "Pre register" }));

  return { ...view, api, invalidate };
};

test("pre registers the server", async () => {
  // The BMC API type is set, if a BMC is given.
  const view = await submit(ok(), "https://bmc01");

  await expectToast("Server server01 pre registered", "success");
  expect(JSON.parse(view.api.calls(preRegister)[0].body ?? "")).toEqual({
    name: "server01",
    description: "",
    properties: {},
    public_connection_url: "",
    channel: "stable",
    bmc_config: {
      api_type: "redfish-v1-generic",
      endpoint: "https://bmc01",
      certificate: "",
      auto_pin_certificate: false,
      username: "",
      password: "",
    },
  });
  expect(view.invalidate).toHaveBeenCalledWith({ queryKey: ["servers"] });
  expect(view.pathname()).toBe("/ui/provisioning/servers-view");
});

test("stays on the form, if the pre registration fails", async () => {
  const { pathname } = await submit(apiError(409, "Server already exists"), "");

  await expectToast("Server already exists", "error");
  expect(pathname()).toBe(path);
});
