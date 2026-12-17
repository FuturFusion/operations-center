import { screen, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import ClusterTemplateDetail from "pages/ClusterTemplateDetail";
import {
  apiError,
  Handler,
  mockFetch,
  ok,
  RecordedRequest,
  Routes,
} from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const template = (name: string) => ({
  name,
  description: "Web servers",
  service_config_template: "lvm:\n  enabled: @ENABLED@",
  application_config_template: "incus: {}",
  variables: {
    ENABLED: { description: "Enable LVM", default: "true" },
  },
  last_updated: "2026-11-18T09:05:07",
});

// Answers with the template named in the path, so a renamed template loads as well.
const templateByPath: Handler = (request: RecordedRequest) =>
  ok(template(request.path.split("/").pop() ?? ""))(request);

const renderPage = (route: string, routes: Routes = {}) => {
  const api = mockFetch({
    "GET /1.0/provisioning/cluster-templates/web": templateByPath,
    "GET /1.0/provisioning/cluster-templates/www": templateByPath,
    ...routes,
  });
  const view = renderWithProviders(<ClusterTemplateDetail />, {
    path: [
      "/ui/provisioning/cluster-templates/:name",
      "/ui/provisioning/cluster-templates/:name/:activeTab",
    ],
    route,
  });

  return { ...view, api };
};

// The nested variables table repeats some headers, so only overview headers are matched.
const overviewValue = (header: string) =>
  screen.getByText(header, { selector: ".detail-table-header" })
    .nextElementSibling?.textContent;

test("shows the overview of the template", async () => {
  renderPage("/ui/provisioning/cluster-templates/web");

  await screen.findByText("Variables");

  expect(overviewValue("Name")).toBe("web");
  expect(overviewValue("Description")).toBe("Web servers");
  expect(overviewValue("Last updated")).toBe("2026-11-18 09:05");
  expect(overviewValue("Service configuration template")).toBe(
    "lvm:\n  enabled: @ENABLED@",
  );
  expect(overviewValue("Application configuration template")).toBe("incus: {}");

  const variable = screen.getByText("ENABLED").closest("tr")!;
  expect(
    within(variable)
      .getAllByRole("cell")
      .map((c) => c.textContent),
  ).toEqual(["ENABLED", "Enable LVM", "true"]);
});

test("shows hidden templates as stars", async () => {
  renderPage("/ui/provisioning/cluster-templates/web", {
    "GET /1.0/provisioning/cluster-templates/web": ok({
      ...template("web"),
      service_config_template: "[REDACTED]",
      application_config_template: "[REDACTED]",
      variables: {
        ENABLED: { description: "Enable LVM", default: "[REDACTED]" },
      },
    }),
  });

  await screen.findByText("Variables");

  expect(overviewValue("Service configuration template")).toBe("***");
  expect(overviewValue("Application configuration template")).toBe("***");

  const variable = screen.getByText("ENABLED").closest("tr")!;
  expect(
    within(variable)
      .getAllByRole("cell")
      .map((c) => c.textContent),
  ).toEqual(["ENABLED", "Enable LVM", "***"]);
});

test("reports failing to load the template", async () => {
  renderPage("/ui/provisioning/cluster-templates/web", {
    "GET /1.0/provisioning/cluster-templates/web": apiError(404, "Not found"),
  });

  expect(
    await screen.findByText("Error while loading cluster template"),
  ).toBeInTheDocument();
});

test("deletes the template", async () => {
  const route = "DELETE /1.0/provisioning/cluster-templates/web";
  const { user, api, queryClient, pathname } = renderPage(
    "/ui/provisioning/cluster-templates/web",
    { [route]: ok() },
  );
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }),
  );

  await expectToast("Cluster template web deleted", "success");
  expect(pathname()).toBe("/ui/provisioning/clusters-view/templates");
  expect(api.calls(route)).toHaveLength(1);
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["cluster-templates"] });
});

test("reports a failed deletion", async () => {
  const { user, pathname } = renderPage(
    "/ui/provisioning/cluster-templates/web",
    {
      "DELETE /1.0/provisioning/cluster-templates/web": apiError(
        400,
        "Template in use",
      ),
    },
  );

  await user.click(await screen.findByRole("button", { name: "Delete" }));
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }),
  );

  await expectToast("Template in use", "error");
  expect(pathname()).toBe("/ui/provisioning/cluster-templates/web");
});

test("updates the template", async () => {
  const route = "PUT /1.0/provisioning/cluster-templates/web";
  const { user, api } = renderPage(
    "/ui/provisioning/cluster-templates/web/configuration",
    { [route]: ok() },
  );

  const description = await screen.findByLabelText("Description");
  expect(description).toHaveValue("Web servers");

  await user.clear(description);
  await user.type(description, "Frontend servers");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Cluster template web updated", "success");
  expect(JSON.parse(api.calls(route)[0].body ?? "")).toEqual({
    ...template("web"),
    description: "Frontend servers",
    last_updated: undefined,
  });
});

test("reports a failed update", async () => {
  const { user } = renderPage(
    "/ui/provisioning/cluster-templates/web/configuration",
    {
      "PUT /1.0/provisioning/cluster-templates/web": apiError(
        400,
        "Invalid template",
      ),
    },
  );

  await screen.findByLabelText("Description");
  await user.click(screen.getByRole("button", { name: "Submit" }));

  await expectToast("Invalid template", "error");
});

test("renames the template", async () => {
  const route = "POST /1.0/provisioning/cluster-templates/web";
  const { user, api, pathname } = renderPage(
    "/ui/provisioning/cluster-templates/web/configuration",
    { [route]: ok() },
  );

  // Renaming to the current name does nothing.
  await user.click(await screen.findByRole("button", { name: "Rename" }));
  expect(api.calls(route)).toHaveLength(0);

  const name = screen.getByLabelText("Name");
  await user.clear(name);
  await user.type(name, "www");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Cluster template www renamed", "success");
  expect(JSON.parse(api.calls(route)[0].body ?? "")).toEqual({ name: "www" });
  expect(pathname()).toBe(
    "/ui/provisioning/cluster-templates/www/configuration",
  );
});

test("reports a failed rename", async () => {
  const { user } = renderPage(
    "/ui/provisioning/cluster-templates/web/configuration",
    {
      "POST /1.0/provisioning/cluster-templates/web": apiError(
        409,
        "Name already in use",
      ),
    },
  );

  const name = await screen.findByLabelText("Name");
  await user.clear(name);
  await user.type(name, "www");
  await user.click(screen.getByRole("button", { name: "Rename" }));

  await expectToast("Name already in use", "error");
});
