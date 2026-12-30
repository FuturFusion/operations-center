import { screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ImageSourceCreate from "pages/ImageSourceCreate";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const create = "POST /1.0/images/incus/sources";

const fillAndSubmit = async (handler: Handler) => {
  const api = mockFetch({ [create]: handler });
  const view = renderWithProviders(<ImageSourceCreate />, {
    path: "/ui/images/sources/create",
    route: "/ui/images/sources/create",
  });
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  expect(screen.getByLabelText("Name")).toBeEnabled();
  await view.user.type(screen.getByLabelText("Name"), "upstream");
  await view.user.type(
    screen.getByLabelText("URL"),
    "https://images.example.com",
  );
  await view.user.type(screen.getByLabelText("Filter expression"), "true");
  await view.user.click(screen.getByRole("button", { name: "Submit" }));

  return { ...view, api, invalidate };
};

test("creates a source and returns to the list", async () => {
  const { api, invalidate, pathname } = await fillAndSubmit(ok());

  await expectToast("Image source created", "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["image-sources"] });
  expect(pathname()).toBe("/ui/images-view/sources");
  expect(JSON.parse(api.calls(create)[0].body ?? "")).toEqual({
    name: "upstream",
    url: "https://images.example.com",
    filter_expression: "true",
    last_updated: "",
  });
});

test("stays on the form, if creating fails", async () => {
  const { pathname } = await fillAndSubmit(apiError(400, "Invalid URL"));

  await expectToast("Invalid URL", "error");
  expect(pathname()).toBe("/ui/images/sources/create");
  expect(screen.getByLabelText("Name")).toHaveValue("upstream");
});
