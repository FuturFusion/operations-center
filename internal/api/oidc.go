package api

import (
	"net/http"

	"github.com/FuturFusion/operations-center/internal/security/authn/oidc"
	"github.com/FuturFusion/operations-center/shared/api/system"
)

// oidcEnabled reports whether the settings are sufficient to authenticate clients with OIDC.
func oidcEnabled(cfg system.SecurityOIDC) bool {
	return cfg.Issuer != "" && cfg.ClientID != ""
}

func registerOIDCHandlers(router Router, oidcVerifier *oidc.Verifier) {
	if oidcVerifier == nil {
		return
	}

	router.HandleFunc("GET /oidc/login", func(w http.ResponseWriter, r *http.Request) {
		oidcVerifier.Login(w, r)
	})

	router.HandleFunc("GET /oidc/callback", func(w http.ResponseWriter, r *http.Request) {
		oidcVerifier.Callback(w, r)
	})

	router.HandleFunc("GET /oidc/logout", func(w http.ResponseWriter, r *http.Request) {
		oidcVerifier.Logout(w, r)
	})
}
