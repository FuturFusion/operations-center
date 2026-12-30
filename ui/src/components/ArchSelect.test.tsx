import { screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ArchSelect from "components/ArchSelect";
import { renderWithProviders } from "test/render";

test.each([
  ["no empty value by default", undefined, ["x86_64", "aarch64"]],
  [
    "an empty value with its label",
    "Detect from BMC",
    ["Detect from BMC", "x86_64", "aarch64"],
  ],
])("offers %s", (_, emptyLabel, wantOptions) => {
  renderWithProviders(
    <ArchSelect value="x86_64" onChange={vi.fn()} emptyLabel={emptyLabel} />,
  );

  const options = screen.getAllByRole("option").map((o) => o.textContent);
  expect(options).toEqual(wantOptions);
});
