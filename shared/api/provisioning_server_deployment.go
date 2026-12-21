package api

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ServerDeploymentPost defines the request to deploy Hypervisor OS on a
// server using the automated deployment control loop.
//
// swagger:model
type ServerDeploymentPost struct {
	// UUID of the provisioning token that owns the token seed in `seed`.
	// In the deployment status, a caller that cannot change servers gets
	// `[REDACTED]` instead of the token UUID.
	// Example: 8f6c3d1a-2b4e-4c9a-9f7d-1a2b3c4d5e6f
	TokenUUID string `json:"token_uuid" yaml:"token_uuid"`

	// Name of the token seed that Operations Center uses to generate the
	// installation media. The token seed must be public, because the BMC fetches
	// the image without authentication.
	// Example: some-seed-name
	Seed string `json:"seed" yaml:"seed"`

	// Type of the image to generate. Optional, defaults to `iso`.
	// Enum: iso,raw
	// Example: iso
	Type string `json:"type" yaml:"type"`

	// CPU architecture of the images to generate, both the installation media
	// and, where it is used, the Secure Boot enrollment media. Optional. If it is
	// empty, Operations Center uses the architecture that the BMC reports. A
	// value that contradicts the BMC is rejected.
	// Enum: x86_64,aarch64
	// Example: x86_64
	Architecture string `json:"architecture" yaml:"architecture"`

	// Update channel that Operations Center takes the most recent update from to
	// generate the image. Optional. If it is empty, Operations Center uses the
	// default update channel.
	// Example: stable
	Channel string `json:"channel" yaml:"channel"`

	// ID of the virtual media device that the installation media is attached to,
	// in the `<service>:<bmc-id>` notation, for example `system:1`. Optional. If
	// it is empty, Operations Center picks the first virtual media device that
	// supports the image type: CD or DVD for an ISO image, USB stick or floppy for
	// a raw image. The devices of the system take precedence over the devices of
	// the manager.
	// Example: system:1
	VirtualMediaID string `json:"virtual_media_id" yaml:"virtual_media_id"`

	// Accept a token seed that does not reboot the server after the installation
	// (`force_reboot`). The deployment then uses only the read progress of the
	// installation media to detect the end of the first stage of the installation.
	// This requires a virtual media device that streams the media instead of
	// uploading it before the server boots.
	// Example: false
	Force bool `json:"force" yaml:"force"`

	// Skip the enrollment of the Secure Boot certificates of Hypervisor OS. Use
	// this for a BMC whose Redfish API cannot modify the UEFI key databases. An
	// operator must then enroll the certificates before the deployment starts.
	// Example: false
	SkipSecureBootCertificates bool `json:"skip_secure_boot_certificates" yaml:"skip_secure_boot_certificates"`

	// Enroll the Secure Boot certificates of Hypervisor OS by booting a generated
	// enrollment media instead of through the Redfish API. Operations Center first
	// resets the key databases of the server. This puts the server into the Secure
	// Boot setup mode that the enrollment media needs.
	// Example: false
	SecureBootEnrollmentMedia bool `json:"secure_boot_enrollment_media" yaml:"secure_boot_enrollment_media"`

	// BIOS profiles that Operations Center resolves the BIOS configuration of the
	// server from, by match and priority. They replace the BIOS profiles that
	// Operations Center ships with. The request is rejected if none of them
	// matches the server. Optional, intended for the development of BIOS profiles.
	BIOSProfiles []BIOSProfile `json:"bios_profiles,omitempty" yaml:"bios_profiles,omitempty"`

	// Additional PEM encoded Secure Boot certificates that the Secure Boot
	// enrollment media enrolls, if the BIOS profiles in `bios_profiles` keep their
	// SHA256 fingerprint in a Secure Boot database. Optional, requires
	// `bios_profiles` and `secure_boot_enrollment_media`.
	SecureBootCertificates []string `json:"secure_boot_certificates,omitempty" yaml:"secure_boot_certificates,omitempty"`
}

// SecureBootMediaPathSegments returns the path segments addressing one generated
// secure boot enrollment media, e.g. "1.0/provisioning/secure-boot-media/a1B2c3D4e5F6.iso".
//
// The extension names the image type, since it is what a BMC derives the kind of
// media to emulate from.
func SecureBootMediaPathSegments(imageType ImageType, mediaID string) []string {
	return []string{"1.0", "provisioning", "secure-boot-media", mediaID + imageType.FileExt()}
}

// ServerDeploymentCancelPost defines the request to cancel the automated
// deployment of a server.
//
// swagger:model
type ServerDeploymentCancelPost struct {
	// Stop the deployment without any cleanup. The installation media stays
	// attached and the server keeps running, the same way as after a deployment
	// that failed on its own.
	// Example: false
	SkipCleanup bool `json:"skip_cleanup" yaml:"skip_cleanup"`
}

// ServerDeploymentState is the state, the automated deployment of a server is in.
type ServerDeploymentState string

const (
	// ServerDeploymentStateRefreshBMCData collects the BMC data of the server,
	// so the deployment operates on an up to date view of the hardware.
	ServerDeploymentStateRefreshBMCData ServerDeploymentState = "refresh-bmc-data"

	// ServerDeploymentStateCheckBIOS reads the BIOS attributes of the server back
	// and records for both BIOS passes, whether they still have anything to
	// apply, so a server, that is configured correctly already, is not power
	// cycled for nothing.
	ServerDeploymentStateCheckBIOS ServerDeploymentState = "check-bios"

	// ServerDeploymentStatePowerOffBIOS powers the server off before the BIOS
	// attributes are applied.
	ServerDeploymentStatePowerOffBIOS ServerDeploymentState = "power-off-bios"

	// ServerDeploymentStateWaitPowerOffBIOS waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffBIOS ServerDeploymentState = "wait-power-off-bios"

	// ServerDeploymentStateApplyBIOS applies the resolved BIOS attributes.
	ServerDeploymentStateApplyBIOS ServerDeploymentState = "apply-bios"

	// ServerDeploymentStatePowerOnBIOS powers the server on, so the staged BIOS
	// attributes are picked up by the firmware.
	ServerDeploymentStatePowerOnBIOS ServerDeploymentState = "power-on-bios"

	// ServerDeploymentStateWaitBIOSApplied waits for the BIOS attributes to be applied.
	ServerDeploymentStateWaitBIOSApplied ServerDeploymentState = "wait-bios-applied"

	// ServerDeploymentStateVerifyBIOS reads the BIOS attributes back and
	// compares them to the resolved BIOS profile.
	ServerDeploymentStateVerifyBIOS ServerDeploymentState = "verify-bios"

	// ServerDeploymentStatePowerOffBIOSDeferred powers the server off before the
	// deferred BIOS attributes are applied.
	ServerDeploymentStatePowerOffBIOSDeferred ServerDeploymentState = "power-off-bios-deferred"

	// ServerDeploymentStateWaitPowerOffBIOSDeferred waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffBIOSDeferred ServerDeploymentState = "wait-power-off-bios-deferred"

	// ServerDeploymentStateApplyBIOSDeferred applies the resolved deferred BIOS
	// attributes, which only the firmware of a server, that has picked the
	// attributes applied before up, accepts.
	ServerDeploymentStateApplyBIOSDeferred ServerDeploymentState = "apply-bios-deferred"

	// ServerDeploymentStatePowerOnBIOSDeferred powers the server on, so the staged
	// deferred BIOS attributes are picked up by the firmware.
	ServerDeploymentStatePowerOnBIOSDeferred ServerDeploymentState = "power-on-bios-deferred"

	// ServerDeploymentStateWaitBIOSAppliedDeferred waits for the deferred BIOS
	// attributes to be applied.
	ServerDeploymentStateWaitBIOSAppliedDeferred ServerDeploymentState = "wait-bios-applied-deferred"

	// ServerDeploymentStateVerifyBIOSDeferred reads the deferred BIOS attributes
	// back and compares them to the resolved BIOS profile.
	ServerDeploymentStateVerifyBIOSDeferred ServerDeploymentState = "verify-bios-deferred"

	// ServerDeploymentStatePowerOffSecureBoot powers the server off, so the
	// secure boot databases can be reinitialized and the installation media can
	// be attached. The server stays off until it is booted from that media.
	ServerDeploymentStatePowerOffSecureBoot ServerDeploymentState = "power-off-secure-boot"

	// ServerDeploymentStateWaitPowerOffSecureBoot waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffSecureBoot ServerDeploymentState = "wait-power-off-secure-boot"

	// ServerDeploymentStateSecureBoot initializes the secure boot databases of
	// the server with the certificates of IncusOS.
	ServerDeploymentStateSecureBoot ServerDeploymentState = "secure-boot-certificates"

	// ServerDeploymentStateResetSecureBootKeys clears the UEFI key databases of
	// the server, which puts it into the secure boot setup mode the enrollment
	// media needs.
	ServerDeploymentStateResetSecureBootKeys ServerDeploymentState = "reset-secure-boot-keys"

	// ServerDeploymentStateWaitSecureBootReset waits for the BMC to be done
	// clearing the key databases, before the server is powered on again.
	ServerDeploymentStateWaitSecureBootReset ServerDeploymentState = "wait-secure-boot-reset"

	// ServerDeploymentStatePowerOnSecureBootReset powers the server on, so the
	// firmware picks the cleared key databases up.
	ServerDeploymentStatePowerOnSecureBootReset ServerDeploymentState = "power-on-secure-boot-reset"

	// ServerDeploymentStateWaitSecureBootSetupMode waits for the server to report
	// the secure boot setup mode.
	ServerDeploymentStateWaitSecureBootSetupMode ServerDeploymentState = "wait-secure-boot-setup-mode"

	// ServerDeploymentStatePowerOffSecureBootReset powers the server off again,
	// so the secure boot enrollment media can be attached.
	ServerDeploymentStatePowerOffSecureBootReset ServerDeploymentState = "power-off-secure-boot-reset"

	// ServerDeploymentStateWaitPowerOffSecureBootReset waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffSecureBootReset ServerDeploymentState = "wait-power-off-secure-boot-reset"

	// ServerDeploymentStateAttachSecureBootMedia attaches the secure boot
	// enrollment media and registers it as the boot device for the next boot.
	ServerDeploymentStateAttachSecureBootMedia ServerDeploymentState = "attach-secure-boot-media"

	// ServerDeploymentStateWaitSecureBootMediaAttached waits for the secure boot
	// enrollment media to be reported as inserted.
	ServerDeploymentStateWaitSecureBootMediaAttached ServerDeploymentState = "wait-secure-boot-media-attached"

	// ServerDeploymentStatePowerOnSecureBootMedia powers the server on, so it
	// boots the secure boot enrollment media.
	ServerDeploymentStatePowerOnSecureBootMedia ServerDeploymentState = "power-on-secure-boot-media"

	// ServerDeploymentStateWaitSecureBootEnrolled waits for the enrollment media
	// to have enrolled the certificates, which the server signals by leaving the
	// secure boot setup mode.
	ServerDeploymentStateWaitSecureBootEnrolled ServerDeploymentState = "wait-secure-boot-enrolled"

	// ServerDeploymentStatePowerOffSecureBootMedia powers the server off again,
	// so the enrollment media can be ejected and the installation media attached.
	ServerDeploymentStatePowerOffSecureBootMedia ServerDeploymentState = "power-off-secure-boot-media"

	// ServerDeploymentStateWaitPowerOffSecureBootMedia waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffSecureBootMedia ServerDeploymentState = "wait-power-off-secure-boot-media"

	// ServerDeploymentStateClearMedia ejects the media left in the virtual media
	// devices of the server.
	ServerDeploymentStateClearMedia ServerDeploymentState = "clear-media"

	// ServerDeploymentStateWaitMediaCleared waits for all the virtual media
	// devices to report no media inserted anymore.
	ServerDeploymentStateWaitMediaCleared ServerDeploymentState = "wait-media-cleared"

	// ServerDeploymentStateEnableSecureBoot switches secure boot on, which can
	// only be done once the certificates are enrolled: a server in the secure
	// boot setup mode with no certificates has nothing to enforce.
	ServerDeploymentStateEnableSecureBoot ServerDeploymentState = "enable-secure-boot"

	// ServerDeploymentStatePowerOnSecureBoot powers the server on, so the
	// firmware picks the enrolled secure boot certificates up.
	ServerDeploymentStatePowerOnSecureBoot ServerDeploymentState = "power-on-secure-boot"

	// ServerDeploymentStateWaitSecureBootSettled waits for the firmware to have
	// picked the enrolled secure boot certificates up, which it signals by
	// rebooting the server on its own.
	ServerDeploymentStateWaitSecureBootSettled ServerDeploymentState = "wait-secure-boot-settled"

	// ServerDeploymentStatePowerOffSecureBootSettled powers the server off again,
	// so the installation media can be attached and booted.
	ServerDeploymentStatePowerOffSecureBootSettled ServerDeploymentState = "power-off-secure-boot-settled"

	// ServerDeploymentStateWaitPowerOffSecureBootSettled waits for the server to be powered off.
	ServerDeploymentStateWaitPowerOffSecureBootSettled ServerDeploymentState = "wait-power-off-secure-boot-settled"

	// ServerDeploymentStateAttachMedia attaches the installation media and
	// registers it as the boot device for the next boot.
	ServerDeploymentStateAttachMedia ServerDeploymentState = "attach-media"

	// ServerDeploymentStateWaitMediaAttached waits for the installation media to
	// be reported as inserted.
	ServerDeploymentStateWaitMediaAttached ServerDeploymentState = "wait-media-attached"

	// ServerDeploymentStatePowerOnInstall powers the server on, so it boots the
	// installation media.
	ServerDeploymentStatePowerOnInstall ServerDeploymentState = "power-on-install"

	// ServerDeploymentStateWaitInstall waits for the first stage of the IncusOS
	// installation to complete.
	ServerDeploymentStateWaitInstall ServerDeploymentState = "wait-install"

	// ServerDeploymentStateDetachMedia ejects the installation media, which also
	// restores the default boot device of the server.
	ServerDeploymentStateDetachMedia ServerDeploymentState = "detach-media"

	// ServerDeploymentStateWaitMediaDetached waits for the installation media to
	// be reported as ejected.
	ServerDeploymentStateWaitMediaDetached ServerDeploymentState = "wait-media-detached"

	// ServerDeploymentStateWaitReboot waits for the server to come back up after
	// the first stage of the installation.
	ServerDeploymentStateWaitReboot ServerDeploymentState = "wait-reboot"

	// ServerDeploymentStatePowerOnReboot powers the server on, if it stayed off
	// after the first stage of the installation.
	ServerDeploymentStatePowerOnReboot ServerDeploymentState = "power-on-reboot"

	// ServerDeploymentStateWaitRegistration waits for the server to register
	// itself with Operations Center.
	ServerDeploymentStateWaitRegistration ServerDeploymentState = "wait-registration"

	// ServerDeploymentStateCleanup ejects any media still attached to the server.
	ServerDeploymentStateCleanup ServerDeploymentState = "cleanup"

	// ServerDeploymentStateCancel ejects the installation media and powers the
	// server off after the deployment has been canceled.
	ServerDeploymentStateCancel ServerDeploymentState = "cancel"

	// ServerDeploymentStateWaitCancel waits for the server to be powered off.
	ServerDeploymentStateWaitCancel ServerDeploymentState = "wait-cancel"

	// ServerDeploymentStateCompleted is the terminal state of a successful deployment.
	ServerDeploymentStateCompleted ServerDeploymentState = "completed"

	// ServerDeploymentStateFailed is the terminal state of a failed deployment.
	// Nothing is cleaned up, so an operator can inspect the server through the BMC.
	ServerDeploymentStateFailed ServerDeploymentState = "failed"

	// ServerDeploymentStateCanceled is the terminal state of a canceled deployment.
	ServerDeploymentStateCanceled ServerDeploymentState = "canceled"
)

var serverDeploymentStates = map[ServerDeploymentState]struct{}{
	ServerDeploymentStateRefreshBMCData:                {},
	ServerDeploymentStateCheckBIOS:                     {},
	ServerDeploymentStatePowerOffBIOS:                  {},
	ServerDeploymentStateWaitPowerOffBIOS:              {},
	ServerDeploymentStateApplyBIOS:                     {},
	ServerDeploymentStatePowerOnBIOS:                   {},
	ServerDeploymentStateWaitBIOSApplied:               {},
	ServerDeploymentStateVerifyBIOS:                    {},
	ServerDeploymentStatePowerOffBIOSDeferred:          {},
	ServerDeploymentStateWaitPowerOffBIOSDeferred:      {},
	ServerDeploymentStateApplyBIOSDeferred:             {},
	ServerDeploymentStatePowerOnBIOSDeferred:           {},
	ServerDeploymentStateWaitBIOSAppliedDeferred:       {},
	ServerDeploymentStateVerifyBIOSDeferred:            {},
	ServerDeploymentStatePowerOffSecureBoot:            {},
	ServerDeploymentStateWaitPowerOffSecureBoot:        {},
	ServerDeploymentStateSecureBoot:                    {},
	ServerDeploymentStateResetSecureBootKeys:           {},
	ServerDeploymentStateWaitSecureBootReset:           {},
	ServerDeploymentStatePowerOnSecureBootReset:        {},
	ServerDeploymentStateWaitSecureBootSetupMode:       {},
	ServerDeploymentStatePowerOffSecureBootReset:       {},
	ServerDeploymentStateWaitPowerOffSecureBootReset:   {},
	ServerDeploymentStateAttachSecureBootMedia:         {},
	ServerDeploymentStateWaitSecureBootMediaAttached:   {},
	ServerDeploymentStatePowerOnSecureBootMedia:        {},
	ServerDeploymentStateWaitSecureBootEnrolled:        {},
	ServerDeploymentStatePowerOffSecureBootMedia:       {},
	ServerDeploymentStateWaitPowerOffSecureBootMedia:   {},
	ServerDeploymentStateClearMedia:                    {},
	ServerDeploymentStateWaitMediaCleared:              {},
	ServerDeploymentStateEnableSecureBoot:              {},
	ServerDeploymentStatePowerOnSecureBoot:             {},
	ServerDeploymentStateWaitSecureBootSettled:         {},
	ServerDeploymentStatePowerOffSecureBootSettled:     {},
	ServerDeploymentStateWaitPowerOffSecureBootSettled: {},
	ServerDeploymentStateAttachMedia:                   {},
	ServerDeploymentStateWaitMediaAttached:             {},
	ServerDeploymentStatePowerOnInstall:                {},
	ServerDeploymentStateWaitInstall:                   {},
	ServerDeploymentStateDetachMedia:                   {},
	ServerDeploymentStateWaitMediaDetached:             {},
	ServerDeploymentStateWaitReboot:                    {},
	ServerDeploymentStatePowerOnReboot:                 {},
	ServerDeploymentStateWaitRegistration:              {},
	ServerDeploymentStateCleanup:                       {},
	ServerDeploymentStateCancel:                        {},
	ServerDeploymentStateWaitCancel:                    {},
	ServerDeploymentStateCompleted:                     {},
	ServerDeploymentStateFailed:                        {},
	ServerDeploymentStateCanceled:                      {},
}

// serverDeploymentStateCanceledBritish is still accepted as input for
// backward compatibility.
const serverDeploymentStateCanceledBritish ServerDeploymentState = "cancelled"

func (s ServerDeploymentState) String() string {
	return string(s)
}

// serverDeploymentTerminalStates are the states, in which no further step is
// performed for a deployment.
var serverDeploymentTerminalStates = []ServerDeploymentState{
	ServerDeploymentStateCompleted,
	ServerDeploymentStateFailed,
	ServerDeploymentStateCanceled,
}

// ServerDeploymentTerminalStates returns the states, in which no further step is
// performed for a deployment.
func ServerDeploymentTerminalStates() []ServerDeploymentState {
	return slices.Clone(serverDeploymentTerminalStates)
}

// IsTerminal reports, if no further step is performed for a deployment in this state.
func (s ServerDeploymentState) IsTerminal() bool {
	return slices.Contains(serverDeploymentTerminalStates, s)
}

// MarshalText implements the encoding.TextMarshaler interface.
func (s ServerDeploymentState) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
func (s *ServerDeploymentState) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*s = ""

		return nil
	}

	state := ServerDeploymentState(text)
	if state == serverDeploymentStateCanceledBritish {
		state = ServerDeploymentStateCanceled
	}

	_, ok := serverDeploymentStates[state]
	if !ok {
		return fmt.Errorf("%q is not a valid server deployment state", string(text))
	}

	*s = state

	return nil
}

// ServerDeploymentStatus reports the progress of the automated deployment of a
// server. It is read only, deployments are triggered through the deploy and
// cancel-deploy endpoints.
//
// swagger:model
type ServerDeploymentStatus struct {
	// Current state of the deployment.
	// Enum: refresh-bmc-data,check-bios,power-off-bios,wait-power-off-bios,apply-bios,power-on-bios,wait-bios-applied,verify-bios,power-off-bios-deferred,wait-power-off-bios-deferred,apply-bios-deferred,power-on-bios-deferred,wait-bios-applied-deferred,verify-bios-deferred,power-off-secure-boot,wait-power-off-secure-boot,secure-boot-certificates,reset-secure-boot-keys,wait-secure-boot-reset,power-on-secure-boot-reset,wait-secure-boot-setup-mode,power-off-secure-boot-reset,wait-power-off-secure-boot-reset,attach-secure-boot-media,wait-secure-boot-media-attached,power-on-secure-boot-media,wait-secure-boot-enrolled,power-off-secure-boot-media,wait-power-off-secure-boot-media,clear-media,wait-media-cleared,enable-secure-boot,power-on-secure-boot,wait-secure-boot-settled,power-off-secure-boot-settled,wait-power-off-secure-boot-settled,attach-media,wait-media-attached,power-on-install,wait-install,detach-media,wait-media-detached,wait-reboot,power-on-reboot,wait-registration,cleanup,cancel,wait-cancel,completed,failed,canceled
	// Example: wait-install
	State ServerDeploymentState `json:"state" yaml:"state"`

	// Deployment request as Operations Center accepted it.
	Request ServerDeploymentPost `json:"request" yaml:"request"`

	// True if the token seed of the deployment reboots the server on its own after
	// the first stage of the installation.
	// Example: true
	ForceReboot bool `json:"force_reboot" yaml:"force_reboot"`

	// Names of the BIOS profiles that Operations Center resolved for the server
	// when the deployment was requested.
	// Example: ["dell-poweredge"]
	BIOSProfiles []string `json:"bios_profiles" yaml:"bios_profiles"`

	// BIOS attributes that Operations Center resolved for the server when the
	// deployment was requested.
	BIOSAttributes map[string]any `json:"bios_attributes" yaml:"bios_attributes"`

	// BIOS attributes that Operations Center resolved for the server when the
	// deployment was requested. Operations Center applies them in a second pass,
	// after the attributes in `bios_attributes` are in effect.
	BIOSDeferredAttributes map[string]any `json:"bios_deferred_attributes" yaml:"bios_deferred_attributes"`

	// Secure Boot allow lists that Operations Center resolved for the server when
	// the deployment was requested. They name the entries of the UEFI key
	// databases that Operations Center keeps when it reinitializes the databases.
	SecureBoot BIOSSecureBoot `json:"secure_boot" yaml:"secure_boot"`

	// Timings that deviate from the defaults, as resolved for the server when the
	// deployment was requested.
	DeploymentSettings ServerDeploymentSettings `json:"deployment_settings,omitzero" yaml:"deployment_settings,omitempty"`

	// URL of the installation media attached to the server.
	// For a caller that cannot change servers, the response contains
	// `[REDACTED]` instead of the URL.
	MediaURL string `json:"media_url" yaml:"media_url"`

	// URL of the Secure Boot enrollment media attached to the server. Empty for a
	// deployment that does not enroll the Secure Boot certificates from an
	// enrollment media.
	SecureBootMediaURL string `json:"secure_boot_media_url" yaml:"secure_boot_media_url"`

	// Number of bytes of the installation media that the BMC has read so far. Each
	// byte of the image counts once, even if the BMC requests it more than once.
	// `-1` means that no read progress is available.
	// Example: 966754304
	MediaBytesRead int64 `json:"media_bytes_read" yaml:"media_bytes_read"`

	// Number of attempts already spent on the current state.
	// Example: 0
	Retries int `json:"retries" yaml:"retries"`

	// Error of the last failed attempt.
	// For a caller that cannot change servers, the response contains
	// `[REDACTED]` instead of the token UUID and the URL of the installation
	// media.
	LastError string `json:"last_error" yaml:"last_error"`

	// State that the deployment failed in. Empty if the deployment did not fail.
	// Enum: ["","refresh-bmc-data","check-bios","power-off-bios","wait-power-off-bios","apply-bios","power-on-bios","wait-bios-applied","verify-bios","power-off-bios-deferred","wait-power-off-bios-deferred","apply-bios-deferred","power-on-bios-deferred","wait-bios-applied-deferred","verify-bios-deferred","power-off-secure-boot","wait-power-off-secure-boot","secure-boot-certificates","reset-secure-boot-keys","wait-secure-boot-reset","power-on-secure-boot-reset","wait-secure-boot-setup-mode","power-off-secure-boot-reset","wait-power-off-secure-boot-reset","attach-secure-boot-media","wait-secure-boot-media-attached","power-on-secure-boot-media","wait-secure-boot-enrolled","power-off-secure-boot-media","wait-power-off-secure-boot-media","clear-media","wait-media-cleared","enable-secure-boot","power-on-secure-boot","wait-secure-boot-settled","power-off-secure-boot-settled","wait-power-off-secure-boot-settled","attach-media","wait-media-attached","power-on-install","wait-install","detach-media","wait-media-detached","wait-reboot","power-on-reboot","wait-registration","cleanup","cancel","wait-cancel","completed","failed","canceled"]
	FailedState ServerDeploymentState `json:"failed_state" yaml:"failed_state"`

	// Time when the deployment was requested, in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	StartedAt time.Time `json:"started_at" yaml:"started_at"`

	// Time when the deployment entered the current state, in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	StateEnteredAt time.Time `json:"state_entered_at" yaml:"state_entered_at"`

	// Time when the deployment reached a terminal state, in RFC3339 format. Zero
	// for a deployment that is still in progress.
	// Example: 2024-11-12T16:15:00Z
	FinishedAt time.Time `json:"finished_at" yaml:"finished_at"`

	// States that the deployment has gone through.
	History []ServerDeploymentStep `json:"history" yaml:"history"`
}

// Redacted returns a copy of s with the secrets replaced by [Redacted]. The
// token UUID registers servers and the media URL downloads the installation
// media with the token without authentication.
func (s ServerDeploymentStatus) Redacted() ServerDeploymentStatus {
	// An error message can name the media URL or the token.
	replacer := strings.NewReplacer(
		nonEmptyOldNew(s.MediaURL, Redacted, s.Request.TokenUUID, Redacted)...,
	)

	s.LastError = replacer.Replace(s.LastError)

	s.History = slices.Clone(s.History)
	for i := range s.History {
		s.History[i].Error = replacer.Replace(s.History[i].Error)
	}

	s.Request.TokenUUID = redactString(s.Request.TokenUUID)
	s.MediaURL = redactString(s.MediaURL)

	return s
}

// nonEmptyOldNew returns the pairs of oldnew with an old value that is not
// empty.
func nonEmptyOldNew(oldnew ...string) []string {
	result := make([]string, 0, len(oldnew))
	for i := 0; i+1 < len(oldnew); i += 2 {
		if oldnew[i] == "" {
			continue
		}

		result = append(result, oldnew[i], oldnew[i+1])
	}

	return result
}

// ServerDeploymentStep is a single state an automated deployment has gone through.
//
// swagger:model
type ServerDeploymentStep struct {
	// State of the deployment.
	// Enum: refresh-bmc-data,check-bios,power-off-bios,wait-power-off-bios,apply-bios,power-on-bios,wait-bios-applied,verify-bios,power-off-bios-deferred,wait-power-off-bios-deferred,apply-bios-deferred,power-on-bios-deferred,wait-bios-applied-deferred,verify-bios-deferred,power-off-secure-boot,wait-power-off-secure-boot,secure-boot-certificates,reset-secure-boot-keys,wait-secure-boot-reset,power-on-secure-boot-reset,wait-secure-boot-setup-mode,power-off-secure-boot-reset,wait-power-off-secure-boot-reset,attach-secure-boot-media,wait-secure-boot-media-attached,power-on-secure-boot-media,wait-secure-boot-enrolled,power-off-secure-boot-media,wait-power-off-secure-boot-media,clear-media,wait-media-cleared,enable-secure-boot,power-on-secure-boot,wait-secure-boot-settled,power-off-secure-boot-settled,wait-power-off-secure-boot-settled,attach-media,wait-media-attached,power-on-install,wait-install,detach-media,wait-media-detached,wait-reboot,power-on-reboot,wait-registration,cleanup,cancel,wait-cancel,completed,failed,canceled
	// Example: attach-media
	State ServerDeploymentState `json:"state" yaml:"state"`

	// Time when the deployment entered the state, in RFC3339 format.
	// Example: 2024-11-12T16:15:00Z
	EnteredAt time.Time `json:"entered_at" yaml:"entered_at"`

	// Number of attempts spent on the state.
	// Example: 1
	Retries int `json:"retries" yaml:"retries"`

	// Error of the last failed attempt in the state.
	Error string `json:"error" yaml:"error"`
}

// ServerDeploymentSettings holds the timings of the automated deployment of a
// server, that deviate from the defaults. A setting, that is not set, leaves in
// place what the BIOS profiles with a lower priority have set, and finally the
// default. Each duration is a duration string, for example `15m`.
//
// swagger:model
type ServerDeploymentSettings struct {
	// Maximum duration of the whole deployment. The provisioning token must stay
	// valid for this duration.
	// Example: 2h
	DeploymentTimeout *Duration `json:"deployment_timeout,omitempty" yaml:"deployment_timeout,omitempty"`

	// Maximum duration of the waits for a power off, for the virtual media and for
	// the cancellation.
	// Example: 5m
	StepTimeout *Duration `json:"step_timeout,omitempty" yaml:"step_timeout,omitempty"`

	// Maximum duration of the waits for the firmware to apply BIOS and Secure Boot
	// changes.
	// Example: 10m
	BIOSAppliedTimeout *Duration `json:"bios_applied_timeout,omitempty" yaml:"bios_applied_timeout,omitempty"`

	// Maximum duration of the wait for the enrollment media to enroll the Secure
	// Boot certificates.
	// Example: 15m
	SecureBootEnrollTimeout *Duration `json:"secure_boot_enroll_timeout,omitempty" yaml:"secure_boot_enroll_timeout,omitempty"`

	// Maximum duration of the first stage of the installation.
	// Example: 45m
	InstallTimeout *Duration `json:"install_timeout,omitempty" yaml:"install_timeout,omitempty"`

	// Maximum duration of the wait for the server to come back up after the first
	// stage of the installation.
	// Example: 15m
	RebootTimeout *Duration `json:"reboot_timeout,omitempty" yaml:"reboot_timeout,omitempty"`

	// Maximum duration of the wait for the server to register with Operations
	// Center.
	// Example: 30m
	RegistrationTimeout *Duration `json:"registration_timeout,omitempty" yaml:"registration_timeout,omitempty"`

	// Time that the server gets to run through its power-on self-test before a
	// wait trusts the state that the BMC reports.
	// Example: 1m
	PostSettleDelay *Duration `json:"post_settle_delay,omitempty" yaml:"post_settle_delay,omitempty"`

	// Time that the BMC must report the server as powered off before the power off
	// counts as settled.
	// Example: 1m
	PowerOffSettleDelay *Duration `json:"power_off_settle_delay,omitempty" yaml:"power_off_settle_delay,omitempty"`

	// Time that the wait for the reboot looks for an actual reboot. After this
	// time, a server that is powered on is accepted.
	// Example: 5m
	RebootObservationWindow *Duration `json:"reboot_observation_window,omitempty" yaml:"reboot_observation_window,omitempty"`

	// Time that the server keeps running after the enrollment of the Secure Boot
	// certificates, if the firmware does not reboot on its own.
	// Example: 5m
	SecureBootSettleDuration *Duration `json:"secure_boot_settle_duration,omitempty" yaml:"secure_boot_settle_duration,omitempty"`

	// Minimum time before the first stage of the installation can be complete.
	// Example: 5m
	InstallMinDuration *Duration `json:"install_min_duration,omitempty" yaml:"install_min_duration,omitempty"`

	// Time after which a reboot counts as the end of the first stage of the
	// installation, if the BMC reports nothing better.
	// Example: 10m
	InstallRebootFallbackDelay *Duration `json:"install_reboot_fallback_delay,omitempty" yaml:"install_reboot_fallback_delay,omitempty"`

	// Time without a read after which the installation media counts as idle.
	// Example: 2m
	InstallMediaIdlePeriod *Duration `json:"install_media_idle_period,omitempty" yaml:"install_media_idle_period,omitempty"`

	// Number of bytes of the installation media that the BMC must read before
	// Operations Center uses `install_media_idle_period` as a signal.
	// Example: 524288000
	InstallMediaMinBytesRead *int64 `json:"install_media_min_bytes_read,omitempty" yaml:"install_media_min_bytes_read,omitempty"`

	// Number of retries for a single step. Also the number of fallbacks and
	// reverts for a single wait.
	// Example: 3
	StepRetries *int `json:"step_retries,omitempty" yaml:"step_retries,omitempty"`

	// Maximum duration of the BMC operations of a single attempt of a step.
	// Example: 2m
	CallTimeout *Duration `json:"call_timeout,omitempty" yaml:"call_timeout,omitempty"`

	// Maximum duration of the BMC operations that attach a virtual media.
	// Example: 20m
	AttachMediaCallTimeout *Duration `json:"attach_media_call_timeout,omitempty" yaml:"attach_media_call_timeout,omitempty"`

	// Maximum duration of the BMC operations that change the Secure Boot key
	// databases.
	// Example: 15m
	SecureBootCallTimeout *Duration `json:"secure_boot_call_timeout,omitempty" yaml:"secure_boot_call_timeout,omitempty"`
}

// IsZero reports, whether no setting is set.
func (s ServerDeploymentSettings) IsZero() bool {
	return s == ServerDeploymentSettings{}
}
