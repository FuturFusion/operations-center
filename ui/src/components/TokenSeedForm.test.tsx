import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import TokenSeedForm from "components/TokenSeedForm";
import { renderWithProviders } from "test/render";
import { TokenSeed } from "types/token";

const settings = {
  auth: "tls",
  environment: {
    server_clustered: false,
    server_name: "operations-center",
    server_address: "",
    deployable_applications: ["incus-lts-7.0", "migration-manager"],
  },
};

const seedWithIncus: TokenSeed = {
  name: "seed",
  description: "",
  public: false,
  seeds: {
    applications: {
      version: "1",
      applications: [{ name: "incus" }],
    },
    install: null,
    network: null,
    migration_manager: null,
    operations_center: null,
  },
};

test("submits the selected primary application", async () => {
  const handleSubmit = vi.fn();
  renderWithProviders(<TokenSeedForm onSubmit={handleSubmit} />, {
    settings,
  });

  const select = screen.getByLabelText("Application");
  await within(select).findByText("Migration Manager");

  fireEvent.change(screen.getByLabelText("Name"), {
    target: { value: "seed" },
  });
  fireEvent.change(select, { target: { value: "migration-manager" } });
  fireEvent.click(screen.getByRole("button", { name: "Submit" }));

  await waitFor(() => {
    expect(handleSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "seed",
        seeds: expect.objectContaining({
          applications: {
            version: "1",
            applications: [{ name: "migration-manager" }],
          },
        }),
      }),
    );
  });
});

test("marks a stored primary application, that is not deployable", async () => {
  renderWithProviders(
    <TokenSeedForm seed={seedWithIncus} onSubmit={vi.fn()} />,
    { settings },
  );

  const select = screen.getByLabelText("Application");
  await within(select).findByText("Migration Manager");

  expect(select).toHaveValue("incus");
  expect(
    within(select).getByRole("option", { selected: true }),
  ).toHaveTextContent("Incus (not deployable)");
});
