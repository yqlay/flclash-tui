//go:build linux && !cgo && cli

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The caller holds the tunnel operation lock. Keep the old relay published
// until the new forward is ready, even if the old relay is waiting for SSH.
func switchCLISSHSupervised(
	profile cliSSHProfile,
	old cliSSHTunnelState,
	prepare func(withRelay bool) (cliSSHTunnelState, error),
) (cliSSHTunnelState, bool, error) {
	ctx := cliSSHOperationContext(profile.operationContext)
	sameProfile := strings.EqualFold(old.Name, profile.Name)
	reuseRelay := sameProfile || profile.LocalPort == old.Port
	prepared, err := prepare(!reuseRelay)
	if err != nil {
		_ = saveCLISSHLastError(profile.Name, err.Error())
		return cliSSHTunnelState{}, false, err
	}
	fail := func(err error) (cliSSHTunnelState, bool, error) {
		return cliSSHTunnelState{}, false, errors.Join(err, discardCLISSHReplacement(prepared))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	next := prepared
	retired := old
	retired.AutoCreated = false
	if reuseRelay {
		upstream := cliSSHUpstreamPort(prepared)
		if upstream == old.Port || upstream == old.DirectPort {
			return fail(fmt.Errorf("SSH forward port %d conflicts with the active proxy listener", upstream))
		}
		next.UpstreamPort = upstream
		next.Port, next.DirectPort = old.Port, old.DirectPort
		next.RelayControl, next.RelayPID, next.Recover = old.RelayControl, old.RelayPID, old.Recover
		retired.RelayControl, retired.RelayPID = "", 0
	}
	if sameProfile {
		next.AutoCreated = next.AutoCreated || old.AutoCreated
	}
	// A retirement record lets full exit reclaim owned resources even if
	// retiring the old transport fails after the switch has committed.
	retired.StatePath = ""
	if retired.RelayControl != "" || retired.ControlPath != "" {
		directory := filepath.Dir(old.StatePath)
		retired.StatePath = filepath.Join(directory, fmt.Sprintf("retired-%d-%d.json", os.Getpid(), time.Now().UnixNano()))
		if err := saveCLISSHTunnelState(retired); err != nil {
			return fail(err)
		}
	}
	committed, err := publishCLISSHTunnelState(next, old.StatePath)
	if err != nil {
		if retired.StatePath != "" {
			_ = os.Remove(retired.StatePath)
		}
		return fail(err)
	}
	_ = clearCLISSHLastError(profile.Name)
	var cleanupErr error
	if retired.StatePath != "" {
		if err := stopCLIStateTunnelForOperation(retired); err != nil {
			cleanupErr = fmt.Errorf("new SSH tunnel is active; retire %q: %w", old.Name, err)
		}
	}
	cleanupErr = errors.Join(cleanupErr, finishCLISSHSwitch(old, committed))
	state, readyErr := waitCLISSHRecovery(ctx, committed)
	return state, false, errors.Join(cleanupErr, readyErr)
}
