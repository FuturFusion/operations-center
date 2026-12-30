import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import BootSecuritySelect from "components/BootSecuritySelect";
import { BootSecurityType } from "types/token";

const options: { value: BootSecurityType; label: string }[] = [
  {
    value: "optimal",
    label: "Optimal boot security (UEFI Secure Boot and TPM 2.0)",
  },
  { value: "no_tpm", label: "Degraded boot security (no TPM 2.0 module)" },
  { value: "no_secure_boot", label: "Degraded boot security (no Secure Boot)" },
];

test.each(options)("selects $value", async ({ value, label }) => {
  const user = userEvent.setup();
  const handleChange = vi.fn();
  const other: BootSecurityType = value == "optimal" ? "no_tpm" : "optimal";
  const { rerender } = render(
    <BootSecuritySelect value={other} onChange={handleChange} />,
  );

  expect(screen.getByLabelText(label)).not.toBeChecked();
  await user.click(screen.getByLabelText(label));
  expect(handleChange).toHaveBeenCalledExactlyOnceWith(value);

  rerender(<BootSecuritySelect value={value} onChange={handleChange} />);
  expect(screen.getByLabelText(label)).toBeChecked();
});
