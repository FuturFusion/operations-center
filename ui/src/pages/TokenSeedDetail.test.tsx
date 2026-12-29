import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import TokenSeedDetail from "pages/TokenSeedDetail";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const uuid = "b32d0079-c48b-4957-b1cb-e54b80dee4cd";
const seedPath = `/1.0/provisioning/tokens/${uuid}/seeds/rack1`;
const seed = {
  token_uuid: uuid,
  name: "rack1",
  description: "First rack",
  public: false,
  seeds: {
    applications: {
      version: "1",
      applications: [{ name: "operations-center" }],
    },
    install: { force_install: true },
    network: { dns: { hostname: "oc01" } },
    migration_manager: null,
    operations_center: { trusted_client_certificates: ["abc"] },
  },
};

const renderDetail = (tab: string, routes: Record<string, Handler> = {}) => {
  const api = mockFetch({ [`GET ${seedPath}`]: ok(seed), ...routes });
  const view = renderWithProviders(<TokenSeedDetail />, {
    path: [
      "/ui/provisioning/tokens/:uuid/seeds/:name",
      "/ui/provisioning/tokens/:uuid/seeds/:name/:activeTab",
    ],
    route: `/ui/provisioning/tokens/${uuid}/seeds/rack1${tab}`,
  });

  return { ...view, api };
};

test("shows the seed overview", async () => {
  renderDetail("");

  expect(await screen.findByText("First rack")).toBeInTheDocument();
  expect(screen.getByText("No")).toBeInTheDocument();
  expect(screen.getByText(/- name: operations-center/)).toBeInTheDocument();
  expect(screen.getByText("Operations Center seed")).toBeInTheDocument();
  expect(screen.getByText(/trusted_client_certificates/)).toBeInTheDocument();
  expect(screen.getByText("force_install: true")).toBeInTheDocument();
  expect(screen.getByText(/hostname: oc01/)).toBeInTheDocument();
  expect(screen.queryByText("Migration Manager seed")).not.toBeInTheDocument();
});

test("reports a seed that can not be loaded", async () => {
  renderDetail("", { [`GET ${seedPath}`]: apiError(404, "Not found") });

  expect(
    await screen.findByText("Error while loading token seed"),
  ).toBeInTheDocument();
});

test("switches to another tab", async () => {
  const { user, pathname } = renderDetail("");

  await user.click(await screen.findByRole("tab", { name: "Configuration" }));

  expect(pathname()).toBe(
    `/ui/provisioning/tokens/${uuid}/seeds/rack1/configuration`,
  );
});

test("deletes the seed", async () => {
  const { user, pathname, queryClient } = renderDetail("", {
    [`DELETE ${seedPath}`]: ok(),
  });
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  const dialog = await screen.findByRole("dialog");
  expect(
    within(dialog).getByText(/delete the token seed "rack1"/),
  ).toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Delete" }));

  await expectToast("Token seed rack1 deleted", "success");
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: ["tokens", uuid, "seeds"],
  });
  expect(pathname()).toBe(`/ui/provisioning/tokens/${uuid}/seeds`);
});

test("reports a failed deletion", async () => {
  const { user } = renderDetail("", {
    [`DELETE ${seedPath}`]: apiError(400, "Seed in use"),
  });

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(await screen.findByRole("dialog")).getByRole("button", {
      name: "Delete",
    }),
  );

  await expectToast("Seed in use", "error");
});

test("updates the seed configuration, without its name", async () => {
  const { user, api } = renderDetail("/configuration", {
    [`PUT ${seedPath}`]: ok(),
  });

  const description = await screen.findByLabelText("Description");
  expect(description).toHaveValue("First rack");
  expect(screen.getByLabelText("Operations Center seed")).toHaveValue(
    "trusted_client_certificates:\n  - abc\n",
  );

  await user.clear(description);
  await user.type(description, "Second rack");
  await user.selectOptions(screen.getByLabelText("Public"), "true");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Token seed rack1 updated", "success");
  expect(JSON.parse(api.calls(`PUT ${seedPath}`)[0].body!)).toEqual({
    description: "Second rack",
    public: true,
    seeds: {
      applications: {
        version: "1",
        applications: [{ name: "operations-center" }],
      },
      install: { force_install: true },
      network: { dns: { hostname: "oc01" } },
      migration_manager: null,
      operations_center: { trusted_client_certificates: ["abc"] },
    },
  });
});

test("reports a failed update", async () => {
  const { user } = renderDetail("/configuration", {
    [`PUT ${seedPath}`]: apiError(400, "Invalid seed"),
  });

  await user.click(await screen.findByRole("button", { name: "Submit" }));

  await expectToast("Invalid seed", "error");
});

test("renames the seed", async () => {
  const { user, api } = renderDetail("/configuration", {
    [`POST ${seedPath}`]: ok(),
    [`GET /1.0/provisioning/tokens/${uuid}/seeds/rack-2`]: ok({
      ...seed,
      name: "rack-2",
    }),
  });

  const name = await screen.findByLabelText("Name");
  await user.clear(name);
  await user.type(name, "rack-2");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Token seed rack-2 renamed", "success");
  expect(api.calls(`POST ${seedPath}`)[0].body).toBe(
    JSON.stringify({ name: "rack-2" }, null, 2),
  );
  // The configuration of the renamed seed is shown.
  await waitFor(() => {
    expect(
      api.calls(`GET /1.0/provisioning/tokens/${uuid}/seeds/rack-2`),
    ).toHaveLength(1);
  });
});

test("does not rename to the same or an invalid name", async () => {
  const { user, api } = renderDetail("/configuration");

  // Renaming to the unchanged name sends no request.
  await user.click(await screen.findByRole("button", { name: "Rename" }));
  expect(api.calls()).toHaveLength(1);

  const name = screen.getByLabelText("Name");
  await user.clear(name);
  await user.type(name, "-rack");
  await user.tab();

  expect(
    await screen.findByText(/Name must start with a letter or a digit/),
  ).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Rename" })).toBeDisabled();
});

test("reports a failed rename", async () => {
  const { user } = renderDetail("/configuration", {
    [`POST ${seedPath}`]: apiError(409, "Name taken"),
  });

  const name = await screen.findByLabelText("Name");
  await user.clear(name);
  await user.type(name, "rack2");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Name taken", "error");
});
