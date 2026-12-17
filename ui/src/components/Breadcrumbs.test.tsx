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
