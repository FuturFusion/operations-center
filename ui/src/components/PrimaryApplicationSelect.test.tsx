import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import PrimaryApplicationSelect from "components/PrimaryApplicationSelect";
import { renderWithProviders } from "test/render";

const settings = {
  auth: "tls",
  environment: {
    server_clustered: false,
    server_name: "operations-center",
    server_address: "",
    deployable_applications: ["incus-lts-7.0", "migration-manager"],
  },
};

test.each([
  {
    name: "offers only deployable applications",
    value: "",
    want: ["Select an application", "Incus (7.0 LTS)", "Migration Manager"],
  },
  {
    name: "keeps a current value, that is not deployable",
    value: "incus",
    want: [
      "Select an application",
      "Incus (7.0 LTS)",
      "Migration Manager",
      "Incus (not deployable)",
    ],
  },
])("$name", async ({ value, want }) => {
  renderWithProviders(
    <PrimaryApplicationSelect value={value} onChange={vi.fn()} />,
    { settings },
  );

  const select = await screen.findByRole("combobox");
  await within(select).findByText("Migration Manager");

  expect(
    within(select)
      .getAllByRole("option")
      .map((option) => option.textContent),
  ).toEqual(want);
});
