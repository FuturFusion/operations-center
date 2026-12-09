import { useEffect, useState } from "react";
import { Routes, Route, useLocation } from "react-router";
import { Button, Container } from "react-bootstrap";
import { logout } from "api/oidc";
import ErrorBoundary from "components/ErrorBoundary";
import Sidebar from "components/Sidebar";
import Notification from "components/Notification";
import { useAuth } from "context/authContext";
import { routes } from "util/routes";

function App() {
  const { isAuthenticated, isAuthLoading, authError } = useAuth();
  const { pathname } = useLocation();
  const [isLoggingOut, setIsLoggingOut] = useState(false);
  const [logoutError, setLogoutError] = useState<Error | null>(null);

  const onLogout = () => {
    setIsLoggingOut(true);
    setLogoutError(null);
    logout().catch((error: Error) => {
      setLogoutError(error);
      setIsLoggingOut(false);
    });
  };

  useEffect(() => {
    if (
      !isAuthLoading &&
      !isAuthenticated &&
      !authError &&
      window.location.pathname !== "/ui/"
    ) {
      window.location.href = "/ui/";
    }
  }, [isAuthLoading, isAuthenticated, authError]);

  if (isAuthLoading) {
    return <div>Loading...</div>;
  }

  // Not reaching the server says nothing about the authentication of the user.
  if (authError) {
    return (
      <div className="p-3">
        <p>Error while connecting to Operations Center: {authError.message}</p>
        {/* A broken OIDC session can cause a 503. Only the server can clear
            the HttpOnly session cookies. */}
        <p>
          If the error persists, log out to end the OIDC session. While the OIDC
          issuer is unavailable, the login fails too.
        </p>
        <Button variant="secondary" onClick={onLogout} disabled={isLoggingOut}>
          {isLoggingOut ? "Logging out..." : "Log out"}
        </Button>
        {logoutError && (
          <p className="text-danger mt-2">
            {logoutError.message}. The session cookies were not cleared.
          </p>
        )}
      </div>
    );
  }

  return (
    <>
      <div style={{ display: "flex" }}>
        <ErrorBoundary label="the navigation">
          <Sidebar />
        </ErrorBoundary>
        <Container
          fluid
          style={{
            // Allow shrinking below the content width, so wide tables scroll.
            minWidth: 0,
            paddingLeft: "30px",
            paddingTop: "30px",
            transition: "padding-left 0.3s",
          }}
        >
          {/* Keyed by path, so navigating away from a failed page recovers. */}
          <ErrorBoundary key={pathname} label="the page">
            <Routes>
              {routes.map((r) => (
                <Route key={r.path} path={r.path} element={<r.component />} />
              ))}
            </Routes>
          </ErrorBoundary>
          <Notification />
        </Container>
      </div>
    </>
  );
}

export default App;
