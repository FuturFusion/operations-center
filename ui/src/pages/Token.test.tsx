import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import Token from "pages/Token";
import { apiError, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";
import * as util from "util/util";

const token = {
  uuid: "b32d0079-c48b-4957-b1cb-e54b80dee4cd",
  channel: "stable",
  description: "Rack 1",
  expire_at: "2026-12-24T10:00:00",
  uses_remaining: 3,
};

// Only deployable applications can be selected.
const settings = {
  environment: {
    server_clustered: false,
    server_name: "operations-center",
    server_address: "",
    deployable_applications: [
      "incus",
      "migration-manager",
      "operations-center",
    ],
  },
};

const renderList = () =>
  renderWithProviders(<Token />, {
    path: "/ui/provisioning/servers-view/tokens",
    route: "/ui/provisioning/servers-view/tokens",
    settings,
  });

test("lists the tokens", async () => {
  mockFetch({ "GET /1.0/provisioning/tokens": ok([token]) });
  const { user, pathname } = renderList();

  const row = (await screen.findByText(token.uuid)).closest("tr")!;
  expect(
    within(row)
      .getAllByRole("cell")
      .map((c) => c.textContent),
  ).toEqual([token.uuid, "Rack 1", "2026-12-24 10:00", "3", ""]);
  expect(screen.getByText(token.uuid)).toHaveAttribute(
    "href",
    `/ui/provisioning/tokens/${token.uuid}`,
  );

  await user.click(screen.getByRole("button", { name: "Issue token" }));
  expect(pathname()).toBe("/ui/provisioning/tokens/create");
});

test("reports a failure to load the tokens", async () => {
  mockFetch({ "GET /1.0/provisioning/tokens": apiError(500, "Database down") });
  renderList();

  expect(
    await screen.findByText("Error while loading tokens: Database down"),
  ).toBeInTheDocument();
});

test("downloads an image for a token", async () => {
  const api = mockFetch({
    "GET /1.0/provisioning/tokens": ok([token]),
    [`POST /1.0/provisioning/tokens/${token.uuid}/image`]: ok({
      image: "/1.0/images/abc",
    }),
  });
  const download = vi.spyOn(util, "downloadFile").mockImplementation(() => {});
  const { user, container } = renderList();

  await screen.findByText(token.uuid);
  await user.click(container.querySelector("td svg")!);

  // An application is required.
  await user.click(await screen.findByRole("button", { name: "Download" }));
  expect(
    await screen.findByText("Application is required"),
  ).toBeInTheDocument();

  await user.click(screen.getByLabelText(/USB/));
  await user.selectOptions(screen.getByLabelText("Application"), "incus");
  await user.click(screen.getByLabelText("Ceph"));
  await user.click(screen.getByLabelText(/no TPM 2.0 module/));
  await user.type(screen.getByPlaceholderText("nvme"), "nvme");
  await user.click(screen.getByLabelText(/smallest/));
  await user.click(screen.getByLabelText("Network seed"));
  await user.paste("dns:\n  hostname: server01\n");
  await user.click(screen.getByRole("button", { name: "Download" }));

  await vi.waitFor(() => {
    expect(download).toHaveBeenCalledWith(
      "/1.0/images/abc",
      `${token.uuid}.raw`,
    );
  });

  const body = JSON.parse(
    api.calls(`POST /1.0/provisioning/tokens/${token.uuid}/image`)[0].body!,
  );
  expect(body).toEqual({
    architecture: "x86_64",
    type: "raw",
    seeds: {
      applications: {
        version: "1",
        applications: [{ name: "incus" }, { name: "incus-ceph" }],
      },
      install: {
        force_install: true,
        force_reboot: false,
        target: {
          id: "",
          bus: "nvme",
          min_size: "",
          max_size: "",
          sort_order: "smallest",
        },
        security: { missing_tpm: true, missing_secure_boot: false },
      },
      network: { dns: { hostname: "server01" } },
      migration_manager: null,
      operations_center: null,
    },
  });
});

test("rejects invalid seed YAML of a token image", async () => {
  const api = mockFetch({ "GET /1.0/provisioning/tokens": ok([token]) });
  const { user, container } = renderList();

  await screen.findByText(token.uuid);
  await user.click(container.querySelector("td svg")!);
  await user.selectOptions(
    await screen.findByLabelText("Application"),
    "operations-center",
  );
  await user.click(screen.getByLabelText("Operations Center seed"));
  await user.paste("key: [unclosed");
  await user.click(screen.getByRole("button", { name: "Download" }));

  await expectToast(/Error during YAML parsing/, "error");
  expect(api.calls()).toHaveLength(1);
});

test("reports a failed image download", async () => {
  mockFetch({
    "GET /1.0/provisioning/tokens": ok([token]),
    [`POST /1.0/provisioning/tokens/${token.uuid}/image`]: apiError(
      400,
      "Token expired",
    ),
  });
  const { user, container } = renderList();

  await screen.findByText(token.uuid);
  await user.click(container.querySelector("td svg")!);
  await user.selectOptions(
    await screen.findByLabelText("Application"),
    "migration-manager",
  );
  expect(screen.getByLabelText("Migration Manager seed")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Download" }));

  await expectToast(
    "Error during image downloading: APIError: Token expired",
    "error",
  );
});
