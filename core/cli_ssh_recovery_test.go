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

func TestSSHForwardListenerDoesNotOpenIdleChannels(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", "[::1]:0"} {
		t.Run(address, func(t *testing.T) {
			upstream, err := net.Listen("tcp", address)
			if err != nil {
				t.Skipf("loopback unavailable: %v", err)
			}
			defer upstream.Close()
			address := upstream.Addr().String()
			port := upstream.Addr().(*net.TCPAddr).Port
			if cliSSHListenerCookie(address) == 0 {
				t.Skip("kernel socket diagnostics unavailable")
			}
			var accepted atomic.Int32
			go func() {
				for {
					c, err := upstream.Accept()
					if err != nil {
						return
					}
					accepted.Add(1)
					_, _ = readCLIInboundSOCKS5(c)
					_ = c.Close()
				}
			}()
			ctx := context.Background()
			listener := (cliSSHForwardListener{}).check(ctx, port, false)
			if listener.address != address || listener.cookie == 0 {
				t.Fatalf("initial SOCKS verification failed: %+v", listener)
			}
			for range 3 {
				if next := listener.check(ctx, port, false); next != listener {
					t.Fatalf("unchanged listener was retired: %+v", next)
				}
			}
			if n := accepted.Load(); n != 1 {
				t.Fatalf("opened %d SSH channels, expected only the initial SOCKS check", n)
			}
			if next := listener.check(ctx, port, true); next != listener || accepted.Load() != 2 {
				t.Fatal("did not recheck SOCKS after a failed request")
			}
			_ = upstream.Close()
			replacement, err := net.Listen("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			defer replacement.Close()
			go acceptCLITestSOCKS(replacement)
			if next := listener.check(ctx, port, false); next.address != "" {
				t.Fatal("same-port replacement inherited verification from the retired listener")
			}
			if next := (cliSSHForwardListener{}).check(ctx, port, false); next.address != address || next.cookie == listener.cookie {
				t.Fatalf("replacement was not independently verified: %+v", next)
			}
		})
	}
}

func TestSSHSlowSOCKSGreetingPreservesVerifiedFlow(t *testing.T) {
	// Exercise the fallback used when socket diagnostics are unavailable.
	// Handle one real CONNECT, then leave new SOCKS greetings unanswered.
	socks := listenCLITestTCP(t)
	defer socks.Close()
	go func() {
		c, err := socks.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := readCLIInboundSOCKS5(c); err == nil && writeCLISOCKS5Reply(c, 0) == nil {
			_, _ = io.Copy(c, c)
		}
	}()
	listener := cliSSHForwardListener{address: socks.Addr().String()}
	state := cliSSHTunnelState{UpstreamPort: socks.Addr().(*net.TCPAddr).Port, RelayPID: os.Getpid(), Reverse: true}
	relay := &cliSSHRelay{}
	relay.setSSHRoute(state, listener.address, false)
	public := listenCLITestTCP(t)
	defer public.Close()
	go func() { _ = relay.acceptLoop(public, true) }()
	stream := dialCLITestHTTPConnect(t, public.Addr().(*net.TCPAddr).Port, "test.invalid:443")
	defer stream.Close()
	echo := func() {
		t.Helper()
		_ = stream.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(stream, "data"); err != nil {
			t.Fatal(err)
		}
		var buf [4]byte
		if _, err := io.ReadFull(stream, buf[:]); err != nil || string(buf[:]) != "data" {
			t.Fatalf("lost established stream: %q (%v)", buf, err)
		}
	}
	echo()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if conn, route, err := relay.dialRelayTarget(ctx, "test.invalid:443", true); err == nil || conn != nil || route == nil || !route.dialFailed.Load() {
		t.Fatal("failed dial did not request a SOCKS recheck")
	}
	probeCtx, endProbe := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer endProbe()
	next := listener.probe(probeCtx, listener.address, 0)
	relay.setSSHRoute(state, next.address, false)
	echo()
	if !relay.stats().UpstreamReady || relay.stats().Connections != 1 {
		t.Fatal("slow greeting retired the active route")
	}
	firstCtx, endFirst := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer endFirst()
	if first := (cliSSHForwardListener{}).probe(firstCtx, listener.address, 0); first.address != "" {
		t.Fatal("trusted a new listener without completing a greeting")
	}
	_ = socks.Close()
	if next := listener.check(context.Background(), state.UpstreamPort, false); next.address != "" {
		t.Fatal("lost listener remained ready")
	}
}

func TestSSHSlowReverseListenerCanRecover(t *testing.T) {
	upstream := listenCLITestTCP(t)
	defer upstream.Close()
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		time.Sleep(1450 * time.Millisecond)
		_, _ = readCLIInboundSOCKS5(c)
	}()
	port := upstream.Addr().(*net.TCPAddr).Port
	if got := readyCLISSHSOCKSAddress(context.Background(), port); got != upstream.Addr().String() {
		t.Fatalf("slow but usable SSH forward did not recover, got %q", got)
	}
}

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
