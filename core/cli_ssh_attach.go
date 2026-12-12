//go:build linux && !cgo && cli

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const cliSSHAttachedKind = "attached"

var attachCLISSHTunnelForOperation = attachCLISSHTunnel

func cliSSHTunnelOwnsMaster(state cliSSHTunnelState) bool {
	return !cliSSHTunnelIsAttached(state.Kind)
}

func findCLILiveSSHMaster(profile cliSSHProfile) (string, bool) {
	if cliSSHReverseProfilePort(profile.Name) != 0 {
		return "", false
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return "", false
	}
	profile = normalizeCLISSHProfile(profile)
	if profile.Username == "" || profile.Host == "" {
		return "", false
	}
	path := cliSSHConfigControlPath(sshPath, profile)
	if path == "" {
		return "", false
	}
	path = filepath.Clean(path)
	if !cliSSHControlPathOwned(path) {
		return "", false
	}
	if !cliSSHMasterCheck(sshPath, path, profile) {
		return "", false
	}
	return path, true
}

func cliSSHConfigControlPath(sshPath string, profile cliSSHProfile) string {
	args := []string{
		"-G",
		"-p", strconv.Itoa(profile.Port),
		"-l", profile.Username,
	}
	if profile.Jump != "" {
		args = append(args, "-o", "ProxyJump="+profile.Jump)
	}
	for _, option := range profile.Options {
		args = append(args, "-o", option)
	}
	args = append(args, profile.Host)
	ctx, cancel := context.WithTimeout(cliSSHOperationContext(profile.operationContext), 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, sshPath, args...)
	command.WaitDelay = time.Second
	prepareCLISSHNonInteractiveCommand(command)
	output, err := command.Output()
	if err != nil {
		return ""
	}
	controlPath := ""
	controlMaster := ""
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		switch strings.ToLower(key) {
		case "controlpath":
			controlPath = strings.TrimSpace(value)
		case "controlmaster":
			controlMaster = strings.ToLower(strings.TrimSpace(value))
		}
	}
	if controlPath == "" || strings.EqualFold(controlPath, "none") {
		return ""
	}
	if !cliSSHControlMasterEnabled(controlMaster) {
		return ""
	}
	return expandCLISSHIdentityPath(controlPath)
}

func cliSSHControlMasterEnabled(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "yes", "true", "auto", "ask", "autoask":
		return true
	default:
		return false
	}
}

func cliSSHControlPathOwned(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if !cliPathOwnedByCurrentUser(info) {
		return false
	}
	if info.Mode().Perm()&0o077 != 0 {
		return false
	}
	return info.Mode()&os.ModeSocket != 0 || info.Mode().IsRegular()
}

func cliSSHMasterCheck(sshPath, controlPath string, profile cliSSHProfile) bool {
	state := cliSSHTunnelState{
		ControlPath: controlPath,
		Destination: formatCLISSHDestination(profile.Username, profile.Host),
	}
	return cliSSHMasterAlive(sshPath, state)
}

func attachCLISSHTunnel(profile cliSSHProfile, controlPath string) (cliSSHTunnelState, error) {
	state, err := prepareCLISSHMasterTunnel(profile, controlPath)
	if err != nil {
		return state, err
	}
	return persistCLISSHTunnelState(state)
}

func prepareCLISSHMasterTunnel(profile cliSSHProfile, controlPath string) (cliSSHTunnelState, error) {
	parent := cliSSHOperationContext(profile.operationContext)
	ctx, cancel := context.WithTimeout(parent, cliSSHConnectTimeout)
	defer cancel()
	profile.operationContext = ctx
	if err := ctx.Err(); err != nil {
		return cliSSHTunnelState{}, err
	}
	profile = normalizeCLISSHProfile(profile)
	if err := validateCLISSHProfile(profile); err != nil {
		return cliSSHTunnelState{}, err
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return cliSSHTunnelState{}, errors.New("OpenSSH client `ssh` is required")
	}
	runtimeDirectory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	if !cliSSHControlPathOwned(controlPath) {
		return cliSSHTunnelState{}, fmt.Errorf("unsafe SSH control socket %q", controlPath)
	}
	configuredPort := configuredCLISSHLocalPort(profile, cliSSHAttachedKind)
	fixedPort := configuredPort > 0
	attemptLimit := 3
	if fixedPort {
		attemptLimit = 1
	}
	for attempt := 0; attempt < attemptLimit; attempt++ {
		if err := ctx.Err(); err != nil {
			return cliSSHTunnelState{}, err
		}
		port := configuredPort
		if !fixedPort {
			port, err = allocateCLISSHPort()
			if err != nil {
				return cliSSHTunnelState{}, err
			}
		} else if err := waitCLISSHPortAvailable(port, time.Second); err != nil {
			return cliSSHTunnelState{}, err
		}
		upstreamPort, err := allocateCLISSHPort()
		if err != nil {
			return cliSSHTunnelState{}, err
		}
		for upstreamPort == port {
			upstreamPort, err = allocateCLISSHPort()
			if err != nil {
				return cliSSHTunnelState{}, err
			}
		}
		state := cliSSHTunnelState{
			Name:             profile.Name,
			Destination:      formatCLISSHDestination(profile.Username, profile.Host),
			Port:             port,
			UpstreamPort:     upstreamPort,
			ControlPath:      controlPath,
			Kind:             cliSSHAttachedKind,
			StartedAt:        time.Now(),
			operationContext: ctx,
			StatePath:        filepath.Join(runtimeDirectory, fmt.Sprintf("%s-%d-%d.json", cliSSHAttachedKind, os.Getpid(), time.Now().UnixNano())),
		}
		if !cliSSHMasterAlive(sshPath, state) {
			return state, fmt.Errorf(
				"no OpenSSH ControlMaster for %s; ordinary ssh sessions cannot be captured",
				state.Destination,
			)
		}
		if err := prepareCLISSHPendingState(&state); err != nil {
			return state, err
		}
		if forwardErr := addCLISSHDynamicForwardForOperation(sshPath, state); forwardErr != nil {
			cleanupErr := stopCLIAttachedTunnel(state)
			if cleanupErr != nil || ctx.Err() != nil {
				return state, errors.Join(forwardErr, cleanupErr)
			}
			if attempt < attemptLimit-1 {
				continue
			}
			return state, fmt.Errorf("configure SSH SOCKS5 forward on existing connection: %w", forwardErr)
		}
		if err := saveCLISSHTunnelState(state); err != nil {
			_ = cancelCLISSHDynamicForward(sshPath, state)
			return state, err
		}
		deadline := time.Now().Add(5 * time.Second)
		for !cliSSHSOCKSReady(state.UpstreamPort) && time.Now().Before(deadline) {
			if err := waitCLISSHOperation(ctx, 25*time.Millisecond); err != nil {
				return state, errors.Join(err, stopCLIAttachedTunnel(state))
			}
		}
		if !cliSSHSOCKSReady(state.UpstreamPort) {
			_ = stopCLIAttachedTunnel(state)
			return state, fmt.Errorf("SSH tunnel %q upstream did not become ready", profile.Name)
		}
		if relayErr := startCLISSHRelayForOperation(&state); relayErr != nil {
			_ = stopCLIAttachedTunnel(state)
			return state, fmt.Errorf("start SSH traffic meter: %w", relayErr)
		}
		if err := saveCLISSHTunnelState(state); err != nil {
			_ = stopCLIAttachedTunnel(state)
			return state, err
		}
		aliveDeadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(aliveDeadline) {
			if err := ctx.Err(); err != nil {
				return state, errors.Join(err, stopCLIAttachedTunnel(state))
			}
			if cliSSHTunnelAlive(sshPath, state) {
				state.operationContext = parent
				return state, nil
			}
			_ = waitCLISSHOperation(ctx, 50*time.Millisecond)
		}
		_ = stopCLIAttachedTunnel(state)
		return state, fmt.Errorf("SSH tunnel %q did not become ready", profile.Name)
	}
	return cliSSHTunnelState{}, errors.New("could not allocate a local SSH SOCKS5 port")
}

func cancelCLISSHDynamicForward(sshPath string, state cliSSHTunnelState) error {
	command := exec.Command(sshPath, cliSSHCancelDynamicForwardArguments(state)...)
	return runCLISSHCommand(command, "ssh_forward_cancel", false)
}

func cliSSHCancelDynamicForwardArguments(state cliSSHTunnelState) []string {
	arguments := cliSSHControlClientArguments(state)
	arguments = append(arguments,
		"-O", "cancel",
		"-D", net.JoinHostPort("127.0.0.1", strconv.Itoa(cliSSHUpstreamPort(state))),
	)
	return append(arguments, state.Destination)
}

func stopCLIAttachedTunnel(state cliSSHTunnelState) error {
	var cleanupErrors []error
	if err := stopCLISSHRelay(state); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("stop SSH traffic meter: %w", err))
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		cleanupErrors = append(cleanupErrors, errors.New("OpenSSH client `ssh` is required to detach the SSH tunnel"))
		return errors.Join(cleanupErrors...)
	}
	cancelFailed := false
	if cliSSHMasterAlive(sshPath, state) {
		if err := cancelCLISSHDynamicForward(sshPath, state); err != nil && cliSSHMasterAlive(sshPath, state) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("cancel SSH SOCKS5 forward %q: %w", state.Name, err))
			cancelFailed = true
		}
	}
	if cancelFailed || len(cleanupErrors) > 0 {
		return errors.Join(cleanupErrors...)
	}
	if state.StatePath != "" {
		if err := os.Remove(state.StatePath); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove SSH runtime state: %w", err))
		}
	}
	return errors.Join(cleanupErrors...)
}

func restoreCLIPreviousSSHTunnel(old cliSSHTunnelState, oldProfile cliSSHProfile) error {
	if old.Kind == cliSSHAttachedSOCKSKind {
		_, err := attachCLISSHSocksTunnel(oldProfile, old.UpstreamPort, old)
		return err
	}
	if cliSSHTunnelOwnsMaster(old) {
		_, err := startCLIPersistentSSHTunnelForOperation(oldProfile)
		return err
	}
	_, err := attachCLISSHTunnelForOperation(oldProfile, old.ControlPath)
	return err
}

func persistCLISSHTunnelState(state cliSSHTunnelState) (cliSSHTunnelState, error) {
	if err := cliSSHOperationContext(state.operationContext).Err(); err != nil {
		return state, errors.Join(err, stopCLIStateTunnel(state))
	}
	runtimeDirectory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHTunnelState{}, errors.Join(err, stopCLIStateTunnel(state))
	}
	persistentPath := filepath.Join(runtimeDirectory, cliSSHPersistentStateFile)
	if state.StatePath == persistentPath {
		return state, nil
	}
	committed, err := publishCLISSHTunnelState(state, persistentPath)
	if err != nil {
		return cliSSHTunnelState{}, errors.Join(err, stopCLIStateTunnel(state))
	}
	return committed, nil
}

func publishCLISSHTunnelState(state cliSSHTunnelState, path string) (cliSSHTunnelState, error) {
	pendingPath := state.StatePath
	state.StatePath = path
	state.Pending = false
	state.HelperPID, state.HelperStart, state.AskpassPath = 0, "", ""
	state.operationContext = nil
	// Publish a complete record in one atomic write. The previous tunnel
	// stays published if the new record cannot be saved.
	if err := saveCLISSHTunnelState(state); err != nil {
		return cliSSHTunnelState{}, err
	}
	if pendingPath != "" && pendingPath != path {
		_ = os.Remove(pendingPath)
	}
	return state, nil
}

func attachCLISSHProfile(name string) (cliSSHTunnelState, bool, error) {
	return attachCLISSHProfileContextForCommand(context.Background(), name)
}

func attachCLISSHProfileContext(parent context.Context, name string) (cliSSHTunnelState, bool, error) {
	ctx, finish := beginCLISSHOperation(parent)
	defer finish()
	if err := ctx.Err(); err != nil {
		return cliSSHTunnelState{}, false, err
	}
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	defer lock.release()
	profile, err := loadCLISSHProfile(name)
	if err != nil {
		_ = saveCLISSHLastError(name, err.Error())
		return cliSSHTunnelState{}, false, err
	}
	profile.operationContext = ctx
	old, oldActive, err := activeCLIPersistentSSHTunnelForOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	if oldActive && strings.EqualFold(old.Name, profile.Name) {
		if cliSSHTunnelReady(old) {
			_ = clearCLISSHLastError(profile.Name)
			return old, true, nil
		}
	}
	controlPath, ok := findCLILiveSSHMaster(profile)
	if !ok {
		if candidate, socksOK := findCLILiveSSHSocks(profile); socksOK {
			capture := cliSSHSOCKSCaptureState(candidate, false)
			return attachCLISSHSocksLocked(profile, old, oldActive, candidate.SocksPort, capture)
		}
		err := fmt.Errorf(
			"no OpenSSH ControlMaster or ssh -D SOCKS for %s; ordinary ssh sessions cannot be captured",
			formatCLISSHDestination(profile.Username, profile.Host),
		)
		if captureHasRemoteSSHProcess() {
			err = fmt.Errorf(
				"%w; VS Code/Cursor is connected without multiplexing — add ControlMaster auto and ControlPath ~/.ssh/cm-%%C to ~/.ssh/config, reconnect, then capture",
				err,
			)
		}
		_ = saveCLISSHLastError(profile.Name, err.Error())
		return cliSSHTunnelState{}, false, err
	}
	return attachCLISSHMasterLocked(profile, old, oldActive, controlPath)
}

func attachCLISSHMasterLocked(
	profile cliSSHProfile,
	old cliSSHTunnelState,
	oldActive bool,
	controlPath string,
) (cliSSHTunnelState, bool, error) {
	if err := validateCLISSHProfile(normalizeCLISSHProfile(profile)); err != nil {
		return cliSSHTunnelState{}, false, err
	}
	if oldActive {
		if _, supervised := cliSSHRecoveryStatus(old); supervised {
			return switchCLISSHSupervised(profile, old, func(withRelay bool) (cliSSHTunnelState, error) {
				if withRelay {
					return prepareCLISSHMasterTunnel(profile, controlPath)
				}
				return prepareCLISSHCapturedForward(profile, controlPath, old.UpstreamPort)
			})
		}
	}
	var oldProfile cliSSHProfile
	var err error
	if oldActive {
		oldProfile, err = loadCLISSHProfile(old.Name)
		if err != nil {
			return cliSSHTunnelState{}, false, fmt.Errorf("cannot restore current SSH profile: %w", err)
		}
		oldProfile.operationContext = profile.operationContext
		if err := cliSSHOperationContext(profile.operationContext).Err(); err != nil {
			return cliSSHTunnelState{}, false, err
		}
		if err := stopCLISSHForSwitch(old); err != nil {
			_ = saveCLISSHLastError(old.Name, err.Error())
			return cliSSHTunnelState{}, false,
				fmt.Errorf("stop previous SSH tunnel %q: %w", old.Name, err)
		}
	}
	state, err := attachCLISSHTunnelForOperation(profile, controlPath)
	if err != nil {
		_ = saveCLISSHLastError(profile.Name, err.Error())
		if oldActive {
			if cliSSHOperationContext(profile.operationContext).Err() != nil {
				return cliSSHTunnelState{}, false, err
			}
			if restoreErr := restoreCLIPreviousSSHTunnel(old, oldProfile); restoreErr != nil {
				return cliSSHTunnelState{}, false, fmt.Errorf("capture SSH: %v; restore previous tunnel %q: %w", err, old.Name, restoreErr)
			}
			return cliSSHTunnelState{}, false, fmt.Errorf("capture SSH: %w; previous tunnel %q restored", err, old.Name)
		}
		return cliSSHTunnelState{}, false, err
	}
	if oldActive {
		if cleanupErr := finishCLISSHSwitch(old, state); cleanupErr != nil {
			return state, false, cleanupErr
		}
	}
	_ = clearCLISSHLastError(profile.Name)
	return state, false, nil
}

func attachCLISSHSocksLocked(
	profile cliSSHProfile,
	old cliSSHTunnelState,
	oldActive bool,
	socksPort int,
	capture cliSSHTunnelState,
) (cliSSHTunnelState, bool, error) {
	if err := validateCLISSHProfile(normalizeCLISSHProfile(profile)); err != nil {
		return cliSSHTunnelState{}, false, err
	}
	if oldActive {
		if _, supervised := cliSSHRecoveryStatus(old); supervised {
			return switchCLISSHSupervised(profile, old, func(withRelay bool) (cliSSHTunnelState, error) {
				return prepareCLISSHSocksTunnel(profile, socksPort, capture, withRelay)
			})
		}
	}
	var oldProfile cliSSHProfile
	var err error
	if oldActive {
		oldProfile, err = loadCLISSHProfile(old.Name)
		if err != nil {
			return cliSSHTunnelState{}, false, fmt.Errorf("cannot restore current SSH profile: %w", err)
		}
		oldProfile.operationContext = profile.operationContext
		if err := cliSSHOperationContext(profile.operationContext).Err(); err != nil {
			return cliSSHTunnelState{}, false, err
		}
		if err := stopCLISSHForSwitch(old); err != nil {
			_ = saveCLISSHLastError(old.Name, err.Error())
			return cliSSHTunnelState{}, false,
				fmt.Errorf("stop previous SSH tunnel %q: %w", old.Name, err)
		}
	}
	state, err := attachCLISSHSocksTunnel(profile, socksPort, capture)
	if err != nil {
		_ = saveCLISSHLastError(profile.Name, err.Error())
		if oldActive {
			if cliSSHOperationContext(profile.operationContext).Err() != nil {
				return cliSSHTunnelState{}, false, err
			}
			if restoreErr := restoreCLIPreviousSSHTunnel(old, oldProfile); restoreErr != nil {
				return cliSSHTunnelState{}, false, fmt.Errorf("capture SSH: %v; restore previous tunnel %q: %w", err, old.Name, restoreErr)
			}
			return cliSSHTunnelState{}, false, fmt.Errorf("capture SSH: %w; previous tunnel %q restored", err, old.Name)
		}
		return cliSSHTunnelState{}, false, err
	}
	if oldActive {
		if cleanupErr := finishCLISSHSwitch(old, state); cleanupErr != nil {
			return state, false, cleanupErr
		}
	}
	_ = clearCLISSHLastError(profile.Name)
	return state, false, nil
}

func cliSSHSOCKSCaptureState(candidate cliSSHCaptureCandidate, autoCreated bool) cliSSHTunnelState {
	capture := cliSSHTunnelState{AutoCreated: autoCreated, Reverse: candidate.Kind == cliSSHCaptureReverseSOCKSKind}
	if !capture.Reverse {
		// Capture may reuse a saved profile with a different ProxyJump.
		// Reconnect must follow the actual SSH client that was selected.
		capture.CaptureJump = &candidate.Jump
	}
	return capture
}

func attachCLISSHSocksTunnel(profile cliSSHProfile, socksPort int, capture cliSSHTunnelState) (cliSSHTunnelState, error) {
	state, err := prepareCLISSHSocksTunnel(profile, socksPort, capture, true)
	if err != nil {
		return state, err
	}
	return persistCLISSHTunnelState(state)
}

func prepareCLISSHSocksTunnel(profile cliSSHProfile, socksPort int, capture cliSSHTunnelState, withRelay bool) (cliSSHTunnelState, error) {
	if err := cliSSHOperationContext(profile.operationContext).Err(); err != nil {
		return cliSSHTunnelState{}, err
	}
	profile = normalizeCLISSHProfile(profile)
	if err := validateCLISSHProfile(profile); err != nil {
		return cliSSHTunnelState{}, err
	}
	if err := probeCLISSHSOCKSContext(cliSSHOperationContext(profile.operationContext), socksPort, cliSSHGreetingTimeout); err != nil {
		return cliSSHTunnelState{}, fmt.Errorf("SSH SOCKS5 on 127.0.0.1:%d is unavailable: %w", socksPort, err)
	}
	state := cliSSHTunnelState{
		Name:             profile.Name,
		Destination:      formatCLISSHDestination(profile.Username, profile.Host),
		UpstreamPort:     socksPort,
		Kind:             cliSSHAttachedSOCKSKind,
		AutoCreated:      capture.AutoCreated,
		Reverse:          capture.Reverse,
		CaptureJump:      capture.CaptureJump,
		StartedAt:        time.Now(),
		operationContext: profile.operationContext,
	}
	if !withRelay {
		return state, nil
	}
	runtimeDirectory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	configuredPort := configuredCLISSHLocalPort(profile, cliSSHAttachedKind)
	fixedPort := configuredPort > 0
	port := configuredPort
	if !fixedPort {
		port, err = allocateCLISSHPort()
		if err != nil {
			return cliSSHTunnelState{}, err
		}
	} else if err := waitCLISSHPortAvailable(port, time.Second); err != nil {
		return cliSSHTunnelState{}, err
	}
	if port == socksPort {
		if fixedPort {
			return cliSSHTunnelState{}, fmt.Errorf("local SOCKS5 port %d is already the captured listener", port)
		}
		port, err = allocateCLISSHPort()
		if err != nil {
			return cliSSHTunnelState{}, err
		}
	}
	state.Port = port
	state.StatePath = filepath.Join(
		runtimeDirectory,
		fmt.Sprintf("%s-%d-%d.json", cliSSHAttachedSOCKSKind, os.Getpid(), time.Now().UnixNano()),
	)
	if err := prepareCLISSHPendingState(&state); err != nil {
		return state, err
	}
	if relayErr := startCLISSHRelayForOperation(&state); relayErr != nil {
		_ = stopCLISSHAttachedSOCKS(state)
		return state, fmt.Errorf("start SSH traffic meter: %w", relayErr)
	}
	if err := saveCLISSHTunnelState(state); err != nil {
		_ = stopCLISSHAttachedSOCKS(state)
		return state, err
	}
	if !cliSSHTunnelReady(state) {
		_ = stopCLISSHAttachedSOCKS(state)
		return state, fmt.Errorf("SSH SOCKS capture %q did not become ready", profile.Name)
	}
	return state, nil
}

func stopCLISSHAttachedSOCKS(state cliSSHTunnelState) error {
	var cleanupErrors []error
	relayErr := stopCLISSHRelay(state)
	if relayErr != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("stop SSH traffic meter: %w", relayErr))
		return errors.Join(cleanupErrors...)
	}
	if state.StatePath != "" {
		if err := os.Remove(state.StatePath); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove SSH runtime state: %w", err))
		}
	}
	if state.AutoCreated && state.Name != "" && relayErr == nil {
		if err := deleteCLISSHProfileConfigOnly(state.Name); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("delete auto-created SSH profile: %w", err))
		}
	}
	return errors.Join(cleanupErrors...)
}

func listCLISSHAttachCandidates() ([]string, error) {
	candidates := discoverCLICaptureCandidates()
	lines := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		lines = append(lines, candidate.Label)
	}
	return lines, nil
}

func findCLILiveSSHSocks(profile cliSSHProfile) (cliSSHCaptureCandidate, bool) {
	profile = normalizeCLISSHProfile(profile)
	if cliSSHReverseProfilePort(profile.Name) != 0 {
		for _, candidate := range discoverReverseSocksCandidates() {
			if strings.EqualFold(profile.Name, candidate.Name) {
				return candidate, true
			}
		}
		return cliSSHCaptureCandidate{}, false
	}
	for _, candidate := range discoverLiveSSHSocksCandidates() {
		if sshCaptureProfileMatches(profile, candidate) {
			return candidate, true
		}
	}
	return cliSSHCaptureCandidate{}, false
}

func cliSSHReverseProfilePort(name string) int {
	port, ok := strings.CutPrefix(strings.ToLower(name), cliSSHReverseProfilePrefix)
	if !ok {
		return 0
	}
	return parseSSHPortValue(port, 0)
}

func attachCLISSHProfileAtPath(name, controlPath string) (cliSSHTunnelState, bool, error) {
	return attachCLISSHProfileAtPathContext(context.Background(), name, controlPath)
}

func attachCLISSHProfileAtPathContext(parent context.Context, name, controlPath string) (cliSSHTunnelState, bool, error) {
	ctx, finish := beginCLISSHOperation(parent)
	defer finish()
	if err := ctx.Err(); err != nil {
		return cliSSHTunnelState{}, false, err
	}
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	defer lock.release()
	profile, err := loadCLISSHProfile(name)
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	profile.operationContext = ctx
	old, oldActive, err := activeCLIPersistentSSHTunnelForOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	if oldActive && strings.EqualFold(old.Name, profile.Name) && old.Kind == cliSSHAttachedKind &&
		old.ControlPath == controlPath && cliSSHTunnelReady(old) {
		return old, true, nil
	}
	return attachCLISSHMasterLocked(profile, old, oldActive, controlPath)
}

func attachCLISSHSocksProfile(profile cliSSHProfile, socksPort int, capture cliSSHTunnelState) (cliSSHTunnelState, bool, error) {
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	defer lock.release()
	old, oldActive, err := activeCLIPersistentSSHTunnelForOperation()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	if oldActive && strings.EqualFold(old.Name, profile.Name) && old.Kind == cliSSHAttachedSOCKSKind &&
		cliSSHUpstreamPort(old) == socksPort && old.Reverse == capture.Reverse && cliSSHTunnelReady(old) {
		return old, true, nil
	}
	return attachCLISSHSocksLocked(profile, old, oldActive, socksPort, capture)
}

func cliSSHAttachCommand(args []string) error {
	if cliSubcommandHelp(args) {
		fmt.Println("Usage: flclash ssh attach [NAME] | --list")
		return nil
	}
	if len(args) == 1 && args[0] == "--list" {
		lines, err := listCLISSHAttachCandidates()
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			fmt.Println(formatCLICaptureEmptyHint())
			return nil
		}
		for _, line := range lines {
			fmt.Println(line)
		}
		return nil
	}
	if len(args) > 1 {
		return errors.New("usage: flclash ssh attach [NAME] | --list")
	}
	name := firstCLIArgument(args)
	resolved, err := resolveCLISSHConnectName(name)
	if err != nil {
		return err
	}
	state, already, err := attachCLISSHProfile(resolved)
	if err != nil {
		return err
	}
	if already {
		fmt.Printf("SSH %s already connected · HTTP/SOCKS 127.0.0.1:%d\n", state.Name, state.Port)
		return nil
	}
	fmt.Printf("SSH %s attached · HTTP/SOCKS 127.0.0.1:%d\n", state.Name, state.Port)
	return nil
}
