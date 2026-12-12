//go:build linux && !cgo && cli

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/proxy"
)

const (
	cliSSHRelayControlTimeout  = 2 * time.Second
	cliSSHRelayClosedFlowLimit = 256
	cliSSHFlowIDPrefix         = "ssh:"
)

type cliSSHRelayStats struct {
	PID              int       `json:"pid"`
	StartedAt        time.Time `json:"started_at"`
	ListenPort       int       `json:"listen_port"`
	DirectListenPort int       `json:"direct_listen_port,omitempty"`
	UpstreamPort     int       `json:"upstream_port"`
	ForwardStartedAt time.Time `json:"forward_started_at,omitempty"`
	Recover          bool      `json:"recover,omitempty"`
	UpstreamReady    bool      `json:"upstream_ready,omitempty"`
	RetryPaused      bool      `json:"retry_paused,omitempty"`
	Upload           int64     `json:"upload"`
	Download         int64     `json:"download"`
	Connections      int64     `json:"connections"`
	OK               bool      `json:"ok"`
	Error            string    `json:"error,omitempty"`
}

type cliSSHRelayRequest struct {
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
}

type cliSSHRelayFlow struct {
	ID        string    `json:"id"`
	Host      string    `json:"host"`
	Network   string    `json:"network"`
	Chain     string    `json:"chain"`
	Upload    int64     `json:"upload"`
	Download  int64     `json:"download"`
	StartedAt time.Time `json:"started_at"`
	LastSeen  time.Time `json:"last_seen"`
	Active    bool      `json:"active"`
}

type cliSSHRelayFlowsReply struct {
	OK    bool              `json:"ok"`
	Error string            `json:"error,omitempty"`
	Flows []cliSSHRelayFlow `json:"flows,omitempty"`
}

type cliSSHRelayFlowState struct {
	id        string
	host      string
	chain     string
	client    net.Conn
	upstream  net.Conn
	route     *cliSSHRelayRoute
	closeOnce sync.Once
	upload    atomic.Int64
	download  atomic.Int64
	startedAt time.Time
}

type cliSSHRelay struct {
	listenPort       int
	directListenPort int
	upstreamPort     int
	recoveryPath     string
	route            atomic.Pointer[cliSSHRelayRoute]
	controlPath      string
	profile          string
	policyHome       string
	startedAt        time.Time
	directListener   net.Listener
	dialUpstream     func(context.Context, int, string) (net.Conn, error)
	upload           atomic.Int64
	download         atomic.Int64
	connections      atomic.Int64
	flowSeq          atomic.Uint64
	shutdown         chan struct{}
	shutdownOnce     sync.Once
	listener         net.Listener
	control          net.Listener
	flowsMu          sync.Mutex
	active           map[string]*cliSSHRelayFlowState
	closed           []cliSSHRelayFlow
}

type cliSSHCountingWriter struct {
	writer  io.Writer
	counter *atomic.Int64
	extra   *atomic.Int64
}

func (w cliSSHCountingWriter) Write(data []byte) (int, error) {
	written, err := w.writer.Write(data)
	n := int64(written)
	if w.counter != nil {
		w.counter.Add(n)
	}
	if w.extra != nil {
		w.extra.Add(n)
	}
	return written, err
}

func runCLISSHRelayCommand(args []string) error {
	fs := flag.NewFlagSet("_ssh_relay", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listenPort := fs.Int("listen-port", 0, "public HTTP/SOCKS5 proxy port")
	upstreamPort := fs.Int("upstream-port", 0, "OpenSSH SOCKS5 port")
	controlPath := fs.String("control", "", "private control socket")
	profile := fs.String("profile", "", "SSH profile name")
	policyHome := fs.String("policy-home", "", "directory containing the SSH route list")
	guardState := fs.String("guard-state", "", "pending SSH ownership record")
	recoveryPath := fs.String("recover-state", "", "persistent SSH state to supervise")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *guardState != "" && fs.NArg() == 0 {
		return runCLISSHPendingGuard(*guardState)
	}
	if fs.NArg() != 0 || *listenPort < 1 || *listenPort > 65535 ||
		*upstreamPort < 1 || *upstreamPort > 65535 || *listenPort == *upstreamPort {
		return errors.New("invalid SSH relay ports")
	}
	if strings.TrimSpace(*controlPath) == "" || !filepath.IsAbs(*controlPath) {
		return errors.New("invalid SSH relay control socket")
	}
	if *recoveryPath != "" && (!filepath.IsAbs(*recoveryPath) ||
		filepath.Base(*recoveryPath) != cliSSHPersistentStateFile) {
		return errors.New("invalid SSH recovery state path")
	}
	home := filepath.Clean(strings.TrimSpace(*policyHome))
	if !filepath.IsAbs(home) {
		home = ""
	}
	relay := &cliSSHRelay{
		listenPort:   *listenPort,
		upstreamPort: *upstreamPort,
		recoveryPath: *recoveryPath,
		controlPath:  filepath.Clean(*controlPath),
		profile:      strings.TrimSpace(*profile),
		policyHome:   home,
		startedAt:    time.Now(),
		shutdown:     make(chan struct{}),
		active:       map[string]*cliSSHRelayFlowState{},
	}
	return relay.run()
}

func (r *cliSSHRelay) run() error {
	publicListener, err := net.Listen(
		"tcp",
		net.JoinHostPort("127.0.0.1", strconv.Itoa(r.listenPort)),
	)
	if err != nil {
		return err
	}
	// flc ssh and flc ssh -d share one relay process. The second listener has
	// route policy off so -d does not apply Skip SSH.
	directListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = publicListener.Close()
		return err
	}
	if tcp, ok := directListener.Addr().(*net.TCPAddr); ok {
		r.directListenPort = tcp.Port
	}
	r.directListener = directListener
	r.listener = publicListener
	_ = os.Remove(r.controlPath)
	controlListener, err := net.Listen("unix", r.controlPath)
	if err != nil {
		_ = publicListener.Close()
		_ = directListener.Close()
		return err
	}
	r.control = controlListener
	defer os.Remove(r.controlPath)
	defer publicListener.Close()
	defer directListener.Close()
	defer controlListener.Close()
	if err := os.Chmod(r.controlPath, 0o600); err != nil {
		return err
	}
	if r.recoveryPath != "" {
		r.route.Store(&cliSSHRelayRoute{
			state:   cliSSHTunnelState{UpstreamPort: r.upstreamPort},
			address: net.JoinHostPort("127.0.0.1", strconv.Itoa(r.upstreamPort)),
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.superviseSSH(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(interrupt)
	go r.acceptControl()
	errCh := make(chan error, 2)
	go func() { errCh <- r.acceptLoop(publicListener, true) }()
	go func() { errCh <- r.acceptLoop(directListener, false) }()
	for {
		select {
		case <-interrupt:
			r.stop()
			return nil
		case <-r.shutdown:
			return nil
		case acceptErr := <-errCh:
			if acceptErr != nil {
				r.stop()
				return acceptErr
			}
		}
	}
}

func (r *cliSSHRelay) acceptLoop(listener net.Listener, applyRoutePolicy bool) error {
	for {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			select {
			case <-r.shutdown:
				return nil
			default:
				return acceptErr
			}
		}
		go r.serveAccepted(connection, applyRoutePolicy)
	}
}

func (r *cliSSHRelay) stop() {
	r.shutdownOnce.Do(func() {
		close(r.shutdown)
		_ = r.closeFlows("all")
		if r.listener != nil {
			_ = r.listener.Close()
		}
		if r.directListener != nil {
			_ = r.directListener.Close()
		}
		if r.control != nil {
			_ = r.control.Close()
		}
	})
}

func (r *cliSSHRelay) acceptControl() {
	for {
		connection, err := r.control.Accept()
		if err != nil {
			return
		}
		go r.serveControl(connection)
	}
}

func (r *cliSSHRelay) serveControl(connection net.Conn) {
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(cliSSHRelayControlTimeout))
	var request cliSSHRelayRequest
	if err := json.NewDecoder(bufio.NewReader(connection)).Decode(&request); err != nil {
		_ = json.NewEncoder(connection).Encode(cliSSHRelayStats{Error: err.Error()})
		return
	}
	switch request.Action {
	case "status":
		_ = json.NewEncoder(connection).Encode(r.stats())
	case "shutdown":
		_ = json.NewEncoder(connection).Encode(r.stats())
		r.stop()
	case "flows":
		_ = json.NewEncoder(connection).Encode(cliSSHRelayFlowsReply{
			OK:    true,
			Flows: r.listFlows(),
		})
	case "close":
		if err := r.closeFlows(request.ID); err != nil {
			_ = json.NewEncoder(connection).Encode(cliSSHRelayStats{
				Error: err.Error(),
			})
			return
		}
		_ = json.NewEncoder(connection).Encode(r.stats())
	default:
		stats := r.stats()
		stats.OK = false
		stats.Error = "unknown relay action"
		_ = json.NewEncoder(connection).Encode(stats)
	}
}

func (r *cliSSHRelay) stats() cliSSHRelayStats {
	stats := cliSSHRelayStats{
		PID:              os.Getpid(),
		StartedAt:        r.startedAt,
		ListenPort:       r.listenPort,
		DirectListenPort: r.directListenPort,
		UpstreamPort:     r.upstreamPort,
		Upload:           r.upload.Load(),
		Download:         r.download.Load(),
		Connections:      r.connections.Load(),
		OK:               true,
	}
	if route := r.route.Load(); route != nil {
		stats.Recover = true
		stats.UpstreamPort = route.state.UpstreamPort
		stats.ForwardStartedAt = route.state.StartedAt
		stats.UpstreamReady = route.address != "" && route.state.RelayPID != 0
		stats.RetryPaused = route.retryPaused
	}
	return stats
}

type cliRelayBufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *cliRelayBufferedConn) Read(data []byte) (int, error) {
	return c.reader.Read(data)
}

func (r *cliSSHRelay) serveAccepted(raw net.Conn, applyRoutePolicy bool) {
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	client := &cliRelayBufferedConn{Conn: raw, reader: bufio.NewReader(raw)}
	peek, err := client.reader.Peek(1)
	if err != nil {
		return
	}
	if peek[0] == 5 {
		r.serveSOCKS(client, applyRoutePolicy)
		return
	}
	r.serveHTTP(client, applyRoutePolicy)
}

func (r *cliSSHRelay) dialRelayTarget(ctx context.Context, target string, applyRoutePolicy bool) (net.Conn, *cliSSHRelayRoute, error) {
	if applyRoutePolicy {
		skip, err := sshRouteSkipsProxy(r.policyHome, target)
		if err != nil {
			return nil, nil, err
		}
		if skip {
			connection, err := dialRouteDirect(ctx, "tcp", target)
			return connection, nil, err
		}
	}
	if r.dialUpstream != nil {
		connection, err := r.dialUpstream(ctx, r.upstreamPort, target)
		return connection, nil, err
	}
	if route := r.route.Load(); route != nil {
		if route.address == "" {
			return nil, nil, errors.New("SSH forward is reconnecting")
		}
		if !applyRoutePolicy {
			if err := route.verifyDirect(ctx); err != nil {
				return nil, nil, err
			}
		}
		if route != r.route.Load() {
			return nil, nil, errors.New("SSH forward changed")
		}
		connection, err := dialCLISSHRelayUpstreamAddress(ctx, route.address, target)
		if err != nil {
			// The listener may still exist while SSH stops answering. Ask for
			// one SOCKS check on the next poll, coalescing concurrent failures.
			route.dialFailed.Store(true)
		}
		return connection, route, err
	}
	connection, err := dialCLISSHRelayUpstream(ctx, r.upstreamPort, target)
	return connection, nil, err
}

func dialRouteDirect(ctx context.Context, network, address string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, address)
}

func (r *cliSSHRelay) serveSOCKS(client *cliRelayBufferedConn, applyRoutePolicy bool) {
	target, err := readCLIInboundSOCKS5(client)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	upstream, route, err := r.dialRelayTarget(ctx, target, applyRoutePolicy)
	if err != nil {
		_ = writeCLISOCKS5Reply(client, 0x05)
		return
	}
	defer upstream.Close()
	if err := writeCLISOCKS5Reply(client, 0); err != nil {
		return
	}
	r.relayTunnel(client, target, upstream, route)
}

func (r *cliSSHRelay) serveHTTP(client *cliRelayBufferedConn, applyRoutePolicy bool) {
	request, err := http.ReadRequest(client.reader)
	if err != nil {
		return
	}
	target, err := cliHTTPProxyTarget(request)
	if err != nil {
		writeCLIHTTPProxyStatus(client, http.StatusBadRequest, "Bad Request")
		_ = client.Close()
		_ = request.Body.Close()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	upstream, route, err := r.dialRelayTarget(ctx, target, applyRoutePolicy)
	if err != nil {
		writeCLIHTTPProxyStatus(client, http.StatusBadGateway, "Bad Gateway")
		_ = client.Close()
		_ = request.Body.Close()
		return
	}
	defer upstream.Close()
	if request.Method == http.MethodConnect {
		_ = request.Body.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		r.relayTunnel(client, target, upstream, route)
		return
	}
	prepareCLIHTTPProxyRequest(request)
	_ = client.SetDeadline(time.Time{})
	_ = upstream.SetDeadline(time.Time{})
	flow := r.beginFlow(client, target, upstream, route)
	if flow == nil {
		return
	}
	defer r.endFlow(flow)
	r.connections.Add(1)
	defer r.connections.Add(-1)
	// Read responses while uploading. A client may wait for 100 Continue
	// before sending its body, and an origin may reject that body early.
	// Serializing request.Write and response reads deadlocks both cases.
	written := make(chan struct{})
	go func() {
		defer close(written)
		if err := request.Write(cliSSHCountingWriter{
			writer:  upstream,
			counter: &r.upload,
			extra:   &flow.upload,
		}); err != nil {
			_ = upstream.Close()
		}
		_ = request.Body.Close()
		closeCLIHalfClose(upstream)
	}()
	_, _ = io.Copy(cliSSHCountingWriter{
		writer:  client,
		counter: &r.download,
		extra:   &flow.download,
	}, upstream)
	// An early final response must release the request-body reader as well as
	// its upstream writer before endFlow snapshots the final byte counters.
	_ = client.Close()
	_ = upstream.Close()
	<-written
}

func (r *cliSSHRelay) relayTunnel(client net.Conn, target string, upstream net.Conn, route *cliSSHRelayRoute) {
	_ = client.SetDeadline(time.Time{})
	_ = upstream.SetDeadline(time.Time{})
	flow := r.beginFlow(client, target, upstream, route)
	if flow == nil {
		return
	}
	defer r.endFlow(flow)
	r.connections.Add(1)
	defer r.connections.Add(-1)
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		_, err := io.Copy(cliSSHCountingWriter{
			writer:  upstream,
			counter: &r.upload,
			extra:   &flow.upload,
		}, client)
		if err != nil {
			flow.close()
			return
		}
		closeCLIHalfClose(upstream)
	}()
	go func() {
		defer wait.Done()
		_, err := io.Copy(cliSSHCountingWriter{
			writer:  client,
			counter: &r.download,
			extra:   &flow.download,
		}, upstream)
		if err != nil {
			flow.close()
			return
		}
		closeCLIHalfClose(client)
	}()
	wait.Wait()
}

func closeCLIHalfClose(connection net.Conn) {
	switch conn := connection.(type) {
	case *net.TCPConn:
		_ = conn.CloseWrite()
	case *cliRelayBufferedConn:
		if tcp, ok := conn.Conn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}
}

func cliHTTPProxyTarget(request *http.Request) (string, error) {
	if request == nil {
		return "", errors.New("HTTP proxy target is missing")
	}
	if request.Method == http.MethodConnect {
		return cliHTTPProxyHostPort(request.Host, "443")
	}
	if request.URL == nil || !request.URL.IsAbs() || request.URL.Host == "" {
		return "", errors.New("HTTP proxy target is missing")
	}
	port := "80"
	if strings.EqualFold(request.URL.Scheme, "https") {
		port = "443"
	}
	return cliHTTPProxyHostPort(request.URL.Host, port)
}

func cliHTTPProxyHostPort(host, defaultPort string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("HTTP proxy target is missing")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		}
		return net.JoinHostPort(host, defaultPort), nil
	}
	return host, nil
}

func prepareCLIHTTPProxyRequest(request *http.Request) {
	request.RequestURI = ""
	request.Close = true
	removeCLIHTTPHopHeaders(request.Header)
	request.Header.Set("Connection", "close")
}

func removeCLIHTTPHopHeaders(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				header.Del(name)
			}
		}
	}
	for _, name := range []string{
		"Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Te",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
	} {
		header.Del(name)
	}
}

func writeCLIHTTPProxyStatus(connection net.Conn, status int, text string) {
	_, _ = fmt.Fprintf(
		connection,
		"HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		status,
		text,
	)
}

func cliSSHRelayChain(profile string) string {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return "SSH"
	}
	return "SSH · " + profile
}

func (r *cliSSHRelay) beginFlow(client net.Conn, host string, upstream net.Conn, route *cliSSHRelayRoute) *cliSSHRelayFlowState {
	r.flowsMu.Lock()
	defer r.flowsMu.Unlock()
	current := r.route.Load()
	select {
	case <-r.shutdown:
		return nil
	default:
	}
	if route != nil && route != current {
		return nil
	}
	profile := r.profile
	if current != nil && current.state.Name != "" {
		profile = current.state.Name
	}
	flow := &cliSSHRelayFlowState{
		id: fmt.Sprintf(
			"%s%d-%d",
			cliSSHFlowIDPrefix,
			os.Getpid(),
			r.flowSeq.Add(1),
		),
		host:      host,
		chain:     cliSSHRelayChain(profile),
		client:    client,
		upstream:  upstream,
		route:     route,
		startedAt: time.Now(),
	}
	if r.active == nil {
		r.active = map[string]*cliSSHRelayFlowState{}
	}
	r.active[flow.id] = flow
	return flow
}

func (r *cliSSHRelay) endFlow(flow *cliSSHRelayFlowState) {
	if flow == nil {
		return
	}
	now := time.Now()
	snapshot := cliSSHRelayFlow{
		ID:        flow.id,
		Host:      flow.host,
		Network:   "tcp",
		Chain:     flow.chain,
		Upload:    flow.upload.Load(),
		Download:  flow.download.Load(),
		StartedAt: flow.startedAt,
		LastSeen:  now,
		Active:    false,
	}
	r.flowsMu.Lock()
	delete(r.active, flow.id)
	r.closed = append(r.closed, snapshot)
	if len(r.closed) > cliSSHRelayClosedFlowLimit {
		r.closed = append([]cliSSHRelayFlow(nil), r.closed[len(r.closed)-cliSSHRelayClosedFlowLimit:]...)
	}
	r.flowsMu.Unlock()
}

func (r *cliSSHRelay) listFlows() []cliSSHRelayFlow {
	now := time.Now()
	r.flowsMu.Lock()
	defer r.flowsMu.Unlock()
	flows := make([]cliSSHRelayFlow, 0, len(r.active)+len(r.closed))
	for _, flow := range r.active {
		flows = append(flows, cliSSHRelayFlow{
			ID:        flow.id,
			Host:      flow.host,
			Network:   "tcp",
			Chain:     flow.chain,
			Upload:    flow.upload.Load(),
			Download:  flow.download.Load(),
			StartedAt: flow.startedAt,
			LastSeen:  now,
			Active:    true,
		})
	}
	flows = append(flows, r.closed...)
	return flows
}

func (r *cliSSHRelay) closeFlows(id string) error {
	id = strings.TrimSpace(id)
	r.flowsMu.Lock()
	targets := make([]*cliSSHRelayFlowState, 0, len(r.active))
	if id == "" || strings.EqualFold(id, "all") {
		for _, flow := range r.active {
			targets = append(targets, flow)
		}
	} else if flow, ok := r.active[id]; ok {
		targets = append(targets, flow)
	}
	r.flowsMu.Unlock()
	if id != "" && !strings.EqualFold(id, "all") && len(targets) == 0 {
		return fmt.Errorf("SSH flow %q is not active", id)
	}
	for _, flow := range targets {
		flow.close()
	}
	return nil
}

func (r *cliSSHRelay) closeRouteFlows(route *cliSSHRelayRoute) {
	r.flowsMu.Lock()
	var targets []*cliSSHRelayFlowState
	for _, flow := range r.active {
		if flow.route == route {
			targets = append(targets, flow)
		}
	}
	r.flowsMu.Unlock()
	for _, flow := range targets {
		flow.close()
	}
}

func (f *cliSSHRelayFlowState) close() {
	f.closeOnce.Do(func() {
		_ = f.client.Close()
		_ = f.upstream.Close()
	})
}

func dialCLISSHRelayUpstream(ctx context.Context, port int, target string) (net.Conn, error) {
	return dialCLISSHRelayUpstreamAddress(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), target)
}

func dialCLISSHRelayUpstreamAddress(ctx context.Context, address string, target string) (net.Conn, error) {
	dialer, err := proxy.SOCKS5(
		"tcp",
		address,
		nil,
		&net.Dialer{},
	)
	if err != nil {
		return nil, err
	}
	// The context bounds the SOCKS handshake as well as the TCP connection.
	return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
}

func readCLIInboundSOCKS5(connection net.Conn) (string, error) {
	header := make([]byte, 2)
	if _, err := io.ReadFull(connection, header); err != nil {
		return "", err
	}
	if header[0] != 5 || header[1] == 0 {
		return "", errors.New("unsupported SOCKS version")
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(connection, methods); err != nil {
		return "", err
	}
	supportsNoAuth := false
	for _, method := range methods {
		if method == 0 {
			supportsNoAuth = true
		}
	}
	if !supportsNoAuth {
		_, _ = connection.Write([]byte{5, 0xff})
		return "", errors.New("SOCKS authentication is unsupported")
	}
	if _, err := connection.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	request := make([]byte, 4)
	if _, err := io.ReadFull(connection, request); err != nil {
		return "", err
	}
	if request[0] != 5 || request[1] != 1 || request[2] != 0 {
		_ = writeCLISOCKS5Reply(connection, 0x07)
		return "", errors.New("only SOCKS5 CONNECT is supported")
	}
	var host string
	switch request[3] {
	case 1:
		address := make([]byte, net.IPv4len)
		if _, err := io.ReadFull(connection, address); err != nil {
			return "", err
		}
		host = net.IP(address).String()
	case 4:
		address := make([]byte, net.IPv6len)
		if _, err := io.ReadFull(connection, address); err != nil {
			return "", err
		}
		host = net.IP(address).String()
	case 3:
		length := []byte{0}
		if _, err := io.ReadFull(connection, length); err != nil {
			return "", err
		}
		address := make([]byte, int(length[0]))
		if len(address) == 0 {
			return "", errors.New("empty SOCKS domain")
		}
		if _, err := io.ReadFull(connection, address); err != nil {
			return "", err
		}
		host = string(address)
	default:
		_ = writeCLISOCKS5Reply(connection, 0x08)
		return "", errors.New("unsupported SOCKS address")
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(connection, portBytes); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(portBytes)))), nil
}

func writeCLISOCKS5Reply(connection net.Conn, code byte) error {
	_, err := connection.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

func startCLISSHRelay(state *cliSSHTunnelState) error {
	ctx := cliSSHOperationContext(state.operationContext)
	if err := ctx.Err(); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	runtimeDirectory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return err
	}
	socketDirectory, err := ensureCLISSHSocketDirectory(runtimeDirectory)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", time.Now().UnixNano())
	state.RelayControl = filepath.Join(socketDirectory, "relay-"+digest+".sock")
	args := []string{
		"_ssh_relay",
		"--listen-port", strconv.Itoa(state.Port),
		"--upstream-port", strconv.Itoa(state.UpstreamPort),
		"--control", state.RelayControl,
	}
	if name := strings.TrimSpace(state.Name); name != "" {
		args = append(args, "--profile", name)
	}
	if state.StatePath != "" && (state.Kind == "persistent" || cliSSHTunnelIsAttached(state.Kind)) {
		state.Recover = true
		args = append(args, "--recover-state", filepath.Join(runtimeDirectory, cliSSHPersistentStateFile))
	}
	if paths, pathErr := resolvePaths("", ""); pathErr == nil && filepath.IsAbs(paths.HomeDir) {
		args = append(args, "--policy-home", paths.HomeDir)
	}
	command := exec.Command(executable, args...)
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return err
	}
	state.RelayPID = command.Process.Pid
	if err := saveCLISSHTunnelState(*state); err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return err
	}
	go func() { _ = command.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, stopCLISSHRelay(*state))
		}
		stats, statusErr := queryCLISSHRelay(*state, "status")
		if statusErr == nil && stats.OK && stats.PID == state.RelayPID &&
			stats.ListenPort == state.Port && stats.UpstreamPort == state.UpstreamPort {
			if stats.DirectListenPort > 0 {
				state.DirectPort = stats.DirectListenPort
				if err := saveCLISSHTunnelState(*state); err != nil {
					_ = stopCLISSHRelay(*state)
					return err
				}
			}
			return nil
		}
		_ = waitCLISSHOperation(ctx, 25*time.Millisecond)
	}
	_ = stopCLISSHRelay(*state)
	return errors.New("SSH traffic meter did not become ready")
}

func queryCLISSHRelay(state cliSSHTunnelState, action string) (cliSSHRelayStats, error) {
	return queryCLISSHRelayRequest(state, cliSSHRelayRequest{Action: action})
}

func queryCLISSHRelayRequest(
	state cliSSHTunnelState,
	request cliSSHRelayRequest,
) (cliSSHRelayStats, error) {
	if state.RelayControl == "" {
		return cliSSHRelayStats{}, errors.New("SSH traffic meter is unavailable")
	}
	connection, err := net.DialTimeout("unix", state.RelayControl, cliSSHRelayControlTimeout)
	if err != nil {
		return cliSSHRelayStats{}, err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(cliSSHRelayControlTimeout))
	if err := json.NewEncoder(connection).Encode(request); err != nil {
		return cliSSHRelayStats{}, err
	}
	var stats cliSSHRelayStats
	if err := json.NewDecoder(bufio.NewReader(connection)).Decode(&stats); err != nil {
		return cliSSHRelayStats{}, err
	}
	if !stats.OK {
		return stats, errors.New(stats.Error)
	}
	return stats, nil
}

func queryCLISSHRelayFlows(state cliSSHTunnelState) ([]cliSSHRelayFlow, error) {
	if state.RelayControl == "" {
		return nil, errors.New("SSH traffic meter is unavailable")
	}
	connection, err := net.DialTimeout("unix", state.RelayControl, cliSSHRelayControlTimeout)
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(cliSSHRelayControlTimeout))
	if err := json.NewEncoder(connection).Encode(cliSSHRelayRequest{Action: "flows"}); err != nil {
		return nil, err
	}
	var reply cliSSHRelayFlowsReply
	if err := json.NewDecoder(bufio.NewReader(connection)).Decode(&reply); err != nil {
		return nil, err
	}
	if !reply.OK {
		if reply.Error == "" {
			reply.Error = "SSH flow list is unavailable"
		}
		return nil, errors.New(reply.Error)
	}
	return reply.Flows, nil
}

func cliSSHFlowRelays() ([]cliSSHTunnelState, error) {
	directory, err := ensureCLISSHRuntimeDirectory()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var relays []cliSSHTunnelState
	persistent, active, inspectErr := activeCLIPersistentSSHTunnel()
	if active && persistent.RelayControl != "" {
		relays = append(relays, persistent)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "transient-") ||
			!strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		state, err := loadCLISSHTunnelState(filepath.Join(directory, entry.Name()))
		if err == nil && state.Kind == "transient" && state.RelayControl != "" && state.RelayPID > 0 &&
			cliSSHRecordedProcessAlive(state.OwnerPID, state.OwnerStart) {
			relays = append(relays, state)
		}
	}
	return relays, inspectErr
}

func closeCLISSHRelayFlow(id string) error {
	id = strings.TrimSpace(id)
	relays, inspectErr := cliSSHFlowRelays()
	for _, state := range relays {
		prefix := cliSSHFlowIDPrefix + strconv.Itoa(state.RelayPID) + "-"
		if strings.HasPrefix(id, prefix) {
			_, err := queryCLISSHRelayRequest(state, cliSSHRelayRequest{Action: "close", ID: id})
			return err
		}
	}
	if inspectErr != nil {
		return inspectErr
	}
	return fmt.Errorf("SSH flow %q is not active", id)
}

func closeAllCLISSHRelayFlows() error {
	relays, inspectErr := cliSSHFlowRelays()
	var failures []error
	if inspectErr != nil {
		failures = append(failures, inspectErr)
	}
	for _, state := range relays {
		_, err := queryCLISSHRelayRequest(state, cliSSHRelayRequest{Action: "close", ID: "all"})
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func loadCLISSHRelayFlows() []cliSSHRelayFlow {
	relays, _ := cliSSHFlowRelays()
	var all []cliSSHRelayFlow
	for _, state := range relays {
		flows, err := queryCLISSHRelayFlows(state)
		if err == nil {
			all = append(all, flows...)
		}
	}
	return all
}

func stopCLISSHRelay(state cliSSHTunnelState) error {
	if state.RelayControl == "" {
		return nil
	}
	_, requestErr := queryCLISSHRelay(state, "shutdown")
	deadline := time.Now().Add(time.Second)
	for cliSSHRelayProcessAlive(state.RelayPID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	var stopErr error
	if cliSSHRelayProcessAlive(state.RelayPID) && cliSSHRelayProcessMatches(state) {
		if err := syscall.Kill(state.RelayPID, syscall.SIGTERM); err != nil &&
			!errors.Is(err, syscall.ESRCH) {
			stopErr = err
		}
		deadline = time.Now().Add(time.Second)
		for cliSSHRelayProcessAlive(state.RelayPID) && cliSSHRelayProcessMatches(state) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if cliSSHRelayProcessAlive(state.RelayPID) && cliSSHRelayProcessMatches(state) {
			_ = syscall.Kill(state.RelayPID, syscall.SIGKILL)
			deadline = time.Now().Add(time.Second)
			for cliSSHRelayProcessAlive(state.RelayPID) && cliSSHRelayProcessMatches(state) && time.Now().Before(deadline) {
				time.Sleep(25 * time.Millisecond)
			}
		}
		if cliSSHRelayProcessAlive(state.RelayPID) && cliSSHRelayProcessMatches(state) {
			return errors.Join(stopErr, requestErr, errors.New("SSH traffic meter did not stop; runtime ownership retained"))
		}
	}
	if err := os.Remove(state.RelayControl); err != nil && !os.IsNotExist(err) {
		stopErr = errors.Join(stopErr, err)
	}
	if requestErr != nil && cliSSHRelayProcessAlive(state.RelayPID) {
		stopErr = errors.Join(stopErr, requestErr)
	}
	return stopErr
}

func cliSSHRelayProcessAlive(pid int) bool {
	start, err := linuxProcessStartTime(pid)
	return err == nil && cliSSHRecordedProcessAlive(pid, start)
}

func cliSSHRelayProcessMatches(state cliSSHTunnelState) bool {
	if state.RelayPID <= 0 || state.RelayControl == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(state.RelayPID), "cmdline"))
	if err != nil {
		return false
	}
	arguments := strings.ReplaceAll(string(data), "\x00", " ")
	return strings.Contains(arguments, "_ssh_relay") &&
		strings.Contains(arguments, state.RelayControl)
}

func cliSSHRelayStatus(state cliSSHTunnelState) (cliSSHRelayStats, bool) {
	stats, err := queryCLISSHRelay(state, "status")
	return stats, err == nil && stats.PID == state.RelayPID && stats.ListenPort == state.Port
}

func cliSSHRelayReady(state cliSSHTunnelState) bool {
	stats, live := cliSSHRelayStatus(state)
	if !live || stats.UpstreamPort != state.UpstreamPort {
		return false
	}
	if stats.Recover {
		// Initial connect waits for the listener before publishing the state.
		// Wrapped commands wait until the relay has adopted that state.
		return (stats.UpstreamReady && stats.matchesForward(state)) ||
			(state.Pending && cliSSHSOCKSReady(cliSSHUpstreamPort(state)))
	}
	return cliSSHSOCKSReady(cliSSHUpstreamPort(state))
}

func (s cliSSHRelayStats) matchesForward(state cliSSHTunnelState) bool {
	return s.UpstreamPort == state.UpstreamPort && s.ForwardStartedAt.Equal(state.StartedAt)
}
