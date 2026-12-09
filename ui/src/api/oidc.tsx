// logout ends the OIDC session and opens the start page. The server clears the
// session cookies. The UI cannot do this, because the cookies are HttpOnly.
// logout throws if the server does not confirm the logout.
export const logout = async (): Promise<void> => {
  const response = await fetch("/oidc/logout");
  if (!response.ok) {
    throw new Error(`Logout failed with status ${response.status}`);
  }

  window.location.href = "/ui/";
};
