import { FC } from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { useFormik } from "formik";
import { expect, test, vi } from "vitest";
import TokenImageForm from "components/TokenImageForm";
import { renderWithProviders } from "test/render";
import { TokenImageFormValues } from "types/token";
import { BootSecurity, DriveSortOrder } from "util/token";

const settings = {
  auth: "tls",
  environment: {
    server_clustered: false,
    server_name: "operations-center",
    server_address: "",
    deployable_applications: ["incus-lts-7.0", "migration-manager"],
  },
};

const initialValues: TokenImageFormValues = {
  architecture: "x86_64",
  type: "iso",
  seeds: {
    application: "",
    secondary_applications: [],
    migration_manager: "",
    operations_center: "",
    install: {
      force_install: true,
      force_reboot: false,
      boot_security: BootSecurity.OPTIMAL,
      target: {
        id: "",
        bus: "",
        min_size: "",
        max_size: "",
        sort_order: DriveSortOrder.SINGLE,
      },
    },
    network: "",
  },
};

// TokenImageForm gets its form state from its parent.
const Harness: FC<{ onSubmit: (values: TokenImageFormValues) => void }> = ({
  onSubmit,
}) => {
  const formik = useFormik({ initialValues, onSubmit });

  return (
    <>
      <TokenImageForm formik={formik} />
      <button onClick={() => formik.handleSubmit()}>Submit</button>
    </>
  );
};

test("offers only deployable applications and keeps the selection", async () => {
  const handleSubmit = vi.fn();
  renderWithProviders(<Harness onSubmit={handleSubmit} />, { settings });

  const select = screen.getByLabelText("Application");
  await within(select).findByText("Migration Manager");

  expect(
    within(select)
      .getAllByRole("option")
      .map((option) => option.textContent),
  ).toEqual(["Select an application", "Incus (7.0 LTS)", "Migration Manager"]);

  fireEvent.change(select, { target: { value: "incus-lts-7.0" } });
  fireEvent.click(screen.getByRole("button", { name: "Submit" }));

  await waitFor(() => {
    expect(handleSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        seeds: expect.objectContaining({ application: "incus-lts-7.0" }),
      }),
      expect.anything(),
    );
  });
});
