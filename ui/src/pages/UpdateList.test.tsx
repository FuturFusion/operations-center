import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import UpdateList from "pages/UpdateList";
import { apiError, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const deleteUpdates = "DELETE /1.0/provisioning/updates";

const renderList = () =>
  renderWithProviders(<UpdateList />, {
    queryData: [
      [["updates"], []],
      [["channels"], []],
    ],
  });

const openCleanup = async (user: ReturnType<typeof renderList>["user"]) => {
  await user.click(screen.getByRole("button", { name: "Clean up" }));
  return screen.findByRole("dialog");
};

test("cleanup without force keeps protected updates", async () => {
  const api = mockFetch({
    [deleteUpdates]: ok(),
    "GET /1.0/provisioning/updates": ok([]),
  });
  const { user, queryClient } = renderList();
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  const dialog = await openCleanup(user);
  expect(
    within(dialog).queryByText(
      /removes all updates and all channel assignments/,
    ),
  ).not.toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Clean up" }));

  await expectToast("Updates cleanup performed successfully", "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["updates"] });
  expect(api.calls(deleteUpdates)).toHaveLength(1);
  expect(api.calls(deleteUpdates)[0].url).toBe(
    "/1.0/provisioning/updates?force=false",
  );
});

test("cleanup with force removes all updates", async () => {
  const api = mockFetch({
    [deleteUpdates]: ok(),
    "GET /1.0/provisioning/updates": ok([]),
  });
  const { user } = renderList();

  const dialog = await openCleanup(user);
  await user.click(within(dialog).getByRole("checkbox"));
  expect(
    within(dialog).getByText(/removes all updates and all channel assignments/),
  ).toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Clean up" }));

  await waitFor(() => expect(api.calls(deleteUpdates)).toHaveLength(1));
  expect(api.calls(deleteUpdates)[0].url).toBe(
    "/1.0/provisioning/updates?force=true",
  );
});

test("reports a failed cleanup", async () => {
  mockFetch({ [deleteUpdates]: apiError(500, "Cleanup failed") });
  const { user } = renderList();

  const dialog = await openCleanup(user);
  await user.click(within(dialog).getByRole("button", { name: "Clean up" }));

  await expectToast("Cleanup failed", "error");
});

test("closing the cleanup dialog resets force", async () => {
  const api = mockFetch({
    [deleteUpdates]: ok(),
    "GET /1.0/provisioning/updates": ok([]),
  });
  const { user } = renderList();

  let dialog = await openCleanup(user);
  await user.click(within(dialog).getByRole("checkbox"));
  await user.click(within(dialog).getByRole("button", { name: "Close" }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );

  dialog = await openCleanup(user);
  expect(within(dialog).getByRole("checkbox")).not.toBeChecked();
  await user.click(within(dialog).getByRole("button", { name: "Clean up" }));

  await waitFor(() => expect(api.calls(deleteUpdates)).toHaveLength(1));
  expect(api.calls(deleteUpdates)[0].url).toBe(
    "/1.0/provisioning/updates?force=false",
  );
});
