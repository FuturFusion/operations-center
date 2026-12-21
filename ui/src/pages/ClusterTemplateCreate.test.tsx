import { screen } from "@testing-library/react";
import { expect, test } from "vitest";
import ClusterTemplateCreate from "pages/ClusterTemplateCreate";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const create = "POST /1.0/provisioning/cluster-templates";

const path = "/ui/provisioning/cluster-templates/create";

const renderPage = (handler: Handler) => {
  const api = mockFetch({ [create]: handler });
  const view = renderWithProviders(<ClusterTemplateCreate />, {
    path,
    route: path,
  });

  return { ...view, api };
};

test("creates a template", async () => {
  const { user, api, pathname } = renderPage(ok());

  await user.type(screen.getByLabelText("Name"), "web");
  await user.type(screen.getByLabelText("Description"), "Web servers");
  await user.click(screen.getByLabelText("Service configuration template"));
  await user.paste("lvm:\n  enabled: @ENABLED@");
  await user.click(screen.getByLabelText("Application configuration template"));
  await user.paste("incus: {}");
  await user.type(screen.getByPlaceholderText("Variable name"), "ENABLED");
  await user.type(screen.getByPlaceholderText("Description"), "Enable LVM");
  await user.type(screen.getByPlaceholderText("Default value"), "true");
  await user.click(screen.getByTitle("Add"));
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Cluster template web created", "success");
  expect(pathname()).toBe("/ui/provisioning/clusters-view/templates");
  expect(JSON.parse(api.calls(create)[0].body ?? "")).toEqual({
    name: "web",
    description: "Web servers",
    service_config_template: "lvm:\n  enabled: @ENABLED@",
    application_config_template: "incus: {}",
    variables: { ENABLED: { description: "Enable LVM", default: "true" } },
  });
});

test("reports a failed creation", async () => {
  const { user, pathname } = renderPage(
    apiError(409, "Template already exists"),
  );

  await user.type(screen.getByLabelText("Name"), "web");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Template already exists", "error");
  expect(pathname()).toBe(path);
});
