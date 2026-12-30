import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import NetworkAddressSet from "pages/NetworkAddressSet";
import { apiError, mockFetch, ok } from "test/fetch";
import { renderWithProviders } from "test/render";

const addressSet = (cluster: string, project: string, name: string) => ({
  uuid: `${cluster}-${project}-${name}`,
  cluster,
  project_name: project,
  name,
  object: {},
  last_updated: "2025-03-12T10:57:43Z",
});

const mockAddressSets = (handler: ReturnType<typeof ok>) =>
  mockFetch({
    "GET /1.0/inventory/network_address_sets": handler,
    "GET /1.0/provisioning/clusters": ok([]),
    "GET /1.0/provisioning/servers": ok([]),
  });

const renderPage = (query = "") =>
  renderWithProviders(<NetworkAddressSet />, {
    route: `/ui/inventory/network_address_sets${query}`,
  });

test("lists the network address sets sorted by cluster, project and name", async () => {
  mockAddressSets(
    ok([
      addressSet("c2", "default", "app"),
      addressSet("c1", "tenant", "db"),
      addressSet("c1", "default", "web"),
      addressSet("c1", "default", "mail"),
    ]),
  );
  renderPage();

  await screen.findByText("db");
  const rows = screen
    .getAllByRole("row")
    .slice(1)
    .map((row) =>
      within(row)
        .getAllByRole("cell")
        .slice(0, 3)
        .map((cell) => cell.textContent),
    );
  expect(rows).toEqual([
    ["mail", "default", "c1"],
    ["web", "default", "c1"],
    ["db", "tenant", "c1"],
    ["app", "default", "c2"],
  ]);
});

test("passes the filter of the URL and of the search box to the API", async () => {
  const api = mockAddressSets(ok([]));
  const { user } = renderPage("?filter=name%3D%3D%22web%22");

  await screen.findByText("Name");
  const search = screen.getByRole("textbox");
  await user.clear(search);
  await user.type(search, 'name=="db" && project=="a+b"{Enter}');
  await screen.findByText("Name");

  expect(
    api
      .calls("GET /1.0/inventory/network_address_sets")
      .map(({ url }) =>
        new URL(url, "http://localhost").searchParams.get("filter"),
      ),
  ).toEqual(['name=="web"', 'name=="db" && project=="a+b"']);
});

test("reports a failed request", async () => {
  mockAddressSets(apiError(500, "Database down"));
  renderPage();

  expect(await screen.findByText("Database down")).toBeInTheDocument();
});
