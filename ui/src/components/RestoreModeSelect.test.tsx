import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import RestoreModeSelect from "components/RestoreModeSelect";

test("selects the restore mode", async () => {
  const user = userEvent.setup();
  const handleChange = vi.fn();
  const { rerender } = render(
    <RestoreModeSelect value="" onChange={handleChange} />,
  );

  // The label is not associated with the select.
  const select = screen.getByRole("combobox");
  expect(screen.getByText("Restore mode")).toBeInTheDocument();
  expect(select).toHaveDisplayValue(
    "Move the evacuated instances back (default)",
  );

  await user.selectOptions(select, "Leave the instances where they are");
  expect(handleChange).toHaveBeenCalledExactlyOnceWith("skip");

  rerender(<RestoreModeSelect value="skip" onChange={handleChange} />);
  expect(select).toHaveDisplayValue("Leave the instances where they are");
});
