import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, test } from "vitest";
import App from "./App";
import { apiError, mockFetch, networkError, ok, raw } from "test/fetch";
import { renderWithProviders } from "test/render";

const settings = (auth: string) => ({
  api_status: "stable",
  api_version: 1,
  auth,
  server_version: "1.0.0",
});

const initialURL = window.location.href;

afterEach(() => {
  window.history.replaceState({}, "", initialURL);
});

const renderApp = () => {
  // App redirects to /ui/ based on the location of the window, not of the router.
  window.history.replaceState({}, "", "/ui/");

  return renderWithProviders(<App />, {
    route: "/ui/",
    settings: null,
    queryData: [[["os-check"], false]],
    notifications: false,
  });
};

test("reports an unreachable server", async () => {
  mockFetch({ "GET /1.0": networkError() });
  renderApp();

  expect(
    await screen.findByText(
      "Error while connecting to Operations Center: Failed to fetch",
    ),
  ).toBeInTheDocument();
  expect(
    screen.queryByText("Welcome to Operations Center"),
  ).not.toBeInTheDocument();
});

test("asks an untrusted user to log in", async () => {
  mockFetch({ "GET /1.0": ok(settings("untrusted")) });
  renderApp();

  expect(
    await screen.findByText(/Log in with the link on the left/),
  ).toBeInTheDocument();
  expect(screen.queryByText("Servers")).not.toBeInTheDocument();
});

test("asks a user with rejected credentials to log in", async () => {
  const fetchMock = mockFetch({
    "GET /1.0": apiError(
      401,
      "Failed to authenticate: ErrorType=invalid_grant",
    ),
  });
  renderApp();

  expect(
    await screen.findByText(/Log in with the link on the left/),
  ).toBeInTheDocument();
  expect(screen.getByText("Log in")).toBeInTheDocument();
  expect(
    screen.queryByText(/Error while connecting to Operations Center/),
  ).not.toBeInTheDocument();
  expect(
    fetchMock.calls("GET /1.0"),
    "the settings must not be fetched again and again",
  ).toHaveLength(1);
});

test.each([
  { code: 403, message: "Forbidden" },
  { code: 500, message: "Internal error" },
  { code: 503, message: "The OIDC issuer is unavailable" },
])("reports an error with code $code", async ({ code, message }) => {
  mockFetch({ "GET /1.0": apiError(code, message) });
  renderApp();

  expect(
    await screen.findByText(
      `Error while connecting to Operations Center: ${message}`,
    ),
  ).toBeInTheDocument();
  expect(
    screen.queryByText(/Log in with the link on the left/),
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Log out" }),
    "a broken OIDC session can cause the error, offer to end it",
  ).toBeInTheDocument();
});

test("ends the OIDC session from the error page", async () => {
  const fetchMock = mockFetch({
    "GET /1.0": apiError(503, "The OIDC token refresh failed"),
    "GET /oidc/logout": ok(),
  });
  renderApp();

  fireEvent.click(await screen.findByRole("button", { name: "Log out" }));

  await waitFor(() =>
    expect(
      fetchMock.calls("GET /oidc/logout"),
      "the server clears the HttpOnly session cookies",
    ).toHaveLength(1),
  );
  expect(
    await screen.findByRole("button", { name: "Logging out..." }),
    "the button stays disabled until the start page opens",
  ).toBeDisabled();
});

test.each([
  {
    name: "an error status",
    handler: raw(502, "Bad Gateway"),
    message: "Logout failed with status 502",
  },
  {
    name: "a network error",
    handler: networkError(),
    message: "Failed to fetch",
  },
])("reports a failed logout with $name", async ({ handler, message }) => {
  mockFetch({
    "GET /1.0": apiError(503, "The OIDC token refresh failed"),
    "GET /oidc/logout": handler,
  });
  renderApp();

  fireEvent.click(await screen.findByRole("button", { name: "Log out" }));

  expect(
    await screen.findByText(
      `${message}. The session cookies were not cleared.`,
    ),
  ).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: "Log out" }),
    "the user can retry the logout",
  ).toBeEnabled();
});

test("shows the navigation to an authenticated user", async () => {
  mockFetch({ "GET /1.0": ok(settings("tls")) });
  renderApp();

  expect(
    await screen.findByText("Welcome to Operations Center"),
  ).toBeInTheDocument();
  expect(
    screen.queryByText(/Log in with the link on the left/),
  ).not.toBeInTheDocument();
  expect(screen.getByText("Servers")).toBeInTheDocument();
});
