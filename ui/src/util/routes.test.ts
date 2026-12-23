import { matchRoutes } from "react-router";
import { expect, test } from "vitest";
import NetworkAddressSet from "pages/NetworkAddressSet";
import { routes } from "util/routes";

test("routes to the network address sets", () => {
  const matches = matchRoutes(
    routes.map(({ path }) => ({ path })),
    "/ui/inventory/network_address_sets",
  );
  const path = matches?.[0].route.path;

  expect(routes.find((route) => route.path === path)?.component).toBe(
    NetworkAddressSet,
  );
});
