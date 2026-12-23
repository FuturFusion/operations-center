import { screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ServerDeployBtn from "components/ServerDeployBtn";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";
import { Server } from "types/server";

const server = {
  name: "server01",
  bmc_data: {
    virtual_media: {
      cd: { id: "cd", media_types: ["CD", "DVD"] },
      usb: { id: "usb", media_types: null },
    },
  },
} as unknown as Server;

// A list entry of the server list does not contain the BMC data.
const listEntry = { name: "server01" } as Server;
const getServer = "GET /1.0/provisioning/servers/server01";

const deploy = "POST /1.0/provisioning/servers/server01/:deploy";

const openModal = async (deployHandler: Handler = ok()) => {
  const api = mockFetch({
    "GET /1.0/provisioning/tokens": ok([
      { uuid: "token-1", description: "Lab", uses_remaining: 3 },
    ]),
    "GET /1.0/provisioning/tokens/token-1/seeds": ok([
      { name: "public-seed", description: "Auto", public: true },
      { name: "private-seed", description: "", public: false },
    ]),
    "GET /1.0/provisioning/channels": ok([{ name: "stable" }]),
    [getServer]: ok(server),
    [deploy]: deployHandler,
  });
  const view = renderWithProviders(<ServerDeployBtn server={listEntry} />);

  await view.user.click(screen.getByTitle("Deploy Hypervisor OS"));
  const dialog = await screen.findByRole("dialog");

  return { ...view, api, dialog };
};

const selectSeed = async ({
  user,
  dialog,
}: Awaited<ReturnType<typeof openModal>>) => {
  await user.selectOptions(
    within(dialog).getByLabelText("Token"),
    await within(dialog).findByRole("option", {
      name: "token-1: Lab (3 remaining uses)",
    }),
  );
  await user.selectOptions(
    within(dialog).getByLabelText("Token seed"),
    await within(dialog).findByRole("option", { name: "public-seed: Auto" }),
  );
};

test("lists the tokens, public seeds and virtual media", async () => {
  const { user, dialog } = await openModal();

  expect(
    within(dialog).getByText('Deploy Hypervisor OS on "server01"'),
  ).toBeInTheDocument();
  expect(within(dialog).getByLabelText("Token seed")).toBeDisabled();
  expect(
    await within(dialog).findByRole("option", { name: "cd (CD, DVD)" }),
  ).toBeInTheDocument();
  expect(
    within(dialog).getByRole("option", { name: "usb" }),
  ).toBeInTheDocument();

  await user.selectOptions(
    within(dialog).getByLabelText("Token"),
    await within(dialog).findByRole("option", {
      name: "token-1: Lab (3 remaining uses)",
    }),
  );

  expect(
    await within(dialog).findByRole("option", {
      name: "private-seed (not public)",
    }),
  ).toBeDisabled();
});

test("requires a token and a seed", async () => {
  const view = await openModal();
  const button = within(view.dialog).getByRole("button", { name: "Deploy" });

  expect(button).toBeDisabled();

  await selectSeed(view);

  expect(button).toBeEnabled();
});

test("deploys with the selected options", async () => {
  const view = await openModal();
  const { user, dialog, api, queryClient } = view;
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await selectSeed(view);
  await user.selectOptions(
    within(dialog).getByLabelText("Virtual media"),
    "cd",
  );
  await user.click(
    within(dialog).getByLabelText(
      "Skip the enrollment of the Secure Boot certificates",
    ),
  );
  await user.click(
    within(dialog).getByLabelText(
      "Accept a token seed without automatic reboot",
    ),
  );

  // Enrollment media and skipping the certificates exclude each other.
  expect(
    within(dialog).getByLabelText(
      "Enroll the Secure Boot certificates from an enrollment media",
    ),
  ).toBeDisabled();

  await user.click(within(dialog).getByRole("button", { name: "Deploy" }));

  await expectToast('Deployment of server "server01" triggered', "success");
  expect(JSON.parse(api.calls(deploy)[0].body ?? "")).toEqual({
    token_uuid: "token-1",
    seed: "public-seed",
    type: "iso",
    architecture: "",
    channel: "",
    virtual_media_id: "cd",
    force: true,
    skip_secure_boot_certificates: true,
    secure_boot_enrollment_media: false,
  });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["servers"] });
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

test("keeps the dialog open, if the deployment fails", async () => {
  const view = await openModal(apiError(400, "BMC unreachable"));

  await selectSeed(view);
  await view.user.click(
    within(view.dialog).getByRole("button", { name: "Deploy" }),
  );

  await expectToast(
    "Error during server deployment: APIError: BMC unreachable",
    "error",
  );
  expect(screen.getByRole("dialog")).toBeInTheDocument();
});

test("resets the selection when closed", async () => {
  const view = await openModal();

  await selectSeed(view);
  await view.user.click(
    within(view.dialog).getByRole("button", { name: "Close" }),
  );
  await waitFor(() => {
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  await view.user.click(screen.getByTitle("Deploy Hypervisor OS"));

  expect(
    within(await screen.findByRole("dialog")).getByLabelText("Token"),
  ).toHaveValue("");
});

const openDialogWith = async (serverHandler: Handler) => {
  const api = mockFetch({
    [getServer]: serverHandler,
    "GET /1.0/provisioning/tokens": ok([]),
    "GET /1.0/provisioning/channels": ok([]),
  });
  const view = renderWithProviders(<ServerDeployBtn server={listEntry} />);

  expect(api.calls(getServer)).toHaveLength(0);

  await view.user.click(screen.getByTitle("Deploy Hypervisor OS"));

  return { api };
};

test("dialog loads the virtual media of the server", async () => {
  const { api } = await openDialogWith(
    ok({
      name: "server01",
      bmc_data: {
        virtual_media: {
          cd: { id: "cd", media_types: ["CD", "DVD"] },
        },
      },
    }),
  );

  const select = screen.getByLabelText("Virtual media");
  expect(
    await within(select).findByRole("option", { name: "cd (CD, DVD)" }),
  ).toBeInTheDocument();
  expect(select).toBeEnabled();
  expect(api.calls(getServer)).toHaveLength(1);
});

test("dialog shows an error if the server can not be loaded", async () => {
  const { api } = await openDialogWith(apiError(500, "Database is down"));

  expect(
    await screen.findByText(
      /Failed to load the virtual media:.*Database is down/,
    ),
  ).toBeInTheDocument();
  expect(
    within(screen.getByLabelText("Virtual media")).getAllByRole("option"),
  ).toHaveLength(1);
  expect(api.calls(getServer)).toHaveLength(1);
});
