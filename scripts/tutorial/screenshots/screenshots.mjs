// Drives the Operations Center web UI along the tutorials and captures the screenshots.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { chromium } from "playwright-core";

const env = (name) => {
  const value = process.env[name];
  if (!value) {
    throw new Error(`environment variable ${name} is not set`);
  }

  return value;
};

const ocURL = readFileSync(env("OC_URL_FILE"), "utf8").trim();
const outDir = env("SCREENSHOT_DIR");
const clientCert = env("CLIENT_CERT");

// Viewport sizes in CSS pixels, captured at 1.5x to match the earlier screenshots.
const SHORT = { width: 1280, height: 860 };
const TALL = { width: 1280, height: 1000 };
const FORM = { width: 1280, height: 1800 };

const browser = await chromium.launch({ executablePath: env("CHROMIUM") });

const newPage = async (authenticated = true) => {
  const context = await browser.newContext({
    ignoreHTTPSErrors: true,
    viewport: SHORT,
    deviceScaleFactor: 1.5,
    acceptDownloads: true,
    clientCertificates: authenticated
      ? [{ origin: ocURL, certPath: clientCert, keyPath: env("CLIENT_KEY") }]
      : [],
  });

  const page = await context.newPage();
  await page.goto(`${ocURL}/ui/`);
  return page;
};

const shot = async (page, name, viewport = SHORT) => {
  await page.setViewportSize(viewport);
  await page.waitForLoadState("networkidle");
  // Show the page as a reader sees it: no notifications, no focus, textareas from the start.
  const toasts = page.locator(".toast svg");
  while ((await toasts.count()) > 0) {
    await toasts.first().click();
  }

  // Avoid hover effects.
  await page.mouse.move(viewport.width - 1, viewport.height - 1);
  await page.evaluate(() => {
    document.activeElement?.blur();
    document.querySelectorAll("textarea").forEach((el) => (el.scrollTop = 0));
  });
  // Let transitions settle.
  await page.waitForTimeout(1000);
  const path = join(outDir, `${name}.png`);
  await page.screenshot({ path });
  console.log(`captured ${path}`);
};

const tokenDescription = "IncusOS Cluster Tutorial";

const sidebar = (page, label) =>
  page.locator("nav").getByRole("link", { name: label, exact: true }).click();

const steps = {
  // setup-operations-center-ui.md: Set up the web UI
  async login() {
    const anonymous = await newPage(false);
    await anonymous.getByRole("link", { name: "Log in" }).waitFor();
    await shot(anonymous, "tutorial-setup-operations-center-ui-not-logged-in");

    const page = await newPage();
    await page.getByRole("link", { name: "Log out" }).waitFor();
    await shot(page, "tutorial-setup-operations-center-ui-logged-in");
  },

  // deploy-incusos-cluster.md: Check the self-registration
  async "self-registration"() {
    const page = await newPage();
    await sidebar(page, "Servers");
    await page.getByRole("cell", { name: "operations-center" }).first().waitFor();
    await shot(page, "tutorial-deploy-incusos-cluster-operations-center-self-registration");
  },

  // deploy-incusos-cluster.md: Wait for updates
  async updates() {
    const page = await newPage();
    await sidebar(page, "Updates");
    await page.getByRole("cell", { name: "ready" }).first().waitFor();
    await shot(page, "tutorial-deploy-incusos-cluster-updates");
  },

  // deploy-incusos-cluster.md: Get the installation image for the servers. "no-submit" only captures the screenshots.
  async token(mode) {
    const page = await newPage();
    await sidebar(page, "Servers");
    await page.getByRole("tab", { name: "Tokens" }).click();
    await page.getByRole("button", { name: "Issue token" }).waitFor();
    await shot(page, "tutorial-deploy-incusos-cluster-tokens");

    await page.getByRole("button", { name: "Issue token" }).click();
    await page.getByLabel("Description", { exact: true }).fill(tokenDescription);
    await page.getByLabel("Remaining uses", { exact: true }).fill("20");
    await shot(page, "tutorial-deploy-incusos-cluster-issue-token");
    if (mode === "no-submit") {
      return;
    }

    await page.getByRole("button", { name: "Submit" }).click();
    await page.getByRole("row").filter({ hasText: tokenDescription }).waitFor();
  },

  // deploy-incusos-cluster.md: Get the installation image for the servers. Skips the download if isoPath is "-".
  async download(isoPath) {
    const page = await newPage();
    await sidebar(page, "Servers");
    await page.getByRole("tab", { name: "Tokens" }).click();
    const row = page.getByRole("row").filter({ hasText: tokenDescription }).first();
    await row.locator("svg").last().click();
    const modal = page.getByRole("dialog");
    await modal.getByLabel(/^ISO /).check();
    await modal.getByLabel("Application", { exact: true }).selectOption("incus");
    await modal.getByLabel("Network seed", { exact: true }).fill(
      [
        'version: "1"',
        "interfaces:",
        "  - name: enp5s0",
        "    hwaddr: enp5s0",
        "    required_for_online: both",
        "    addresses:",
        "    - dhcp4",
        "    - dhcp6",
        "    - slaac",
      ].join("\n"),
    );
    await shot(page, "tutorial-deploy-incusos-cluster-token-download-iso", TALL);
    if (isoPath === "-") {
      return;
    }

    // Generating the image takes a while.
    const download = page.waitForEvent("download", { timeout: 60 * 60 * 1000 });
    await modal.getByRole("button", { name: "Download" }).click();
    await (await download).saveAs(isoPath);
    console.log(`downloaded ${isoPath}`);
  },

  // deploy-incusos-cluster.md: Rename the servers. The args are pairs of current and new name.
  async rename(...names) {
    const page = await newPage();
    for (let i = 0; i < names.length; i += 2) {
      const [current, wanted] = [names[i], names[i + 1]];
      await sidebar(page, "Servers");
      await page.getByRole("link", { name: current, exact: true }).click();
      await page.getByRole("tab", { name: "Configuration" }).click();
      await page.getByLabel("Name", { exact: true }).fill(wanted);
      if (i === 0) {
        await shot(page, "tutorial-deploy-incusos-cluster-rename-server");
      }

      await page.getByRole("button", { name: "Rename" }).click();
      await page.getByText(wanted).first().waitFor();
      console.log(`renamed ${current} to ${wanted}`);
    }
  },

  // deploy-incusos-cluster.md: Create the cluster
  async cluster(connectionURL, ...serverNames) {
    const cert = readFileSync(clientCert, "utf8").trim().replace(/^/gm, "      ");
    const page = await newPage();
    await sidebar(page, "Clusters");
    await page.getByRole("button", { name: "Create cluster" }).waitFor();
    await shot(page, "tutorial-deploy-incusos-cluster-clusters");

    await page.getByRole("button", { name: "Create cluster" }).click();
    await page.getByRole("tab", { name: "From configuration" }).click();
    await page.getByLabel("Name", { exact: true }).fill("tutorial-incusos-cluster");
    await page.getByLabel("Connection URL", { exact: true }).fill(connectionURL);
    await page.getByLabel("Server type", { exact: true }).selectOption("incus");
    // The list of servers is loaded asynchronously.
    const servers = page.getByLabel("Servers", { exact: true });
    for (const name of serverNames) {
      await servers.locator(`option[value="${name}"]`).waitFor({ state: "attached" });
    }

    await servers.selectOption(serverNames);
    const selected = await servers.evaluate((el) => Array.from(el.selectedOptions, (o) => o.value));
    if (selected.length !== serverNames.length) {
      throw new Error(`selected servers ${selected}, want ${serverNames}`);
    }

    await page.getByLabel("Application configuration", { exact: true }).fill(
      [
        "certificates:",
        "  - type: client",
        "    name: my-client-cert",
        '    description: "Client certificate for accessing the cluster"',
        "    certificate: |-",
        cert,
        "config:",
        '  core.https_address: ":8443"',
      ].join("\n"),
    );
    await page.locator(".scroll-container").evaluate((el) => (el.scrollTop = 0));
    await shot(page, "tutorial-deploy-incusos-cluster-create-cluster", FORM);

    // Creating the cluster takes several minutes. Closing the browser cancels the request.
    const response = page.waitForResponse(
      (r) => r.request().method() === "POST" && r.url().endsWith("/1.0/provisioning/clusters"),
      { timeout: 60 * 60 * 1000 },
    );
    await page.getByRole("button", { name: "Create", exact: true }).click();
    const result = await (await response).json();
    if (result.error_code !== 0) {
      throw new Error(`creating cluster failed: ${result.error}`);
    }

    console.log("cluster created");
  },
};

const [step, ...args] = process.argv.slice(2);
if (!steps[step]) {
  console.error(`unknown step ${step}, known steps: ${Object.keys(steps).join(", ")}`);
  process.exit(1);
}

try {
  await steps[step](...args);
} finally {
  await browser.close();
}
