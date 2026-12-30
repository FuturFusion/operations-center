import { useEffect, useState } from "react";
import { Nav, Navbar, Collapse } from "react-bootstrap";
import { useLocation } from "react-router";
import { AiOutlineCluster } from "react-icons/ai";
import { GoServer } from "react-icons/go";
import { IoChevronDownOutline, IoChevronForward } from "react-icons/io5";
import {
  MdLogin,
  MdLogout,
  MdOutlineDesktopWindows,
  MdOutlineHub,
  MdOutlineImage,
  MdOutlineInventory2,
  MdOutlineSettings,
  MdOutlineSystemUpdateAlt,
  MdPersonOutline,
  MdWarningAmber,
} from "react-icons/md";
import {
  RiArticleLine,
  RiBox3Line,
  RiDatabase2Line,
  RiHardDrive2Line,
  RiOrganizationChart,
  RiPassPendingLine,
} from "react-icons/ri";
import { useQuery } from "@tanstack/react-query";
import logo from "../assets/logo.png";
import { logout } from "api/oidc";
import { isIncusOS } from "api/os";
import { fetchSettings } from "api/server";
import { MenuItem, NavItemLink } from "components/NavItemLink";
import NotificationHistory from "components/NotificationHistory";
import { useAuth } from "context/authContext";
import { useNotification } from "context/notificationContext";

const Sidebar = () => {
  const { isAuthenticated } = useAuth();
  const { pathname } = useLocation();
  const { notify } = useNotification();
  const { data: settings = null } = useQuery({
    queryKey: ["settings"],
    queryFn: fetchSettings,
    // Behind a load balancer, a new connection can reach another member.
    refetchInterval: (query) =>
      query.state.data?.environment?.server_clustered ? 30000 : false,
  });

  const memberName = settings?.environment?.server_clustered
    ? settings.environment.server_name
    : "";

  useEffect(() => {
    document.title = memberName
      ? `${memberName} · Operations Center`
      : "Operations Center";
  }, [memberName]);

  const { data: isRunningIncusOS = false } = useQuery({
    queryKey: ["os-check"],
    queryFn: async () => isIncusOS(),
  });

  const toggleSubmenu = (menuKey: string, level: number) => {
    const updated = openSubmenu.map((item, i) => {
      if (i !== level) {
        return item;
      }

      return openSubmenu[level] === menuKey ? "" : menuKey;
    });

    setOpenSubmenu(updated);
  };

  const menuFoldIcon = (menuKey: string, level: number) => {
    if (openSubmenu[level] === menuKey) {
      return <IoChevronDownOutline />;
    }

    return <IoChevronForward />;
  };

  const menuItems: Record<string, MenuItem> = {
    images: {
      id: "images",
      to: "/ui/inventory/images",
      menu: ["inventory", ""],
    },
    instances: {
      id: "instances",
      to: "/ui/inventory/instances",
      menu: ["inventory", ""],
    },
    networks: {
      id: "networks",
      to: "/ui/inventory/networks",
      menu: ["inventory", "networking"],
    },
    network_acls: {
      id: "network_acls",
      to: "/ui/inventory/network_acls",
      menu: ["inventory", "networking"],
    },
    network_address_sets: {
      id: "network_address_sets",
      to: "/ui/inventory/network_address_sets",
      menu: ["inventory", "networking"],
    },
    network_forwards: {
      id: "network_forwards",
      to: "/ui/inventory/network_forwards",
      menu: ["inventory", "networking"],
    },
    network_integrations: {
      id: "network_integrations",
      to: "/ui/inventory/network_integrations",
      menu: ["inventory", "networking"],
    },
    network_load_balancers: {
      id: "network_load_balancers",
      to: "/ui/inventory/network_load_balancers",
      menu: ["inventory", "networking"],
    },
    network_peers: {
      id: "network_peers",
      to: "/ui/inventory/network_peers",
      menu: ["inventory", "networking"],
    },
    network_zones: {
      id: "network_zones",
      to: "/ui/inventory/network_zones",
      menu: ["inventory", "networking"],
    },
    storage_buckets: {
      id: "storage_buckets",
      to: "/ui/inventory/storage_buckets",
      menu: ["inventory", "storage"],
    },
    storage_pools: {
      id: "storage_pools",
      to: "/ui/inventory/storage_pools",
      menu: ["inventory", "storage"],
    },
    storage_volumes: {
      id: "storage_volumes",
      to: "/ui/inventory/storage_volumes",
      menu: ["inventory", "storage"],
    },
    profiles: {
      id: "profiles",
      to: "/ui/inventory/profiles",
      menu: ["inventory", ""],
    },
    projects: {
      id: "projects",
      to: "/ui/inventory/projects",
      menu: ["inventory", ""],
    },
    clusters: {
      id: "clusters",
      to: "/ui/provisioning/clusters-view",
      menu: ["", ""],
    },
    servers: {
      id: "servers",
      to: "/ui/provisioning/servers-view",
      menu: ["", ""],
    },
    updates: {
      id: "updates",
      to: "/ui/provisioning/updates-view",
      menu: ["", ""],
    },
    image_server: {
      id: "image_server",
      to: "/ui/images-view",
      menu: ["", ""],
    },
    warnings: {
      id: "warnings",
      to: "/ui/provisioning/warnings",
      menu: ["", ""],
    },
    os: {
      id: "os",
      to: "/ui/os",
      menu: ["", ""],
    },
    oc_cluster: {
      id: "oc_cluster",
      to: "/ui/oc-cluster",
      menu: ["", ""],
    },
    settings: {
      id: "settings",
      to: "/ui/settings",
      menu: ["", ""],
    },
  };

  const getActiveMenuItem = (items: Record<string, MenuItem>): string => {
    const item = Object.values(items).find((item) =>
      pathname.startsWith(item?.to ?? ""),
    );
    return item?.id ?? "";
  };

  const activeMenuItem = getActiveMenuItem(menuItems);

  const isItemActive = (name: string): boolean => {
    return activeMenuItem == name;
  };

  // Open the submenu of the active menu item on the initial render.
  const [openSubmenu, setOpenSubmenu] = useState(
    () => menuItems[activeMenuItem]?.menu ?? ["", ""],
  );

  return (
    <>
      <Navbar bg="dark" variant="dark" className="d-flex flex-column vh-100">
        <Navbar.Brand href="/ui/">
          <img src={logo} alt="FuturFusion" />
        </Navbar.Brand>
        <Navbar.Brand href="/ui/" style={{ margin: "5px 15px" }}>
          Operations Center
        </Navbar.Brand>
        {memberName && (
          <Navbar.Text
            className="mw-100 px-3 pb-2 small text-truncate"
            title={`Cluster member serving this page: ${memberName}`}
          >
            Member: {memberName}
          </Navbar.Text>
        )}

        <Nav className="flex-column w-100 flex-grow-1 overflow-auto">
          {isAuthenticated && (
            <>
              <Nav.Item>
                <NavItemLink onClick={() => toggleSubmenu("inventory", 0)}>
                  <MdOutlineInventory2 /> Inventory{" "}
                  {menuFoldIcon("inventory", 0)}
                </NavItemLink>
                <Collapse in={openSubmenu[0] === "inventory"}>
                  <div>
                    <Nav className="flex-column ms-2">
                      <NavItemLink
                        item={menuItems["images"]}
                        isActive={isItemActive("images")}
                      >
                        <RiHardDrive2Line /> Images
                      </NavItemLink>
                      <NavItemLink
                        item={menuItems["instances"]}
                        isActive={isItemActive("instances")}
                      >
                        <RiBox3Line /> Instances
                      </NavItemLink>
                      <Nav.Item>
                        <NavItemLink
                          onClick={() => toggleSubmenu("networking", 1)}
                        >
                          <RiOrganizationChart /> Networking
                          {menuFoldIcon("networking", 1)}
                        </NavItemLink>
                        <Collapse in={openSubmenu[1] === "networking"}>
                          <div>
                            <Nav className="flex-column ms-2">
                              <NavItemLink
                                item={menuItems["networks"]}
                                isActive={isItemActive("networks")}
                              >
                                Networks
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_acls"]}
                                isActive={isItemActive("network_acls")}
                              >
                                ACLs
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_address_sets"]}
                                isActive={isItemActive("network_address_sets")}
                              >
                                Address sets
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_forwards"]}
                                isActive={isItemActive("network_forwards")}
                              >
                                Forwards
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_integrations"]}
                                isActive={isItemActive("network_integrations")}
                              >
                                Integrations
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_load_balancers"]}
                                isActive={isItemActive(
                                  "network_load_balancers",
                                )}
                              >
                                Load balancers
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_peers"]}
                                isActive={isItemActive("network_peers")}
                              >
                                Peers
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["network_zones"]}
                                isActive={isItemActive("network_zones")}
                              >
                                Zones
                              </NavItemLink>
                            </Nav>
                          </div>
                        </Collapse>
                      </Nav.Item>
                      <Nav.Item>
                        <NavItemLink
                          onClick={() => toggleSubmenu("storage", 1)}
                        >
                          <RiDatabase2Line /> Storage
                          {menuFoldIcon("storage", 1)}
                        </NavItemLink>
                        <Collapse in={openSubmenu[1] === "storage"}>
                          <div>
                            <Nav className="flex-column ms-2">
                              <NavItemLink
                                item={menuItems["storage_buckets"]}
                                isActive={isItemActive("storage_buckets")}
                              >
                                Buckets
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["storage_pools"]}
                                isActive={isItemActive("storage_pools")}
                              >
                                Pools
                              </NavItemLink>
                              <NavItemLink
                                item={menuItems["storage_volumes"]}
                                isActive={isItemActive("storage_volumes")}
                              >
                                Volumes
                              </NavItemLink>
                            </Nav>
                          </div>
                        </Collapse>
                      </Nav.Item>
                      <NavItemLink
                        item={menuItems["profiles"]}
                        isActive={isItemActive("profiles")}
                      >
                        <RiPassPendingLine /> Profiles
                      </NavItemLink>
                      <NavItemLink
                        item={menuItems["projects"]}
                        isActive={isItemActive("projects")}
                      >
                        <RiArticleLine /> Projects
                      </NavItemLink>
                    </Nav>
                  </div>
                </Collapse>
              </Nav.Item>
              <Nav.Item>
                <NavItemLink
                  item={menuItems["clusters"]}
                  isActive={isItemActive("clusters")}
                >
                  <AiOutlineCluster /> Clusters
                </NavItemLink>
              </Nav.Item>
              <Nav.Item>
                <NavItemLink
                  item={menuItems["image_server"]}
                  isActive={isItemActive("image_server")}
                >
                  <MdOutlineImage /> Image server
                </NavItemLink>
              </Nav.Item>
              <Nav.Item>
                <NavItemLink
                  item={menuItems["servers"]}
                  isActive={isItemActive("servers")}
                >
                  <GoServer /> Servers
                </NavItemLink>
              </Nav.Item>
              <Nav.Item>
                <NavItemLink
                  item={menuItems["updates"]}
                  isActive={isItemActive("updates")}
                >
                  <MdOutlineSystemUpdateAlt /> Updates
                </NavItemLink>
              </Nav.Item>
              <Nav.Item>
                <NavItemLink
                  item={menuItems["warnings"]}
                  isActive={isItemActive("warnings")}
                >
                  <MdWarningAmber /> Warnings
                </NavItemLink>
              </Nav.Item>
            </>
          )}
          {!isAuthenticated && (
            <>
              <NavItemLink href="/oidc/login">
                <MdLogin /> Log in
              </NavItemLink>
            </>
          )}
        </Nav>
        <Nav className="flex-column w-100 flex-shrink-0 border-top border-secondary pt-2">
          {isAuthenticated && (
            <>
              {settings?.auth === "oidc" && settings.auth_user_name && (
                <li>
                  <span
                    className="nav-link d-flex align-items-center"
                    title={settings.auth_user_name}
                  >
                    <MdPersonOutline className="flex-shrink-0" />
                    <span className="text-truncate">
                      {settings.auth_user_name}
                    </span>
                  </span>
                </li>
              )}
              {isRunningIncusOS && (
                <NavItemLink
                  item={menuItems["os"]}
                  isActive={isItemActive("os")}
                >
                  <MdOutlineDesktopWindows /> Operations Center host
                </NavItemLink>
              )}
              <NotificationHistory />
              {memberName && (
                <NavItemLink
                  item={menuItems["oc_cluster"]}
                  isActive={isItemActive("oc_cluster")}
                >
                  <MdOutlineHub /> Operations Center cluster
                </NavItemLink>
              )}
              <NavItemLink
                item={menuItems["settings"]}
                isActive={isItemActive("settings")}
              >
                <MdOutlineSettings /> Settings
              </NavItemLink>
              <NavItemLink
                onClick={() => {
                  logout().catch((error: Error) => {
                    notify.error(
                      `${error.message}. The session cookies were not cleared.`,
                    );
                  });
                }}
              >
                <MdLogout /> Log out
              </NavItemLink>
            </>
          )}
          <Navbar.Text as="span" className="mx-auto">
            <small>Version: {settings?.server_version}</small>
          </Navbar.Text>
        </Nav>
      </Navbar>
    </>
  );
};

export default Sidebar;
