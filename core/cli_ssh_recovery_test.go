//go:build linux && !cgo && cli

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestSSHReverseCaptureKeepsProxyAcrossDisconnect(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	previousRuntime := cliRuntimeDirectoryOverride
	cliRuntimeDirectoryOverride = t.TempDir()
	t.Cleanup(func() { cliRuntimeDirectoryOverride = previousRuntime })

	upstream := listenCLITestTCP(t)
	defer upstream.Close()
	go acceptCLITestSOCKS(upstream)
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		t.Fatal(err)
	}
	profile := cliSSHProfile{Name: "reverse", Username: "user", Host: "127.0.0.1", Port: 22}
	if err := addCLISSHProfile(profile); err != nil {
		t.Fatal(err)
	}
	state := cliSSHTunnelState{
		Name: profile.Name, Kind: cliSSHAttachedSOCKSKind, Reverse: true,
		AutoCreated: true, Recover: true, StartedAt: time.Now(),
		Port: availableCLITestPort(t), UpstreamPort: upstream.Addr().(*net.TCPAddr).Port,
		RelayControl: filepath.Join(t.TempDir(), "relay.sock"), RelayPID: os.Getpid(),
		StatePath: filepath.Join(directory, cliSSHPersistentStateFile),
	}
	previousOwners := linuxLoopbackListenOwners
	var rejectOwner atomic.Bool
	rejected := make(chan struct{}, 1)
	linuxLoopbackListenOwners = func() map[int]string {
		if rejectOwner.Load() {
			select {
			case rejected <- struct{}{}:
			default:
			}
			return map[int]string{state.UpstreamPort: "mihomo"}
		}
		return map[int]string{state.UpstreamPort: "sshd-session"}
	}
	t.Cleanup(func() { linuxLoopbackListenOwners = previousOwners })
	if err := saveCLISSHTunnelState(state); err != nil {
		t.Fatal(err)
	}
	relay := &cliSSHRelay{
		listenPort: state.Port, upstreamPort: state.UpstreamPort, controlPath: state.RelayControl,
		recoveryPath: state.StatePath, startedAt: time.Now(), shutdown: make(chan struct{}),
	}
	done := make(chan error, 1)
	go func() { done <- relay.run() }()
	t.Cleanup(func() {
		_, _ = queryCLISSHRelay(state, "shutdown")
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("recovery relay did not shut down")
		}
	})
	waitSSHRecoveryTestStatus(t, state, true)

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "through SSH")
	}))
	defer origin.Close()
	proxy, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", state.Port))
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	get := func(want int) {
		t.Helper()
		response, err := client.Get(origin.URL)
		if err != nil {
			t.Fatalf("request through unchanged proxy: %v", err)
		}
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want || (want == http.StatusOK && string(payload) != "through SSH") {
			t.Fatalf("got %d %q (%v), want %d", response.StatusCode, payload, err, want)
		}
	}
	get(http.StatusOK)

	stream := dialCLITestHTTPConnect(t, state.Port, origin.Listener.Addr().String())
	defer stream.Close()
	_ = upstream.Close()
	waitSSHRecoveryTestStatus(t, state, false)
	_ = stream.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := stream.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("stream on the retired SSH transport stayed open: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		flows, err := queryCLISSHRelayFlows(state)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(flows, func(flow cliSSHRelayFlow) bool { return flow.Active }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retired SSH transport kept active connections: %+v", flows)
		}
		time.Sleep(10 * time.Millisecond)
	}
	get(http.StatusBadGateway)
	profiles, err := loadCLISSHProfileViews()
	if err != nil || len(profiles) != 1 || !profiles[0].Recovering || !profiles[0].Reverse {
		t.Fatalf("lost the captured profile or did not report the outage: %+v (%v)", profiles, err)
	}
	replacement, err := net.Listen("tcp4", upstream.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	rejectOwner.Store(true)
	go acceptCLITestSOCKS(replacement)
	select {
	case <-rejected:
		get(http.StatusBadGateway)
	case <-time.After(6 * time.Second):
		t.Fatal("did not check the owner of the replacement listener")
	}
	rejectOwner.Store(false)
	recovered, err := waitCLISSHRecovery(context.Background(), state)
	if err != nil || recovered.RelayPID != state.RelayPID || recovered.Port != state.Port {
		t.Fatalf("did not resume through original relay: %+v (%v)", recovered, err)
	}
	get(http.StatusOK)

	anotherForward := listenCLITestTCP(t)
	defer anotherForward.Close()
	go acceptCLITestSOCKS(anotherForward)
	anotherPort := anotherForward.Addr().(*net.TCPAddr).Port
	selected, already, err := attachCLISSHSocksProfile(profile, anotherPort, cliSSHTunnelState{Reverse: true})
	if err != nil || already || selected.UpstreamPort != anotherPort ||
		selected.Port != state.Port || selected.RelayPID != state.RelayPID {
		t.Fatalf("Capture ignored the explicitly selected listener: %+v already=%v err=%v", selected, already, err)
	}
	get(http.StatusOK)
}

func waitSSHRecoveryTestStatus(t *testing.T, state cliSSHTunnelState, ready bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := queryCLISSHRelay(state, "status")
		if err == nil && stats.Recover && stats.UpstreamReady == ready &&
			stats.ListenPort == state.Port {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("SSH recovery did not report ready=%v", ready)
}

func TestSSHStrictDirectRechecksAfterReconnect(t *testing.T) {
	previousProbe := probeCLISSHRemoteForCommand
	t.Cleanup(func() { probeCLISSHRemoteForCommand = previousProbe })
	var probes []string
	probeCLISSHRemoteForCommand = func(state cliSSHTunnelState) (cliSSHRemoteProbe, error) {
		probes = append(probes, state.ControlPath)
		return cliSSHRemoteProbe{
			ProtocolVersion: cliSSHRemoteProbeVersion,
			Available:       true,
			DirectAllowed:   state.ControlPath == "original",
		}, nil
	}
	relay := &cliSSHRelay{}
	state := cliSSHTunnelState{ControlPath: "original", UpstreamPort: 12345}
	relay.setSSHRoute(state, "127.0.0.1:12345", false)
	if err := relay.route.Load().verifyDirect(context.Background()); err != nil {
		t.Fatal(err)
	}
	relay.setSSHRoute(state, "127.0.0.1:12345", false)
	if err := relay.route.Load().verifyDirect(context.Background()); err != nil {
		t.Fatal(err)
	}
	state.ControlPath = "replacement"
	relay.setSSHRoute(state, "127.0.0.1:12345", false)
	if err := relay.route.Load().verifyDirect(context.Background()); err == nil {
		t.Fatal("direct traffic was authorized using the old SSH host probe")
	}
	if len(probes) != 2 || probes[0] != "original" || probes[1] != "replacement" {
		t.Fatalf("unexpected SSH probes: %v", probes)
	}
}
