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
	OS() OS
	GetToken(ctx context.Context) (string, error)
	GetSecureBootCertificates(ctx context.Context) (incusosapi.InternalSecureBootCertificates, error)
	GetSecureBootPlatformKeyUpdate(ctx context.Context) ([]byte, error)
	Clustered() bool
}

// OS is the operating system of the host.
type OS string

// The operating systems, that Operations Center detects. OSOther is the zero
// value and covers every operating system, that is not detected.
const (
	OSOther        OS = ""
	OSIncusOS      OS = "IncusOS"
	OSHypervisorOS OS = "HypervisorOS"
)
