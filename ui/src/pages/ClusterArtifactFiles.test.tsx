import { screen, waitFor } from "@testing-library/react";
import { expect, test } from "vitest";
import ClusterArtifactFiles from "pages/ClusterArtifactFiles";
import { stubDownloads } from "test/download";
import { apiError, Handler, mockFetch, ok } from "test/fetch";
import { expectToast, renderWithProviders } from "test/render";

const artifact = "GET /1.0/provisioning/clusters/c1/artifacts/terraform";
const file = "GET /1.0/provisioning/clusters/c1/artifacts/terraform/main.tf";

const renderPage = (artifactHandler: Handler, fileHandler: Handler = ok()) => {
  const api = mockFetch({ [artifact]: artifactHandler, [file]: fileHandler });
  const view = renderWithProviders(<ClusterArtifactFiles />, {
    path: "/ui/provisioning/clusters/:clusterName/artifacts/:artifactName/files",
    route: "/ui/provisioning/clusters/c1/artifacts/terraform/files",
  });

  return { ...view, api };
};

const files = ok({
  name: "terraform",
  files: [
    { name: "main.tf", mime_type: "text/plain", size: 2048 },
    { name: "state.zip", mime_type: "application/zip", size: 0 },
  ],
});

test("downloads a file", async () => {
  const downloads = stubDownloads();
  const { user, api } = renderPage(files);

  await user.click(await screen.findByText("main.tf"));

  await waitFor(() => {
    expect(downloads).toEqual(["main.tf"]);
  });
  expect(api.calls(file)).toHaveLength(1);
});

test("reports a failed download", async () => {
  const downloads = stubDownloads();
  const { user } = renderPage(files, apiError(404, "File not found"));

  await user.click(await screen.findByText("main.tf"));

  await expectToast(
    "Error during file downloading: Error: File not found",
    "error",
  );
  expect(downloads).toEqual([]);
});

test("reports failing to load the artifact", async () => {
  renderPage(apiError(404, "Artifact not found"));

  expect(
    await screen.findByText(
      "Error while loading cluster artifact files: Artifact not found",
    ),
  ).toBeInTheDocument();
});
