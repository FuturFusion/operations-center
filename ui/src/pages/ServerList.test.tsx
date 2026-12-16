import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import ServerList from "pages/ServerList";
import { apiError, mockFetch, ok } from "test/fetch";
import { renderWithProviders } from "test/render";
import { Server } from "types/server";

const server = (
  name: string,
  cluster: string,
  overrides: Partial<Server> = {},
) =>
  ({
    name,
    cluster,
    description: "",
    properties: {},
    connection_url: `https://${name}:8443`,
    public_connection_url: "",
    server_type: "incus",
    server_status: "ready",
    server_status_detail: "",
    system_state_is_trusted: true,
    bmc_config: { api_type: "" },
    version_data: {
      os: { name: "incusos", version: "202611010000", version_next: "" },
      applications: [
        { name: "incus", version: "202611010000", friendly_version: "6.18" },
      ],
      needs_reboot: false,
      needs_update: false,
      in_maintenance: 0,
    },
    ...overrides,
  }) as Server;

const renderList = (route = "/ui/provisioning/servers-view") =>
  renderWithProviders(<ServerList />, {
    path: "/ui/provisioning/servers-view",
    route,
  });

// Names of the servers in the order shown, taken from the first column.
const shownNames = () =>
  screen
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).getAllByRole("cell")[0].textContent);

test("lists the servers sorted by cluster and name", async () => {
  mockFetch({
    "GET /1.0/provisioning/servers": ok([
      server("b", "cluster02"),
      server("c", "cluster01", {
        description: "Rack 3",
        properties: { rack: "3" },
        public_connection_url: "https://public:8443",
      }),
      server("a", "cluster01"),
    ]),
  });
  renderList();

  expect(await screen.findByText("Rack 3")).toBeInTheDocument();
  expect(shownNames()).toEqual(["a", "c", "b"]);

  const row = screen.getByText("Rack 3").closest("tr") as HTMLElement;
  expect(within(row).getByText("rack:3")).toBeInTheDocument();
  expect(within(row).getByText("202611010000")).toBeInTheDocument();
  expect(within(row).getByText("Incus")).toBeInTheDocument();
  expect(within(row).getByText("6.18")).toBeInTheDocument();
  expect(within(row).getByText("ready")).toBeInTheDocument();
  expect(
    within(row)
      .getByTitle("Open the public connection URL of the server")
      .closest("a"),
  ).toHaveAttribute("href", "https://public:8443");
});

test("passes the filter of the URL to the API", async () => {
  const api = mockFetch({ "GET /1.0/provisioning/servers": ok([]) });
  renderList("/ui/provisioning/servers-view?filter=cluster%3D%3D%22c1%22");

  await screen.findByText("Name");

  // The quotes are encoded by the fetch mock when parsing the URL.
  expect(api.calls()[0].url).toBe(
    "/1.0/provisioning/servers?recursion=1&filter=cluster==%22c1%22",
  );
});

test("reports a failing server list", async () => {
  mockFetch({
    "GET /1.0/provisioning/servers": apiError(500, "Database down"),
  });
  renderList();

  expect(await screen.findByText("Database down")).toBeInTheDocument();
});

test("opens the pre registration", async () => {
  mockFetch({ "GET /1.0/provisioning/servers": ok([]) });
  const { user, pathname } = renderList();

  await user.click(screen.getByRole("button", { name: "Pre register" }));

  expect(pathname()).toBe("/ui/provisioning/servers/pre-register");
});
