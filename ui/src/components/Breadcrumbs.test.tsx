import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import Breadcrumbs from "components/Breadcrumbs";
import { renderWithProviders } from "test/render";

test.each([
  ["manual", "From configuration"],
  ["template", "From template"],
])("names the cluster create tab %s by its title", (tab, title) => {
  renderWithProviders(<Breadcrumbs />, {
    route: `/ui/provisioning/clusters/create/${tab}`,
  });

  const nav = screen.getByRole("navigation", { name: "breadcrumb" });
  expect(nav).toHaveTextContent(`Clusters / Create / ${title}`);
});

test.each([
  ["networks", "Networks"],
  ["network_acls", "Network ACLs"],
  ["network_load_balancers", "Network load balancers"],
  ["storage_volumes", "Storage volumes"],
])("shows the inventory path %s as %s", (path, label) => {
  renderWithProviders(<Breadcrumbs />, { route: `/ui/inventory/${path}` });

  const nav = screen.getByRole("navigation", { name: "breadcrumb" });
  expect(nav.textContent).toBe(label);
});
