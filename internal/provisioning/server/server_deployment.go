package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/stmcginnis/gofish/schemas"

	config "github.com/FuturFusion/operations-center/internal/config/daemon"
	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/provisioning"
	"github.com/FuturFusion/operations-center/internal/sql/transaction"
	"github.com/FuturFusion/operations-center/internal/util/logger"
	"github.com/FuturFusion/operations-center/shared/api"
)

// deploymentStateKind tells the dispatcher, how a state of the deployment state
// machine is driven forward.
type deploymentStateKind int

const (
	deploymentStateKindAction deploymentStateKind = iota + 1
	deploymentStateKindWait
	deploymentStateKindTerminal
)

// deploymentActionFunc performs the operation of a trigger state and returns a
// mutation, that records what the operation produced.
type deploymentActionFunc func(*serverService, context.Context, *slog.Logger, provisioning.Server, deploymentStateDefinition) (func(*provisioning.ServerDeployment), error)

// deploymentWaitFunc evaluates the condition of a wait state.
type deploymentWaitFunc func(*serverService, context.Context, *slog.Logger, provisioning.Server, deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error)

// deploymentWaitOutcome is, what the evaluation of a wait condition found.
type deploymentWaitOutcome int

const (
	// deploymentWaitPending keeps the deployment waiting.
	deploymentWaitPending deploymentWaitOutcome = iota

	// deploymentWaitMet moves the deployment on to the next state.
	deploymentWaitMet

	// deploymentWaitRevert moves the deployment back to the revert state of the
	// wait, since what it observes contradicts the step, that led to it.
	deploymentWaitRevert
)

func deploymentWaitOutcomeOf(met bool) deploymentWaitOutcome {
	if met {
		return deploymentWaitMet
	}

	return deploymentWaitPending
}

// deploymentBIOSPass tells, which of the two BIOS passes a state belongs to,
// which the attributes to apply and to verify are picked by.
type deploymentBIOSPass int

const (
	deploymentBIOSPassNone deploymentBIOSPass = iota
	deploymentBIOSPassFirst
	deploymentBIOSPassDeferred
)

// deploymentInstallThresholds holds, what the install wait tells the first stage
// of the installation by.
type deploymentInstallThresholds struct {
	// minDuration is the time, that has to have passed, before the installation
	// could be done at all.
	minDuration time.Duration

	// rebootFallbackDelay is the time, after which a reboot counts as the end of
	// the first stage, where nothing better is available.
	rebootFallbackDelay time.Duration

	// mediaIdlePeriod is the time without a read, after which the installation
	// media counts as idle.
	mediaIdlePeriod time.Duration

	// mediaMinBytesRead is, how much of the installation media has to have been
	// read, before the idle period is taken as a signal.
	mediaMinBytesRead int64
}

// deploymentStateDefinition describes a single state of the deployment state
// machine. Every step is split into a trigger and a wait state, so a retry
// re-issues the trigger, a wait timeout falls back to it and a daemon restart
// re-enters the persisted state.
//
// Nothing reachable from a function stored here may read deploymentStates: the
// table refers to these functions, so a read back is an initialization cycle.
// Whatever a function needs, it is handed with the definition it is called with.
type deploymentStateDefinition struct {
	// label is the human readable name of the state in the generated state
	// diagram.
	label string

	kind   deploymentStateKind
	detail api.ServerStatusDetail
	next   api.ServerDeploymentState

	// action performs the operation of a trigger state.
	action deploymentActionFunc

	// wait evaluates the condition of a wait state.
	wait deploymentWaitFunc

	// enterState returns the state the deployment enters in place of this one:
	// the state itself, or the state to skip to, where it has nothing left to do
	// here. Every skip moves forward, so the chain of them settles.
	enterState func(*provisioning.ServerDeployment) api.ServerDeploymentState

	// fallback is the trigger state a wait state returns to, when it times out.
	// An empty fallback fails the deployment instead.
	fallback api.ServerDeploymentState

	// branches names the states, that deploymentNextState routes to instead of
	// next, depending on what the deployment was asked for. It is not consulted
	// by the dispatcher, it makes the routing, that only lives in enterState,
	// part of the state machine description.
	branches []api.ServerDeploymentState

	// retryFrom is the earlier state, a failed step routes the deployment back
	// to, instead of being retried in place.
	retryFrom api.ServerDeploymentState

	// revert is the action state a wait returns to, when what it observes
	// contradicts the step, that led to it.
	revert api.ServerDeploymentState

	// revertReason describes, why the wait reverts.
	revertReason string

	// retries is the number of attempts granted to the state, before the
	// deployment fails. A wait spends it on falling back and on reverting,
	// counted per wait in WaitRetries.
	retries int

	// powerOff marks the actions, that power the server off.
	powerOff bool

	// settleDelay is the time, the server is granted to come up and run through
	// its power on self test, before a wait reads anything into what the BMC
	// reports. In contrast to a timeout, it is a minimum rather than a maximum.
	settleDelay time.Duration

	// powerOffSettleDelay is the time, the server has to be observed powered
	// off, before a power off wait takes the power off to have settled.
	powerOffSettleDelay time.Duration

	// rebootWindow is the time, a wait looks for an actual reboot of the server,
	// before it settles for the weaker signal it has.
	rebootWindow time.Duration

	// rebootWindowSetting picks the deployment setting, that overrides rebootWindow.
	rebootWindowSetting deploymentSettingFunc

	// install holds, what the install wait tells the installation by.
	install deploymentInstallThresholds

	// biosPass names the BIOS pass the state belongs to.
	biosPass deploymentBIOSPass

	// status is the server status a terminal state reports. An empty status
	// leaves the server deploying.
	status api.ServerStatus

	// timeout bounds a wait state.
	timeout time.Duration

	// timeoutSetting picks the deployment setting, that overrides timeout.
	timeoutSetting deploymentSettingFunc

	// callTimeout bounds the BMC operations of a single attempt of the state,
	// defaulting to config.ServerDeploymentStepCallTimeout. In contrast to
	// timeout, which bounds how long a wait may stay unsatisfied, it keeps an
	// unresponsive BMC from parking the control loop.
	callTimeout time.Duration

	// callTimeoutSetting picks the deployment setting overriding callTimeout, the common call timeout if unset.
	callTimeoutSetting deploymentSettingFunc

	// cancelPhase marks the states, that clean a cancelled deployment up, and
	// which a cancellation therefore does not preempt.
	cancelPhase bool

	// prepare records, that the action of the state is about to run, and is
	// persisted before it does. It belongs to a step, whose side effect can not
	// be told apart from a no-op once it has been performed, so a re-issued
	// attempt has to learn from the record instead of from the BMC.
	prepare func(*provisioning.ServerDeployment)

	// condition describes, what satisfies the wait, and labels the edge a wait
	// state leaves by. It is rendered as a template against the definition, so a
	// duration it mentions is the one the state declares, rather than a second
	// copy of it.
	condition string

	// retryReason labels the edge back to retryFrom.
	retryReason string

	// enterReason and skipReason describe, why a state, that can be passed by, is
	// entered or passed by. The reasons of a chain of skips are joined, which is
	// where a label like "attributes match, no deferred attributes pending" comes
	// from.
	enterReason string
	skipReason  string

	// branchReason describes, why a state is left for one of its branches.
	branchReason string
}

func (d deploymentStateDefinition) callTimeoutOrDefault() time.Duration {
	if d.callTimeout > 0 {
		return d.callTimeout
	}

	return config.ServerDeploymentStepCallTimeout
}

// deploymentStates holds the deployment state machine. It is the single point
// defining the states and the transitions: the action or the wait condition of a
// state, the retry budget, the timeouts and every threshold, that decides when a
// wait is satisfied, are declared here and nowhere else.
//
// Every wait condition listed here is re-derivable from the BMC data or the
// server record alone, a persisted task monitor is only ever an optimization,
// since a BMC forgets about one once it has been consumed or has been reset.
var deploymentStates = map[api.ServerDeploymentState]deploymentStateDefinition{
	api.ServerDeploymentStateRefreshBMCData: {
		label:   "refresh BMC data",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingPreparing,
		action:  (*serverService).refreshDeploymentBMCData,
		next:    api.ServerDeploymentStateCheckBIOS,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateCheckBIOS: {
		label:   "check BIOS",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingPreparing,
		action:  (*serverService).checkDeploymentBIOSAttributes,
		next:    api.ServerDeploymentStatePowerOffBIOS,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStatePowerOffBIOS: {
		label:    "power off",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingPreparing,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffBIOS,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassFirst,
		powerOff: true,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			if deployment.BIOSPending {
				return api.ServerDeploymentStatePowerOffBIOS
			}

			return api.ServerDeploymentStatePowerOffBIOSDeferred
		},

		enterReason: "attributes not applied",
		skipReason:  "attributes match",
	},
	api.ServerDeploymentStateWaitPowerOffBIOS: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingPreparing,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateApplyBIOS,
		fallback:            api.ServerDeploymentStatePowerOffBIOS,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		biosPass:            deploymentBIOSPassFirst,
		revert:              api.ServerDeploymentStatePowerOffBIOS,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateApplyBIOS: {
		label:    "apply BIOS",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).applyDeploymentBIOSAttributes,
		next:     api.ServerDeploymentStatePowerOnBIOS,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassFirst,
	},
	api.ServerDeploymentStatePowerOnBIOS: {
		label:    "power on",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOnDeploymentServer,
		next:     api.ServerDeploymentStateWaitBIOSApplied,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassFirst,
	},
	api.ServerDeploymentStateWaitBIOSApplied: {
		label:          "wait for BIOS applied",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:           (*serverService).checkDeploymentBIOSApplied,
		next:           api.ServerDeploymentStateVerifyBIOS,
		fallback:       api.ServerDeploymentStatePowerOffBIOS,
		timeout:        config.ServerDeploymentStepWaitBIOSAppliedTimeout,
		timeoutSetting: deploymentSettingBIOSAppliedTimeout,
		retries:        config.ServerDeploymentStepRetries,
		settleDelay:    config.ServerDeploymentSettleDelay,
		biosPass:       deploymentBIOSPassFirst,

		condition: "task completed, or task unavailable after settle delay ({{ .SettleDelay }}) and power state on",
	},
	api.ServerDeploymentStateVerifyBIOS: {
		label:     "verify BIOS",
		kind:      deploymentStateKindAction,
		detail:    api.ServerStatusDetailDeployingConfiguringBIOS,
		action:    (*serverService).verifyDeploymentBIOSAttributes,
		next:      api.ServerDeploymentStatePowerOffBIOSDeferred,
		retries:   config.ServerDeploymentStepRetries,
		retryFrom: api.ServerDeploymentStatePowerOffBIOS,
		biosPass:  deploymentBIOSPassFirst,

		condition:   "attributes match",
		retryReason: "attributes not applied",
	},
	api.ServerDeploymentStatePowerOffBIOSDeferred: {
		label:    "power off",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffBIOSDeferred,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassDeferred,
		powerOff: true,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			if deployment.BIOSDeferredPending {
				return api.ServerDeploymentStatePowerOffBIOSDeferred
			}

			return api.ServerDeploymentStatePowerOffSecureBoot
		},

		skipReason: "no deferred attributes pending",
	},
	api.ServerDeploymentStateWaitPowerOffBIOSDeferred: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateApplyBIOSDeferred,
		fallback:            api.ServerDeploymentStatePowerOffBIOSDeferred,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		biosPass:            deploymentBIOSPassDeferred,
		revert:              api.ServerDeploymentStatePowerOffBIOSDeferred,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateApplyBIOSDeferred: {
		label:    "apply deferred BIOS",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).applyDeploymentBIOSAttributes,
		next:     api.ServerDeploymentStatePowerOnBIOSDeferred,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassDeferred,
	},
	api.ServerDeploymentStatePowerOnBIOSDeferred: {
		label:    "power on",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOnDeploymentServer,
		next:     api.ServerDeploymentStateWaitBIOSAppliedDeferred,
		retries:  config.ServerDeploymentStepRetries,
		biosPass: deploymentBIOSPassDeferred,
	},
	api.ServerDeploymentStateWaitBIOSAppliedDeferred: {
		label:          "wait for BIOS applied",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:           (*serverService).checkDeploymentBIOSApplied,
		next:           api.ServerDeploymentStateVerifyBIOSDeferred,
		fallback:       api.ServerDeploymentStatePowerOffBIOSDeferred,
		timeout:        config.ServerDeploymentStepWaitBIOSAppliedTimeout,
		timeoutSetting: deploymentSettingBIOSAppliedTimeout,
		retries:        config.ServerDeploymentStepRetries,
		settleDelay:    config.ServerDeploymentSettleDelay,
		biosPass:       deploymentBIOSPassDeferred,

		condition: "task completed, or task unavailable after settle delay ({{ .SettleDelay }}) and power state on",
	},
	api.ServerDeploymentStateVerifyBIOSDeferred: {
		label:     "verify deferred BIOS",
		kind:      deploymentStateKindAction,
		detail:    api.ServerStatusDetailDeployingConfiguringBIOS,
		action:    (*serverService).verifyDeploymentBIOSAttributes,
		next:      api.ServerDeploymentStatePowerOffSecureBoot,
		retries:   config.ServerDeploymentStepRetries,
		retryFrom: api.ServerDeploymentStatePowerOffBIOSDeferred,
		biosPass:  deploymentBIOSPassDeferred,

		condition:   "attributes match",
		retryReason: "attributes not applied",
	},
	api.ServerDeploymentStatePowerOffSecureBoot: {
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffSecureBoot,
		retries:  config.ServerDeploymentStepRetries,
		label:    "power off",
		powerOff: true,
	},
	api.ServerDeploymentStateWaitPowerOffSecureBoot: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateSecureBoot,
		fallback:            api.ServerDeploymentStatePowerOffSecureBoot,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		revert:              api.ServerDeploymentStatePowerOffSecureBoot,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateSecureBoot: {
		label:              "secure boot certificates",
		kind:               deploymentStateKindAction,
		detail:             api.ServerStatusDetailDeployingConfiguringBIOS,
		action:             (*serverService).enrollDeploymentSecureBootCertificates,
		next:               api.ServerDeploymentStateClearMedia,
		branches:           []api.ServerDeploymentState{api.ServerDeploymentStateResetSecureBootKeys},
		retries:            config.ServerDeploymentStepRetries,
		callTimeout:        config.ServerDeploymentSecureBootCallTimeout,
		callTimeoutSetting: deploymentSettingSecureBootCallTimeout,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			if deployment.Request.SecureBootEnrollmentMedia {
				return api.ServerDeploymentStateResetSecureBootKeys
			}

			if !deployment.Request.SkipSecureBootCertificates {
				return api.ServerDeploymentStateSecureBoot
			}

			return api.ServerDeploymentStateClearMedia
		},
		prepare: func(deployment *provisioning.ServerDeployment) {
			deployment.SecureBootAttempted = true
			deployment.SecureBootSnapshot = provisioning.ServerDeploymentBMCSnapshot{}
		},

		skipReason:   "secure boot certificates skipped",
		branchReason: "enrollment media requested",
	},
	api.ServerDeploymentStateResetSecureBootKeys: {
		label:              "reset secure boot keys",
		kind:               deploymentStateKindAction,
		detail:             api.ServerStatusDetailDeployingConfiguringBIOS,
		action:             (*serverService).resetDeploymentSecureBootKeys,
		next:               api.ServerDeploymentStateWaitSecureBootReset,
		retries:            config.ServerDeploymentStepRetries,
		callTimeout:        config.ServerDeploymentSecureBootCallTimeout,
		callTimeoutSetting: deploymentSettingSecureBootCallTimeout,

		condition: "key databases cleared",
	},
	api.ServerDeploymentStateWaitSecureBootReset: {
		label:          "wait for key databases cleared",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:           (*serverService).checkDeploymentSecureBootReset,
		next:           api.ServerDeploymentStatePowerOnSecureBootReset,
		timeout:        config.ServerDeploymentStepWaitBIOSAppliedTimeout,
		timeoutSetting: deploymentSettingBIOSAppliedTimeout,
		settleDelay:    config.ServerDeploymentSettleDelay,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			if deployment.SecureBootResetTaskMonitor != "" {
				return api.ServerDeploymentStateWaitSecureBootReset
			}

			return api.ServerDeploymentStatePowerOnSecureBootReset
		},

		condition:   "BMC task done, or task unavailable after settle delay ({{ .SettleDelay }})",
		enterReason: "BMC runs a task",
		skipReason:  "no BMC task",
	},
	api.ServerDeploymentStatePowerOnSecureBootReset: {
		label:   "power on",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingConfiguringBIOS,
		action:  (*serverService).powerOnDeploymentServer,
		next:    api.ServerDeploymentStateWaitSecureBootSetupMode,
		retries: config.ServerDeploymentStepRetries,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			if deployment.SecureBootResetPending {
				return api.ServerDeploymentStatePowerOnSecureBootReset
			}

			return api.ServerDeploymentStateAttachSecureBootMedia
		},

		skipReason: "already in setup mode",
	},
	api.ServerDeploymentStateWaitSecureBootSetupMode: {
		label:          "wait for setup mode",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:           deploymentBMCWait(isDeploymentInSecureBootSetupMode),
		next:           api.ServerDeploymentStatePowerOffSecureBootReset,
		fallback:       api.ServerDeploymentStatePowerOnSecureBootReset,
		timeout:        config.ServerDeploymentStepWaitBIOSAppliedTimeout,
		timeoutSetting: deploymentSettingBIOSAppliedTimeout,
		retries:        config.ServerDeploymentStepRetries,

		condition: "secure boot mode is setup mode",
	},
	api.ServerDeploymentStatePowerOffSecureBootReset: {
		label:    "power off",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffSecureBootReset,
		retries:  config.ServerDeploymentStepRetries,
		powerOff: true,
	},
	api.ServerDeploymentStateWaitPowerOffSecureBootReset: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateAttachSecureBootMedia,
		fallback:            api.ServerDeploymentStatePowerOffSecureBootReset,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		revert:              api.ServerDeploymentStatePowerOffSecureBootReset,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateAttachSecureBootMedia: {
		label:              "attach enrollment media",
		kind:               deploymentStateKindAction,
		detail:             api.ServerStatusDetailDeployingAttachingMedia,
		action:             (*serverService).attachDeploymentSecureBootMedia,
		next:               api.ServerDeploymentStateWaitSecureBootMediaAttached,
		retries:            config.ServerDeploymentStepRetries,
		callTimeout:        config.ServerDeploymentAttachMediaCallTimeout,
		callTimeoutSetting: deploymentSettingAttachMediaCallTimeout,
	},
	api.ServerDeploymentStateWaitSecureBootMediaAttached: {
		label:          "wait for media attached",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingAttachingMedia,
		wait:           deploymentBMCWait(isDeploymentSecureBootMediaHoldingImage),
		next:           api.ServerDeploymentStatePowerOnSecureBootMedia,
		fallback:       api.ServerDeploymentStateAttachSecureBootMedia,
		timeout:        config.ServerDeploymentStepTimeout,
		timeoutSetting: deploymentSettingStepTimeout,
		retries:        config.ServerDeploymentStepRetries,

		condition: "enrollment media inserted in selected device",
	},
	api.ServerDeploymentStatePowerOnSecureBootMedia: {
		label:   "power on",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingConfiguringBIOS,
		action:  (*serverService).powerOnDeploymentServer,
		next:    api.ServerDeploymentStateWaitSecureBootEnrolled,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateWaitSecureBootEnrolled: {
		label:          "wait for certificates enrolled",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:           (*serverService).checkDeploymentSecureBootEnrolled,
		next:           api.ServerDeploymentStatePowerOffSecureBootMedia,
		fallback:       api.ServerDeploymentStatePowerOnSecureBootMedia,
		timeout:        config.ServerDeploymentSecureBootEnrollTimeout,
		timeoutSetting: deploymentSettingSecureBootEnrollTimeout,
		retries:        config.ServerDeploymentStepRetries,
		settleDelay:    config.ServerDeploymentSettleDelay,

		condition: "secure boot mode left setup mode, or reboot detected",
	},
	api.ServerDeploymentStatePowerOffSecureBootMedia: {
		label:    "power off",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffSecureBootMedia,
		retries:  config.ServerDeploymentStepRetries,
		powerOff: true,
	},
	api.ServerDeploymentStateWaitPowerOffSecureBootMedia: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateClearMedia,
		fallback:            api.ServerDeploymentStatePowerOffSecureBootMedia,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		revert:              api.ServerDeploymentStatePowerOffSecureBootMedia,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateClearMedia: {
		label:   "clear stale media",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingAttachingMedia,
		action:  (*serverService).clearDeploymentMedia,
		next:    api.ServerDeploymentStateWaitMediaCleared,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateWaitMediaCleared: {
		label:          "wait for media cleared",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingAttachingMedia,
		wait:           deploymentBMCWait(deploymentNoMediaInserted),
		next:           api.ServerDeploymentStateEnableSecureBoot,
		fallback:       api.ServerDeploymentStateClearMedia,
		timeout:        config.ServerDeploymentStepTimeout,
		timeoutSetting: deploymentSettingStepTimeout,
		retries:        config.ServerDeploymentStepRetries,

		condition: "no media inserted",
	},
	api.ServerDeploymentStateEnableSecureBoot: {
		label:   "enable secure boot",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingConfiguringBIOS,
		action:  (*serverService).enableDeploymentSecureBoot,
		next:    api.ServerDeploymentStatePowerOnSecureBoot,
		retries: config.ServerDeploymentStepRetries,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			// Secure boot is only switched on for a server, whose certificates
			// this deployment enrolled. Where they were enrolled by an operator
			// beforehand, so is the state of secure boot itself.
			if !deployment.Request.SkipSecureBootCertificates {
				return api.ServerDeploymentStateEnableSecureBoot
			}

			return api.ServerDeploymentStatePowerOnSecureBoot
		},

		skipReason: "secure boot certificates skipped",
	},
	api.ServerDeploymentStatePowerOnSecureBoot: {
		label:   "power on",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingConfiguringBIOS,
		action:  (*serverService).powerOnDeploymentServer,
		next:    api.ServerDeploymentStateWaitSecureBootSettled,
		retries: config.ServerDeploymentStepRetries,

		enterState: func(deployment *provisioning.ServerDeployment) api.ServerDeploymentState {
			// A BIOS attribute, whose verification waits for the enrollment, is
			// verified while the server settles, so the settle can not be passed
			// by, even when the enrollment wrote nothing.
			if deployment.SecureBootPending || len(deployment.BIOSSecureBootPendingAttributes) > 0 {
				return api.ServerDeploymentStatePowerOnSecureBoot
			}

			return api.ServerDeploymentStateAttachMedia
		},

		skipReason: "no certificates enrolled, no attributes awaiting the enrollment",
	},
	api.ServerDeploymentStateWaitSecureBootSettled: {
		label:               "wait for secure boot settled",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentSecureBootSettled,
		next:                api.ServerDeploymentStatePowerOffSecureBootSettled,
		fallback:            api.ServerDeploymentStatePowerOnSecureBoot,
		timeout:             config.ServerDeploymentStepWaitBIOSAppliedTimeout,
		timeoutSetting:      deploymentSettingBIOSAppliedTimeout,
		retries:             config.ServerDeploymentStepRetries,
		settleDelay:         config.ServerDeploymentSettleDelay,
		rebootWindow:        config.ServerDeploymentSecureBootSettleDuration,
		rebootWindowSetting: deploymentSettingSecureBootSettleDuration,

		condition: "reboot detected or settle duration ({{ .RebootWindow }}) passed",
	},
	api.ServerDeploymentStatePowerOffSecureBootSettled: {
		label:    "power off",
		kind:     deploymentStateKindAction,
		detail:   api.ServerStatusDetailDeployingConfiguringBIOS,
		action:   (*serverService).powerOffDeploymentServer,
		next:     api.ServerDeploymentStateWaitPowerOffSecureBootSettled,
		retries:  config.ServerDeploymentStepRetries,
		powerOff: true,
	},
	api.ServerDeploymentStateWaitPowerOffSecureBootSettled: {
		label:               "wait for power off",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingConfiguringBIOS,
		wait:                (*serverService).checkDeploymentPoweredOff,
		next:                api.ServerDeploymentStateAttachMedia,
		fallback:            api.ServerDeploymentStatePowerOffSecureBootSettled,
		timeout:             config.ServerDeploymentStepTimeout,
		timeoutSetting:      deploymentSettingStepTimeout,
		retries:             config.ServerDeploymentStepRetries,
		powerOffSettleDelay: config.ServerDeploymentPowerOffSettleDelay,
		revert:              api.ServerDeploymentStatePowerOffSecureBootSettled,
		revertReason:        "server powered on again",

		condition: "power state settled off for {{ .PowerOffSettleDelay }}",
	},
	api.ServerDeploymentStateAttachMedia: {
		label:              "attach media",
		kind:               deploymentStateKindAction,
		detail:             api.ServerStatusDetailDeployingAttachingMedia,
		action:             (*serverService).attachDeploymentMedia,
		next:               api.ServerDeploymentStateWaitMediaAttached,
		retries:            config.ServerDeploymentStepRetries,
		callTimeout:        config.ServerDeploymentAttachMediaCallTimeout,
		callTimeoutSetting: deploymentSettingAttachMediaCallTimeout,
	},
	api.ServerDeploymentStateWaitMediaAttached: {
		label:          "wait for media attached",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingAttachingMedia,
		wait:           (*serverService).checkDeploymentMediaAttached,
		next:           api.ServerDeploymentStatePowerOnInstall,
		fallback:       api.ServerDeploymentStateAttachMedia,
		timeout:        config.ServerDeploymentStepTimeout,
		timeoutSetting: deploymentSettingStepTimeout,
		retries:        config.ServerDeploymentStepRetries,

		condition: "expected media inserted in selected device",
	},
	api.ServerDeploymentStatePowerOnInstall: {
		label:   "power on",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingInstalling,
		action:  (*serverService).powerOnDeploymentServer,
		next:    api.ServerDeploymentStateWaitInstall,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateWaitInstall: {
		// The installation can not be triggered a second time, so the wait has no
		// trigger to fall back to and fails the deployment instead.
		label:          "installing",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingInstalling,
		wait:           (*serverService).checkDeploymentInstalled,
		next:           api.ServerDeploymentStateDetachMedia,
		timeout:        config.ServerDeploymentInstallTimeout,
		timeoutSetting: deploymentSettingInstallTimeout,
		settleDelay:    config.ServerDeploymentSettleDelay,
		install: deploymentInstallThresholds{
			minDuration:         config.ServerDeploymentMinInstallDuration,
			rebootFallbackDelay: config.ServerDeploymentInstallRebootFallbackDelay,
			mediaIdlePeriod:     config.ServerDeploymentMediaIdlePeriod,
			mediaMinBytesRead:   config.ServerDeploymentMediaMinBytesRead,
		},

		condition: "install stage 1 done",
	},
	api.ServerDeploymentStateDetachMedia: {
		label:   "detach media",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingFinalizing,
		action:  (*serverService).ejectDeploymentMedia,
		next:    api.ServerDeploymentStateWaitMediaDetached,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateWaitMediaDetached: {
		label:          "wait for media detached",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingFinalizing,
		wait:           deploymentBMCWait(deploymentMediaEjected),
		next:           api.ServerDeploymentStateWaitReboot,
		fallback:       api.ServerDeploymentStateDetachMedia,
		timeout:        config.ServerDeploymentStepTimeout,
		timeoutSetting: deploymentSettingStepTimeout,
		retries:        config.ServerDeploymentStepRetries,

		condition: "media ejected",
	},
	api.ServerDeploymentStateWaitReboot: {
		// A server, that does not come back, can not be rebooted again, so the
		// wait has no trigger to fall back to on a timeout. One, that stayed off,
		// is powered on again instead.
		label:               "wait for reboot",
		kind:                deploymentStateKindWait,
		detail:              api.ServerStatusDetailDeployingFinalizing,
		wait:                (*serverService).checkDeploymentRebooted,
		next:                api.ServerDeploymentStateWaitRegistration,
		timeout:             config.ServerDeploymentRebootTimeout,
		timeoutSetting:      deploymentSettingRebootTimeout,
		rebootWindow:        config.ServerDeploymentRebootObservationWindow,
		rebootWindowSetting: deploymentSettingRebootObservationWindow,
		settleDelay:         config.ServerDeploymentSettleDelay,
		revert:              api.ServerDeploymentStatePowerOnReboot,
		revertReason:        "server stayed off for the settle delay",
		retries:             config.ServerDeploymentStepRetries,

		condition: "server registered, reboot detected, or observation window ({{ .RebootWindow }}) passed while powered on",
	},
	api.ServerDeploymentStatePowerOnReboot: {
		label:   "power on",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingFinalizing,
		action:  (*serverService).powerOnDeploymentServer,
		next:    api.ServerDeploymentStateWaitReboot,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateWaitRegistration: {
		label:          "wait for registration",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingFinalizing,
		wait:           (*serverService).checkDeploymentRegistered,
		next:           api.ServerDeploymentStateCleanup,
		timeout:        config.ServerDeploymentRegistrationTimeout,
		timeoutSetting: deploymentSettingRegistrationTimeout,

		condition: "server registered",
	},
	api.ServerDeploymentStateCleanup: {
		label:   "cleanup",
		kind:    deploymentStateKindAction,
		detail:  api.ServerStatusDetailDeployingFinalizing,
		action:  (*serverService).runDeploymentCleanup,
		next:    api.ServerDeploymentStateCompleted,
		retries: config.ServerDeploymentStepRetries,
	},
	api.ServerDeploymentStateCancel: {
		label:       "cancel",
		kind:        deploymentStateKindAction,
		detail:      api.ServerStatusDetailDeployingCancelling,
		action:      (*serverService).runDeploymentCancel,
		next:        api.ServerDeploymentStateWaitCancel,
		retries:     config.ServerDeploymentStepRetries,
		cancelPhase: true,
	},
	api.ServerDeploymentStateWaitCancel: {
		label:          "wait for power off",
		kind:           deploymentStateKindWait,
		detail:         api.ServerStatusDetailDeployingCancelling,
		wait:           deploymentBMCWait(deploymentCancelSettled),
		next:           api.ServerDeploymentStateCancelled,
		fallback:       api.ServerDeploymentStateCancel,
		timeout:        config.ServerDeploymentStepTimeout,
		timeoutSetting: deploymentSettingStepTimeout,
		retries:        config.ServerDeploymentStepRetries,
		cancelPhase:    true,

		condition: "power state off, no media inserted",
	},
	// A registration would have moved the server out of status deploying already,
	// so reaching the completed state means the deployment completed without one.
	api.ServerDeploymentStateCompleted: {
		label:  "completed",
		kind:   deploymentStateKindTerminal,
		status: api.ServerStatusUnregistered,
	},
	api.ServerDeploymentStateFailed: {
		label:  "failed",
		kind:   deploymentStateKindTerminal,
		status: api.ServerStatusUnregistered,
		detail: api.ServerStatusDetailUnregisteredDeploymentFailed,
	},
	api.ServerDeploymentStateCancelled: {
		label:  "canceled",
		kind:   deploymentStateKindTerminal,
		status: api.ServerStatusUnregistered,
		detail: api.ServerStatusDetailUnregisteredDeploymentCancelled,
	},
}

// deploymentSettingFunc picks the deployment setting, that overrides a duration of a state.
type deploymentSettingFunc func(api.ServerDeploymentSettings) *api.Duration

func deploymentSettingStepTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.StepTimeout
}

func deploymentSettingBIOSAppliedTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.BIOSAppliedTimeout
}

func deploymentSettingSecureBootEnrollTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.SecureBootEnrollTimeout
}

func deploymentSettingInstallTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.InstallTimeout
}

func deploymentSettingRebootTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.RebootTimeout
}

func deploymentSettingRegistrationTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.RegistrationTimeout
}

func deploymentSettingRebootObservationWindow(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.RebootObservationWindow
}

func deploymentSettingSecureBootSettleDuration(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.SecureBootSettleDuration
}

func deploymentSettingCallTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.CallTimeout
}

func deploymentSettingAttachMediaCallTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.AttachMediaCallTimeout
}

func deploymentSettingSecureBootCallTimeout(settings api.ServerDeploymentSettings) *api.Duration {
	return settings.SecureBootCallTimeout
}

// deploymentOverride returns the override for a duration, unless the state does not declare it.
func deploymentOverride(declared time.Duration, override *api.Duration) time.Duration {
	if declared <= 0 || override == nil {
		return declared
	}

	return time.Duration(*override)
}

// withSettings returns the definition with the deployment settings in place of its defaults.
func (d deploymentStateDefinition) withSettings(settings api.ServerDeploymentSettings) deploymentStateDefinition {
	if settings.IsZero() {
		return d
	}

	if d.timeoutSetting != nil {
		d.timeout = deploymentOverride(d.timeout, d.timeoutSetting(settings))
	}

	if d.rebootWindowSetting != nil {
		d.rebootWindow = deploymentOverride(d.rebootWindow, d.rebootWindowSetting(settings))
	}

	d.settleDelay = deploymentOverride(d.settleDelay, settings.PostSettleDelay)
	d.powerOffSettleDelay = deploymentOverride(d.powerOffSettleDelay, settings.PowerOffSettleDelay)
	d.install.minDuration = deploymentOverride(d.install.minDuration, settings.InstallMinDuration)
	d.install.rebootFallbackDelay = deploymentOverride(d.install.rebootFallbackDelay, settings.InstallRebootFallbackDelay)
	d.install.mediaIdlePeriod = deploymentOverride(d.install.mediaIdlePeriod, settings.InstallMediaIdlePeriod)

	if d.install.mediaMinBytesRead > 0 && settings.InstallMediaMinBytesRead != nil {
		d.install.mediaMinBytesRead = *settings.InstallMediaMinBytesRead
	}

	if d.retries > 0 && settings.StepRetries != nil {
		d.retries = *settings.StepRetries
	}

	// The call timeout defaults outside of the table, so every state calling the
	// BMC reads one, whether it declares it or not.
	if d.kind == deploymentStateKindAction || d.kind == deploymentStateKindWait {
		callTimeoutSetting := d.callTimeoutSetting
		if callTimeoutSetting == nil {
			callTimeoutSetting = deploymentSettingCallTimeout
		}

		callTimeout := callTimeoutSetting(settings)
		if callTimeout != nil {
			d.callTimeout = time.Duration(*callTimeout)
		}
	}

	return d
}

// deploymentTimeout returns the time granted to a deployment as a whole.
func deploymentTimeout(settings api.ServerDeploymentSettings) time.Duration {
	if settings.DeploymentTimeout != nil {
		return time.Duration(*settings.DeploymentTimeout)
	}

	return config.ServerDeploymentTimeout
}

// validateDeploymentSettings checks, that every delay fits into its timeout and every timeout into the deployment timeout.
func validateDeploymentSettings(settings api.ServerDeploymentSettings) error {
	if settings.IsZero() {
		return nil
	}

	overall := deploymentTimeout(settings)

	for _, state := range slices.Sorted(maps.Keys(deploymentStates)) {
		definition := deploymentStates[state].withSettings(settings)

		callTimeout := definition.callTimeoutOrDefault()
		if (definition.kind == deploymentStateKindAction || definition.kind == deploymentStateKindWait) && callTimeout > overall {
			return domain.NewErrorf(domain.ErrInvalidArgument, "", "Deployment settings of the BIOS profiles grant the BMC operations of state %q a timeout of %s, which exceeds the deployment timeout of %s", state, api.Duration(callTimeout), api.Duration(overall)).
				WithHintf("Raise the deployment timeout or lower the call timeout of the state in the deployment settings of the BIOS profiles.").
				WithDetail("state", state.String())
		}

		if definition.kind != deploymentStateKindWait {
			continue
		}

		if definition.timeout > overall {
			return domain.NewErrorf(domain.ErrInvalidArgument, "", "Deployment settings of the BIOS profiles grant state %q a timeout of %s, which exceeds the deployment timeout of %s", state, api.Duration(definition.timeout), api.Duration(overall)).
				WithHintf("Raise the deployment timeout or lower the timeout of the state in the deployment settings of the BIOS profiles.").
				WithDetail("state", state.String())
		}

		delays := []struct {
			name  string
			value time.Duration
		}{
			{name: "post settle delay", value: definition.settleDelay},
			{name: "power off settle delay", value: definition.powerOffSettleDelay},
			{name: "reboot window", value: definition.rebootWindow},
			{name: "minimum install duration", value: definition.install.minDuration},
			{name: "install reboot fallback delay", value: definition.install.rebootFallbackDelay},
			{name: "install media idle period", value: definition.install.mediaIdlePeriod},
		}

		for _, delay := range delays {
			if delay.value < definition.timeout {
				continue
			}

			return domain.NewErrorf(domain.ErrInvalidArgument, "", "Deployment settings of the BIOS profiles hold state %q back for a %s of %s, which does not fit into its timeout of %s", state, delay.name, api.Duration(delay.value), api.Duration(definition.timeout)).
				WithHintf("Raise the timeout of the state or lower the delay in the deployment settings of the BIOS profiles.").
				WithDetail("state", state.String())
		}
	}

	return nil
}

// deploymentRetryFromError routes a failed step back to an earlier state of the
// deployment instead of retrying the step itself.
type deploymentRetryFromError struct {
	state api.ServerDeploymentState
	err   error
}

func (e deploymentRetryFromError) Error() string {
	return e.err.Error()
}

func (e deploymentRetryFromError) Unwrap() error {
	return e.err
}

// deploymentFatalError ends the deployment right away, instead of being retried.
// It is what a wait state reports, when it observes, that the condition it is
// waiting for can never be met.
type deploymentFatalError struct {
	err error
}

func (e deploymentFatalError) Error() string {
	return e.err.Error()
}

func (e deploymentFatalError) Unwrap() error {
	return e.err
}

// deploymentNextState returns the state, the deployment enters after the step it
// just completed. A state, that has nothing to do for this deployment, names the
// state to skip or route to instead of itself. The skips chain, but every one of them
// moves forward, so the loop settles.
func deploymentNextState(deployment *provisioning.ServerDeployment, next api.ServerDeploymentState) api.ServerDeploymentState {
	return deploymentWalkEnterState(deployment, next, nil)
}

func deploymentWalkEnterState(deployment *provisioning.ServerDeployment, next api.ServerDeploymentState, passedBy func(passed api.ServerDeploymentState, entered api.ServerDeploymentState)) api.ServerDeploymentState {
	// The table is finite and every skip moves forward, so this many rounds can
	// not be reached. The bound keeps a table, that does not, from parking the
	// control loop.
	for range len(deploymentStates) {
		enterState := deploymentStates[next].enterState
		if enterState == nil {
			return next
		}

		entered := enterState(deployment)
		if entered == next {
			return next
		}

		if passedBy != nil {
			passedBy(next, entered)
		}

		next = entered
	}

	return next
}

// deploymentBackoff returns how long to wait before the n-th attempt of a step.
func deploymentBackoff(retries int) time.Duration {
	if retries < 1 {
		return 0
	}

	backoff := config.ServerDeploymentRetryBackoff << min(retries-1, 10)
	if backoff > config.ServerDeploymentRetryBackoffMax || backoff <= 0 {
		return config.ServerDeploymentRetryBackoffMax
	}

	return backoff
}

// deploymentRun keeps what the timer driven and the event driven entries into
// the control loop share for a single server.
type deploymentRun struct {
	// mu is held for as long as the deployment of the server is advanced, so the
	// entries do not interleave.
	mu sync.Mutex

	// state guards the fields below, which are read while mu is held by somebody
	// else.
	state sync.Mutex

	// triggered records, that an entry found the deployment busy. The holder
	// picks the trigger up instead of dropping it, so an event, that satisfies a
	// wait, does not have to be waited out by the next tick.
	triggered bool

	// cancelStep interrupts the step in flight, if there is one. It belongs to a
	// single attempt, so the step, that follows a cancellation, starts from a
	// context of its own.
	cancelStep context.CancelFunc

	// users counts, how many callers hold the run. It is guarded by the registry
	// of the service, not by state.
	users int
}

// takeTrigger reports, whether an entry has been dropped while the deployment
// was advanced, and clears the record of it.
func (r *deploymentRun) takeTrigger() bool {
	r.state.Lock()
	defer r.state.Unlock()

	triggered := r.triggered
	r.triggered = false

	return triggered
}

func (r *deploymentRun) recordTrigger() {
	r.state.Lock()
	defer r.state.Unlock()

	r.triggered = true
}

func (r *deploymentRun) setCancelStep(cancel context.CancelFunc) {
	r.state.Lock()
	defer r.state.Unlock()

	r.cancelStep = cancel
}

// cancel interrupts the step in flight, if there is one.
func (r *deploymentRun) cancel() {
	r.state.Lock()
	cancelStep := r.cancelStep
	r.state.Unlock()

	if cancelStep != nil {
		cancelStep()
	}
}

// acquireDeploymentRun returns the state shared for the deployment of a server
// and registers the caller as a user of it. Every caller has to release it
// again.
func (s *serverService) acquireDeploymentRun(name string) *deploymentRun {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	run, ok := s.deploymentControlLoopRuns[name]
	if !ok {
		run = &deploymentRun{}
		s.deploymentControlLoopRuns[name] = run
	}

	run.users++

	return run
}

// releaseDeploymentRun drops the state shared for the deployment of a server, as
// soon as nobody holds it anymore, so the registry does not keep an entry for
// every server ever deployed.
func (s *serverService) releaseDeploymentRun(name string, run *deploymentRun) {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	run.users--

	if run.users == 0 && s.deploymentControlLoopRuns[name] == run {
		delete(s.deploymentControlLoopRuns, name)
	}
}

// lookupDeploymentRun returns the state shared for the deployment of a server,
// or nil, if the deployment is not being advanced right now.
func (s *serverService) lookupDeploymentRun(name string) *deploymentRun {
	s.deploymentControlLoopMu.Lock()
	defer s.deploymentControlLoopMu.Unlock()

	return s.deploymentControlLoopRuns[name]
}

// deploymentStepContext bounds a single attempt of a step and publishes its
// cancellation, so a cancelled deployment does not have to wait the attempt out.
// The caller holds the run of the server, so it can not vanish meanwhile.
// The BMC exchanges of the attempt are recorded if the deployment has an open
// recording.
func (s *serverService) deploymentStepContext(ctx context.Context, server provisioning.Server, timeout time.Duration) (context.Context, context.CancelFunc) {
	deployment := server.StatusInternal.Deployment
	run := s.lookupDeploymentRun(server.Name)

	ctx, cancel := context.WithTimeout(ctx, timeout)

	// An open session can belong to an earlier deployment.
	entry, ok := s.lookupBMCRecordingSession(server.ID)
	if ok && deployment != nil && deployment.BMCRecording != nil && deployment.BMCRecording.ID == entry.id {
		ctx = provisioning.ContextWithBMCRecordingScope(ctx, provisioning.BMCRecordingScope{
			Recorder: entry.session,
			State:    deployment.State,
			Retries:  deployment.Retries,
		})
	}

	if run == nil {
		return ctx, cancel
	}

	run.setCancelStep(cancel)

	return ctx, func() {
		run.setCancelStep(nil)
		cancel()
	}
}

// deploymentRequiresBMCData reports, whether the BMC answered for every part a
// deployment decides on, before it is started. The error is retryable and
// carries the reason the BMC gave, so a caller can tell a BMC, that is
// temporarily unavailable, apart from a server, that genuinely lacks the
// hardware -- the latter keeps its own, terminal error.
func deploymentRequiresBMCData(server provisioning.Server, parts ...api.BMCDataPart) error {
	missing := server.BMCData.Missing(parts...)
	if len(missing) == 0 {
		return nil
	}

	return domain.NewRetryableErr(
		domain.NewErrorf(nil, "", "The BMC of server %q did not report %s, so the deployment can not be started yet",
			server.Name, server.BMCData.DescribeMissing(missing...)).
			WithHintf("Wait for the BMC to answer again and start the deployment afterwards.").
			WithDetail("server", server.Name),
	)
}

// checkServerDeployable reports why a deployment of the server can not be started.
func checkServerDeployable(server provisioning.Server) error {
	if server.Status != api.ServerStatusUnregistered {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is in status %q, only an unregistered server can be deployed", server.Name, server.Status).
			WithDetail("server", server.Name).
			WithDetail("status", string(server.Status))
	}

	if !server.BMCConfig.HasBMC() {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q has no BMC configured", server.Name).
			WithHintf("Configure the BMC of the server first, a deployment is driven through it.").
			WithDetail("server", server.Name)
	}

	if server.StatusInternal.Deployment.IsActive() {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q is already being deployed (%s)", server.Name, server.StatusInternal.Deployment.State).
			WithHintf("Wait for the deployment to finish or cancel it first.").
			WithDetail("server", server.Name).
			WithDetail("deployment_state", string(server.StatusInternal.Deployment.State))
	}

	return nil
}

// DeployByName triggers the automated deployment of IncusOS on a server.
func (s *serverService) DeployByName(ctx context.Context, name string, request provisioning.ServerDeploymentRequest) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	err := request.Validate()
	if err != nil {
		return err
	}

	if request.RecordBMC && s.bmcRecording == nil {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Recording the BMC traffic is not available")
	}

	if config.GetNetwork().OperationsCenterAddress == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Operations Center address is not configured, so the BMC would not be able to fetch the installation media").
			WithHintf(`Configure "network.operations_center_address" first.`)
	}

	// Collect the BMC data before anything is checked against it.
	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("Failed to get server %q by name: %w", name, err)
	}

	if !server.BMCConfig.HasBMC() {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q has no BMC configured", name).
			WithHintf("Configure the BMC of the server first, a deployment is driven through it.").
			WithDetail("server", name)
	}

	err = s.resyncBMCData(ctx, *server)
	if err != nil {
		return fmt.Errorf("Failed to collect the BMC data of server %q: %w", name, err)
	}

	// Open the recording before the first step, which must not run without it.
	unlock := func() {}
	if request.RecordBMC {
		// A running step holds the lock, so reject a running deployment first.
		err = checkServerDeployable(*server)
		if err != nil {
			return err
		}

		unlock, err = s.lockDeploymentRun(ctx, name)
		if err != nil {
			return err
		}

		defer unlock()
	}

	var deployedServer provisioning.Server

	err = transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		err = checkServerDeployable(*server)
		if err != nil {
			return err
		}

		token, err := s.tokenSvc.GetByUUID(ctx, request.TokenUUID)
		if err != nil {
			return fmt.Errorf("Failed to get token %q: %w", request.TokenUUID, err)
		}

		if token.UsesRemaining < 1 {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token %q has no uses remaining", request.TokenUUID).
				WithHintf("Use a token with uses remaining or create a new one.").
				WithDetail("token", request.TokenUUID.String())
		}

		seed, err := s.tokenSvc.GetTokenSeedByName(ctx, request.TokenUUID, request.Seed)
		if err != nil {
			return fmt.Errorf("Failed to get token seed %q: %w", request.Seed, err)
		}

		if !seed.Public {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token seed %q must be public to be used as installation media via the BMC", request.Seed).
				WithHintf("Mark the token seed as public, the BMC fetches the image without authorization.").
				WithDetail("token_seed", request.Seed)
		}

		forceReboot := seed.Seeds.Install.ForceReboot
		if !forceReboot && !request.Force {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", `Token seed %q does not set "force_reboot", so the server does not reboot on its own when the installation is done`, request.Seed).
				WithHintf(`Set "force_reboot" on the token seed or use the force option to rely on the read progress of the installation media alone.`).
				WithDetail("token_seed", request.Seed)
		}

		if request.Channel != "" {
			_, err = s.channelSvc.GetByName(ctx, request.Channel)
			if err != nil {
				return fmt.Errorf("Failed to get channel %q: %w", request.Channel, err)
			}
		}

		// A BMC, that did not report the parts the checks below read, has not
		// established anything about them. Ask again instead.
		err = deploymentRequiresBMCData(*server,
			api.BMCDataPartVirtualMedia,
			api.BMCDataPartSystem,
			api.BMCDataPartProcessor,
			api.BMCDataPartTrustedModules,
		)
		if err != nil {
			return err
		}

		if request.VirtualMediaID == "" {
			request.VirtualMediaID, err = selectVirtualMediaID(server.BMCData, request.ImageType, !forceReboot)
			if err != nil {
				return fmt.Errorf("Failed to select a virtual media device of server %q: %w", name, err)
			}
		} else {
			media, ok := server.BMCData.VirtualMedia[request.VirtualMediaID]
			if !ok {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q has no virtual media device %q, the BMC reports %s", name, request.VirtualMediaID, describeVirtualMedia(server.BMCData)).
					WithHintf("Use one of the virtual media devices the BMC reports or leave the device unset to let Operations Center pick one.").
					WithDetail("server", name).
					WithDetail("virtual_media", request.VirtualMediaID)
			}

			if !virtualMediaSupportsImageType(media, request.ImageType) {
				return domain.NewErrorf(domain.ErrOperationNotPermitted, "",
					"Virtual media device %q of server %q does not accept a %q image, it supports %s",
					request.VirtualMediaID, name, request.ImageType, strings.Join(media.MediaTypes, ", "),
				).
					WithHintf("Use a virtual media device which accepts the image type or deploy a different image type.").
					WithDetail("server", name).
					WithDetail("virtual_media", request.VirtualMediaID).
					WithDetail("image_type", string(request.ImageType))
			}
		}

		if !forceReboot && virtualMediaUploads(server.BMCData.VirtualMedia[request.VirtualMediaID]) {
			return deploymentUploadedMediaError(name, request.VirtualMediaID)
		}

		request.Architecture, err = resolveDeploymentArchitecture(ctx, *server, request.Architecture)
		if err != nil {
			return err
		}

		if request.SecureBootEnrollmentMedia {
			err = s.checkSecureBootEnrollmentMediaSupported(ctx, *server, request.ImageType, request.Architecture)
			if err != nil {
				return err
			}
		}

		var resolution *provisioning.BIOSProfileResolution

		// BIOS profiles provided with the request take the place of the catalog.
		if len(request.BIOSProfiles) > 0 {
			resolution, err = request.BIOSProfiles.Resolve(server.BMCData)
			if err != nil {
				return err
			}

			if resolution == nil {
				return domain.NewErrorf(domain.ErrInvalidArgument, "", "None of the provided BIOS profiles matches server %q", name).
					WithHintf("Adjust the match of the provided BIOS profiles to what the BMC reports about the server.").
					WithDetail("server", name)
			}
		} else {
			resolution, err = s.resolveBIOSProfile(ctx, *server)
			if err != nil {
				return err
			}

			if resolution == nil {
				return domain.NewErrorf(domain.ErrNotFound, "", "No BIOS profile matches server %q", name).
					WithHintf("Add a BIOS profile which matches the server.").
					WithDetail("server", name)
			}
		}

		err = validateDeploymentSettings(resolution.Deployment)
		if err != nil {
			return err
		}

		// The server registers with the token at the very end of the deployment.
		timeout := deploymentTimeout(resolution.Deployment)
		if token.ExpireAt.Before(s.now().Add(timeout)) {
			return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Token %q expires at %s, which does not cover the deployment timeout of %s, so the server would not be able to register", request.TokenUUID, token.ExpireAt.Format(time.RFC3339), timeout).
				WithHintf("Extend the expiry of the token or use a token, which outlives the deployment timeout.").
				WithDetail("token", request.TokenUUID.String()).
				WithDetail("expire_at", token.ExpireAt.Format(time.RFC3339)).
				WithDetail("deployment_timeout", timeout.String())
		}

		secureBootCertificates, err := request.SecureBootCertificatesByFingerprint()
		if err != nil {
			return err
		}

		if len(request.BIOSProfiles) > 0 && request.SecureBootEnrollmentMedia {
			err = s.validateKeptSecureBootCertificates(name, resolution.SecureBoot, secureBootCertificates)
			if err != nil {
				return err
			}
		}

		// What has been provided for this request only, is not kept with it.
		request.BIOSProfiles = nil
		request.SecureBootCertificates = nil

		now := s.now()

		server.StatusInternal.Deployment = &provisioning.ServerDeployment{
			State:                  api.ServerDeploymentStateRefreshBMCData,
			Request:                request,
			ForceReboot:            forceReboot,
			BIOSProfiles:           resolution.Profiles,
			BIOSAttributes:         maps.Clone(resolution.Attributes),
			BIOSDeferredAttributes: maps.Clone(resolution.DeferredAttributes),
			SecureBoot:             resolution.SecureBoot.Clone(),
			SecureBootCertificates: secureBootCertificates,
			Settings:               resolution.Deployment,
			BIOSPending:            len(resolution.Attributes) > 0,
			BIOSDeferredPending:    len(resolution.DeferredAttributes) > 0,
			MediaBytesRead:         -1,
			StartedAt:              now,
			StateEnteredAt:         now,
			History:                []api.ServerDeploymentStep{},
		}

		if request.RecordBMC {
			server.StatusInternal.Deployment.BMCRecording = &provisioning.ServerDeploymentBMCRecording{
				ID: provisioning.BMCRecordingID(now),
			}
		}

		server.Status = api.ServerStatusDeploying
		server.StatusDetail = api.ServerStatusDetailDeployingPreparing
		server.LastStatusUpdated = now

		err = server.Validate()
		if err != nil {
			return err
		}

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return err
		}

		deployedServer = *server

		return nil
	})
	if err != nil {
		return err
	}

	s.startBMCRecording(context.WithoutCancel(ctx), deployedServer)

	// The signal can trigger the first step.
	unlock()

	deployedServer.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

// resolveDeploymentArchitecture settles the architecture a deployment installs
// and boots, so that everything it generates from here on is built for the same
// one.
//
// The BMC is the source: it is the only one available before the server has been
// installed, since the hardware data is collected from Incus once the server has
// registered itself. A requested architecture is therefore an override, which is
// only accepted where the BMC does not contradict it.
func resolveDeploymentArchitecture(ctx context.Context, server provisioning.Server, requested images.UpdateFileArchitecture) (images.UpdateFileArchitecture, error) {
	reported, err := server.BMCData.ServerArchitecture()
	if err != nil {
		if requested == images.UpdateFileArchitectureUndefined {
			return "", fmt.Errorf("Failed to determine the architecture of server %q, pass it explicitly to deploy the server anyway: %w", server.Name, err)
		}

		slog.WarnContext(ctx, "BMC does not report an architecture, the requested one can not be confirmed", logger.Err(err), slog.String("name", server.Name), slog.String("architecture", requested.String()))

		return requested, nil
	}

	if requested == images.UpdateFileArchitectureUndefined {
		return reported, nil
	}

	if requested != reported {
		return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server %q was requested to be deployed for the architecture %q, but its BMC reports %q", server.Name, requested, reported).
			WithDetail("server", server.Name).
			WithDetail("requested_architecture", string(requested)).
			WithDetail("reported_architecture", string(reported))
	}

	return requested, nil
}

// checkSecureBootEnrollmentMediaSupported reports, whether a deployment can
// enroll the secure boot certificates from an enrollment media at all.
func (s *serverService) checkSecureBootEnrollmentMediaSupported(ctx context.Context, server provisioning.Server, imageType api.ImageType, architecture images.UpdateFileArchitecture) error {
	if s.secureBootMedia == nil {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Enrolling the secure boot certificates from an enrollment media is not supported by this Operations Center installation")
	}

	if server.BMCData.ServerSecureBootMode == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "The BMC of server %q does not report the secure boot mode, so Operations Center can neither put the server into the secure boot setup mode nor tell, whether the enrollment succeeded", server.Name).
			WithHintf("Put the server into setup mode by clearing its platform key and deploy it with the secure boot certificates skipped instead.").
			WithDetail("server", server.Name)
	}

	return s.secureBootMedia.CheckSupported(ctx, imageType, architecture)
}

// CancelDeploymentByName asks a running deployment to stop. In contrast to a
// failed deployment, a cancelled one is cleaned up: the installation media is
// ejected and the server is powered off. With skipCleanup, the deployment is
// stopped right away and the server is left untouched instead.
func (s *serverService) CancelDeploymentByName(ctx context.Context, name string, skipCleanup bool) error {
	if name == "" {
		return domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Server name cannot be empty")
	}

	var cancelledServer provisioning.Server

	err := transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("Failed to get server %q by name: %w", name, err)
		}

		deployment := server.StatusInternal.Deployment
		if !deployment.IsActive() {
			return domain.NewErrorf(domain.ErrNotFound, "", "Server %q has no deployment in progress", name).
				WithDetail("server", name)
		}

		if deployment.CancelRequested {
			return nil
		}

		deployment.CancelRequested = true
		deployment.CancelSkipCleanup = skipCleanup

		err = s.repo.Update(ctx, *server)
		if err != nil {
			return err
		}

		cancelledServer = *server

		return nil
	})
	if err != nil {
		return err
	}

	// Interrupt the step in flight, so the cancellation does not have to wait out
	// a BMC, that is not answering anymore.
	run := s.lookupDeploymentRun(name)
	if run != nil {
		run.cancel()
	}

	cancelledServer.SignalLifecycleEvent(s.signalLifecycleEventDelay)

	return nil
}

// DeploymentControlLoop advances the automated deployment of every server
// matching the filter and that has one in progress.
func (s *serverService) DeploymentControlLoop(ctx context.Context, serverNameFilter *string) error {
	names, err := s.deploymentCandidates(ctx, serverNameFilter)
	if err != nil {
		return fmt.Errorf("Failed to get servers for the deployment control loop: %w", err)
	}

	// Every step blocks on the BMC of its server, so the deployments are advanced
	// independently of each other: an unresponsive BMC must not keep the other
	// servers from moving on.
	var (
		errsMu sync.Mutex
		errs   []error
		wg     sync.WaitGroup
	)

	slots := make(chan struct{}, config.ServerDeploymentControlLoopConcurrency)

	for _, name := range names {
		slots <- struct{}{}

		wg.Go(func() {
			defer func() { <-slots }()

			err := s.runDeployment(ctx, name)
			if err == nil {
				return
			}

			errsMu.Lock()
			defer errsMu.Unlock()

			errs = append(errs, fmt.Errorf("Failed to advance the deployment of server %q: %w", name, err))
		})
	}

	wg.Wait()

	return errors.Join(errs...)
}

func (s *serverService) GetAllNamesWithActiveDeploymentByTokenSeed(ctx context.Context, tokenUUID uuid.UUID, seed string) ([]string, error) {
	return s.repo.GetAllNamesWithActiveDeploymentByTokenSeed(ctx, tokenUUID, seed)
}

// deploymentCandidates returns the names of the servers, that have a deployment
// in progress.
func (s *serverService) deploymentCandidates(ctx context.Context, serverNameFilter *string) ([]string, error) {
	if serverNameFilter == nil {
		return s.repo.GetAllNamesWithActiveDeployment(ctx)
	}

	server, err := s.repo.GetByName(ctx, *serverNameFilter)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil
		}

		return nil, err
	}

	if !server.StatusInternal.Deployment.IsActive() {
		return nil, nil
	}

	return []string{server.Name}, nil
}

// runDeployment advances the deployment of a single server as far as it gets
// without blocking, so a trigger and the wait it enables are handled within the
// same tick.
func (s *serverService) runDeployment(ctx context.Context, name string) error {
	run := s.acquireDeploymentRun(name)
	defer s.releaseDeploymentRun(name, run)

	ok := run.mu.TryLock()
	if !ok {
		// The deployment is already being advanced. Hand the trigger over to the
		// holder instead of dropping it, so an event, that satisfies the wait it
		// is in, is not waited out by the next tick.
		run.recordTrigger()

		return nil
	}

	defer run.mu.Unlock()

	run.takeTrigger()

	// Every transition of the tick is spent, before a trigger, that arrived
	// meanwhile, is picked up, so the re-run can not turn into a spin.
	for range config.ServerDeploymentMaxTransitionsPerTick {
		progressed, err := s.deploymentStep(ctx, name)
		if err != nil {
			return err
		}

		if !progressed && !run.takeTrigger() {
			return nil
		}
	}

	return nil
}

// deploymentStep performs a single step of the deployment of a server. It
// reports, whether the deployment advanced, so the caller can immediately
// evaluate the state entered.
func (s *serverService) deploymentStep(ctx context.Context, name string) (bool, error) {
	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return false, err
	}

	deployment := server.StatusInternal.Deployment
	if !deployment.IsActive() {
		return false, nil
	}

	now := s.now()

	log := slog.With(
		slog.String("name", name),
		slog.String("deployment_state", deployment.State.String()),
	)

	s.ensureBMCRecordingSession(ctx, log, *server)

	// The deployment may end within this step, on any of the paths below.
	defer s.settleBMCRecording(context.WithoutCancel(ctx), log, server.ID, name)

	// An unknown state yields the zero definition, which is not a cancel phase and
	// not a kind the dispatcher drives, so it reaches the check below.
	definition, ok := deploymentStates[deployment.State]
	definition = definition.withSettings(deployment.Settings)

	// Cancellation preempts everything but the clean up it triggers itself. A
	// cancellation, that skips the clean up, has nothing to trigger and ends the
	// deployment right here.
	if deployment.CancelRequested && !definition.cancelPhase {
		log.InfoContext(ctx, "Deployment cancelled", slog.Bool("skip_cleanup", deployment.CancelSkipCleanup))

		next := api.ServerDeploymentStateCancel
		if deployment.CancelSkipCleanup {
			next = api.ServerDeploymentStateCancelled
		}

		return true, s.advanceDeployment(ctx, name, next, nil)
	}

	timeout := deploymentTimeout(deployment.Settings)
	if !deployment.CancelRequested && now.Sub(deployment.StartedAt) > timeout {
		timeoutErr := domain.NewErrorf(domain.ErrTerminal, "", "The deployment did not complete within %s", timeout)

		if deployment.LastError != "" {
			timeoutErr = domain.NewErrorf(domain.ErrTerminal, "", "The deployment did not complete within %s, the step %q last reported: %s", timeout, deployment.State, deployment.LastError)
		}

		return false, s.failDeployment(ctx, name, timeoutErr.
			WithHintf("Check the server and the BMC, then start the deployment again.").
			WithDetail("server", name).
			WithDetail("timeout", timeout.String()))
	}

	if !ok {
		return false, s.failDeployment(ctx, name, domain.NewErrorf(domain.ErrTerminal, "", "The deployment is in the state %q, which Operations Center does not know how to continue from", deployment.State).
			WithHintf("Start the deployment again.").
			WithDetail("server", name).
			WithDetail("deployment_state", string(deployment.State)))
	}

	switch definition.kind {
	case deploymentStateKindAction:
		return s.deploymentAction(ctx, log, *server, definition)

	case deploymentStateKindWait:
		return s.deploymentWait(ctx, log, *server, definition)

	default:
		//domain-errors:internal Programmer error, the state table declares no kind the dispatcher drives.
		return false, s.failDeployment(ctx, name, fmt.Errorf("Deployment state %q is neither an action nor a wait", deployment.State))
	}
}

func (s *serverService) deploymentAction(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (bool, error) {
	deployment := server.StatusInternal.Deployment
	now := s.now()

	// Gate a retry on the backoff, so a BMC, that is rejecting requests, is not
	// hammered.
	if deployment.Retries > 0 && now.Before(deployment.LastAttemptAt.Add(deploymentBackoff(deployment.Retries))) {
		return false, nil
	}

	// Record the attempt of a retry before performing it, so the backoff above
	// measures from it. The first attempt of a state is not recorded, since
	// nothing reads it and a failure stamps it anyway. A crash in between leaves
	// the deployment in the trigger state, so the action is simply re-issued,
	// which every action tolerates: the BMC adapter establishes the precondition
	// of an operation before issuing it.
	if deployment.Retries > 0 {
		err := s.updateDeployment(ctx, server.Name, func(deployment *provisioning.ServerDeployment) {
			deployment.LastAttemptAt = now
		})
		if err != nil {
			return false, err
		}
	}

	// Record, that the action is about to be performed, before it is, so a
	// re-issued attempt knows about the side effect of the one before it, which
	// the BMC does not report anymore.
	if definition.prepare != nil {
		err := s.updateDeployment(ctx, server.Name, definition.prepare)
		if err != nil {
			return false, err
		}
	}

	log.InfoContext(ctx, "Deployment action triggered", slog.Int("retries", deployment.Retries))

	mutate, err := s.runBoundedDeploymentAction(ctx, log, server, definition)
	if err != nil {
		return false, s.recordDeploymentFailure(ctx, log, server.Name, definition, err)
	}

	return true, s.advanceDeployment(ctx, server.Name, definition.next, func(deployment *provisioning.ServerDeployment) {
		if mutate != nil {
			mutate(deployment)
		}

		// A power off is what a request, that the BMC turns down for the server
		// not being settled, sends the deployment back to.
		if definition.powerOff {
			deployment.LastPowerOffState = server.StatusInternal.Deployment.State
			deployment.PoweredOffSince = time.Time{}
		}
	})
}

func (s *serverService) deploymentWait(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (bool, error) {
	deployment := server.StatusInternal.Deployment
	now := s.now()

	outcome, mutate, err := s.checkBoundedDeploymentWait(ctx, log, server, definition)
	if err != nil {
		fatal, ok := errors.AsType[deploymentFatalError](err)
		if ok {
			return false, s.failDeployment(ctx, server.Name, fatal)
		}

		_, ok = errors.AsType[deploymentRetryFromError](err)
		if ok {
			return false, s.recordDeploymentFailure(ctx, log, server.Name, definition, err)
		}

		// Failing to observe the condition is not failing the step, it is simply
		// repeated on the next tick until the state times out.
		log.WarnContext(ctx, "Failed to evaluate the deployment wait condition", logger.Err(err))

		outcome = deploymentWaitPending
		mutate = nil

		if deployment.LastError != domain.UserMessage(err) {
			mutate = func(deployment *provisioning.ServerDeployment) {
				deployment.LastError = domain.UserMessage(err)
			}
		}
	}

	switch outcome {
	case deploymentWaitMet:
		return true, s.advanceDeployment(ctx, server.Name, definition.next, func(deployment *provisioning.ServerDeployment) {
			if mutate != nil {
				mutate(deployment)
			}

			delete(deployment.WaitRetries, server.StatusInternal.Deployment.State)
		})

	case deploymentWaitRevert:
		return s.revertDeployment(ctx, log, server, definition, mutate)
	}

	if now.Sub(deployment.StateEnteredAt) <= definition.timeout {
		if mutate == nil {
			return false, nil
		}

		return false, s.updateDeployment(ctx, server.Name, mutate)
	}

	timeoutErr := domain.NewErrorf(domain.ErrTerminal, "", "The deployment step %q did not complete within %s", deployment.State, definition.timeout)

	if err != nil {
		timeoutErr = domain.NewErrorf(domain.ErrTerminal, "", "The deployment step %q did not complete within %s: %s", deployment.State, definition.timeout, domain.UserMessage(err)).
			WithCause(err)
	}

	timeoutErr = timeoutErr.
		WithHintf("Check the server and the BMC, then start the deployment again.").
		WithDetail("server", server.Name).
		WithDetail("deployment_state", string(deployment.State)).
		WithDetail("timeout", definition.timeout.String())

	if definition.fallback == "" {
		return false, s.failDeployment(ctx, server.Name, timeoutErr)
	}

	if deployment.WaitRetries[deployment.State]+1 > definition.retries {
		return false, s.failDeployment(ctx, server.Name, timeoutErr)
	}

	log.WarnContext(ctx, "Deployment wait timed out, falling back to the trigger", logger.Err(timeoutErr), slog.String("fallback", definition.fallback.String()))

	return true, s.updateDeployment(ctx, server.Name, func(deployment *provisioning.ServerDeployment) {
		// The retries gate the re-issued trigger on the backoff, while the
		// wait retries hold the budget, since the trigger succeeding resets the
		// retries.
		deployment.Retries++
		spendDeploymentWaitRetry(deployment)
		deployment.LastError = domain.UserMessage(timeoutErr)
		deployment.FallBackTo(now, definition.fallback)
	})
}

func spendDeploymentWaitRetry(deployment *provisioning.ServerDeployment) {
	if deployment.WaitRetries == nil {
		deployment.WaitRetries = map[api.ServerDeploymentState]int{}
	}

	deployment.WaitRetries[deployment.State]++
}

func (s *serverService) revertDeployment(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition, mutate func(*provisioning.ServerDeployment)) (bool, error) {
	deployment := server.StatusInternal.Deployment

	if definition.revert == "" {
		//domain-errors:internal Programmer error, the state table and the wait disagree.
		return false, s.failDeployment(ctx, server.Name, fmt.Errorf("Deployment state %q has nothing to revert to", deployment.State))
	}

	reverts := deployment.WaitRetries[deployment.State]
	if reverts+1 > definition.retries {
		return false, s.failDeployment(ctx, server.Name, domain.NewErrorf(domain.ErrTerminal, "", "The deployment step %q failed after going back %d times, since %s", deployment.State, reverts, definition.revertReason).
			WithHintf("Check the server and the BMC, then start the deployment again.").
			WithDetail("server", server.Name).
			WithDetail("deployment_state", string(deployment.State)))
	}

	revertErr := domain.NewErrorf(domain.ErrTerminal, "", "The deployment step %q was reverted, since %s", deployment.State, definition.revertReason).
		WithHintf("Check the server and the BMC, then start the deployment again.").
		WithDetail("server", server.Name).
		WithDetail("deployment_state", string(deployment.State))

	log.WarnContext(ctx, "Deployment wait reverted", slog.String("reason", definition.revertReason), slog.String("revert", definition.revert.String()), slog.Int("reverts", reverts+1))

	return true, s.updateDeployment(ctx, server.Name, func(deployment *provisioning.ServerDeployment) {
		if mutate != nil {
			mutate(deployment)
		}

		spendDeploymentWaitRetry(deployment)
		deployment.LastError = domain.UserMessage(revertErr)
		deployment.FallBackTo(s.now(), definition.revert)
	})
}

// deploymentForcePowerOff cuts the power instead of asking the server to shut
// down gracefully, since an ACPI request might get ignored depending on the
// stage the server is in.
const deploymentForcePowerOff = true

// runBoundedDeploymentAction performs the operation of a trigger state with a
// deadline of its own, so a BMC, that accepts the connection and then stops
// answering, ends the attempt instead of parking the control loop. Only the
// operation is bounded, never what the caller records about it.
func (s *serverService) runBoundedDeploymentAction(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	if definition.action == nil {
		//domain-errors:internal Programmer error, the state table and the state disagree.
		return nil, fmt.Errorf("Deployment state %q is not an action", server.StatusInternal.Deployment.State)
	}

	callCtx, cancel := s.deploymentStepContext(ctx, server, definition.callTimeoutOrDefault())
	defer cancel()

	return definition.action(s, callCtx, log, server, definition)
}

// checkBoundedDeploymentWait evaluates the condition of a wait state with the
// same deadline the trigger states get.
func (s *serverService) checkBoundedDeploymentWait(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	if definition.wait == nil {
		//domain-errors:internal Programmer error, the state table and the state disagree.
		return deploymentWaitPending, nil, deploymentFatalError{err: fmt.Errorf("Deployment state %q is not a wait", server.StatusInternal.Deployment.State)}
	}

	callCtx, cancel := s.deploymentStepContext(ctx, server, definition.callTimeoutOrDefault())
	defer cancel()

	return definition.wait(s, callCtx, log, server, definition)
}

func (s *serverService) refreshDeploymentBMCData(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	return nil, s.resyncBMCData(ctx, server)
}

func (s *serverService) powerOffDeploymentServer(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	_, err := s.bmcServerPowerOffByName(ctx, server.Name, deploymentForcePowerOff, false)

	return nil, err
}

func (s *serverService) powerOnDeploymentServer(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	_, err := s.bmcServerPowerOnByName(ctx, server.Name, false, false)

	return nil, err
}

func (s *serverService) applyDeploymentBIOSAttributes(ctx context.Context, _ *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	taskMonitor, err := s.applyBIOSAttributesByName(ctx, server.Name, deploymentBIOSAttributes(definition, server.StatusInternal.Deployment), false)
	if err != nil {
		return nil, err
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.BIOSTaskMonitor = ""
		if taskMonitor != nil {
			deployment.BIOSTaskMonitor = taskMonitor.URI
		}
	}, nil
}

func (s *serverService) enrollDeploymentSecureBootCertificates(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment
	attempted := deployment.SecureBootAttempted

	enrolled, err := s.applySecureBootCertificatesByName(ctx, server.Name, deployment.SecureBoot)
	if err != nil {
		return nil, err
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.SecureBootPending = enrolled || attempted
	}, nil
}

func (s *serverService) resetDeploymentSecureBootKeys(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	reset, taskMonitor, err := s.resetSecureBootKeysByName(ctx, server.Name)
	if err != nil {
		return nil, err
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.SecureBootResetPending = reset
		deployment.SecureBootResetTaskMonitor = ""

		if taskMonitor != nil {
			deployment.SecureBootResetTaskMonitor = taskMonitor.URI
		}
	}, nil
}

// clearDeploymentMedia detaches every media, that is inserted, so the
// installation media is attached to a server with nothing else in the way.
func (s *serverService) clearDeploymentMedia(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	return nil, s.detachDeploymentMedia(ctx, server, "")
}

func (s *serverService) ejectDeploymentMedia(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	_, err := s.bmcDetachMediaByName(ctx, server.Name, server.StatusInternal.Deployment.Request.VirtualMediaID, false)

	return nil, err
}

func (s *serverService) runDeploymentCleanup(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	return nil, s.cleanupDeploymentMedia(ctx, server)
}

func (s *serverService) runDeploymentCancel(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	err := s.cleanupDeploymentMedia(ctx, server)
	if err != nil {
		return nil, err
	}

	_, err = s.bmcServerPowerOffByName(ctx, server.Name, deploymentForcePowerOff, false)

	return nil, err
}

func (s *serverService) attachDeploymentMedia(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment
	request := deployment.Request

	deploymentID := deployment.ImageDeploymentID
	if deploymentID == "" {
		deploymentID = provisioning.NewSeedImageDeploymentID()
	}

	if s.seedImageProgress != nil {
		s.seedImageProgress.Reset(ctx, deploymentID)
	}

	attached, err := s.bmcAttachMediaByName(ctx, server.Name, api.ServerBMCAttachMedia{
		TokenUUID:      request.TokenUUID.String(),
		Seed:           request.Seed,
		Type:           request.ImageType.String(),
		Architecture:   request.Architecture.String(),
		Channel:        request.Channel,
		VirtualMediaID: request.VirtualMediaID,
		SetBootDevice:  true,
	}, deploymentID, false)
	if err != nil {
		return nil, err
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.MediaURL = attached.imageURL
		deployment.ImageDeploymentID = deploymentID
		deployment.MediaBytesRead = -1
	}, nil
}

// attachDeploymentSecureBootMedia generates the secure boot enrollment media,
// attaches it and registers it as the boot device for the next boot.
func (s *serverService) attachDeploymentSecureBootMedia(ctx context.Context, log *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	attached, err := s.bmcAttachSecureBootMediaByName(ctx, log, server, deployment.Request.ImageType, deployment.Request.Architecture, deployment.SecureBoot, deployment.SecureBootCertificates, deployment.Request.VirtualMediaID)
	if err != nil {
		return nil, err
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.SecureBootMediaURL = attached.imageURL
		deployment.SecureBootMediaID = attached.fingerprintID
		deployment.SecureBootEnrollSnapshot = provisioning.ServerDeploymentBMCSnapshot{}
	}, nil
}

// enableDeploymentSecureBoot switches secure boot on, once the certificates are
// enrolled.
//
// It is done here rather than in the BIOS passes, because a server in the secure
// boot setup mode with no certificates enrolled has nothing to enforce and
// refuses to have secure boot switched on. The setting takes effect on the next
// boot, which is the one the deployment performs right after to let the firmware
// pick the certificates up.
func (s *serverService) enableDeploymentSecureBoot(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return nil, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	enabled, err := client.EnableSecureBoot(ctx, server)
	if err != nil {
		return nil, fmt.Errorf("Failed to enable secure boot of server %q via BMC: %w", server.Name, err)
	}

	if !enabled {
		return nil, nil
	}

	return func(deployment *provisioning.ServerDeployment) {
		// The server has to boot for the firmware to pick the setting up, which
		// is what the states after this one do anyway.
		deployment.SecureBootPending = true
	}, nil
}

// cleanupDeploymentMedia drops the read progress recorded for the installation
// media of this deployment and ejects it.
func (s *serverService) cleanupDeploymentMedia(ctx context.Context, server provisioning.Server) error {
	deployment := server.StatusInternal.Deployment

	if s.seedImageProgress != nil && deployment.ImageDeploymentID != "" {
		s.seedImageProgress.Reset(ctx, deployment.ImageDeploymentID)
	}

	return s.detachDeploymentMedia(ctx, server, deployment.Request.VirtualMediaID)
}

// detachDeploymentMedia ejects the media of every virtual media device, that
// reports something inserted, and of alsoDetach, if it is set.
func (s *serverService) detachDeploymentMedia(ctx context.Context, server provisioning.Server, alsoDetach string) error {
	var ids []string

	current, dataErr := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartVirtualMedia})
	if dataErr == nil {
		ids = make([]string, 0, len(current.BMCData.VirtualMedia)+1)

		for _, id := range slices.Sorted(maps.Keys(current.BMCData.VirtualMedia)) {
			if !current.BMCData.VirtualMedia[id].Inserted {
				continue
			}

			ids = append(ids, id)
		}
	}

	if alsoDetach != "" && !slices.Contains(ids, alsoDetach) {
		ids = append(ids, alsoDetach)
	}

	errs := []error{dataErr}

	for _, id := range ids {
		_, err := s.bmcDetachMediaByName(ctx, server.Name, id, false)
		if err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func deploymentBIOSAttributes(definition deploymentStateDefinition, deployment *provisioning.ServerDeployment) map[string]any {
	if definition.biosPass == deploymentBIOSPassDeferred {
		return deployment.BIOSDeferredAttributes
	}

	return deployment.BIOSAttributes
}

// deploymentEnrollsSecureBootCertificates reports, whether the deployment still
// enrolls the secure boot certificates, either through the BMC or from an
// enrollment media.
func deploymentEnrollsSecureBootCertificates(deployment *provisioning.ServerDeployment) bool {
	return deployment.Request.SecureBootEnrollmentMedia || !deployment.Request.SkipSecureBootCertificates
}

// deploymentBIOSSecureBootDeferred reports, whether the verification of the
// mismatching BIOS attributes has to wait for the secure boot certificates.
//
// Only a server, that is in the secure boot setup mode and has its certificates
// enrolled by this deployment, gets the reprieve: everywhere else an attribute,
// that does not hold, is an attribute the firmware is never going to accept.
func (s *serverService) deploymentBIOSSecureBootDeferred(ctx context.Context, server provisioning.Server, mismatchedNames []string) (bool, error) {
	deployment := server.StatusInternal.Deployment

	if len(mismatchedNames) == 0 || !deploymentEnrollsSecureBootCertificates(deployment) {
		return false, nil
	}

	current, err := s.deploymentBMCData(ctx, server, isDeploymentInSecureBootSetupMode.requires)
	if err != nil {
		return false, err
	}

	return isDeploymentInSecureBootSetupMode.met(deployment, current.BMCData), nil
}

// verifyDeploymentBIOSSecureBootAttributes verifies the BIOS attributes, whose
// verification has been put off until the secure boot certificates are enrolled.
func (s *serverService) verifyDeploymentBIOSSecureBootAttributes(ctx context.Context, server provisioning.Server) error {
	deployment := server.StatusInternal.Deployment

	if len(deployment.BIOSSecureBootPendingAttributes) == 0 {
		return nil
	}

	current, err := s.deploymentBIOSAttributesByName(ctx, server)
	if err != nil {
		return err
	}

	applied := maps.Clone(deployment.BIOSAttributes)
	maps.Copy(applied, deployment.BIOSDeferredAttributes)

	var mismatches []string

	for _, name := range deployment.BIOSSecureBootPendingAttributes {
		want, ok := applied[name]
		if !ok {
			continue
		}

		biosAttribute, ok := current[name]
		if !ok {
			continue
		}

		if !biosAttributeMatches(biosAttribute, want) {
			mismatches = append(mismatches, fmt.Sprintf("%q is %q instead of %q", name, fmt.Sprint(biosAttribute.CurrentValue), fmt.Sprint(want)))
		}
	}

	if len(mismatches) == 0 {
		return nil
	}

	return deploymentFatalError{
		err: domain.NewErrorf(domain.ErrOperationNotPermitted, "",
			"BIOS attributes of server %q have not been applied, not even after the secure boot certificates were enrolled, so the firmware does not accept them: %s",
			server.Name, strings.Join(mismatches, ", "),
		).
			WithDetail("server", server.Name),
	}
}

func biosAttributeMatches(biosAttribute api.BIOSAttribute, want any) bool {
	return strings.EqualFold(strings.TrimSpace(fmt.Sprint(want)), strings.TrimSpace(fmt.Sprint(biosAttribute.CurrentValue)))
}

func (s *serverService) deploymentBIOSAttributesByName(ctx context.Context, server provisioning.Server) (map[string]api.BIOSAttribute, error) {
	biosAttributes, err := s.BMCBIOSAttributesByName(ctx, server.Name)
	if err != nil {
		return nil, err
	}

	current := make(map[string]api.BIOSAttribute, len(biosAttributes))
	for _, biosAttribute := range biosAttributes {
		current[biosAttribute.Name] = biosAttribute
	}

	return current, nil
}

// checkDeploymentBIOSAttributes records for both BIOS passes, whether they still
// have anything to apply, so an already correctly configured server is not power
// cycled for nothing. The outcome recorded for the second pass is only a first
// estimate, which the verification of the first pass overwrites, if it runs.
func (s *serverService) checkDeploymentBIOSAttributes(ctx context.Context, log *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBIOSAttributesByName(ctx, server)
	if err != nil {
		return nil, err
	}

	pending := deploymentBIOSPassPending(current, deployment.BIOSAttributes)
	if !pending && len(deployment.BIOSAttributes) > 0 {
		log.InfoContext(ctx, "BIOS attributes are applied already, passing the first BIOS pass by")
	}

	deferredPending := deploymentBIOSPassPending(current, deployment.BIOSDeferredAttributes)
	if !pending && !deferredPending && len(deployment.BIOSDeferredAttributes) > 0 {
		log.InfoContext(ctx, "Deferred BIOS attributes are applied already, passing the second BIOS pass by")
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.BIOSPending = pending
		deployment.BIOSDeferredPending = deferredPending
	}, nil
}

// verifyDeploymentBIOSAttributes reads the BIOS attributes back and compares
// them to the set, the BIOS pass, that just ran, has applied. Attributes, that
// the BMC does not report at all, are skipped: not every attribute the firmware
// accepts is published back through the attribute registry.
func (s *serverService) verifyDeploymentBIOSAttributes(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBIOSAttributesByName(ctx, server)
	if err != nil {
		return nil, err
	}

	deferredPass := definition.biosPass == deploymentBIOSPassDeferred

	applied := deploymentBIOSAttributes(definition, deployment)

	var (
		mismatches      []string
		mismatchedNames []string
	)

	for _, name := range slices.Sorted(maps.Keys(applied)) {
		want := applied[name]

		biosAttribute, ok := current[name]
		if !ok {
			log.WarnContext(ctx, "BIOS attribute is not reported back by the BMC, skipping its verification", slog.String("attribute", name))
			continue
		}

		if !biosAttributeMatches(biosAttribute, want) {
			mismatches = append(mismatches, fmt.Sprintf("%q is %q instead of %q", name, fmt.Sprint(biosAttribute.CurrentValue), fmt.Sprint(want)))
			mismatchedNames = append(mismatchedNames, name)
		}
	}

	if len(mismatches) > 0 {
		// An attribute reflecting the secure boot state can not hold while the
		// server is in the secure boot setup mode. Retrying the pass would only
		// power cycle the server until the deployment gives up, so the
		// verification is put off until the enrollment has given the attribute a
		// chance to become true.
		deferred, err := s.deploymentBIOSSecureBootDeferred(ctx, server, mismatchedNames)
		if err != nil {
			return nil, err
		}

		if deferred {
			log.WarnContext(
				ctx, "BIOS attributes have not been applied, verifying them again once the secure boot certificates are enrolled",
				slog.String("attributes", strings.Join(mismatches, ", ")),
			)

			return func(deployment *provisioning.ServerDeployment) {
				deployment.BIOSSecureBootPendingAttributes = mismatchedNames
			}, nil
		}

		// A mismatch has to repeat the pass, that applied the attributes, power
		// cycle included: the firmware only picks the staged attributes up on the
		// next reset, so re-applying them without one changes nothing.
		return nil, deploymentRetryFromError{
			state: definition.retryFrom,
			err:   domain.NewRetryableErr(fmt.Errorf("BIOS attributes of server %q have not been applied: %s", server.Name, strings.Join(mismatches, ", "))),
		}
	}

	if deferredPass {
		return nil, nil
	}

	deferredPending := deploymentBIOSPassPending(current, deployment.BIOSDeferredAttributes)
	if !deferredPending && len(deployment.BIOSDeferredAttributes) > 0 {
		log.InfoContext(ctx, "Deferred BIOS attributes are applied already, passing the second BIOS pass by")
	}

	return func(deployment *provisioning.ServerDeployment) {
		deployment.BIOSDeferredPending = deferredPending
	}, nil
}

// deploymentBIOSPassPending reports, whether a BIOS pass still has anything to
// apply. An unreported attribute keeps the pass pending: not being able to tell
// has to run the pass, never skip it.
func deploymentBIOSPassPending(current map[string]api.BIOSAttribute, attributes map[string]any) bool {
	for name, want := range attributes {
		biosAttribute, ok := current[name]
		if !ok || !biosAttributeMatches(biosAttribute, want) {
			return true
		}
	}

	return false
}

// deploymentBMCCondition is a wait condition, that is nothing but a look at
// defined parts of the BMC data.
type deploymentBMCCondition struct {
	requires []api.BMCDataPart
	met      func(*provisioning.ServerDeployment, api.BMCData) bool
}

// deploymentBMCWait turns a condition over the BMC data of the server into a
// wait, so a state, whose condition is nothing but a look at the BMC, only has
// to name the condition.
func deploymentBMCWait(condition deploymentBMCCondition) deploymentWaitFunc {
	return func(s *serverService, ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
		current, err := s.deploymentBMCData(ctx, server, condition.requires)
		if err != nil {
			return deploymentWaitPending, nil, err
		}

		return deploymentWaitOutcomeOf(condition.met(server.StatusInternal.Deployment, current.BMCData)), nil, nil
	}
}

var deploymentPowerIsOff = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartSystem},
	met: func(_ *provisioning.ServerDeployment, data api.BMCData) bool {
		return data.ServerPowerState == bmcPowerStateOff
	},
}

// deploymentCancelSettled tells, whether the clean up of a cancelled deployment
// has come through.
var deploymentCancelSettled = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartSystem, api.BMCDataPartVirtualMedia},
	met: func(deployment *provisioning.ServerDeployment, data api.BMCData) bool {
		return deploymentPowerIsOff.met(deployment, data) && deploymentNoMediaInserted.met(deployment, data)
	},
}

// deploymentNoMediaInserted tells, whether no virtual media device of the BMC
// holds anything.
var deploymentNoMediaInserted = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
	met: func(_ *provisioning.ServerDeployment, data api.BMCData) bool {
		for _, media := range data.VirtualMedia {
			if media.Inserted {
				return false
			}
		}

		return true
	},
}

var deploymentMediaHoldsImage = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
	met: func(deployment *provisioning.ServerDeployment, data api.BMCData) bool {
		media, ok := data.VirtualMedia[deployment.Request.VirtualMediaID]

		return ok && media.Inserted && media.Image == deployment.MediaURL
	},
}

// deploymentMediaEjected tells, whether the device, the deployment attached its
// media to, has let go of it.
var deploymentMediaEjected = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
	met: func(deployment *provisioning.ServerDeployment, data api.BMCData) bool {
		media, ok := data.VirtualMedia[deployment.Request.VirtualMediaID]

		return !ok || !media.Inserted
	},
}

var isDeploymentSecureBootMediaHoldingImage = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartVirtualMedia},
	met: func(deployment *provisioning.ServerDeployment, data api.BMCData) bool {
		media, ok := data.VirtualMedia[deployment.Request.VirtualMediaID]

		return ok && media.Inserted && media.Image == deployment.SecureBootMediaURL
	},
}

var isDeploymentInSecureBootSetupMode = deploymentBMCCondition{
	requires: []api.BMCDataPart{api.BMCDataPartSystem},
	met: func(_ *provisioning.ServerDeployment, data api.BMCData) bool {
		return data.ServerSecureBootMode == string(schemas.SetupModeSecureBootModeType)
	},
}

// checkDeploymentPoweredOff tells, whether the server has settled at powered
// off. A single observation does not establish it: firmware, that resets the
// server on its own to pick up what has been staged for it, has the BMC report
// the power state off in the trough of that reset, and the server is back in
// its power on self test moments later, where it accepts neither a boot source
// override nor a modification of its UEFI key databases. A server, that is
// found powered on again, sends the deployment back to the power off.
func (s *serverService) checkDeploymentPoweredOff(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBMCData(ctx, server, deploymentPowerIsOff.requires)
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	now := s.now()

	if !deploymentPowerIsOff.met(deployment, current.BMCData) {
		// A server, that has not been seen powered off yet, is still carrying
		// out the power off.
		if deployment.PoweredOffSince.IsZero() {
			return deploymentWaitPending, nil, nil
		}

		log.WarnContext(ctx, "Server is powered on again after it had been reported powered off", slog.String("power_state", current.BMCData.ServerPowerState))

		return deploymentWaitRevert, nil, nil
	}

	if deployment.PoweredOffSince.IsZero() {
		return deploymentWaitPending, func(deployment *provisioning.ServerDeployment) {
			deployment.PoweredOffSince = now
		}, nil
	}

	return deploymentWaitOutcomeOf(now.Sub(deployment.PoweredOffSince) >= definition.powerOffSettleDelay), nil, nil
}

func (s *serverService) checkDeploymentMediaAttached(ctx context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartVirtualMedia})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	media, ok := current.BMCData.VirtualMedia[deployment.Request.VirtualMediaID]
	if ok && !deployment.ForceReboot && virtualMediaUploads(media) {
		return deploymentWaitPending, nil, deploymentFatalError{err: deploymentUploadedMediaError(server.Name, deployment.Request.VirtualMediaID)}
	}

	return deploymentWaitOutcomeOf(deploymentMediaHoldsImage.met(deployment, current.BMCData)), nil, nil
}

// checkDeploymentRebooted tells, whether the server has come back up after the
// first stage of the installation. A server, that stayed off, sends the
// deployment to power it on.
func (s *serverService) checkDeploymentRebooted(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	if serverHasRegistered(server) {
		return deploymentWaitMet, nil, nil
	}

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartSystem})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	if current.BMCData.ServerPowerState == bmcPowerStateOff {
		deployment := server.StatusInternal.Deployment

		// BMC data, that has not been collected since the state was entered,
		// predates the power on, that might have led here.
		if !current.BMCData.LastUpdated.After(deployment.StateEnteredAt) {
			return deploymentWaitPending, nil, nil
		}

		// A power on, that the BMC accepted, takes a while to show.
		if s.now().Sub(deployment.StateEnteredAt) < definition.settleDelay {
			return deploymentWaitPending, nil, nil
		}

		return deploymentWaitRevert, nil, nil
	}

	rebooted, observed := deploymentRebootObserved(s.now(), server.StatusInternal.Deployment, current.BMCData, definition.rebootWindow)
	if rebooted && !observed {
		log.InfoContext(ctx, "Reboot of the server could not be observed, falling back to the power state")
	}

	return deploymentWaitOutcomeOf(rebooted), nil, nil
}

// checkDeploymentBIOSApplied tells, whether the firmware has picked the staged
// BIOS attributes up.
func (s *serverService) checkDeploymentBIOSApplied(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return deploymentWaitPending, nil, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	var taskMonitor *provisioning.BMCTaskMonitor
	if deployment.BIOSTaskMonitor != "" {
		taskMonitor = &provisioning.BMCTaskMonitor{URI: deployment.BIOSTaskMonitor}
	}

	taskState, err := client.TaskState(ctx, server, taskMonitor)
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	switch taskState {
	case api.BMCTaskStateCompleted:
		return deploymentWaitMet, nil, nil

	case api.BMCTaskStateRunning:
		return deploymentWaitPending, nil, nil
	}

	// The BMC does not know the task monitor anymore, which happens once it has
	// been consumed or after a BMC reset. Fall through to the observable
	// condition: the server is up again and had time to run through its POST.
	if s.now().Sub(deployment.StateEnteredAt) < definition.settleDelay {
		return deploymentWaitPending, nil, nil
	}

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartSystem})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	if current.BMCData.ServerPowerState != bmcPowerStateOn {
		return deploymentWaitPending, nil, nil
	}

	log.InfoContext(ctx, "BMC does not know the BIOS task monitor anymore, falling back to the power state")

	return deploymentWaitMet, nil, nil
}

// checkDeploymentSecureBootReset tells, whether the BMC is done clearing the key
// databases, so the server is only powered on once the reset has taken effect.
func (s *serverService) checkDeploymentSecureBootReset(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return deploymentWaitPending, nil, fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	taskState, err := client.TaskState(ctx, server, &provisioning.BMCTaskMonitor{URI: deployment.SecureBootResetTaskMonitor})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	switch taskState {
	case api.BMCTaskStateCompleted:
		return deploymentWaitMet, nil, nil

	case api.BMCTaskStateRunning:
		return deploymentWaitPending, nil, nil
	}

	// The BMC does not know the task monitor anymore, which happens once it has
	// been consumed or after a BMC reset. Unlike the BIOS pass there is no
	// observable condition to fall back to, since the server stays powered off
	// until the next step, so give the BMC the time to settle and move on.
	if s.now().Sub(deployment.StateEnteredAt) < definition.settleDelay {
		return deploymentWaitPending, nil, nil
	}

	log.InfoContext(ctx, "BMC does not know the secure boot reset task monitor anymore, treating the reset as done")

	return deploymentWaitMet, nil, nil
}

// deploymentSettleSnapshot records the reboot relevant BMC properties, once the
// server is up and has reached a stable boot progress, so the power on, that
// starts a step, is not mistaken for the reboot, that ends it. It returns nil,
// as long as the server has not settled yet.
func deploymentSettleSnapshot(now time.Time, deployment *provisioning.ServerDeployment, current api.BMCData, settleDelay time.Duration, set func(*provisioning.ServerDeployment, provisioning.ServerDeploymentBMCSnapshot)) func(*provisioning.ServerDeployment) {
	if current.ServerPowerState != bmcPowerStateOn || now.Sub(deployment.StateEnteredAt) < settleDelay {
		return nil
	}

	snapshot := provisioning.NewServerDeploymentBMCSnapshot(now, current)

	return func(deployment *provisioning.ServerDeployment) {
		set(deployment, snapshot)
	}
}

// checkDeploymentSecureBootSettled tells, whether the firmware has picked the
// enrolled secure boot certificates up.
func (s *serverService) checkDeploymentSecureBootSettled(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartSystem})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	now := s.now()

	if deployment.SecureBootSnapshot.Taken.IsZero() {
		return deploymentWaitPending, deploymentSettleSnapshot(now, deployment, current.BMCData, definition.settleDelay, func(deployment *provisioning.ServerDeployment, snapshot provisioning.ServerDeploymentBMCSnapshot) {
			deployment.SecureBootSnapshot = snapshot
		}), nil
	}

	if deployment.SecureBootSnapshot.HasRebootedSince(current.BMCData) == api.BMCRebootStateRebooted {
		log.InfoContext(ctx, "Firmware has picked the enrolled secure boot certificates up, the BMC reports a reboot of the server")

		return deploymentWaitMet, nil, s.verifyDeploymentSecureBootSettled(ctx, server)
	}

	if now.Sub(deployment.StateEnteredAt) < definition.rebootWindow {
		return deploymentWaitPending, nil, nil
	}

	log.InfoContext(ctx, "Firmware did not reboot after the secure boot certificates were enrolled, continuing with the installation")

	return deploymentWaitMet, nil, s.verifyDeploymentSecureBootSettled(ctx, server)
}

// verifyDeploymentSecureBootSettled verifies, what the settle boot was performed
// for, before the installation is started on top of it.
func (s *serverService) verifyDeploymentSecureBootSettled(ctx context.Context, server provisioning.Server) error {
	err := s.verifyDeploymentSecureBootCertificates(ctx, server)
	if err != nil {
		return err
	}

	return s.verifyDeploymentBIOSSecureBootAttributes(ctx, server)
}

// verifyDeploymentSecureBootCertificates reads the key databases back, since a
// BMC accepting every request does not tell, that the certificates made it. A
// server, whose key databases differ, has them enrolled again from the power off
// on. Nothing is read back, where the BMC did not enroll the certificates.
func (s *serverService) verifyDeploymentSecureBootCertificates(ctx context.Context, server provisioning.Server) error {
	deployment := server.StatusInternal.Deployment

	if deployment.Request.SkipSecureBootCertificates || deployment.Request.SecureBootEnrollmentMedia {
		return nil
	}

	client, ok := s.bmcServerClients[server.BMCConfig.APIType]
	if !ok {
		//domain-errors:internal Programmer error, the BMC API type is not handled.
		return fmt.Errorf("Failed to get BMC server client for type %q", server.BMCConfig.APIType)
	}

	applied, err := client.SecureBootCertificatesApplied(ctx, server, deployment.SecureBoot)
	if err != nil {
		return fmt.Errorf("Failed to verify secure boot certificates of server %q via BMC: %w", server.Name, err)
	}

	if applied {
		return nil
	}

	return deploymentRetryFromError{
		state: api.ServerDeploymentStatePowerOffSecureBoot,
		err: domain.NewErrorf(domain.ErrOperationNotPermitted, "", "Secure boot key databases of server %q do not hold the expected certificates, even though the BMC accepted them", server.Name).
			WithHintf("Check the secure boot key databases of the server through the BMC.").
			WithDetail("server", server.Name),
	}
}

// checkDeploymentSecureBootEnrolled tells, whether the secure boot enrollment
// media has enrolled the certificates, which the server signals by leaving the
// secure boot setup mode.
func (s *serverService) checkDeploymentSecureBootEnrolled(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartSystem})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	if current.BMCData.ServerSecureBootMode != "" {
		if current.BMCData.ServerSecureBootMode == string(schemas.SetupModeSecureBootModeType) {
			return deploymentWaitPending, nil, nil
		}

		log.InfoContext(ctx, "Secure boot certificates enrolled, the server has left the setup mode", slog.String("secure_boot_mode", current.BMCData.ServerSecureBootMode))

		return deploymentWaitMet, nil, nil
	}

	now := s.now()

	if deployment.SecureBootEnrollSnapshot.Taken.IsZero() {
		return deploymentWaitPending, deploymentSettleSnapshot(now, deployment, current.BMCData, definition.settleDelay, func(deployment *provisioning.ServerDeployment, snapshot provisioning.ServerDeploymentBMCSnapshot) {
			deployment.SecureBootEnrollSnapshot = snapshot
		}), nil
	}

	if deployment.SecureBootEnrollSnapshot.HasRebootedSince(current.BMCData) != api.BMCRebootStateRebooted {
		return deploymentWaitPending, nil, nil
	}

	log.WarnContext(ctx, "BMC does not report the secure boot mode, assuming the enrollment media has enrolled the certificates, since the BMC reports a reboot of the server")

	return deploymentWaitMet, nil, nil
}

// checkDeploymentInstalled tells, whether the first stage of the IncusOS
// installation is done, from the strongest signal available.
func (s *serverService) checkDeploymentInstalled(ctx context.Context, log *slog.Logger, server provisioning.Server, definition deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	deployment := server.StatusInternal.Deployment

	// 1. The server registered itself, so it rebooted and finished on its own.
	if serverHasRegistered(server) {
		log.InfoContext(ctx, "Installation completed, the server has registered itself")

		return deploymentWaitMet, nil, nil
	}

	current, err := s.deploymentBMCData(ctx, server, []api.BMCDataPart{api.BMCDataPartSystem})
	if err != nil {
		return deploymentWaitPending, nil, err
	}

	now := s.now()

	if deployment.InstallSnapshot.Taken.IsZero() {
		return deploymentWaitPending, deploymentSettleSnapshot(now, deployment, current.BMCData, definition.settleDelay, func(deployment *provisioning.ServerDeployment, snapshot provisioning.ServerDeploymentBMCSnapshot) {
			deployment.InstallSnapshot = snapshot
		}), nil
	}

	// The read progress of the installation media is what tells the installation
	// apart from the server merely booting, so both remaining signals consult it.
	progress, progressKnown := s.deploymentMediaProgress(ctx, *current)

	bytesRead := int64(-1)
	if progressKnown {
		bytesRead = progress.BytesCovered
	}

	// The installer having been running is what tells the reboot at the end of
	// the first stage apart from the one the firmware performs to pick up, what
	// has been staged for it, since the latter comes within the POST cycles of
	// the very boot, that is supposed to start the installer.
	osObserved := deployment.InstallOSObserved || deploymentInstallOSObserved(deployment, current.BMCData)

	bootProgressState := current.BMCData.ServerBootProgress.LastState

	var mutate func(*provisioning.ServerDeployment)
	if bytesRead != deployment.MediaBytesRead || osObserved != deployment.InstallOSObserved || bootProgressState != deployment.InstallBootProgressState {
		mutate = func(deployment *provisioning.ServerDeployment) {
			deployment.MediaBytesRead = bytesRead
			deployment.InstallOSObserved = osObserved
			deployment.InstallBootProgressState = bootProgressState
		}
	}

	// 2. The BMC reports, that the server has rebooted since.
	rebootState := deployment.InstallSnapshot.HasRebootedSince(current.BMCData)
	if rebootState == api.BMCRebootStateRebooted {
		// The firmware reboots the server on its own, once it has applied the
		// staged BIOS attributes or picked the enrolled secure boot certificates
		// up, both of which happen on the very boot, that is supposed to start
		// the installer, before it ever gets to run. Such a reboot re-anchors the
		// detection instead of ending the wait.
		if !deploymentInstallRebootTellsTheInstallation(now, deployment, osObserved, definition.install) {
			log.InfoContext(
				ctx, "Server rebooted before the installation could have completed, waiting for the installation",
				slog.Bool("media_progress_known", progressKnown),
				slog.Int64("bytes_covered", progress.BytesCovered),
				slog.Int64("bytes_served", progress.BytesServed),
				slog.Int64("bytes_required", deploymentMediaBytesRequired(progress.Size, definition.install.mediaMinBytesRead)),
				slog.String("boot_progress_before_reboot", deployment.InstallBootProgressState),
				slog.Duration("installing_for", now.Sub(deployment.StateEnteredAt)),
			)

			snapshot := provisioning.NewServerDeploymentBMCSnapshot(now, current.BMCData)

			return deploymentWaitPending, func(deployment *provisioning.ServerDeployment) {
				if mutate != nil {
					mutate(deployment)
				}

				deployment.InstallSnapshot = snapshot
			}, nil
		}

		log.InfoContext(
			ctx, "Installation completed, the BMC reports a reboot of the server",
			slog.Bool("os_observed", osObserved),
			slog.Bool("media_read_out", progressKnown && deploymentMediaReadOut(progress, definition.install.mediaMinBytesRead)),
			slog.Int64("bytes_covered", progress.BytesCovered),
			slog.Duration("installing_for", now.Sub(deployment.StateEnteredAt)),
		)

		return deploymentWaitMet, mutate, nil
	}

	// 3. The BMC has read enough of the installation media and stopped reading.
	//    Only a deployment, whose server does not reboot on its own, is told by
	//    the read progress: a BMC, that caches the media instead of handing every
	//    read through to the installer, reads it out while the server boots and
	//    then goes quiet, which is indistinguishable from an installation, that
	//    has been read out and is done.
	if !deployment.ForceReboot && deploymentInstallCouldBeDone(now, deployment, definition.install.minDuration) && progressKnown && deploymentMediaReadOut(progress, definition.install.mediaMinBytesRead) && deploymentMediaIdle(now, progress, definition.install.mediaIdlePeriod) {
		log.InfoContext(ctx, "Installation completed, the installation media has been read and is idle", slog.Int64("bytes_covered", progress.BytesCovered))

		return deploymentWaitMet, mutate, nil
	}

	return deploymentWaitPending, mutate, nil
}

// deploymentMediaProgress returns the read progress recorded for the
// installation media of the deployment and reports, whether it can be relied on
// at all. A daemon restart loses the in memory progress and a BMC, that uploads
// the media instead of streaming it, reads it before the server even boots.
// Both are reported as "cannot tell", so the caller falls back to the other
// signals instead of waiting for a progress, that will never come.
func (s *serverService) deploymentMediaProgress(ctx context.Context, server provisioning.Server) (provisioning.SeedImageProgress, bool) {
	deployment := server.StatusInternal.Deployment

	if s.seedImageProgress == nil || deployment.ImageDeploymentID == "" {
		return provisioning.SeedImageProgress{}, false
	}

	// A BMC, that did not report its virtual media devices, leaves open, whether
	// it uploads the media rather than streaming it.
	if len(server.BMCData.Missing(api.BMCDataPartVirtualMedia)) > 0 {
		return provisioning.SeedImageProgress{}, false
	}

	media, ok := server.BMCData.VirtualMedia[deployment.Request.VirtualMediaID]
	if ok && virtualMediaUploads(media) {
		return provisioning.SeedImageProgress{}, false
	}

	progress, ok := s.seedImageProgress.Get(ctx, deployment.ImageDeploymentID)
	if !ok {
		slog.DebugContext(
			ctx, "The BMC has not read anything of the installation media yet",
			slog.String("name", server.Name),
			slog.String("deployment_id", deployment.ImageDeploymentID),
		)

		return provisioning.SeedImageProgress{}, false
	}

	return progress, true
}

// deploymentInstallCouldBeDone reports, whether the first stage of the
// installation can be done at all. A firmware, that still has something to pick
// up, reboots within the first POST cycles and keeps the media quiet meanwhile,
// while the installation itself takes considerably longer.
func deploymentInstallCouldBeDone(now time.Time, deployment *provisioning.ServerDeployment, minDuration time.Duration) bool {
	return now.Sub(deployment.StateEnteredAt) >= minDuration
}

// deploymentInstallRebootTellsTheInstallation reports, whether a reboot the BMC
// observed can be taken as the end of the first stage of the installation.
func deploymentInstallRebootTellsTheInstallation(now time.Time, deployment *provisioning.ServerDeployment, osObserved bool, thresholds deploymentInstallThresholds) bool {
	if osObserved {
		return true
	}

	// A boot, the BMC last reported short of the hand over to the operating
	// system, never ran the installer, however long it took.
	if api.BMCBootProgressBeforeOS(deployment.InstallBootProgressState) {
		return false
	}

	return now.Sub(deployment.StateEnteredAt) >= thresholds.rebootFallbackDelay
}

// deploymentInstallOSObserved reports, whether the BMC has the server past the
// hand over to the operating system, which the installer, and only a boot, that
// got as far as starting it, reaches. A state, that was already reported when
// the install wait was anchored, belongs to an earlier boot and says nothing
// about this one.
func deploymentInstallOSObserved(deployment *provisioning.ServerDeployment, current api.BMCData) bool {
	progress := current.ServerBootProgress

	if !api.BMCBootProgressHandedOverToOS(progress.LastState) {
		return false
	}

	return !progress.LastStateTime.Before(deployment.InstallSnapshot.Taken)
}

// deploymentMediaReadOut reports, whether enough of the installation media has
// been read to tell the installer apart from the server merely booting. It
// counts the distinct bytes served, since a BMC re-requesting ranges it has
// fetched before must not be mistaken for the installer streaming the image.
func deploymentMediaReadOut(progress provisioning.SeedImageProgress, minBytesRead int64) bool {
	return progress.BytesCovered >= deploymentMediaBytesRequired(progress.Size, minBytesRead)
}

func deploymentMediaIdle(now time.Time, progress provisioning.SeedImageProgress, idlePeriod time.Duration) bool {
	return progress.IdleFor(now) >= idlePeriod
}

// deploymentMediaBytesRequired returns how much of the installation media has to
// have been read, before the installation counts as under way. It is capped at
// the size of the image, so a smaller media is not excluded from the signal.
func deploymentMediaBytesRequired(size int64, minBytesRead int64) int64 {
	if size > 0 && size < minBytesRead {
		return size
	}

	return minBytesRead
}

// deploymentBMCData returns the server with its BMC data refreshed, unless it is
// fresh enough already, and provided the BMC answered for every part the caller
// reads.
func (s *serverService) deploymentBMCData(ctx context.Context, server provisioning.Server, requires []api.BMCDataPart) (*provisioning.Server, error) {
	current := &server

	if current.BMCData.LastUpdated.IsZero() || s.now().Sub(current.BMCData.LastUpdated) >= config.ServerDeploymentControlLoopInterval {
		err := s.resyncBMCData(ctx, server)
		if err != nil {
			return nil, err
		}

		current, err = s.repo.GetByName(ctx, server.Name)
		if err != nil {
			return nil, err
		}
	}

	missing := current.BMCData.Missing(requires...)
	if len(missing) > 0 {
		return nil, domain.NewRetryableErr(fmt.Errorf(
			"The BMC of server %q did not report %s",
			server.Name, current.BMCData.DescribeMissing(missing...),
		))
	}

	return current, nil
}

// deploymentRebootObserved reports, whether the server can be taken to have
// rebooted after the first stage of the installation, and whether the reboot has
// actually been observed rather than merely assumed. The reboot is measured
// against the snapshot taken for the install wait, so a reboot, that already
// ended that wait, is recognized right away. A BMC, that reports none of the
// properties the detection needs, can never answer the question, so the
// observation window bounds the wait instead of failing the deployment.
func deploymentRebootObserved(now time.Time, deployment *provisioning.ServerDeployment, current api.BMCData, rebootWindow time.Duration) (rebooted bool, observed bool) {
	if deployment.InstallSnapshot.Taken.IsZero() {
		return true, false
	}

	if deployment.InstallSnapshot.HasRebootedSince(current) == api.BMCRebootStateRebooted {
		return true, true
	}

	if now.Sub(deployment.StateEnteredAt) < rebootWindow {
		return false, false
	}

	return true, false
}

// checkDeploymentRegistered tells, whether the server has registered itself with
// Operations Center after the installation.
func (*serverService) checkDeploymentRegistered(_ context.Context, _ *slog.Logger, server provisioning.Server, _ deploymentStateDefinition) (deploymentWaitOutcome, func(*provisioning.ServerDeployment), error) {
	return deploymentWaitOutcomeOf(serverHasRegistered(server)), nil, nil
}

func serverHasRegistered(server provisioning.Server) bool {
	switch server.Status {
	case api.ServerStatusPending, api.ServerStatusReady:
		return true
	}

	return false
}

// advanceDeployment applies, what the completed step produced, and enters the
// state it leads to, passing by the states with nothing left to do.
func (s *serverService) advanceDeployment(ctx context.Context, name string, next api.ServerDeploymentState, mutate func(*provisioning.ServerDeployment)) error {
	return s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
		if mutate != nil {
			mutate(deployment)
		}

		deployment.EnterState(s.now(), deploymentNextState(deployment, next))
	})
}

// recordDeploymentFailure accounts for a failed step, either by scheduling
// another attempt or by failing the deployment.
func (s *serverService) recordDeploymentFailure(ctx context.Context, log *slog.Logger, name string, definition deploymentStateDefinition, stepErr error) error {
	server, err := s.repo.GetByName(ctx, name)
	if err != nil {
		return err
	}

	deployment := server.StatusInternal.Deployment
	if !deployment.IsActive() {
		return nil
	}

	// The next run starts the pending cancellation, so do not fail the
	// deployment. The cancel phase needs the retry limit below.
	if deployment.CancelRequested && !deploymentStates[deployment.State].cancelPhase {
		log.WarnContext(ctx, "Deployment step failed, the cancellation is pending", logger.Err(stepErr))

		return nil
	}

	// A BMC, that turned the request down because the server is not settled,
	// contradicts the power off, that the deployment took to have come through,
	// so the deployment goes back to it rather than issuing the request against
	// a server, that is running through its power on self test. Where no power
	// off has been performed yet, the request is simply issued again.
	if domain.IsNotSettledError(stepErr) {
		if deployment.LastPowerOffState != "" {
			stepErr = deploymentRetryFromError{state: deployment.LastPowerOffState, err: stepErr}
		} else {
			stepErr = domain.NewRetryableErr(stepErr)
		}
	}

	// A step, that routes the deployment back to an earlier state, gets its own
	// budget: the state it falls back to succeeds every time, so a shared retry
	// counter would be reset on every round and the two states would loop.
	retryFrom, ok := errors.AsType[deploymentRetryFromError](stepErr)
	if ok {
		_, known := deploymentStates[retryFrom.state]
		if !known {
			//domain-errors:internal Programmer error, the state table and the step disagree.
			return s.failDeployment(ctx, name, fmt.Errorf("Deployment state %q has no known state %q to go back to: %w", deployment.State, retryFrom.state, stepErr))
		}

		if deployment.FallbackAttempts+1 > definition.retries {
			return s.failDeployment(ctx, name, stepErr)
		}

		log.WarnContext(ctx, "Deployment step failed, going back to an earlier state", logger.Err(stepErr), slog.String("state", retryFrom.state.String()), slog.Int("attempts", deployment.FallbackAttempts+1))

		return s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
			deployment.FallbackAttempts++
			deployment.LastError = domain.UserMessage(stepErr)
			deployment.LastAttemptAt = s.now()
			deployment.FallBackTo(s.now(), retryFrom.state)
		})
	}

	if !domain.IsRetryableError(stepErr) || deployment.Retries+1 > definition.retries {
		return s.failDeployment(ctx, name, stepErr)
	}

	log.WarnContext(ctx, "Deployment step failed, scheduling another attempt", logger.Err(stepErr), slog.Int("retries", deployment.Retries+1))

	return s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
		deployment.Retries++
		deployment.LastError = domain.UserMessage(stepErr)
		deployment.LastAttemptAt = s.now()
	})
}

// failDeployment ends a deployment, recording the state it failed in and the
// error. Nothing is cleaned up on purpose, so an operator can look at the server
// through the BMC console.
func (s *serverService) failDeployment(ctx context.Context, name string, stepErr error) error {
	slog.ErrorContext(ctx, "Deployment failed", slog.String("name", name), logger.Err(stepErr))

	return s.updateDeployment(ctx, name, func(deployment *provisioning.ServerDeployment) {
		// The message is recorded twice on purpose: before the transition, so
		// the history entry of the failing state carries it, and after it, since
		// entering a state resets the error.
		deployment.LastError = domain.UserMessage(stepErr)
		deployment.FailedState = deployment.State
		deployment.EnterState(s.now(), api.ServerDeploymentStateFailed)
		deployment.LastError = domain.UserMessage(stepErr)
	})
}

// updateDeployment applies a change to the deployment of a server and keeps the
// server status in sync with it.
func (s *serverService) updateDeployment(ctx context.Context, name string, mutate func(*provisioning.ServerDeployment)) error {
	return transaction.Do(ctx, func(ctx context.Context) error {
		server, err := s.repo.GetByName(ctx, name)
		if err != nil {
			return err
		}

		if server.StatusInternal.Deployment == nil {
			return domain.NewErrorf(domain.ErrNotFound, "", "Server %q has no deployment", name).
				WithDetail("server", name)
		}

		mutate(server.StatusInternal.Deployment)

		s.applyDeploymentServerStatus(server)

		return s.repo.Update(ctx, *server)
	})
}

// applyDeploymentServerStatus reports the progress of the deployment through the
// server status and status detail, which is also how the control loop finds its
// work again. The status is only ever touched, while the server is in status
// deploying: once it has registered itself, it owns its status again.
func (s *serverService) applyDeploymentServerStatus(server *provisioning.Server) {
	deployment := server.StatusInternal.Deployment

	if server.Status != api.ServerStatusDeploying {
		return
	}

	definition := deploymentStates[deployment.State]

	status := definition.status
	if status == "" {
		status = api.ServerStatusDeploying
	}

	statusDetail := definition.detail

	if server.Status == status && server.StatusDetail == statusDetail {
		return
	}

	server.Status = status
	server.StatusDetail = statusDetail
	server.LastStatusUpdated = s.now()
}

const (
	bmcPowerStateOn                  = string(schemas.OnPowerState)
	bmcPowerStateOff                 = string(schemas.OffPowerState)
	virtualMediaTransferMethodUpload = string(schemas.UploadTransferMethod)
)

// virtualMediaTypesByImageType holds the virtual media types able to hold an
// image of a given type. It mirrors, what the BMC adapter derives from the
// extension of the media URL, so a device, that the attachment would reject, is
// not picked in the first place.
var virtualMediaTypesByImageType = map[api.ImageType][]string{
	api.ImageTypeISO: {string(schemas.CDVirtualMediaType), string(schemas.DVDVirtualMediaType)},
	api.ImageTypeRaw: {string(schemas.USBStickVirtualMediaType), string(schemas.FloppyVirtualMediaType)},
}

var virtualMediaServicePrecedence = []string{"system", "manager"}

// virtualMediaUploads reports, whether a virtual media device pulls the image in
// before the server boots, instead of streaming.
func virtualMediaUploads(media api.BMCVirtualMedia) bool {
	return strings.EqualFold(media.TransferMethod, virtualMediaTransferMethodUpload)
}

func deploymentUploadedMediaError(name string, virtualMediaID string) error {
	return domain.NewErrorf(domain.ErrOperationNotPermitted, "",
		`Virtual media device %q of server %q uploads the installation media instead of streaming it, so its read progress can not tell, when the installation is done`,
		virtualMediaID, name,
	).
		WithHintf(`Use a token seed, which sets "force_reboot", or a virtual media device, which streams.`).
		WithDetail("server", name).
		WithDetail("virtual_media", virtualMediaID)
}

// virtualMediaAdvertisesImageType reports, whether a virtual media device says
// itself, that it can hold an image of the given type.
func virtualMediaAdvertisesImageType(media api.BMCVirtualMedia, imageType api.ImageType) bool {
	wanted := virtualMediaTypesByImageType[imageType]

	return slices.ContainsFunc(media.MediaTypes, func(mediaType string) bool {
		return slices.Contains(wanted, mediaType)
	})
}

// virtualMediaSupportsImageType reports, whether a virtual media device can hold
// an image of the given type. A device, that advertises no media type at all,
// leaves the decision to the BMC.
func virtualMediaSupportsImageType(media api.BMCVirtualMedia, imageType api.ImageType) bool {
	if len(media.MediaTypes) == 0 || len(virtualMediaTypesByImageType[imageType]) == 0 {
		return true
	}

	return virtualMediaAdvertisesImageType(media, imageType)
}

// selectVirtualMediaID picks the virtual media device the installation media is
// attached to, preferring a device advertising support for the requested image
// type over one advertising nothing and, among equally suitable devices, one
// offered by the system over one offered by the manager.
//
// A deployment, that has only the read progress of the installation media to
// tell the installation by, needs a device, that streams it.
func selectVirtualMediaID(data api.BMCData, imageType api.ImageType, requireStreaming bool) (string, error) {
	if len(data.VirtualMedia) == 0 {
		return "", domain.NewErrorf(domain.ErrNotFound, "", "The BMC reports no virtual media device").
			WithHintf("The server cannot be deployed through a BMC without a virtual media device.")
	}

	ids := virtualMediaIDsByPreference(data)

	if requireStreaming {
		streaming := slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			return virtualMediaUploads(data.VirtualMedia[id])
		})

		id, ok := selectVirtualMediaIDFrom(data, streaming, imageType)
		if ok {
			return id, nil
		}
	}

	id, ok := selectVirtualMediaIDFrom(data, ids, imageType)
	if ok {
		return id, nil
	}

	return "", domain.NewErrorf(domain.ErrOperationNotPermitted, "",
		"No virtual media device of the BMC accepts a %q image, it reports %s",
		imageType, describeVirtualMediaTypes(data),
	).
		WithHintf("Deploy an image type one of the virtual media devices accepts.").
		WithDetail("image_type", string(imageType))
}

// selectVirtualMediaIDFrom picks the device holding an image of the given type
// out of ids, which the caller has already brought into the order of preference.
func selectVirtualMediaIDFrom(data api.BMCData, ids []string, imageType api.ImageType) (string, bool) {
	for _, id := range ids {
		if virtualMediaAdvertisesImageType(data.VirtualMedia[id], imageType) {
			return id, true
		}
	}

	// Nothing advertises the media type the image needs, so fall back to a
	// device, that does not say, what it takes.
	for _, id := range ids {
		if len(data.VirtualMedia[id].MediaTypes) == 0 {
			return id, true
		}
	}

	return "", false
}

// virtualMediaIDsByPreference returns the IDs of all virtual media devices, the
// ones offered by the system first, each service in a stable order.
func virtualMediaIDsByPreference(data api.BMCData) []string {
	ids := slices.Sorted(maps.Keys(data.VirtualMedia))

	slices.SortStableFunc(ids, func(a string, b string) int {
		return cmp.Compare(virtualMediaServiceRank(a), virtualMediaServiceRank(b))
	})

	return ids
}

// virtualMediaServiceRank ranks the service a virtual media ID names, an unknown
// service last.
func virtualMediaServiceRank(id string) int {
	service, _, _ := strings.Cut(id, ":")

	rank := slices.Index(virtualMediaServicePrecedence, service)
	if rank < 0 {
		return len(virtualMediaServicePrecedence)
	}

	return rank
}

func describeVirtualMedia(data api.BMCData) string {
	if len(data.VirtualMedia) == 0 {
		return "no virtual media device"
	}

	return strings.Join(slices.Sorted(maps.Keys(data.VirtualMedia)), ", ")
}

// describeVirtualMediaTypes names every virtual media device along with the
// media types it advertises, so an operator can tell, which device to ask for.
func describeVirtualMediaTypes(data api.BMCData) string {
	if len(data.VirtualMedia) == 0 {
		return "no virtual media device"
	}

	descriptions := make([]string, 0, len(data.VirtualMedia))

	for _, id := range slices.Sorted(maps.Keys(data.VirtualMedia)) {
		mediaTypes := "no media type"
		if len(data.VirtualMedia[id].MediaTypes) > 0 {
			mediaTypes = strings.Join(data.VirtualMedia[id].MediaTypes, ", ")
		}

		descriptions = append(descriptions, fmt.Sprintf("%s (%s)", id, mediaTypes))
	}

	return strings.Join(descriptions, ", ")
}
