import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import ImageServer from "pages/ImageServer";
import { apiError, mockFetch, ok } from "test/fetch";
import { renderWithProviders } from "test/render";

const image = {
  name: "debian-12",
  aliases: [],
  description: "Debian 12",
  os: "Debian",
  release: "12",
  arch: "amd64",
  variant: "default",
  versions: {},
  last_updated: "2026-11-18T09:05:00",
};

const source = {
  name: "upstream",
  url: "https://user:secret@images.example.com",
  filter_expression: "true",
  last_updated: "2026-11-17T08:00:00",
};

const renderPage = (route: string) =>
  renderWithProviders(<ImageServer />, {
    path: ["/ui/images-view", "/ui/images-view/:activeTab"],
    route,
  });

const cells = (link: HTMLElement) =>
  within(link.closest("tr")!)
    .getAllByRole("cell")
    .map((c) => c.textContent);

test("lists the images and switches to the sources", async () => {
  mockFetch({
    "GET /1.0/images/incus": ok([image]),
    "GET /1.0/images/incus/sources": ok([source]),
  });
  const { user, pathname } = renderPage("/ui/images-view");

  const link = await screen.findByRole("link", { name: "debian-12" });
  expect(link).toHaveAttribute("href", "/ui/images/incus/debian-12");
  expect(cells(link)).toEqual([
    "debian-12",
    "Debian",
    "12",
    "amd64",
    "default",
    "Debian 12",
    "2026-11-18 09:05",
    expect.any(String),
  ]);

  await user.click(screen.getByRole("tab", { name: "Sources" }));

  const sourceLink = await screen.findByRole("link", { name: "upstream" });
  expect(sourceLink).toHaveAttribute("href", "/ui/images/sources/upstream");
  // The password of the URL is hidden, also in the tooltip.
  expect(cells(sourceLink)).toEqual([
    "upstream",
    "https://user:****@images.example.com",
    "true",
    "2026-11-17 08:00",
    expect.any(String),
  ]);
  expect(
    screen.getByTitle("https://user:****@images.example.com"),
  ).toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "Create source" }));
  expect(pathname()).toBe("/ui/images/sources/create");
});

test("reports a failure to load the images", async () => {
  mockFetch({ "GET /1.0/images/incus": apiError(500, "Database down") });
  renderPage("/ui/images-view/images");

  expect(
    await screen.findByText("Error while loading images: Database down"),
  ).toBeInTheDocument();
});

test("reports a failure to load the sources", async () => {
  mockFetch({ "GET /1.0/images/incus/sources": apiError(403, "Forbidden") });
  renderPage("/ui/images-view/sources");

  expect(
    await screen.findByText("Error while loading image sources: Forbidden"),
  ).toBeInTheDocument();
});
