import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import ImageTypeSelect from "components/ImageTypeSelect";

test("selects the image type", async () => {
  const user = userEvent.setup();
  const handleChange = vi.fn();
  const { rerender } = render(
    <ImageTypeSelect value="raw" onChange={handleChange} />,
  );

  expect(screen.getByLabelText(/USB/)).toBeChecked();
  await user.click(screen.getByLabelText(/ISO/));
  expect(handleChange).toHaveBeenLastCalledWith("iso");

  rerender(<ImageTypeSelect value="iso" onChange={handleChange} />);
  expect(screen.getByLabelText(/ISO/)).toBeChecked();
  await user.click(screen.getByLabelText(/USB/));
  expect(handleChange).toHaveBeenLastCalledWith("raw");
});
