import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ImageSourceDetail from "pages/ImageSourceDetail";
import { apiError, mockFetch, ok, Routes } from "test/fetch";
import { expectToast, renderWithProviders, rowValue } from "test/render";

const source = {
  name: "upstream",
  url: "https://user:secret@images.example.com",
  filter_expression: 'architecture == "amd64"',
  last_updated: "2026-11-17T08:00:00",
};

const get = "GET /1.0/images/incus/sources/upstream";
const refresh = "POST /1.0/images/incus/sources/upstream/:refresh";
const remove = "DELETE /1.0/images/incus/sources/upstream";
const update = "PUT /1.0/images/incus/sources/upstream";

const renderPage = (routes: Routes, route = "/ui/images/sources/upstream") => {
  const api = mockFetch({ [get]: ok(source), ...routes });
  const view = renderWithProviders(<ImageSourceDetail />, {
    path: ["/ui/images/sources/:name", "/ui/images/sources/:name/:activeTab"],
    route,
  });
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  return { ...view, api, invalidate };
};

test("shows the overview of the source", async () => {
  renderPage({});

  await screen.findByText("Filter expression");
  expect(rowValue("Name")).toBe("upstream");
  // The password of the URL is hidden.
  expect(rowValue("URL")).toBe("https://user:****@images.example.com");
  expect(rowValue("Filter expression")).toBe('architecture == "amd64"');
  expect(rowValue("Last updated")).toBe("2026-11-17 08:00");
});

test("reports a source that can not be loaded", async () => {
  renderPage({ [get]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading image source"),
  ).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Delete" }),
  ).not.toBeInTheDocument();
});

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
    const { user, api, invalidate } = renderPage({ [refresh]: handler });

    await user.click(await screen.findByRole("button", { name: "Refresh" }));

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

test("deletes the source and returns to the list", async () => {
  const { user, api, invalidate, pathname } = renderPage({ [remove]: ok() });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  expect(
    screen.getByText(/delete the image source "upstream"/),
  ).toBeInTheDocument();
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }),
  );

  await expectToast("Image source upstream deleted", "success");
  expect(pathname()).toBe("/ui/images-view/sources");
  expect(api.calls(remove)).toHaveLength(1);
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["image-sources"] });
});

test("reports a failed deletion", async () => {
  const { user, pathname } = renderPage({
    [remove]: apiError(409, "Source is in use"),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }),
  );

  await expectToast("Source is in use", "error");
  expect(pathname()).toBe("/ui/images/sources/upstream");
});

test("updates the configuration", async () => {
  const { user, api, invalidate } = renderPage(
    { [update]: ok() },
    "/ui/images/sources/upstream/configuration",
  );

  const url = await screen.findByLabelText("URL");
  expect(screen.getByLabelText("Name")).toBeDisabled();
  // The actions are only offered on the overview.
  expect(
    screen.queryByRole("button", { name: "Refresh" }),
  ).not.toBeInTheDocument();

  await user.clear(url);
  await user.type(url, "https://mirror.example.com");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Image source upstream updated", "success");
  expect(JSON.parse(api.calls(update)[0].body ?? "")).toEqual({
    name: "upstream",
    url: "https://mirror.example.com",
    filter_expression: 'architecture == "amd64"',
    last_updated: "",
  });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["image-sources"] });
});

test("reports a failed update", async () => {
  const { user } = renderPage(
    { [update]: apiError(400, "Invalid URL") },
    "/ui/images/sources/upstream/configuration",
  );

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Invalid URL", "error");
});

test("switches tabs through the URL", async () => {
  const { user, pathname } = renderPage({});

  await user.click(await screen.findByRole("tab", { name: "Configuration" }));

  expect(pathname()).toBe("/ui/images/sources/upstream/configuration");
  expect(await screen.findByLabelText("Name")).toHaveValue("upstream");
});
