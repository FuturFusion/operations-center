import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ServerConfiguration from "pages/ServerConfiguration";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";
import { Server } from "types/server";

const server = {
  name: "server01",
  description: "Rack 3",
  properties: {},
  public_connection_url: "https://server01:8443",
  channel: "stable",
  bmc_config: {
    api_type: "redfish-v1-generic",
    endpoint: "https://bmc01",
    certificate: "",
    auto_pin_certificate: true,
    username: "admin",
    password: "secret",
  },
} as unknown as Server;

const base = "/1.0/provisioning/servers/server01";
const update = `PUT ${base}`;
const rename = `POST ${base}`;
const network = `PUT ${base}/system/network`;
const storage = `PUT ${base}/system/storage`;

const mockServer = (handlers: Record<string, Handler>) =>
  mockFetch({
    [`GET ${base}`]: ok(server),
    [`GET ${base}/system/network`]: ok({ dns: { hostname: "server01" } }),
    [`GET ${base}/system/storage`]: ok({ pools: [] }),
    "GET /1.0/provisioning/channels": ok([
      { name: "stable" },
      { name: "testing" },
    ]),
    ...handlers,
  });

const renderPage = () =>
  renderWithProviders(<ServerConfiguration />, {
    path: "/ui/provisioning/servers/:name/configuration",
    route: "/ui/provisioning/servers/server01/configuration",
  });

const renderConfiguration = async (handlers: Record<string, Handler> = {}) => {
  const api = mockServer(handlers);
  const view = renderPage();

  await screen.findByDisplayValue("Rack 3");

  return { ...view, api };
};

// The sections of the form are fieldsets, each with its own submit button.
const submitSection = async (
  user: Awaited<ReturnType<typeof renderConfiguration>>["user"],
  label: string,
) => {
  const fieldset = screen
    .getByLabelText(label)
    .closest("fieldset") as HTMLElement;
  await user.click(within(fieldset).getByRole("button", { name: "Submit" }));
};

const body = (
  api: Awaited<ReturnType<typeof renderConfiguration>>["api"],
  route: string,
) => JSON.parse(api.calls(route)[0].body ?? "");

test("shows the configuration of the server", async () => {
  await renderConfiguration();

  expect(screen.getByLabelText("Name")).toHaveValue("server01");
  expect(screen.getByLabelText("Public connection URL")).toHaveValue(
    "https://server01:8443",
  );
  expect(screen.getByLabelText("URL")).toHaveValue("https://bmc01");
  expect(screen.getByLabelText("Username")).toHaveValue("admin");
  expect(screen.getByLabelText("Network configuration")).toHaveValue(
    "dns:\n  hostname: server01\n",
  );
  expect(screen.getByLabelText("Storage configuration")).toHaveValue(
    "pools: []\n",
  );
});

test.each([
  ["allows to change the channel of a standalone server", "", true],
  ["does not allow to change the channel of a cluster member", "c1", false],
])("%s", async (_, cluster, wantEnabled) => {
  await renderConfiguration({ [`GET ${base}`]: ok({ ...server, cluster }) });

  const select = await screen.findByRole("combobox");
  expect(select.matches(":enabled")).toBe(wantEnabled);
});

test("reports a configuration, which can not be loaded", async () => {
  mockServer({
    [`GET ${base}/system/network`]: apiError(500, "Server offline"),
  });
  renderPage();

  expect(
    await screen.findByText("Error while loading servers"),
  ).toBeInTheDocument();
});

test("updates the configuration", async () => {
  const { user, api, queryClient } = await renderConfiguration({
    [update]: ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.clear(screen.getByLabelText("Description"));
  await user.type(screen.getByLabelText("Description"), "Rack 4");
  await submitSection(user, "Description");

  await expectToast("Server server01 updated", "success");
  expect(body(api, update)).toEqual({
    description: "Rack 4",
    properties: {},
    public_connection_url: "https://server01:8443",
    channel: "stable",
    bmc_config: {
      api_type: "redfish-v1-generic",
      endpoint: "https://bmc01",
      certificate: "",
      auto_pin_certificate: true,
      username: "admin",
      password: "secret",
    },
  });
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: ["servers", "server01"],
  });
});

test("clears the BMC API type without a BMC", async () => {
  const { user, api } = await renderConfiguration({ [update]: ok() });

  await user.clear(screen.getByLabelText("URL"));
  await submitSection(user, "URL");

  await expectToast("Server server01 updated", "success");
  expect(body(api, update).bmc_config.api_type).toBe("");
});

test("reports a failed update", async () => {
  const { user } = await renderConfiguration({
    [update]: apiError(400, "Invalid URL"),
  });

  await submitSection(user, "Description");

  await expectToast("Error during server update: Invalid URL", "error");
});

test.each([
  { label: "Network configuration", route: network, kind: "network" },
  { label: "Storage configuration", route: storage, kind: "storage" },
])("updates the $kind configuration", async ({ label, route }) => {
  const { user, api } = await renderConfiguration({ [route]: ok() });

  fireEvent.change(screen.getByLabelText(label), {
    target: { value: "key: value\n" },
  });
  await submitSection(user, label);

  await waitFor(() => {
    expect(api.calls(route)).toHaveLength(1);
  });
  expect(body(api, route)).toEqual({ key: "value" });
});

test.each([
  { label: "Network configuration", route: network, kind: "network" },
  { label: "Storage configuration", route: storage, kind: "storage" },
])(
  "rejects invalid YAML for the $kind configuration",
  async ({ label, route, kind }) => {
    const { user, api } = await renderConfiguration({ [route]: ok() });

    fireEvent.change(screen.getByLabelText(label), {
      target: { value: "key: [unclosed" },
    });
    await submitSection(user, label);

    await expectToast(
      new RegExp(`Error during YAML ${kind} value parsing`),
      "error",
    );
    expect(api.calls(route)).toHaveLength(0);
  },
);

test.each([
  { label: "Network configuration", route: network, kind: "network" },
  { label: "Storage configuration", route: storage, kind: "storage" },
])(
  "reports a failed update of the $kind configuration",
  async ({ label, route, kind }) => {
    const { user } = await renderConfiguration({
      [route]: apiError(400, "Rejected"),
    });

    await submitSection(user, label);

    await expectToast(
      `Error during ${kind} configuration update: Rejected`,
      "error",
    );
  },
);

test("renames the server", async () => {
  const renamed = "/1.0/provisioning/servers/server02";
  const view = await renderConfiguration({
    [rename]: ok(),
    // The configuration of the renamed server is loaded after the navigation.
    [`GET ${renamed}`]: ok({ ...server, name: "server02" }),
    [`GET ${renamed}/system/network`]: ok({}),
    [`GET ${renamed}/system/storage`]: ok({}),
  });

  await view.user.clear(screen.getByLabelText("Name"));
  await view.user.type(screen.getByLabelText("Name"), "server02");
  await view.user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Server server02 renamed", "success");
  expect(body(view.api, rename)).toEqual({ name: "server02" });
  expect(view.pathname()).toBe(
    "/ui/provisioning/servers/server02/configuration",
  );
});

test("does not rename to the same name", async () => {
  const { user, api } = await renderConfiguration();

  await user.click(screen.getByRole("button", { name: "Rename" }));

  expect(api.calls(rename)).toHaveLength(0);
});

test("reports a failed rename", async () => {
  const { user } = await renderConfiguration({
    [rename]: apiError(409, "Name taken"),
  });

  await user.type(screen.getByLabelText("Name"), "-new");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Name taken", "error");
});
