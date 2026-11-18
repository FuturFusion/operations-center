import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import IncusImageDetail from "pages/IncusImageDetail";
import { stubDownloads } from "test/download";
import { apiError, mockFetch, ok, raw, Routes } from "test/fetch";
import { expectToast, renderWithProviders, rowValue } from "test/render";

const image = {
  name: "debian-12",
  aliases: ["debian", "debian/12"],
  description: "Debian 12",
  os: "Debian",
  release: "12",
  arch: "amd64",
  variant: "default",
  versions: {
    "20261117_0000": { items: {} },
    "20261118_0000": {
      items: {
        "rootfs.squashfs": { ftype: "squashfs", path: "", size: 2048 },
        "incus.tar.xz": {
          ftype: "incus.tar.xz",
          path: "",
          size: 1536,
          sha256: "abc123",
        },
      },
    },
  },
  last_updated: "2026-11-18T09:05:00",
};

const get = "GET /1.0/images/incus/debian-12";
const remove = "DELETE /1.0/images/incus/debian-12";
const update = "PUT /1.0/images/incus/debian-12";
const removeVersion = "DELETE /1.0/images/incus/debian-12/20261118_0000";
const file = "GET /1.0/images/incus/debian-12/20261118_0000/incus.tar.xz";

const renderPage = (routes: Routes, tab = "") => {
  const api = mockFetch({ [get]: ok(image), ...routes });
  const view = renderWithProviders(<IncusImageDetail />, {
    path: ["/ui/images/incus/:name", "/ui/images/incus/:name/:activeTab"],
    route: `/ui/images/incus/debian-12${tab}`,
  });
  const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");

  return { ...view, api, invalidate };
};

const confirmDialog = () =>
  within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" });

test("shows the overview of the image", async () => {
  renderPage({});

  await screen.findByText("Aliases");
  expect(rowValue("Name")).toBe("debian-12");
  expect(rowValue("Aliases")).toBe("debian, debian/12");
  expect(rowValue("Operating system")).toBe("Debian");
  expect(rowValue("Release")).toBe("12");
  expect(rowValue("Architecture")).toBe("amd64");
  expect(rowValue("Variant")).toBe("default");
  expect(rowValue("Description")).toBe("Debian 12");
  expect(rowValue("Last updated")).toBe("2026-11-18 09:05");
});

test("reports an image that can not be loaded", async () => {
  renderPage({ [get]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading image"),
  ).toBeInTheDocument();
});

test("deletes the image and returns to the list", async () => {
  const { user, api, invalidate, pathname } = renderPage({ [remove]: ok() });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(confirmDialog());

  await expectToast("Image debian-12 deleted", "success");
  expect(pathname()).toBe("/ui/images-view");
  expect(api.calls(remove)).toHaveLength(1);
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["incus-images"] });
});

test("reports a failed deletion", async () => {
  const { user, pathname } = renderPage({
    [remove]: apiError(409, "Image is in use"),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(confirmDialog());

  await expectToast("Image is in use", "error");
  expect(pathname()).toBe("/ui/images/incus/debian-12");
});

test("updates the aliases and description", async () => {
  const { user, api, invalidate } = renderPage(
    { [update]: ok() },
    "/configuration",
  );

  const aliases = await screen.findByLabelText("Aliases");
  expect(aliases).toHaveValue("debian\ndebian/12");

  await user.clear(aliases);
  // Blank lines and surrounding spaces are dropped.
  await user.type(aliases, " bookworm {enter}{enter}stable");
  await user.clear(screen.getByLabelText("Description"));
  await user.type(screen.getByLabelText("Description"), "Stable Debian");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Image debian-12 updated", "success");
  expect(JSON.parse(api.calls(update)[0].body ?? "")).toEqual({
    aliases: ["bookworm", "stable"],
    description: "Stable Debian",
  });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["incus-images"] });
});

test("reports a failed update", async () => {
  const { user } = renderPage(
    { [update]: apiError(400, "Alias is taken") },
    "/configuration",
  );

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Alias is taken", "error");
});

test("lists the versions, newest first, with their files", async () => {
  const { user } = renderPage({}, "/versions");

  const headings = await screen.findAllByRole("heading", { level: 5 });
  expect(headings.map((h) => h.textContent)).toEqual([
    "20261118_0000",
    "20261117_0000",
  ]);

  // Files are sorted by name.
  const links = screen.getAllByTitle(/\.(xz|squashfs)$/);
  expect(links.map((l) => l.textContent)).toEqual([
    "incus.tar.xz",
    "rootfs.squashfs",
  ]);
  expect(screen.getByText("1.50 KiB")).toBeInTheDocument();
  expect(screen.getByTitle("abc123")).toBeInTheDocument();

  // The upload adds a version to this image.
  await user.click(screen.getByRole("button", { name: "Upload" }));
  expect(screen.getByText("Upload version for debian-12")).toBeInTheDocument();
});

test("shows an image without versions", async () => {
  renderPage({ [get]: ok({ ...image, versions: {} }) }, "/versions");

  expect(await screen.findByText("No versions available.")).toBeInTheDocument();
});

test.each([
  {
    handler: ok(),
    type: "success" as const,
    message: "Version 20261118_0000 of image debian-12 deleted",
    invalidated: true,
  },
  {
    handler: apiError(400, "Last version"),
    type: "error" as const,
    message: "Last version",
    invalidated: false,
  },
])(
  "deleting a version shows $message",
  async ({ handler, type, message, invalidated }) => {
    const { user, api, invalidate } = renderPage(
      { [removeVersion]: handler },
      "/versions",
    );

    const deleteButtons = await screen.findAllByRole("button", {
      name: "Delete",
    });
    await user.click(deleteButtons[0]);
    expect(
      screen.getByText(/delete version "20261118_0000" of image/),
    ).toBeInTheDocument();
    await user.click(confirmDialog());

    await expectToast(message, type);
    expect(api.calls(removeVersion)).toHaveLength(1);
    if (invalidated) {
      expect(invalidate).toHaveBeenCalledWith({ queryKey: ["incus-images"] });
    } else {
      expect(invalidate).not.toHaveBeenCalled();
    }
  },
);

test("downloads a file of a version", async () => {
  const downloads = stubDownloads();
  const { user, api } = renderPage(
    { [file]: raw(200, "tarball") },
    "/versions",
  );

  await user.click(await screen.findByTitle("incus.tar.xz"));

  await waitFor(() => {
    expect(downloads).toEqual(["incus.tar.xz"]);
  });
  expect(api.calls(file)).toHaveLength(1);
});

test("reports a failed download", async () => {
  const downloads = stubDownloads();
  const { user } = renderPage(
    { [file]: apiError(404, "File not found") },
    "/versions",
  );

  await user.click(await screen.findByTitle("incus.tar.xz"));

  await expectToast(
    "Error during file downloading: Error: File not found",
    "error",
  );
  expect(downloads).toHaveLength(0);
});
