import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import OCClusterEnable from "components/OCClusterEnable";
import { mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

test("enables clustering and waits until the server answers clustered", async () => {
  const fetches = mockFetch({
    ["POST /1.0/membership/:enable"]: ok(),
    ["GET /1.0"]: ok({
      auth: "tls",
      environment: {
        server_clustered: true,
        server_name: "oc01",
        server_address: "192.0.2.11:8443",
        deployable_applications: [],
      },
    }),
  });

  const { user } = renderWithProviders(<OCClusterEnable />, {
    settings: {
      auth: "tls",
      environment: {
        server_clustered: false,
        server_name: "operations-center",
        server_address: "",
        deployable_applications: [],
      },
    },
  });

  await user.click(
    await screen.findByRole("button", { name: "Enable clustering" }),
  );
  await user.type(screen.getByLabelText("Server name"), "oc01");
  const address = screen.getByLabelText("Server address");
  await user.clear(address);
  await user.type(address, "192.0.2.11:8443");
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Enable clustering",
    }),
  );

  // The first poll of the restarted server happens after two seconds.
  await screen.findByText(/Clustering enabled/, {}, { timeout: 5000 });
  await expectToast("Clustering enabled, oc01 is the first member", "success");
  expect(
    JSON.parse(fetches.calls("POST /1.0/membership/:enable")[0].body ?? ""),
  ).toEqual({ server_name: "oc01", cluster_address: "192.0.2.11:8443" });
});
