package environment

import (
	"context"

	incusosapi "github.com/lxc/incus-os/incus-osd/api"
)

// Environment gives access to the directories and the host system of the
// application. Package osenv implements it.
type Environment interface {
	LogDir() string
	RunDir() string
	VarDir() string
	CacheDir() string
	UsrShareDir() string
	GetUnixSocket() string
	UserConfigDir() (string, error)
	HasIncusOSStateDir() bool
	IsIncusOS() bool
	IsHypervisorOS() bool
	GetToken(ctx context.Context) (string, error)
	GetSecureBootCertificates(ctx context.Context) (incusosapi.InternalSecureBootCertificates, error)
	GetSecureBootPlatformKeyUpdate(ctx context.Context) ([]byte, error)
	Clustered() bool
}
