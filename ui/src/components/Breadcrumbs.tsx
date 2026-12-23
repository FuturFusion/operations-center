import { Link, useLocation, matchPath } from "react-router";
import { routes } from "util/routes";

const breadcrumbPathMap: Record<string, string> = {
  "/ui/images": "/ui/images-view",
  "/ui/images/sources": "/ui/images-view/sources",
  "/ui/provisioning/clusters": "/ui/provisioning/clusters-view",
  "/ui/provisioning/cluster-templates":
    "/ui/provisioning/clusters-view/templates",
  "/ui/provisioning/servers": "/ui/provisioning/servers-view",
  "/ui/provisioning/tokens": "/ui/provisioning/servers-view/tokens",
  "/ui/provisioning/updates": "/ui/provisioning/updates-view",
  "/ui/provisioning/channels": "/ui/provisioning/updates-view/channels",
};

const customLabels: Record<string, string> = {
  "/ui/images-view": "Image server",
  "/ui/images-view/images": "Images",
  "/ui/images-view/sources": "Image sources",
  "/ui/provisioning/clusters-view": "Clusters",
  "/ui/provisioning/clusters-view/clusters": "Clusters",
  "/ui/provisioning/clusters-view/templates": "Cluster templates",
  "/ui/provisioning/servers-view": "Servers",
  "/ui/provisioning/servers-view/servers": "Servers",
  "/ui/provisioning/servers-view/tokens": "Tokens",
  "/ui/provisioning/updates-view": "Updates",
  "/ui/provisioning/updates-view/images": "Updates",
  "/ui/provisioning/updates-view/channels": "Channels",
  "/ui/oc-cluster": "Operations Center cluster",
  "/ui/oc-cluster/members": "Operations Center cluster",
  "/ui/oc-cluster/tokens": "Operations Center cluster",
  "/ui/oc-cluster/configuration": "Operations Center cluster",
};

// Tabs whose URL key differs from their title.
const tabLabels: Record<string, string> = {
  "/ui/provisioning/clusters/create/manual": "From configuration",
  "/ui/provisioning/clusters/create/template": "From template",
};

const Breadcrumbs = () => {
  const location = useLocation();
  const pathnames = location.pathname.split("/").filter((x) => x);

  const replacePath = (path: string) => {
    return breadcrumbPathMap[path] ?? path;
  };

  const formatBreadcrumb = (str: string) => {
    if (str === "os") {
      return "Operations Center host";
    }

    if (str === "bmc") {
      return "BMC";
    }

    if (str === "pre-register") {
      return "Pre-register";
    }

    return (str.charAt(0).toUpperCase() + str.slice(1))
      .replace(/[-_]/g, " ")
      .replace(/\bacls\b/, "ACLs");
  };

  const customLabel = customLabels[location.pathname];

  return (
    <nav aria-label="breadcrumb" className="w-100">
      {customLabel && <span className="breadcrumb-text">{customLabel}</span>}
      {!customLabel &&
        pathnames.map((_, index) => {
          const last = index === pathnames.length - 1;
          const to = `/${pathnames.slice(0, index + 1).join("/")}`;

          const match = routes.find((r) =>
            matchPath({ path: r.path }, replacePath(to)),
          );

          // Omit /ui.
          if (index == 0) {
            return "";
          }

          if (!match) {
            return "";
          }

          const matchedItems = match.path.split("/").filter((x) => x);
          const lastMatched = matchedItems[matchedItems.length - 1];
          const routeName =
            tabLabels[to] ??
            ((lastMatched.startsWith(":") &&
              lastMatched != ":activeTab" &&
              lastMatched != ":subTab") ||
            (lastMatched === ":subTab" &&
              (to.includes("/ui/os/applications") ||
                to.includes("/ui/os/services")))
              ? pathnames[index]
              : formatBreadcrumb(pathnames[index]));

          return (
            <span>
              {last ? (
                <span className="breadcrumb-text">{routeName}</span>
              ) : (
                <>
                  <Link className="breadcrumb-link" to={replacePath(to)}>
                    {routeName}
                  </Link>{" "}
                  /{" "}
                </>
              )}
            </span>
          );
        })}
    </nav>
  );
};

export default Breadcrumbs;
