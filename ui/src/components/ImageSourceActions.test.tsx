import { screen, waitFor } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ImageSourceActions from "components/ImageSourceActions";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const source = {
  name: "upstream",
  url: "https://images.example.com",
  filter_expression: "true",
  last_updated: "",
};

const refresh = "POST /1.0/images/incus/sources/upstream/:refresh";
const remove = "DELETE /1.0/images/incus/sources/upstream";

const renderActions = (routes: Record<string, Handler>) => {
  const api = mockFetch(routes);
  const view = renderWithProviders(<ImageSourceActions source={source} />);
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  return { ...view, api, invalidate };
};

test.each([
  {
    handler: ok(),
    type: "success" as const,
    message: "Refresh of image source upstream triggered",
    invalidated: true,
  },
  {
    handler: apiError(400, "Source is unreachable"),
    type: "error" as const,
    message: "Source is unreachable",
    invalidated: false,
  },
])(
  "refresh shows $message",
  async ({ handler, type, message, invalidated }) => {
    const { user, api, invalidate } = renderActions({ [refresh]: handler });

    await user.click(screen.getByTitle("Refresh"));

    await expectToast(message, type);
    expect(api.calls(refresh)).toHaveLength(1);
    if (invalidated) {
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["image-sources"] });
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["incus-images"] });
    } else {
      expect(invalidate).not.toHaveBeenCalled();
    }
  },
);

test.each([
  {
    handler: ok(),
    type: "success" as const,
    message: "Image source upstream deleted",
    invalidated: true,
  },
  {
    handler: apiError(409, "Source is in use"),
    type: "error" as const,
    message: "Source is in use",
    invalidated: false,
  },
])("delete shows $message", async ({ handler, type, message, invalidated }) => {
  const { user, api, invalidate } = renderActions({ [remove]: handler });

  await user.click(screen.getByTitle("Delete"));
  expect(
    screen.getByText(/delete the image source "upstream"/),
  ).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Delete" }));

  await expectToast(message, type);
  expect(api.calls(remove)).toHaveLength(1);
  if (invalidated) {
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["image-sources"] });
  } else {
    expect(invalidate).not.toHaveBeenCalled();
  }
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

test("cancelling the delete sends no request", async () => {
  const { user, api } = renderActions({});

  await user.click(screen.getByTitle("Delete"));
  await user.click(screen.getByRole("button", { name: "Close" }));

  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
  expect(api.calls()).toHaveLength(0);
});
