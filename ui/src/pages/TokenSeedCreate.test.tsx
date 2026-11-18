import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import TokenSeedCreate from "pages/TokenSeedCreate";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const uuid = "b32d0079-c48b-4957-b1cb-e54b80dee4cd";
const create = `POST /1.0/provisioning/tokens/${uuid}/seeds`;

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

const renderCreate = (handler: Handler = ok()) => {
  const api = mockFetch({ [create]: handler });
  const view = renderWithProviders(<TokenSeedCreate />, {
    path: "/ui/provisioning/tokens/:uuid/seeds/create",
    route: `/ui/provisioning/tokens/${uuid}/seeds/create`,
    settings,
  });

  return { ...view, api };
};

test("requires a valid name and an application", async () => {
  const { user, api } = renderCreate();

  await user.type(screen.getByLabelText("Name"), "_seed");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  expect(
    await screen.findByText(/Name must start with a letter or a digit/),
  ).toBeInTheDocument();
  expect(screen.getByText("Applications is required")).toBeInTheDocument();
  expect(api.calls()).toHaveLength(0);
});

test("creates a seed with secondary applications", async () => {
  const { user, api, pathname } = renderCreate();

  await user.type(screen.getByLabelText("Name"), "rack1");
  await user.selectOptions(screen.getByLabelText("Application"), "incus");
  await user.click(screen.getByLabelText("Ceph"));
  await user.click(screen.getByLabelText("Ceph"));
  await user.click(screen.getByLabelText("LINSTOR"));
  await user.click(screen.getByLabelText("Install seed"));
  await user.paste("force_install: true");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Token seed created", "success");
  expect(pathname()).toBe(`/ui/provisioning/tokens/${uuid}/seeds`);
  expect(JSON.parse(api.calls(create)[0].body!)).toEqual({
    name: "rack1",
    description: "",
    public: false,
    seeds: {
      applications: {
        version: "1",
        applications: [{ name: "incus" }, { name: "incus-linstor" }],
      },
      install: { force_install: true },
      network: null,
      migration_manager: null,
      operations_center: null,
    },
  });
});

test("drops secondary applications of other applications", async () => {
  const { user, api } = renderCreate();

  await user.type(screen.getByLabelText("Name"), "mm");
  await user.selectOptions(screen.getByLabelText("Application"), "incus");
  await user.click(screen.getByLabelText("LINSTOR"));
  await user.selectOptions(
    screen.getByLabelText("Application"),
    "migration-manager",
  );
  await user.click(screen.getByLabelText("Migration Manager seed"));
  await user.paste("port: 8443");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Token seed created", "success");
  const body = JSON.parse(api.calls(create)[0].body!);
  expect(body.seeds.applications.applications).toEqual([
    { name: "migration-manager" },
  ]);
  expect(body.seeds.migration_manager).toEqual({ port: 8443 });
});

test("rejects invalid YAML", async () => {
  const { user, api } = renderCreate();

  await user.type(screen.getByLabelText("Name"), "rack1");
  await user.selectOptions(screen.getByLabelText("Application"), "incus");
  await user.click(screen.getByLabelText("Network seed"));
  await user.paste("dns: [unclosed");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast(/Error during yaml parsing/, "error");
  expect(api.calls()).toHaveLength(0);
});

test("reports a failed creation", async () => {
  const { user } = renderCreate(apiError(409, "Seed exists"));

  await user.type(screen.getByLabelText("Name"), "rack1");
  await user.selectOptions(screen.getByLabelText("Application"), "incus");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Seed exists", "error");
});
