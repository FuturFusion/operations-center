import { screen, waitFor, within } from "@testing-library/react";
import { Route, Routes } from "react-router";
import { expect, test } from "vitest";
import OCCluster from "pages/OCCluster";
import {
  apiError,
  mockFetch,
  ok,
  raw,
  Routes as FetchRoutes,
} from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";
import { OCClusterMember } from "types/oc_cluster";
import { Settings } from "types/server";

const getMembers = "GET /1.0/membership/members";

const member = (name: string, extra: Partial<OCClusterMember> = {}) => ({
  name: name,
  address: `${name}.example.com:8443`,
  roles: ["voter"],
  last_heartbeat: "2026-12-02T10:00:00Z",
  leader: false,
  offline: false,
  file_sets: 0,
  ...extra,
});

const renderOCCluster = (
  clustered: boolean,
  tab = "",
  serverName = clustered ? "m2" : "operations-center",
) => {
  return renderWithProviders(
    <Routes>
      <Route path="/ui/oc-cluster" element={<OCCluster />} />
      <Route path="/ui/oc-cluster/:activeTab" element={<OCCluster />} />
    </Routes>,
    {
      route: tab ? `/ui/oc-cluster/${tab}` : "/ui/oc-cluster",
      settings: {
        environment: {
          server_clustered: clustered,
          server_name: serverName,
          server_address: clustered ? "m2.example.com:8443" : "",
          deployable_applications: [],
        },
      },
    },
  );
};

test.each([
  { name: "with its name", serverName: "m2" },
  { name: "with its address as name", serverName: "m2.example.com:8443" },
])(
  "lists the members and marks the leader and the member serving the page $name",
  async ({ serverName }) => {
    mockFetch({
      [getMembers]: ok([
        member("m1", { leader: true }),
        member("m2"),
        member("m3", { offline: true }),
      ]),
    });

    renderOCCluster(true, "", serverName);

    // The address is unique, unlike the name, which the address contains.
    const row = async (name: string) =>
      (await screen.findByText(`${name}.example.com:8443`)).closest("tr")!;

    expect(within(await row("m1")).getByText("leader")).toBeInTheDocument();
    expect(
      within(await row("m2")).getByText("this member"),
    ).toBeInTheDocument();
    expect(within(await row("m3")).getByText("Offline")).toBeInTheDocument();
    expect(screen.getAllByText("this member")).toHaveLength(1);
  },
);

test.each<{
  name: string;
  settings: Partial<Settings> | null;
  routes: FetchRoutes;
  wantText: string | RegExp;
}>([
  {
    name: "points a standalone server to the settings",
    settings: {
      environment: {
        server_clustered: false,
        server_name: "operations-center",
        server_address: "",
        deployable_applications: [],
      },
    },
    routes: {},
    wantText: /This Operations Center is not clustered/,
  },
  {
    name: "does not claim standalone without the environment",
    settings: {},
    routes: {},
    wantText: "The cluster state is not available. Log in again.",
  },
  {
    name: "shows why loading the settings failed",
    settings: null,
    routes: { ["GET /1.0"]: apiError(500, "boom") },
    wantText: "Error while loading the server state: boom",
  },
])("$name", async ({ settings, routes, wantText }) => {
  const fetches = mockFetch(routes);

  renderWithProviders(<OCCluster />, { settings: settings });

  expect(await screen.findByText(wantText)).toBeInTheDocument();
  expect(fetches.calls(getMembers)).toHaveLength(0);
});

test("shows the status of a response, which is not JSON", async () => {
  mockFetch({
    [getMembers]: ok([member("m1", { leader: true }), member("m3")]),
    ["DELETE /1.0/membership/members/m3"]: raw(502, "<html>Bad Gateway</html>"),
  });

  const { user } = renderOCCluster(true);

  const row = (await screen.findByText("m3.example.com:8443")).closest("tr")!;
  await user.click(within(row).getByTitle("Remove member"));
  await user.click(await screen.findByRole("button", { name: "Remove" }));

  await expectToast(
    "Error during cluster member removal: 502 : <html>Bad Gateway</html>",
    "error",
  );
  expect(screen.getByRole("dialog")).toBeInTheDocument();
});

test("removes a member storing files only by force with its name typed", async () => {
  const fetches = mockFetch({
    [getMembers]: ok([
      member("m1", { leader: true }),
      member("m3", { file_sets: 2 }),
    ]),
    ["DELETE /1.0/membership/members/m3"]: ok(),
  });

  const { user } = renderOCCluster(true);

  const row = (await screen.findByText("m3.example.com:8443")).closest("tr")!;
  await user.click(within(row).getByTitle("Remove member"));

  const remove = await screen.findByRole("button", { name: "Remove" });
  expect(remove).toBeDisabled();

  await user.click(screen.getByLabelText("Force the removal"));
  expect(remove).toBeDisabled();

  await user.type(screen.getByLabelText(/to confirm the forced removal/), "m3");
  await user.click(remove);

  await waitFor(() =>
    expect(fetches.calls("DELETE /1.0/membership/members/m3")).toHaveLength(1),
  );
  expect(fetches.calls("DELETE /1.0/membership/members/m3")[0].url).toBe(
    "/1.0/membership/members/m3?force=1",
  );
});

test("shows the join token after issuing it", async () => {
  const fetches = mockFetch({
    ["GET /1.0/membership/tokens"]: ok([]),
    ["POST /1.0/membership/tokens"]: ok(),
    ["GET /1.0/membership/tokens/m4"]: ok("encoded-token"),
  });

  const { user } = renderOCCluster(true, "tokens");

  await user.click(
    await screen.findByRole("button", { name: "Issue join token" }),
  );
  await user.type(screen.getByLabelText("Member name"), "m4");
  await user.click(screen.getByRole("button", { name: "Issue" }));

  expect(await screen.findByLabelText("Join token")).toHaveValue(
    "encoded-token",
  );
  expect(
    JSON.parse(fetches.calls("POST /1.0/membership/tokens")[0].body ?? ""),
  ).toEqual({ server_name: "m4", expiry: "3h" });
});

test("closes the issue dialog if only loading the issued token fails", async () => {
  mockFetch({
    ["GET /1.0/membership/tokens"]: ok([]),
    ["POST /1.0/membership/tokens"]: ok(),
    ["GET /1.0/membership/tokens/m4"]: apiError(500, "boom"),
  });

  const { user } = renderOCCluster(true, "tokens");

  await user.click(
    await screen.findByRole("button", { name: "Issue join token" }),
  );
  await user.type(screen.getByLabelText("Member name"), "m4");
  await user.click(screen.getByRole("button", { name: "Issue" }));

  await expectToast(/Join token issued, but loading it failed/, "error");
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
  await user.click(screen.getByRole("button", { name: "Issue join token" }));
  expect(screen.getByLabelText("Member name")).toHaveValue("");
});
