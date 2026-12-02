import { screen, within } from "@testing-library/react";
import { Route, Routes } from "react-router";
import { expect, test } from "vitest";
import OCCluster from "pages/OCCluster";
import { mockFetch, ok } from "test/fetch";
import { renderWithProviders } from "test/render";
import { OCClusterMember } from "types/oc_cluster";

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

const renderOCCluster = (clustered: boolean) => {
  return renderWithProviders(
    <Routes>
      <Route path="/ui/oc-cluster" element={<OCCluster />} />
    </Routes>,
    {
      route: "/ui/oc-cluster",
      settings: {
        environment: {
          server_clustered: clustered,
          server_name: clustered ? "m2" : "operations-center",
        },
      },
    },
  );
};

test("lists the members and marks the leader and the member serving the page", async () => {
  mockFetch({
    [getMembers]: ok([
      member("m1", { leader: true }),
      member("m2"),
      member("m3", { offline: true }),
    ]),
  });

  renderOCCluster(true);

  // The address is unique, unlike the name, which the address contains.
  const row = async (name: string) =>
    (await screen.findByText(`${name}.example.com:8443`)).closest("tr")!;

  expect(within(await row("m1")).getByText("leader")).toBeInTheDocument();
  expect(within(await row("m2")).getByText("this member")).toBeInTheDocument();
  expect(within(await row("m3")).getByText("Offline")).toBeInTheDocument();
  expect(screen.getAllByText("this member")).toHaveLength(1);
});

test("shows a standalone server as not clustered", async () => {
  const fetches = mockFetch({});

  renderOCCluster(false);

  expect(
    await screen.findByText("This Operations Center is not clustered."),
  ).toBeInTheDocument();
  expect(fetches.calls(getMembers)).toHaveLength(0);
});
