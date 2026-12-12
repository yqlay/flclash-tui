//go:build linux && !cgo && cli

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func runCLISSHCommand(
	command *exec.Cmd,
	event string,
	logSuccessOutput bool,
) error {
	ctx, cancel := context.WithTimeout(context.Background(), cliSSHControlTimeout)
	defer cancel()
	return runCLISSHCommandContext(ctx, command, event, logSuccessOutput, nil)
}

func runCLISSHCommandContext(ctx context.Context, command *exec.Cmd, event string, logSuccessOutput bool, state *cliSSHTunnelState) error {
	var stdout, stderr cliSSHCappedBuffer
	prepareCLISSHNonInteractiveCommand(command)
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := runCLISSHProcess(ctx, command, state)
	output := strings.TrimSpace(strings.Join(
		[]string{stdout.String(), stderr.String()},
		"\n",
	))
	if output != "" && (err != nil || logSuccessOutput) {
		level := "WARN"
		if err != nil {
			level = "ERROR"
		}
		if paths, pathErr := resolvePaths("", ""); pathErr == nil {
			appendCLIApplicationLog(paths.HomeDir, level, event, output)
		} else {
			appendTUILogEvent(level, event+" · "+output)
		}
	}
	if err == nil {
		return nil
	}
	summary := cliSSHOutputSummary(stderr.String())
	if summary == "" {
		summary = cliSSHOutputSummary(stdout.String())
	}
	if summary == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, formatCLISSHErrorSummary(summary))
}

func formatCLISSHErrorSummary(summary string) string {
	friendly := cliSSHFriendlyError(summary)
	if friendly == summary {
		return summary
	}
	return friendly + " · " + summary
}

func runCLISSHProbe(command *exec.Cmd) error {
	var stdout, stderr cliSSHCappedBuffer
	prepareCLISSHNonInteractiveCommand(command)
	command.Stdout = &stdout
	command.Stderr = &stderr
	return command.Run()
}

// prepareCLISSHNonInteractiveCommand makes every OpenSSH helper incapable of
// taking over the terminal. Authentication is either supplied through our
// private askpass file during initial connect or rejected by the control-only
// arguments below; a TUI must never be obscured by an OpenSSH prompt.
func prepareCLISSHNonInteractiveCommand(command *exec.Cmd) {
	command.Stdin = nil
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	command.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

func probeCLISSHRemote(state cliSSHTunnelState) (cliSSHRemoteProbe, error) {
	if strings.TrimSpace(state.ControlPath) == "" || strings.TrimSpace(state.Destination) == "" {
		return cliSSHRemoteProbe{}, errors.New("SSH control connection is unavailable")
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return cliSSHRemoteProbe{}, errors.New("OpenSSH client `ssh` is required")
	}
	arguments := cliSSHControlClientArguments(state)
	arguments = append(
		arguments,
		state.Destination,
		"flclash", "ssh", "probe", "--json",
	)
	ctx, cancel := context.WithTimeout(cliSSHOperationContext(state.operationContext), cliSSHRemoteProbeTimeout)
	defer cancel()
	command := exec.Command(sshPath, arguments...)
	var stdout, stderr cliSSHCappedBuffer
	prepareCLISSHNonInteractiveCommand(command)
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := runCLISSHProcess(ctx, command, nil); err != nil {
		summary := cliSSHOutputSummary(stderr.String())
		if summary == "" {
			summary = cliSSHOutputSummary(stdout.String())
		}
		if summary != "" {
			return cliSSHRemoteProbe{}, fmt.Errorf("run remote FlClash probe: %w: %s", err, formatCLISSHErrorSummary(summary))
		}
		return cliSSHRemoteProbe{}, fmt.Errorf("run remote FlClash probe: %w", err)
	}
	var probe cliSSHRemoteProbe
	if err := json.Unmarshal([]byte(stdout.String()), &probe); err != nil {
		return cliSSHRemoteProbe{}, fmt.Errorf("parse remote FlClash probe: %w", err)
	}
	return probe, nil
}

func cliSSHOutputSummary(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.Join(strings.Fields(lines[index]), " ")
		if line == "" || strings.Contains(line, "post-quantum key exchange") ||
			strings.Contains(line, "store now, decrypt later") ||
			strings.Contains(line, "openssh.com/pq.html") {
			continue
		}
		return truncateTUI(line, 320)
	}
	return ""
}

func cliSSHFriendlyError(summary string) string {
	lower := strings.ToLower(summary)
	switch {
	case strings.Contains(lower, "permission denied"):
		return "authentication failed; check username, private key, passphrase, or password"
	case strings.Contains(lower, "connection timed out") || strings.Contains(lower, "operation timed out"):
		return "connection timed out; check the SSH host, port, and network path"
	case strings.Contains(lower, "connection refused"):
		return "connection refused; the SSH server is not accepting connections on that port"
	case strings.Contains(lower, "no route to host"):
		return "no route to the SSH host; check the destination and local network"
	case strings.Contains(lower, "network is unreachable"):
		return "network is unreachable; check the destination and local network"
	case strings.Contains(lower, "could not resolve hostname") || strings.Contains(lower, "name or service not known"):
		return "SSH host name could not be resolved"
	case strings.Contains(lower, "host key verification failed"):
		return "SSH host key changed or is not trusted; inspect known_hosts before retrying"
	case strings.Contains(lower, "too many authentication"):
		return "too many authentication failures; specify Identity(private key) or a saved password"
	case strings.Contains(lower, "identity file") && strings.Contains(lower, "not accessible"):
		return "private key is not accessible; copy it out of /mnt/c and chmod 600"
	case strings.Contains(lower, "bad permissions"):
		return "private key permissions are too open; copy it to ~/.ssh and chmod 600"
	case strings.Contains(lower, "connection reset"):
		return "SSH connection reset by the remote host"
	default:
		return summary
	}
}

func cliSSHMaskedSecret(set bool) string {
	if set {
		return "********"
	}
	return "not saved"
}

func startCLISSHTunnel(profile cliSSHProfile, kind string) (cliSSHTunnelState, error) {
	ctx, cancel := context.WithTimeout(cliSSHOperationContext(profile.operationContext), cliSSHConnectTimeout)
	defer cancel()
	profile.operationContext = ctx
	var err error
	profile, err = prepareCLISSHProfileCredentials(profile, cliSSHCredentials{})
	if err != nil {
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
	socketDirectory, err := ensureCLISSHSocketDirectory(runtimeDirectory)
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	configuredPort := configuredCLISSHLocalPort(profile, kind)
	fixedPort := configuredPort > 0
	attemptLimit := 3
	if fixedPort || kind == "reconnect" {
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
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d:%s", profile.Name, os.Getpid(), time.Now().UnixNano(), kind)))
		controlPath := filepath.Join(socketDirectory, fmt.Sprintf("ctl-%x.sock", digest[:8]))
		upstreamPort := port
		if kind == "persistent" {
			upstreamPort, err = allocateCLISSHPort()
			if err != nil {
				return cliSSHTunnelState{}, err
			}
			for upstreamPort == port {
				upstreamPort, err = allocateCLISSHPort()
				if err != nil {
					return cliSSHTunnelState{}, err
				}
			}
		}
		state := cliSSHTunnelState{
			Name:             profile.Name,
			Destination:      formatCLISSHDestination(profile.Username, profile.Host),
			Port:             port,
			UpstreamPort:     upstreamPort,
			ControlPath:      controlPath,
			Kind:             kind,
			StartedAt:        time.Now(),
			operationContext: ctx,
			StatePath:        filepath.Join(runtimeDirectory, fmt.Sprintf("%s-%d-%d.json", kind, os.Getpid(), time.Now().UnixNano())),
		}
		if kind != "persistent" {
			state.UpstreamPort = 0
		}
		if err := prepareCLISSHPendingState(&state); err != nil {
			return state, err
		}
		args := cliSSHTunnelArguments(profile, controlPath)
		args = append(args, profile.Host)
		command := exec.Command(sshPath, args...)
		cleanup, err := configureCLISSHAskpass(
			command,
			profile.IdentityPassphrase,
			profile.Password,
		)
		if err != nil {
			_ = stopCLIStateTunnel(state)
			return state, err
		}
		for _, item := range command.Env {
			if value, ok := strings.CutPrefix(item, cliSSHAskpassFileEnv+"="); ok {
				state.AskpassPath = value
			}
		}
		runErr := runCLISSHCommandContext(ctx, command, "ssh_connect", true, &state)
		cleanup()
		state.AskpassPath = ""
		if runErr == nil {
			if forwardErr := addCLISSHDynamicForwardForOperation(sshPath, state); forwardErr != nil {
				runErr = errors.Join(
					fmt.Errorf("configure SSH SOCKS5 forward: %w", forwardErr),
					stopCLIStateTunnel(state),
				)
			}
		}
		if runErr != nil {
			cleanupErr := stopCLIStateTunnel(state)
			if cleanupErr != nil {
				return state, errors.Join(runErr, cleanupErr)
			}
			if ctx.Err() != nil {
				return state, runErr
			}
			if attempt < attemptLimit-1 {
				continue
			}
			return state, fmt.Errorf("start SSH SOCKS5 tunnel %q: %w", profile.Name, runErr)
		}
		if err := saveCLISSHTunnelState(state); err != nil {
			_ = stopCLIStateTunnel(state)
			return state, err
		}
		if kind == "persistent" {
			deadline := time.Now().Add(5 * time.Second)
			for !cliSSHSOCKSReady(state.UpstreamPort) && time.Now().Before(deadline) {
				if err := waitCLISSHOperation(ctx, 25*time.Millisecond); err != nil {
					return state, errors.Join(err, stopCLIStateTunnel(state))
				}
			}
			if !cliSSHSOCKSReady(state.UpstreamPort) {
				_ = stopCLIStateTunnel(state)
				return state, fmt.Errorf("SSH tunnel %q upstream did not become ready", profile.Name)
			}
			if relayErr := startCLISSHRelayForOperation(&state); relayErr != nil {
				_ = stopCLIStateTunnel(state)
				return state, fmt.Errorf("start SSH traffic meter: %w", relayErr)
			}
			if err := saveCLISSHTunnelState(state); err != nil {
				_ = stopCLIStateTunnel(state)
				return state, err
			}
		}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if err := ctx.Err(); err != nil {
				return state, errors.Join(err, stopCLIStateTunnel(state))
			}
			if cliSSHTunnelAlive(sshPath, state) {
				state.operationContext = profile.operationContext
				if kind == "transient" {
					state.operationContext = nil
				}
				return state, nil
			}
			_ = waitCLISSHOperation(ctx, 50*time.Millisecond)
		}
		_ = stopCLIStateTunnel(state)
		return state, fmt.Errorf("SSH tunnel %q did not become ready", profile.Name)
	}
	return cliSSHTunnelState{}, errors.New("could not allocate a local SSH SOCKS5 port")
}

func startCLITransientSSHTunnel(profile cliSSHProfile) (cliSSHTunnelState, error) {
	if cliSSHReverseProfilePort(profile.Name) != 0 {
		return cliSSHTunnelState{}, errors.New("capture the inbound -R forward, then run flc ssh without -u")
	}
	ctx, finish := beginCLISSHOperation(profile.operationContext)
	defer finish()
	profile.operationContext = ctx
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	defer lock.release()
	state, err := startCLISSHTunnel(profile, "transient")
	if err != nil {
		return state, err
	}
	// flc supplies an HTTP proxy URL, so temporary commands need the same
	// HTTP/SOCKS relay as persistent commands. The OpenSSH port stays private.
	state.operationContext = ctx
	state.UpstreamPort = state.Port
	state.Port, err = allocateCLISSHPublicPort(state.UpstreamPort)
	if err == nil {
		err = startCLISSHRelayForOperation(&state)
	}
	if err != nil {
		return state, errors.Join(err, stopCLIStateTunnel(state))
	}
	state.operationContext = nil
	return state, nil
}

func stopCLITransientSSHTunnel(state cliSSHTunnelState) error {
	// Give Backend a final sample before removing the relay. Short commands
	// can start and finish between two regular History collections.
	if paths, err := resolvePaths("", ""); err == nil && state.RelayControl != "" {
		_, _ = newTUIServiceClient(paths.HomeDir).history()
	}
	lock, err := waitCLISSHTunnelOperationLock(15 * time.Second)
	if err != nil {
		return err
	}
	defer lock.release()
	return stopCLIStateTunnel(state)
}

func waitCLISSHTunnelOperationLock(timeout time.Duration) (*cliFileLock, error) {
	deadline := time.Now().Add(timeout)
	for {
		lock, err := lockCLISSHTunnelOperation()
		if err == nil {
			return lock, nil
		}
		var busy *cliLockBusyError
		if !errors.As(err, &busy) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func cliSSHTunnelArguments(
	profile cliSSHProfile,
	controlPath string,
) []string {
	args := []string{
		"-f",
		"-N",
		"-M",
		"-S", controlPath,
		"-p", strconv.Itoa(profile.Port),
		"-l", profile.Username,
		"-o", "ControlMaster=yes",
		"-o", "ControlPersist=no",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ClearAllForwardings=yes",
	}
	if !cliSSHOptionConfigured(profile.Options, "ServerAliveInterval") {
		args = append(args, "-o", "ServerAliveInterval=10")
	}
	if !cliSSHOptionConfigured(profile.Options, "ServerAliveCountMax") {
		args = append(args, "-o", "ServerAliveCountMax=3")
	}
	if !cliSSHOptionConfigured(profile.Options, "ConnectTimeout") {
		args = append(args, "-o", "ConnectTimeout=15")
	}
	if !cliSSHOptionConfigured(profile.Options, "ConnectionAttempts") {
		args = append(args, "-o", "ConnectionAttempts=1")
	}
	if profile.IdentityPassphrase == "" && profile.Password == "" {
		args = append(args, "-o", "BatchMode=yes")
	} else {
		args = append(args, "-o", "BatchMode=no")
	}
	switch {
	case profile.Identity != "" && profile.Password != "":
		args = append(args,
			"-o", "PubkeyAuthentication=yes",
			"-o", "PasswordAuthentication=yes",
			"-o", "KbdInteractiveAuthentication=yes",
			"-o", "IdentitiesOnly=yes",
			"-o", "PreferredAuthentications=publickey,keyboard-interactive,password",
			"-o", "NumberOfPasswordPrompts=1",
		)
	case profile.Identity != "":
		args = append(args,
			"-o", "PubkeyAuthentication=yes",
			"-o", "IdentitiesOnly=yes",
			"-o", "PreferredAuthentications=publickey",
			"-o", "PasswordAuthentication=no",
			"-o", "KbdInteractiveAuthentication=no",
		)
	case profile.Password != "":
		args = append(args,
			"-o", "PubkeyAuthentication=no",
			"-o", "PasswordAuthentication=yes",
			"-o", "KbdInteractiveAuthentication=yes",
			"-o", "PreferredAuthentications=keyboard-interactive,password",
			"-o", "NumberOfPasswordPrompts=1",
		)
	default:
		args = append(args,
			"-o", "PubkeyAuthentication=yes",
			"-o", "PreferredAuthentications=publickey",
			"-o", "PasswordAuthentication=no",
			"-o", "KbdInteractiveAuthentication=no",
		)
	}
	if !cliSSHOptionConfigured(profile.Options, "StrictHostKeyChecking") {
		args = append(args, "-o", "StrictHostKeyChecking=accept-new")
	}
	if profile.Identity != "" {
		args = append(args, "-i", profile.Identity)
	}
	if profile.Jump != "" &&
		!cliSSHOptionConfigured(profile.Options, "ProxyJump") &&
		!cliSSHOptionConfigured(profile.Options, "JumpHost") {
		args = append(args, "-o", "ProxyJump="+profile.Jump)
	}
	for _, option := range profile.Options {
		args = append(args, "-o", option)
	}
	return args
}

func addCLISSHDynamicForward(sshPath string, state cliSSHTunnelState) error {
	ctx, cancel := context.WithTimeout(cliSSHOperationContext(state.operationContext), cliSSHControlTimeout)
	defer cancel()
	command := exec.Command(sshPath, cliSSHDynamicForwardArguments(state)...)
	return runCLISSHCommandContext(ctx, command, "ssh_forward", true, nil)
}

func cliSSHDynamicForwardArguments(state cliSSHTunnelState) []string {
	arguments := cliSSHControlClientArguments(state)
	arguments = append(arguments,
		"-O", "forward",
		"-D", net.JoinHostPort("127.0.0.1", strconv.Itoa(cliSSHUpstreamPort(state))),
	)
	return append(arguments, state.Destination)
}

// cliSSHControlClientArguments is used only after an authenticated master has
// been created. If its socket has disappeared, OpenSSH must fail locally
// rather than fall back to a new network connection and prompt on /dev/tty.
func cliSSHControlClientArguments(state cliSSHTunnelState) []string {
	return []string{
		"-S", state.ControlPath,
		// A missing master must never fall back to a fresh network connection.
		"-o", "ProxyCommand=false",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "PubkeyAuthentication=no",
		"-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no",
		"-o", "PreferredAuthentications=none",
	}
}

func cliSSHControlOperationArguments(
	state cliSSHTunnelState,
	operation string,
) []string {
	arguments := cliSSHControlClientArguments(state)
	arguments = append(arguments, "-O", operation)
	return append(arguments, state.Destination)
}

func cliSSHUpstreamPort(state cliSSHTunnelState) int {
	if state.UpstreamPort > 0 {
		return state.UpstreamPort
	}
	return state.Port
}

func cliSSHOptionConfigured(options []string, wantedKey string) bool {
	for _, option := range options {
		key, _, found := strings.Cut(option, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), wantedKey) {
			return true
		}
	}
	return false
}

func startCLIPersistentSSHTunnel(profile cliSSHProfile) (cliSSHTunnelState, error) {
	state, err := prepareCLIPersistentSSHTunnel(profile, true, 0)
	if err != nil {
		return state, err
	}
	return persistCLISSHTunnelState(state)
}

func prepareCLIPersistentSSHTunnel(profile cliSSHProfile, withRelay bool, previousUpstream int) (cliSSHTunnelState, error) {
	parent := cliSSHOperationContext(profile.operationContext)
	ctx, cancel := context.WithTimeout(parent, cliSSHConnectTimeout)
	defer cancel()
	profile.operationContext = ctx
	if err := ctx.Err(); err != nil {
		return cliSSHTunnelState{}, err
	}
	if controlPath, ok := findCLILiveSSHMaster(profile); ok {
		var state cliSSHTunnelState
		var err error
		if withRelay {
			state, err = prepareCLISSHMasterTunnel(profile, controlPath)
		} else {
			state, err = prepareCLISSHCapturedForward(profile, controlPath, previousUpstream)
		}
		if err != nil {
			return cliSSHTunnelState{}, fmt.Errorf(
				"reuse existing SSH connection %q: %w",
				profile.Name,
				err,
			)
		}
		state.operationContext = parent
		return state, nil
	}
	if candidate, ok := findCLILiveSSHSocks(profile); ok {
		capture := cliSSHSOCKSCaptureState(candidate, false)
		state, err := prepareCLISSHSocksTunnel(profile, candidate.SocksPort, capture, withRelay)
		if err != nil {
			return cliSSHTunnelState{}, fmt.Errorf(
				"reuse existing SSH SOCKS %q: %w",
				profile.Name,
				err,
			)
		}
		state.operationContext = parent
		return state, nil
	}
	if port := cliSSHReverseProfilePort(profile.Name); port != 0 {
		return cliSSHTunnelState{}, fmt.Errorf("SSH %q is waiting for the client to restore its -R forward on port %d", profile.Name, port)
	}
	kind := "persistent"
	if !withRelay {
		kind = "reconnect"
	}
	state, err := startCLISSHTunnel(profile, kind)
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	if !withRelay {
		state.Kind = "persistent"
		state.UpstreamPort = state.Port
	}
	state.operationContext = parent
	return state, nil
}

func configuredCLISSHLocalPort(profile cliSSHProfile, kind string) int {
	if kind != "persistent" && !cliSSHTunnelIsAttached(kind) {
		return 0
	}
	return profile.LocalPort
}

func configureCLISSHAskpass(
	command *exec.Cmd,
	identityPassphrase,
	password string,
) (func(), error) {
	if identityPassphrase == "" && password == "" {
		return func() {}, nil
	}
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return nil, err
	}
	if err := cleanupCLISSHAskpassSecrets(directory); err != nil {
		return nil, err
	}
	ownerStart, err := linuxProcessStartTime(os.Getpid())
	if err != nil {
		return nil, err
	}
	secret, err := os.CreateTemp(directory, fmt.Sprintf("askpass-%d-%s-*.secret", os.Getpid(), ownerStart))
	if err != nil {
		return nil, err
	}
	path := secret.Name()
	cleanup := func() { _ = secret.Close(); _ = os.Remove(path) }
	if err := secret.Chmod(0o600); err != nil {
		cleanup()
		return nil, err
	}
	data, err := json.Marshal(cliSSHAskpassSecrets{
		IdentityPassphrase: identityPassphrase,
		Password:           password,
	})
	if err != nil {
		cleanup()
		return nil, err
	}
	if _, err := secret.Write(data); err != nil {
		cleanup()
		return nil, err
	}
	if err := secret.Close(); err != nil {
		cleanup()
		return nil, err
	}
	executable, err := cliSSHAskpassExecutable()
	if err != nil {
		cleanup()
		return nil, err
	}
	command.Env = cliSSHAskpassEnvironment(os.Environ(), executable, path)
	return cleanup, nil
}

func cliSSHAskpassEnvironment(environment []string, executable, secretPath string) []string {
	replaced := map[string]bool{
		"SSH_ASKPASS":         true,
		"SSH_ASKPASS_REQUIRE": true,
		"DISPLAY":             true,
		"LC_ALL":              true,
		cliSSHAskpassFileEnv:  true,
	}
	result := make([]string, 0, len(environment)+len(replaced))
	for _, item := range environment {
		key, _, found := strings.Cut(item, "=")
		if found && replaced[key] {
			continue
		}
		result = append(result, item)
	}
	return append(
		result,
		"SSH_ASKPASS="+executable,
		"SSH_ASKPASS_REQUIRE=force",
		"DISPLAY=flclash-askpass",
		"LC_ALL=C",
		cliSSHAskpassFileEnv+"="+secretPath,
	)
}

func cleanupCLISSHAskpassSecrets(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var cleanupErrors []error
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "askpass-") ||
			!strings.HasSuffix(name, ".secret") {
			continue
		}
		path := filepath.Join(directory, name)
		owner := strings.SplitN(strings.TrimPrefix(strings.TrimSuffix(name, ".secret"), "askpass-"), "-", 3)
		if len(owner) == 3 {
			pid, _ := strconv.Atoi(owner[0])
			if cliSSHRecordedProcessAlive(pid, owner[1]) {
				continue
			}
		}
		info, err := os.Lstat(path)
		if err != nil {
			if !os.IsNotExist(err) {
				cleanupErrors = append(cleanupErrors, err)
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 ||
			!cliPathOwnedByCurrentUser(info) || info.Mode().Perm()&0o077 != 0 {
			cleanupErrors = append(
				cleanupErrors,
				fmt.Errorf("unsafe stale SSH askpass secret %q", path),
			)
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(
				cleanupErrors,
				fmt.Errorf("remove stale SSH askpass secret %q: %w", path, err),
			)
		}
	}
	return errors.Join(cleanupErrors...)
}

func cliSSHAskpassCommand(args []string) error {
	path := os.Getenv(cliSSHAskpassFileEnv)
	answer, err := cliSSHAskpassAnswer(strings.Join(args, " "), path)
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, answer)
	return err
}

func cliSSHAskpassAnswer(prompt, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !cliPathOwnedByCurrentUser(info) || info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("unsafe SSH askpass secret")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var secrets cliSSHAskpassSecrets
	if err := json.Unmarshal(data, &secrets); err != nil {
		return "", errors.New("invalid SSH askpass secret")
	}
	lowerPrompt := strings.ToLower(prompt)
	switch {
	case strings.Contains(lowerPrompt, "passphrase"):
		if secrets.IdentityPassphrase == "" {
			return "", errors.New("no private key passphrase is saved")
		}
		return secrets.IdentityPassphrase, nil
	case strings.Contains(lowerPrompt, "password"):
		if secrets.Password == "" {
			return "", errors.New("no SSH password is saved")
		}
		return secrets.Password, nil
	default:
		return "", errors.New("unsupported SSH authentication prompt")
	}
}

func allocateCLISSHPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func allocateCLISSHPublicPort(avoid int) (int, error) {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		port, err := allocateCLISSHPort()
		if err != nil {
			return 0, err
		}
		if port != avoid {
			return port, nil
		}
		lastErr = fmt.Errorf("local proxy port %d is the SSH forward", port)
	}
	if lastErr == nil {
		lastErr = errors.New("could not allocate a local proxy port")
	}
	return 0, lastErr
}

func checkCLISSHPortAvailable(port int) error {
	listener, err := net.Listen(
		"tcp4",
		net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
	)
	if err != nil {
		return fmt.Errorf("local proxy port %d is already in use: %w", port, err)
	}
	return listener.Close()
}

func waitCLISSHPortAvailable(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		lastErr = checkCLISSHPortAvailable(port)
		if lastErr == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return lastErr
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// rebindCLISSHPublicPort moves the public HTTP/SOCKS relay. port 0 allocates
// one now and leaves the saved port on auto. A live tunnel keeps its SSH
// session and hidden forward; only the local relay process is restarted.
func rebindCLISSHPublicPort(name string, port int) (cliSSHTunnelState, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return cliSSHTunnelState{}, errors.New("SSH profile name is required")
	}
	if port < 0 || port > 65535 {
		return cliSSHTunnelState{}, fmt.Errorf("invalid local proxy port %d", port)
	}
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	defer lock.release()
	state, active, err := activeCLIPersistentSSHTunnelForOperation()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	if !active || !strings.EqualFold(state.Name, name) {
		if err := setCLISSHProfileLocalPort(name, port); err != nil {
			return cliSSHTunnelState{}, err
		}
		return cliSSHTunnelState{Name: name, Port: port}, nil
	}
	savedPort := port
	if port == 0 {
		allocated, allocErr := allocateCLISSHPublicPort(state.UpstreamPort)
		if allocErr != nil {
			return state, allocErr
		}
		port = allocated
	}
	if port == state.Port {
		if err := setCLISSHProfileLocalPort(name, savedPort); err != nil {
			return state, err
		}
		return state, nil
	}
	if state.UpstreamPort < 1 || state.UpstreamPort > 65535 {
		return state, errors.New("SSH forward port is unavailable")
	}
	if port == state.UpstreamPort {
		return state, fmt.Errorf("local proxy port %d is the SSH forward", port)
	}
	if err := waitCLISSHPortAvailable(port, time.Second); err != nil {
		return state, err
	}
	previous := state
	if err := stopCLISSHRelay(state); err != nil && cliSSHRelayProcessAlive(state.RelayPID) {
		return previous, err
	}
	state.Port = port
	state.RelayPID = 0
	state.RelayControl = ""
	if err := startCLISSHRelayForOperation(&state); err != nil {
		restore := previous
		restore.RelayPID = 0
		restore.RelayControl = ""
		var restoreErr error
		if waitErr := waitCLISSHPortAvailable(restore.Port, time.Second); waitErr != nil {
			restoreErr = waitErr
		} else if startErr := startCLISSHRelayForOperation(&restore); startErr != nil {
			restoreErr = startErr
		} else if restore.StatePath != "" {
			restoreErr = saveCLISSHTunnelState(restore)
		}
		if restoreErr != nil {
			return previous, errors.Join(err, fmt.Errorf("restore SSH proxy port: %w", restoreErr))
		}
		return previous, err
	}
	if state.StatePath != "" {
		if err := saveCLISSHTunnelState(state); err != nil {
			return state, err
		}
	}
	if err := setCLISSHProfileLocalPort(name, savedPort); err != nil {
		return state, err
	}
	return state, nil
}

func ensureCLISSHRuntimeDirectory() (string, error) {
	base, err := ensureCLIRuntimeDirectory()
	if err != nil {
		return "", err
	}
	directory := filepath.Join(base, cliSSHRuntimeDirectoryName)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !cliPathOwnedByCurrentUser(info) {
		return "", fmt.Errorf("unsafe SSH runtime directory %q", directory)
	}
	if info.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(directory, 0o700)
	}
	return directory, nil
}

func ensureCLISSHSocketDirectory(runtimeDirectory string) (string, error) {
	maximumPath := len((syscall.RawSockaddrUnix{}).Path) - 1
	probePath := filepath.Join(runtimeDirectory, "ctl-0000000000000000.sock")
	// OpenSSH creates a temporary control socket with an additional random
	// suffix before atomically moving it into place.
	if len(probePath)+24 <= maximumPath {
		return runtimeDirectory, nil
	}
	digest := sha256.Sum256([]byte(runtimeDirectory))
	directory := filepath.Join(
		"/tmp",
		fmt.Sprintf("flclash-ssh-%d-%x", os.Getuid(), digest[:4]),
	)
	if err := os.Mkdir(directory, 0o700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		!cliPathOwnedByCurrentUser(info) {
		return "", fmt.Errorf("unsafe SSH socket directory %q", directory)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(directory, 0o700); err != nil {
			return "", err
		}
	}
	return directory, nil
}

func lockCLISSHTunnelOperation() (*cliFileLock, error) {
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return nil, err
	}
	return lockCLISSHRuntimeOperation(directory)
}

func lockCLISSHRuntimeOperation(directory string) (*cliFileLock, error) {
	lock, err := acquireCLIFileLock(
		filepath.Join(directory, "operation.lock"),
		cliProcessOwner{
			Kind:      "ssh-tunnel",
			PID:       os.Getpid(),
			StartedAt: time.Now(),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("another SSH tunnel operation is running: %w", err)
	}
	return lock, nil
}

func cliSSHTunnelAlive(sshPath string, state cliSSHTunnelState) bool {
	if state.Kind == cliSSHAttachedSOCKSKind {
		return cliSSHTunnelReady(state)
	}
	if state.Port < 1 || state.ControlPath == "" {
		return false
	}
	if !cliSSHMasterAlive(sshPath, state) {
		return false
	}
	return cliSSHTunnelReady(state)
}

func cliSSHTunnelReady(state cliSSHTunnelState) bool {
	if state.RelayControl != "" || state.RelayPID > 0 ||
		(state.UpstreamPort > 0 && (state.Kind == "persistent" || cliSSHTunnelIsAttached(state.Kind))) {
		return cliSSHRelayReady(state)
	}
	return cliSSHSOCKSReady(state.Port)
}

func cliSSHSOCKSReady(port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		connection, err := net.DialTimeout(
			"tcp",
			net.JoinHostPort(host, strconv.Itoa(port)),
			250*time.Millisecond,
		)
		if err == nil {
			_ = connection.Close()
			return true
		}
	}
	return false
}

func probeCLISSHSOCKS(port int, timeout time.Duration) error {
	return probeCLISSHSOCKSContext(context.Background(), port, timeout)
}

func probeCLISSHSOCKSContext(ctx context.Context, port int, timeout time.Duration) error {
	if port < 1 || port > 65535 {
		return errors.New("SSH SOCKS5 port is invalid")
	}
	var last error
	for _, host := range []string{"127.0.0.1", "::1"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		probeCtx, cancel := context.WithTimeout(ctx, timeout)
		err := probeCLISSHSOCKSAddress(probeCtx, net.JoinHostPort(host, strconv.Itoa(port)))
		cancel()
		if err == nil {
			return nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("SSH SOCKS5 port is not accepting connections")
	}
	return last
}

func probeCLIHTTPProxy(port int, timeout time.Duration) error {
	if port < 1 || port > 65535 {
		return errors.New("SSH HTTP proxy port is invalid")
	}
	var last error
	for _, host := range []string{"127.0.0.1", "::1"} {
		if err := probeCLIHTTPProxyHost(host, port, timeout); err == nil {
			return nil
		} else {
			last = err
		}
	}
	if last == nil {
		last = errors.New("SSH HTTP proxy is not accepting connections")
	}
	return last
}

func probeCLIHTTPProxyHost(host string, port int, timeout time.Duration) error {
	connection, err := net.DialTimeout(
		"tcp",
		net.JoinHostPort(host, strconv.Itoa(port)),
		timeout,
	)
	if err != nil {
		return err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(
		connection,
		"GET / HTTP/1.1\r\nHost: probe\r\nConnection: close\r\n\r\n",
	); err != nil {
		return err
	}
	status, err := bufio.NewReader(connection).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(status, "HTTP/1.") {
		return errors.New("listener is not an HTTP proxy")
	}
	return nil
}

func probeCLISSHSOCKSAddress(ctx context.Context, address string) error {
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	if _, err := connection.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(connection, reply); err != nil {
		return err
	}
	if reply[0] != 5 {
		return errors.New("listener is not SOCKS5")
	}
	if reply[1] != 0 {
		return errors.New("SOCKS5 authentication is required")
	}
	return nil
}

func saveCLISSHLastError(name, message string) error {
	name = strings.TrimSpace(name)
	message = strings.TrimSpace(message)
	if name == "" || message == "" {
		return nil
	}
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return err
	}
	data, err := json.Marshal(cliSSHLastError{
		Name:  name,
		Error: truncateTUI(message, 320),
		At:    time.Now(),
	})
	if err != nil {
		return err
	}
	return writeCLISSHFileAtomically(
		filepath.Join(directory, cliSSHLastErrorFile),
		append(data, '\n'),
	)
}

func clearCLISSHLastError(name string) error {
	lastError, err := loadCLISSHLastError()
	if err != nil || lastError.Name == "" {
		return err
	}
	if name != "" && !strings.EqualFold(lastError.Name, name) {
		return nil
	}
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(directory, cliSSHLastErrorFile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func loadCLISSHLastError() (cliSSHLastError, error) {
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHLastError{}, err
	}
	data, err := os.ReadFile(filepath.Join(directory, cliSSHLastErrorFile))
	if os.IsNotExist(err) {
		return cliSSHLastError{}, nil
	}
	if err != nil {
		return cliSSHLastError{}, err
	}
	var lastError cliSSHLastError
	if err := json.Unmarshal(data, &lastError); err != nil {
		return cliSSHLastError{}, err
	}
	return lastError, nil
}

type cliSSHMasterStatus byte

const (
	cliSSHMasterDead cliSSHMasterStatus = iota
	cliSSHMasterAliveStatus
	cliSSHMasterUnknown
)

func inspectCLISSHMaster(sshPath string, state cliSSHTunnelState) cliSSHMasterStatus {
	if state.ControlPath == "" {
		return cliSSHMasterDead
	}
	if _, err := os.Lstat(state.ControlPath); err != nil {
		if os.IsNotExist(err) {
			return cliSSHMasterDead
		}
		return cliSSHMasterUnknown
	}
	ctx, cancel := context.WithTimeout(cliSSHOperationContext(state.operationContext), 3*time.Second)
	defer cancel()
	check := exec.CommandContext(
		ctx,
		sshPath,
		cliSSHControlOperationArguments(state, "check")...,
	)
	check.WaitDelay = time.Second
	err := runCLISSHProbe(check)
	if err == nil {
		return cliSSHMasterAliveStatus
	}
	if ctx.Err() != nil {
		return cliSSHMasterUnknown
	}
	return cliSSHMasterDead
}

func cliSSHMasterAlive(sshPath string, state cliSSHTunnelState) bool {
	return inspectCLISSHMaster(sshPath, state) != cliSSHMasterDead
}

func saveCLISSHTunnelState(state cliSSHTunnelState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeCLISSHFileAtomically(state.StatePath, append(data, '\n'))
}
func loadCLISSHTunnelState(path string) (cliSSHTunnelState, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !cliPathOwnedByCurrentUser(info) || info.Mode().Perm()&0o077 != 0 {
		return cliSSHTunnelState{}, fmt.Errorf("unsafe SSH runtime state %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	var state cliSSHTunnelState
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	state.StatePath = path
	return state, nil
}

func activeCLIPersistentSSHTunnel() (cliSSHTunnelState, bool, error) {
	return inspectCLIPersistentSSHTunnel(false)
}

func activeCLIPersistentSSHTunnelLocked() (cliSSHTunnelState, bool, error) {
	return inspectCLIPersistentSSHTunnel(true)
}

func inspectCLIPersistentSSHTunnel(ownsOperationLock bool) (cliSSHTunnelState, bool, error) {
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHTunnelState{}, false, err
	}
	path := filepath.Join(directory, cliSSHPersistentStateFile)
	state, err := loadCLISSHTunnelState(path)
	if os.IsNotExist(err) {
		return cliSSHTunnelState{}, false, nil
	}
	if err != nil {
		return state, false, err
	}
	if _, supervised := cliSSHRecoveryStatus(state); supervised {
		return state, true, nil
	}
	if state.Kind == cliSSHAttachedSOCKSKind {
		if cliSSHSOCKSReady(cliSSHUpstreamPort(state)) {
			return state, true, nil
		}
		if !ownsOperationLock {
			return cleanCLIPersistentSSHTunnelUnderLock(state)
		}
		if err := stopCLISSHRelay(state); err != nil {
			return state, false, err
		}
		_ = os.Remove(path)
		if state.AutoCreated && state.Name != "" {
			_ = deleteCLISSHProfileConfigOnly(state.Name)
		}
		return cliSSHTunnelState{}, false, nil
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return state, false,
			errors.New("OpenSSH client `ssh` is required to inspect the SSH tunnel")
	}
	switch inspectCLISSHMaster(sshPath, state) {
	case cliSSHMasterDead:
		if !ownsOperationLock {
			return cleanCLIPersistentSSHTunnelUnderLock(state)
		}
		if err := stopCLISSHRelay(state); err != nil {
			return state, false, err
		}
		if !cliSSHTunnelOwnsMaster(state) {
			_ = cancelCLISSHDynamicForward(sshPath, state)
		} else if state.ControlPath != "" {
			_ = os.Remove(state.ControlPath)
		}
		_ = os.Remove(path)
		return cliSSHTunnelState{}, false, nil
	default:
		return state, true, nil
	}
}

func cleanCLIPersistentSSHTunnelUnderLock(observed cliSSHTunnelState) (cliSSHTunnelState, bool, error) {
	lock, err := lockCLISSHTunnelOperation()
	if err != nil {
		var busy *cliLockBusyError
		if errors.As(err, &busy) {
			// A switch owns this path. Keep the last view until it completes;
			// never unlink a new tunnel based on a stale status snapshot.
			return observed, true, nil
		}
		return observed, false, err
	}
	defer lock.release()
	return activeCLIPersistentSSHTunnelLocked()
}

func stopCLIStateTunnel(state cliSSHTunnelState) error {
	// Cleanup must run even after the operation that acquired the resources has
	// been canceled. Its control helpers have their own short deadline.
	state.operationContext = nil
	if state.Kind == cliSSHAttachedSOCKSKind {
		return stopCLISSHAttachedSOCKS(state)
	}
	if !cliSSHTunnelOwnsMaster(state) {
		return stopCLIAttachedTunnel(state)
	}
	var cleanupErrors []error
	if err := stopCLISSHRelay(state); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("stop SSH traffic meter: %w", err))
	}
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		cleanupErrors = append(cleanupErrors, errors.New("OpenSSH client `ssh` is required to stop the SSH tunnel"))
		return errors.Join(cleanupErrors...)
	}
	if cliSSHMasterAlive(sshPath, state) {
		command := exec.Command(
			sshPath,
			cliSSHControlOperationArguments(state, "exit")...,
		)
		if err := runCLISSHCommand(command, "ssh_disconnect", false); err != nil &&
			cliSSHMasterAlive(sshPath, state) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("stop SSH tunnel %q: %w", state.Name, err))
		}
		deadline := time.Now().Add(time.Second)
		for cliSSHMasterAlive(sshPath, state) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if cliSSHMasterAlive(sshPath, state) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("SSH tunnel %q did not stop", state.Name))
			return errors.Join(cleanupErrors...)
		}
	}
	if state.ControlPath != "" {
		if len(cleanupErrors) > 0 {
			return errors.Join(cleanupErrors...)
		}
		if err := os.Remove(state.ControlPath); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove SSH control socket: %w", err))
		}
	}
	if state.StatePath != "" {
		if len(cleanupErrors) > 0 {
			return errors.Join(cleanupErrors...)
		}
		if err := os.Remove(state.StatePath); err != nil && !os.IsNotExist(err) {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove SSH runtime state: %w", err))
		}
	}
	return errors.Join(cleanupErrors...)
}

func stopAllCLISSHTunnels() error {
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return err
	}
	shutdown, err := lockCLISSHShutdown(directory)
	if err != nil {
		return err
	}
	defer shutdown.release()
	lock, err := waitCLISSHTunnelOperationLock(15 * time.Second)
	if err != nil {
		return err
	}
	defer lock.release()
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var stopErrors []error
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == cliSSHLastErrorFile || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		state, stateErr := loadCLISSHTunnelState(path)
		if stateErr == nil {
			if err := stopCLIStateTunnelForOperation(state); err != nil {
				stopErrors = append(stopErrors, err)
			}
		} else if !os.IsNotExist(stateErr) {
			stopErrors = append(
				stopErrors,
				fmt.Errorf("inspect SSH runtime state %q: %w", path, stateErr),
			)
		}
	}
	if err := cleanupCLISSHAskpassSecrets(directory); err != nil {
		stopErrors = append(stopErrors, err)
	}
	return errors.Join(stopErrors...)
}

func lockCLISSHShutdown(directory string) (*cliFileLock, error) {
	path := filepath.Join(directory, cliSSHShutdownLockFile)
	owner := cliProcessOwner{Kind: "ssh-shutdown", PID: os.Getpid(), StartedAt: time.Now()}
	deadline := time.Now().Add(time.Second)
	for {
		lock, err := acquireCLIFileLock(path, owner)
		var busy *cliLockBusyError
		if !errors.As(err, &busy) || time.Now().After(deadline) {
			return lock, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runCLICommandWithSSHProxy(args []string, port int) error {
	if len(args) == 0 {
		return errors.New("flc ssh requires a local command")
	}
	executable, err := exec.LookPath(args[0])
	if err != nil {
		return fmt.Errorf("command not found or cannot be executed: %q (%v)", args[0], err)
	}
	args = cliWrappedCommandArguments(executable, args)
	proxyURL := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	command := exec.Command(executable, args[1:]...)
	command.Args, command.Env = args, cliProxyEnvironment(os.Environ(), proxyURL)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	command.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := command.Start(); err != nil {
		return fmt.Errorf("cannot start command %q: %w", args[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	interrupt := make(chan os.Signal, 2)
	signal.Notify(interrupt, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(interrupt)
	var result error
	select {
	case result = <-done:
	case received := <-interrupt:
		_ = command.Process.Signal(received)
		select {
		case <-done:
		case <-time.After(cliExitTerminatePeriod):
			_ = command.Process.Kill()
			<-done
		}
		if received == syscall.SIGINT {
			return &cliExitCodeError{code: 130}
		}
		return &cliExitCodeError{code: 143}
	}
	if result != nil {
		var exitError *exec.ExitError
		if errors.As(result, &exitError) {
			code := exitError.ExitCode()
			if status, ok := exitError.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				code = 128 + int(status.Signal())
			}
			return &cliExitCodeError{code: code}
		}
		return fmt.Errorf("command %q failed: %w", args[0], result)
	}
	return nil
}
