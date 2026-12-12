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
	"sync"
	"sync/atomic"
	"time"
)

const (
	cliSSHRecoveryPoll = 2 * time.Second
	// An explicitly selected -R listener may need a round trip over a busy
	// SSH connection. Discovery of unrelated ports keeps its short deadline.
	cliSSHGreetingTimeout = 3 * time.Second
)

// Each route belongs to one SSH transport. The relay listeners and their
// counters survive while this route is unavailable or being replaced.
type cliSSHRelayRoute struct {
	state       cliSSHTunnelState
	address     string
	retryPaused bool
	dialFailed  atomic.Bool

	directMu sync.Mutex
	directOK bool
}

func (route *cliSSHRelayRoute) verifyDirect(ctx context.Context) error {
	route.directMu.Lock()
	defer route.directMu.Unlock()
	if route.directOK {
		return nil
	}
	state := route.state
	state.operationContext = ctx
	if err := requireCLISSHDirectExit(state); err != nil {
		return err
	}
	route.directOK = true
	return nil
}

func (r *cliSSHRelay) setSSHRoute(state cliSSHTunnelState, address string, paused bool) {
	old := r.route.Load()
	if old != nil && sameCLISSHForward(old.state, state) &&
		old.address == address && old.retryPaused == paused {
		return
	}
	r.route.Store(&cliSSHRelayRoute{state: state, address: address, retryPaused: paused})
	if old != nil {
		r.closeRouteFlows(old)
	}
}

func sameCLISSHForward(a, b cliSSHTunnelState) bool {
	return a.RelayControl == b.RelayControl && a.RelayPID == b.RelayPID &&
		a.Port == b.Port && a.UpstreamPort == b.UpstreamPort && a.ControlPath == b.ControlPath &&
		a.StartedAt.Equal(b.StartedAt)
}

func (r *cliSSHRelay) superviseSSH(ctx context.Context) {
	deadline := time.Now().Add(cliSSHConnectTimeout)
	for ctx.Err() == nil {
		state, err := loadCLISSHTunnelState(r.recoveryPath)
		// Initial connect and relay rebind publish the ownership record only
		// after the control socket and both listeners are running.
		if err == nil && !state.Pending && state.Recover &&
			state.RelayPID == os.Getpid() && state.RelayControl == r.controlPath {
			r.watchSSHForward(ctx, state)
			return
		}
		if time.Now().After(deadline) {
			r.stop()
			return
		}
		if waitCLISSHOperation(ctx, 100*time.Millisecond) != nil {
			return
		}
	}
}

func (r *cliSSHRelay) watchSSHForward(ctx context.Context, initial cliSSHTunnelState) {
	type recoveryAttempt struct {
		state  cliSSHTunnelState
		cancel context.CancelFunc
		done   chan error
	}
	var attempt *recoveryAttempt
	defer func() {
		if attempt != nil {
			attempt.cancel()
			<-attempt.done
		}
	}()
	state := initial
	var listener cliSSHForwardListener
	var nextAttempt time.Time
	retryDelay := cliSSHRecoveryPoll
	paused := false
	for ctx.Err() == nil {
		current, err := loadCLISSHTunnelState(r.recoveryPath)
		if err != nil || current.Pending || current.RelayPID != initial.RelayPID ||
			current.RelayControl != initial.RelayControl {
			r.stop()
			return
		}
		if !sameCLISSHForward(state, current) {
			if attempt != nil {
				attempt.cancel()
			}
			nextAttempt, retryDelay, paused = time.Time{}, cliSSHRecoveryPoll, false
			state = current
			listener = cliSSHForwardListener{}
		}
		if attempt != nil {
			select {
			case err := <-attempt.done:
				attempt.cancel()
				if err != nil && sameCLISSHForward(state, attempt.state) {
					paused = cliSSHRecoveryNeedsInput(err)
					if paused && ctx.Err() == nil {
						saveCLISSHRecoveryError(state, err)
					}
					nextAttempt = time.Now().Add(retryDelay)
					retryDelay = min(2*retryDelay, 30*time.Second)
				}
				attempt = nil
			default:
			}
		}

		previousRoute := r.route.Load()
		recheck := previousRoute != nil && previousRoute.dialFailed.Swap(false)
		listener = listener.check(ctx, state.UpstreamPort, recheck)
		if ctx.Err() != nil {
			return
		}
		if listener.address != "" && previousRoute != nil && previousRoute.address == "" &&
			state.Kind == cliSSHAttachedSOCKSKind && !capturedCLISSHForwardOwnerOK(state) {
			listener = cliSSHForwardListener{}
		}
		address := listener.address
		r.setSSHRoute(state, address, paused && address == "")
		if address != "" {
			if previousRoute != nil && previousRoute.address == "" {
				r.logSSHRecovery(state)
			}
			nextAttempt, retryDelay, paused = time.Time{}, cliSSHRecoveryPoll, false
		} else if attempt == nil && !state.Reverse && !paused && !time.Now().Before(nextAttempt) {
			// Keep observing the published transport while authentication is
			// underway. A foreground switch can install a newer route.
			attemptCtx, cancel := context.WithCancel(ctx)
			attempt = &recoveryAttempt{state: state, cancel: cancel, done: make(chan error, 1)}
			go func(pending *recoveryAttempt) {
				_, err := recoverCLISSHForward(attemptCtx, pending.state)
				pending.done <- err
			}(attempt)
		}
		if waitCLISSHOperation(ctx, cliSSHRecoveryPoll) != nil {
			return
		}
	}
}

func capturedCLISSHForwardOwnerOK(state cliSSHTunnelState) bool {
	owner := linuxLoopbackListenOwners()[state.UpstreamPort]
	// Some Linux hosts hide sshd's descriptors from the logged-in user.
	// For those, the explicitly selected loopback port is the identity.
	if owner == "" {
		return true
	}
	if state.Reverse {
		return isSSHDComm(owner)
	}
	return isOpenSSHClientName(owner)
}

func (r *cliSSHRelay) logSSHRecovery(state cliSSHTunnelState) {
	if r.policyHome != "" {
		appendCLIApplicationLog(r.policyHome, "INFO", "ssh_reconnect",
			fmt.Sprintf("SSH %s recovered on 127.0.0.1:%d", state.Name, state.Port))
	}
}

func readyCLISSHSOCKSAddress(ctx context.Context, port int) string {
	return (cliSSHForwardListener{}).check(ctx, port, false).address
}

// Only the supervisor owns this cache. A profile switch always invalidates it,
// including a switch which reuses the same port.
type cliSSHForwardListener struct {
	address string
	cookie  uint64
}

func (l cliSSHForwardListener) check(ctx context.Context, port int, recheck bool) cliSSHForwardListener {
	if port < 1 || port > 65535 {
		return cliSSHForwardListener{}
	}
	if l.address != "" {
		cookie := cliSSHListenerCookie(l.address)
		if l.cookie != 0 && cookie != 0 {
			if cookie != l.cookie {
				// A new listener took the port between polls. Retire the old
				// transport and require a fresh SOCKS and owner check.
				return cliSSHForwardListener{}
			}
			if !recheck {
				return l
			}
		}
		return l.probe(ctx, l.address, cookie)
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		if ctx.Err() != nil {
			break
		}
		address := net.JoinHostPort(host, strconv.Itoa(port))
		if listener := l.probe(ctx, address, cliSSHListenerCookie(address)); listener.address != "" {
			return listener
		}
	}
	return cliSSHForwardListener{}
}

func (l cliSSHForwardListener) probe(ctx context.Context, address string, cookie uint64) cliSSHForwardListener {
	probeCtx, cancel := context.WithTimeout(ctx, cliSSHGreetingTimeout)
	defer cancel()
	err := probeCLISSHSOCKSAddress(probeCtx, address)
	if err == nil {
		return cliSSHForwardListener{address: address, cookie: cookie}
	}
	// A new -R greeting travels through SSH. Its deadline says nothing
	// about established streams. Only trust a previously verified endpoint.
	if l.address == address && (probeCtx.Err() == context.DeadlineExceeded || os.IsTimeout(err)) {
		return l
	}
	return cliSSHForwardListener{}
}

func recoverCLISSHForward(ctx context.Context, old cliSSHTunnelState) (cliSSHTunnelState, error) {
	profile, err := loadCLISSHProfile(old.Name)
	if err != nil {
		return old, err
	}
	profile.operationContext = ctx
	var replacement cliSSHTunnelState
	switch old.Kind {
	case cliSSHAttachedSOCKSKind:
		var port int
		port, err = findCLISSHReplacementSOCKS(ctx, old, profile)
		replacement = cliSSHTunnelState{UpstreamPort: port, StartedAt: time.Now()}
	case cliSSHAttachedKind:
		replacement, err = recoverCLISSHAttachedMaster(ctx, old, profile)
	default:
		replacement, err = startCLISSHTunnel(profile, "reconnect")
	}
	if err != nil {
		return old, err
	}
	// Dial and authenticate outside the operation lock. Disconnect and exit
	// can cancel the relay without waiting for a blocked SSH login.
	lock, err := lockCLISSHRuntimeOperation(filepath.Dir(old.StatePath))
	if err != nil {
		return old, errors.Join(err, discardCLISSHReplacement(replacement))
	}
	defer lock.release()
	return commitCLISSHReplacement(ctx, old, replacement)
}

func discardCLISSHReplacement(replacement cliSSHTunnelState) error {
	if replacement.StatePath == "" {
		return nil
	}
	return stopCLIStateTunnel(replacement)
}

// Callers hold the same lock as connect, detach and full shutdown.
func commitCLISSHReplacement(ctx context.Context, old, replacement cliSSHTunnelState) (cliSSHTunnelState, error) {
	current, err := loadCLISSHTunnelState(old.StatePath)
	if err != nil {
		return old, errors.Join(err, discardCLISSHReplacement(replacement))
	}
	if err := ctx.Err(); err != nil {
		return old, errors.Join(err, discardCLISSHReplacement(replacement))
	}
	if !sameCLISSHForward(old, current) || current.Pending {
		return old, errors.Join(errors.New("SSH tunnel changed during reconnect"), discardCLISSHReplacement(replacement))
	}
	next := current
	next.UpstreamPort = cliSSHUpstreamPort(replacement)
	next.ControlPath = replacement.ControlPath
	next.StartedAt = replacement.StartedAt
	if replacement.StatePath != "" {
		next.OwnerPID, next.OwnerStart = replacement.OwnerPID, replacement.OwnerStart
	}
	if err := saveCLISSHTunnelState(next); err != nil {
		return old, errors.Join(err, discardCLISSHReplacement(replacement))
	}
	if replacement.StatePath != "" {
		_ = os.Remove(replacement.StatePath)
	}
	_ = clearCLISSHLastError(old.Name)
	if cliSSHTunnelOwnsMaster(current) ||
		(current.Kind == cliSSHAttachedKind && cliSSHSOCKSReady(current.UpstreamPort)) {
		// Stop only the old transport (or cancel its forwarded port).
		// The relay and the committed ownership record belong to next now.
		current.RelayControl, current.RelayPID, current.StatePath = "", 0, ""
		_ = stopCLIStateTunnel(current)
	}
	return next, nil
}

func findCLISSHReplacementSOCKS(ctx context.Context, old cliSSHTunnelState, profile cliSSHProfile) (int, error) {
	resetCachedLoopbackListenOwners()
	candidates := discoverLiveSSHSocksCandidates()
	if cliRunningOnWSL() {
		candidates = append(candidates, discoverWindowsSSHSocksCandidates()...)
	}
	jump := profile.Jump
	if old.CaptureJump != nil {
		jump = *old.CaptureJump
	}
	port := 0
	for _, candidate := range candidates {
		if !sshCaptureProfileMatches(profile, candidate) || old.Port == candidate.SocksPort ||
			old.DirectPort == candidate.SocksPort || jump != candidate.Jump {
			continue
		}
		if port != 0 && port != candidate.SocksPort {
			return 0, errors.New("more than one matching SSH SOCKS listener")
		}
		port = candidate.SocksPort
	}
	if readyCLISSHSOCKSAddress(ctx, port) == "" {
		return 0, errors.New("waiting for the captured SSH SOCKS listener")
	}
	return port, nil
}

func recoverCLISSHAttachedMaster(ctx context.Context, old cliSSHTunnelState, profile cliSSHProfile) (cliSSHTunnelState, error) {
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	controlPath := old.ControlPath
	old.operationContext = ctx
	if !cliSSHControlPathOwned(controlPath) ||
		inspectCLISSHMaster(sshPath, old) != cliSSHMasterAliveStatus {
		var found bool
		controlPath, found = findCLILiveSSHMaster(profile)
		if !found {
			return cliSSHTunnelState{}, errors.New("waiting for the captured SSH master")
		}
	}
	return prepareCLISSHCapturedForward(profile, controlPath, old.UpstreamPort)
}

func prepareCLISSHCapturedForward(profile cliSSHProfile, controlPath string, previousUpstream int) (cliSSHTunnelState, error) {
	ctx := cliSSHOperationContext(profile.operationContext)
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	port, err := allocateCLISSHPublicPort(previousUpstream)
	if err != nil {
		return cliSSHTunnelState{}, err
	}
	replacement := cliSSHTunnelState{
		Name:             profile.Name,
		Kind:             cliSSHAttachedKind,
		Destination:      formatCLISSHDestination(profile.Username, profile.Host),
		ControlPath:      controlPath,
		UpstreamPort:     port,
		StartedAt:        time.Now(),
		StatePath:        filepath.Join(directory, fmt.Sprintf("reconnect-%d-%d.json", os.Getpid(), time.Now().UnixNano())),
		operationContext: ctx,
	}
	if !cliSSHControlPathOwned(controlPath) || inspectCLISSHMaster(sshPath, replacement) != cliSSHMasterAliveStatus {
		return cliSSHTunnelState{}, errors.New("captured SSH master is unavailable")
	}
	if err := prepareCLISSHPendingState(&replacement); err != nil {
		return replacement, err
	}
	if err := addCLISSHDynamicForwardForOperation(sshPath, replacement); err != nil {
		// A control helper can fail before it adds anything or lose its reply
		// after adding the forward. Cancel only this allocated port if present.
		if !cliSSHSOCKSReady(port) {
			_ = os.Remove(replacement.StatePath)
			return replacement, err
		}
		return replacement, errors.Join(err, discardCLISSHReplacement(replacement))
	}
	if readyCLISSHSOCKSAddress(ctx, port) == "" {
		return replacement, errors.Join(errors.New("captured SSH forward is unavailable"), discardCLISSHReplacement(replacement))
	}
	return replacement, nil
}

func cliSSHRecoveryStatus(state cliSSHTunnelState) (cliSSHRelayStats, bool) {
	if !state.Recover || state.Pending {
		return cliSSHRelayStats{}, false
	}
	stats, live := cliSSHRelayStatus(state)
	if !stats.matchesForward(state) {
		stats.RetryPaused = false
	}
	return stats, live && stats.Recover
}

func cliSSHRecoveryError(state cliSSHTunnelState, paused bool) error {
	switch {
	case state.Reverse:
		return fmt.Errorf("SSH %q is waiting for the client to restore its -R forward on port %d", state.Name, state.UpstreamPort)
	case cliSSHTunnelIsAttached(state.Kind):
		return fmt.Errorf("SSH %q is waiting for the captured SSH connection to return", state.Name)
	case paused:
		if last, err := loadCLISSHLastError(); err == nil && strings.EqualFold(last.Name, state.Name) {
			return fmt.Errorf("SSH %q needs attention before it can reconnect: %s", state.Name, last.Error)
		}
		return fmt.Errorf("SSH %q needs attention; run flclash ssh connect %q", state.Name, state.Name)
	default:
		return fmt.Errorf("SSH %q is reconnecting; retry shortly", state.Name)
	}
}

func awaitCLISSHReplacement(ctx context.Context, old, replacement cliSSHTunnelState) (cliSSHTunnelState, bool, error) {
	state, err := commitCLISSHReplacement(ctx, old, replacement)
	if err != nil {
		return state, false, err
	}
	// The relay adopts the committed transport on its next health check.
	state, err = waitCLISSHRecovery(ctx, state)
	return state, false, err
}

// A new command can wait briefly for the same relay. It must never select
// another profile or start a new login in place of a captured reverse forward.
func waitCLISSHRecovery(ctx context.Context, old cliSSHTunnelState) (cliSSHTunnelState, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		state, err := loadCLISSHTunnelState(old.StatePath)
		if err != nil || state.RelayPID != old.RelayPID || state.RelayControl != old.RelayControl {
			return old, fmt.Errorf("SSH tunnel %q was disconnected while reconnecting", old.Name)
		}
		stats, supervised := cliSSHRecoveryStatus(state)
		if !supervised {
			return state, fmt.Errorf("SSH relay for %q stopped while reconnecting", state.Name)
		}
		if stats.UpstreamReady && stats.matchesForward(state) {
			return state, nil
		}
		if stats.RetryPaused {
			if profile, err := loadCLISSHProfile(state.Name); err == nil {
				var credential *cliSSHCredentialRequiredError
				if _, err := prepareCLISSHProfileCredentials(profile, cliSSHCredentials{}); errors.As(err, &credential) {
					return state, err
				}
			}
			return state, cliSSHRecoveryError(state, true)
		}
		if waitCLISSHOperation(ctx, 150*time.Millisecond) != nil {
			return state, cliSSHRecoveryError(state, false)
		}
	}
}

func cliSSHRecoveryNeedsInput(err error) bool {
	var credential *cliSSHCredentialRequiredError
	if errors.As(err, &credential) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, reason := range []string{
		"authentication failed", "permission denied", "too many authentication",
		"host key verification failed", "remote host identification has changed",
		"passphrase", "private key", "bad configuration option",
	} {
		if strings.Contains(message, reason) {
			return true
		}
	}
	return false
}

func saveCLISSHRecoveryError(state cliSSHTunnelState, cause error) {
	lock, err := lockCLISSHRuntimeOperation(filepath.Dir(state.StatePath))
	if err != nil {
		return
	}
	defer lock.release()
	if current, err := loadCLISSHTunnelState(state.StatePath); err == nil && sameCLISSHForward(state, current) {
		_ = saveCLISSHLastError(state.Name, cause.Error())
	}
}
