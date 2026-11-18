import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import TokenDetail from "pages/TokenDetail";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";
import * as util from "util/util";

const uuid = "b32d0079-c48b-4957-b1cb-e54b80dee4cd";
const tokenPath = `/1.0/provisioning/tokens/${uuid}`;
const token = {
  uuid,
  channel: "stable",
  description: "Rack 1",
  expire_at: "2026-12-24T10:00:00",
  uses_remaining: 3,
};

const renderDetail = (tab: string, routes: Record<string, Handler> = {}) => {
  const api = mockFetch({
    "GET /1.0/provisioning/channels": ok([{ name: "stable" }]),
    [`GET ${tokenPath}`]: ok(token),
    [`GET ${tokenPath}/provider-config`]: ok({ url: "https://oc.example.com" }),
    ...routes,
  });
  const view = renderWithProviders(<TokenDetail />, {
    path: [
      "/ui/provisioning/tokens/:uuid",
      "/ui/provisioning/tokens/:uuid/:activeTab",
    ],
    route: `/ui/provisioning/tokens/${uuid}${tab}`,
  });

  return { ...view, api };
};

test("shows the token overview", async () => {
  renderDetail("");

  expect(await screen.findByText("Rack 1")).toBeInTheDocument();
  expect(screen.getByText("2026-12-24 10:00")).toBeInTheDocument();
  expect(screen.getByText("3")).toBeInTheDocument();
  expect(
    await screen.findByText("url: https://oc.example.com"),
  ).toBeInTheDocument();
});

test("reports a token that can not be loaded", async () => {
  renderDetail("", { [`GET ${tokenPath}`]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading token"),
  ).toBeInTheDocument();
});

test("switches to another tab", async () => {
  const { user } = renderDetail("", {
    [`GET ${tokenPath}/seeds`]: ok([]),
  });

  await user.click(await screen.findByRole("tab", { name: "Token seeds" }));

  expect(
    await screen.findByRole("button", { name: "Create token seed" }),
  ).toBeInTheDocument();
  // The delete button is only shown on the overview.
  expect(
    screen.queryByRole("button", { name: "Delete" }),
  ).not.toBeInTheDocument();
});

test("deletes the token", async () => {
  const { user, pathname, queryClient } = renderDetail("", {
    [`DELETE ${tokenPath}`]: ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  const dialog = await screen.findByRole("dialog");
  expect(
    within(dialog).getByText(new RegExp(`delete the token "${uuid}"`)),
  ).toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Delete" }));

  await expectToast(`Token ${uuid} deleted`, "success");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["tokens"] });
  expect(pathname()).toBe("/ui/provisioning/servers-view/tokens");
});

test("reports a failed deletion", async () => {
  const { user, pathname } = renderDetail("", {
    [`DELETE ${tokenPath}`]: apiError(400, "Token in use"),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(await screen.findByRole("dialog")).getByRole("button", {
      name: "Delete",
    }),
  );

  await expectToast("Token in use", "error");
  expect(pathname()).toBe(`/ui/provisioning/tokens/${uuid}`);
});

test("updates the token configuration", async () => {
  const { user, api } = renderDetail("/configuration", {
    [`PUT ${tokenPath}`]: ok(),
  });

  const description = await screen.findByLabelText("Description");
  expect(description).toHaveValue("Rack 1");

  await user.clear(description);
  await user.type(description, "Rack 2");
  await user.clear(screen.getByLabelText("Remaining uses"));
  await user.type(screen.getByLabelText("Remaining uses"), "5");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast(`Token ${uuid} updated`, "success");
  expect(JSON.parse(api.calls(`PUT ${tokenPath}`)[0].body!)).toEqual({
    description: "Rack 2",
    channel: "stable",
    expire_at: "2026-12-24T10:00:00",
    uses_remaining: 5,
  });
});

test("reports a failed update", async () => {
  const { user } = renderDetail("/configuration", {
    [`PUT ${tokenPath}`]: apiError(400, "Invalid expiry"),
  });

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Invalid expiry", "error");
});

const seed = {
  token_uuid: uuid,
  name: "rack1",
  description: "",
  public: true,
  seeds: {},
  last_updated: "2026-11-01T08:30:00",
};

test("lists the seeds of the token", async () => {
  const { user, pathname } = renderDetail("/seeds", {
    [`GET ${tokenPath}/seeds`]: ok([seed]),
  });

  const link = await screen.findByText("rack1");
  const row = link.closest("tr")!;
  expect(
    within(row)
      .getAllByRole("cell")
      .map((c) => c.textContent),
  ).toEqual(["rack1", "Yes", "2026-11-01 08:30", ""]);
  expect(link).toHaveAttribute(
    "href",
    `/ui/provisioning/tokens/${uuid}/seeds/rack1`,
  );

  await user.click(screen.getByRole("button", { name: "Create token seed" }));
  expect(pathname()).toBe(`/ui/provisioning/tokens/${uuid}/seeds/create`);
});

test("reports seeds that can not be loaded", async () => {
  renderDetail("/seeds", {
    [`GET ${tokenPath}/seeds`]: apiError(500, "Database down"),
  });

  expect(
    await screen.findByText("Error while loading seeds: Database down"),
  ).toBeInTheDocument();
});

test("downloads the image of a seed", async () => {
  const download = vi.spyOn(util, "downloadFile").mockImplementation(() => {});
  const { user, container } = renderDetail("/seeds", {
    [`GET ${tokenPath}/seeds`]: ok([seed]),
  });

  await screen.findByText("rack1");
  await user.click(container.querySelector("td svg")!);
  const dialog = await screen.findByRole("dialog");
  await user.selectOptions(within(dialog).getByRole("combobox"), "aarch64");
  await user.click(within(dialog).getByLabelText(/USB/));
  await user.click(within(dialog).getByRole("button", { name: "Download" }));

  // The extension of the URL names the image type.
  expect(download).toHaveBeenCalledExactlyOnceWith(
    `/1.0/provisioning/tokens/${uuid}/seeds/rack1/architecture/aarch64/type/raw/file.raw`,
    "rack1.raw",
  );
});
