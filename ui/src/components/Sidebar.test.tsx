import { fireEvent, screen } from "@testing-library/react";
import { expect, test } from "vitest";
import Sidebar from "components/Sidebar";
import { mockFetch, raw } from "test/fetch";
import { renderWithProviders } from "test/render";

test.each(["oidc", "tls", "untrusted"])(
  "shows the username only for an OIDC login (%s)",
  (auth) => {
    renderWithProviders(<Sidebar />, {
      settings: { auth },
      queryData: [[["os-check"], false]],
    });

    if (auth === "oidc") {
      expect(screen.getByText("user@example.com")).toBeInTheDocument();
    } else {
      expect(screen.queryByText("user@example.com")).not.toBeInTheDocument();
    }
  },
);

test.each([
  [true, "oc01", "Member: oc01", "oc01 · Operations Center"],
  [false, "operations-center", null, "Operations Center"],
])(
  "shows the member serving the page and the Operations Center cluster menu only if clustered (%s)",
  (clustered, name, wantText, wantTitle) => {
    renderWithProviders(<Sidebar />, {
      settings: {
        environment: {
          server_clustered: clustered,
          server_name: name,
          server_address: clustered ? "192.0.2.11:8443" : "",
          deployable_applications: [],
        },
      },
      queryData: [[["os-check"], false]],
    });

    if (wantText) {
      expect(screen.getByText(wantText)).toBeInTheDocument();
      expect(screen.getByText("Operations Center cluster")).toBeInTheDocument();
    } else {
      expect(screen.queryByText(/^Member:/)).not.toBeInTheDocument();
      expect(
        screen.queryByText("Operations Center cluster"),
      ).not.toBeInTheDocument();
    }

    expect(document.title).toBe(wantTitle);
  },
);

test("links the page of the network address sets", () => {
  renderWithProviders(<Sidebar />, { queryData: [[["os-check"], false]] });

  expect(screen.getByText("Address sets").closest("a")).toHaveAttribute(
    "href",
    "/ui/inventory/network_address_sets",
  );
});

test("reports a failed logout", async () => {
  mockFetch({ "GET /oidc/logout": raw(502, "Bad Gateway") });
  renderWithProviders(<Sidebar />, { queryData: [[["os-check"], false]] });

  fireEvent.click(screen.getByText("Log out"));

  expect(
    await screen.findByText(
      "Logout failed with status 502. The session cookies were not cleared.",
    ),
  ).toBeInTheDocument();
});
