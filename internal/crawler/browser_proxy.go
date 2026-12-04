package crawler

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const browserNetworkBudget = 32 << 20

type browserProxy struct {
	dialer    *safeDialer
	transport *http.Transport
	server    *http.Server
	listener  net.Listener
	remaining atomic.Int64
}

func newBrowserProxy(options Options) (*browserProxy, error) {
	testHosts := make(map[string]struct{}, len(options.AllowPrivateTestHosts))
	for _, host := range options.AllowPrivateTestHosts {
		testHosts[strings.ToLower(strings.TrimSuffix(host, "."))] = struct{}{}
	}
	dialer := &safeDialer{
		dialer:    &net.Dialer{Timeout: options.RequestTimeout},
		testHosts: testHosts,
	}
	proxy := &browserProxy{
		dialer: dialer,
		transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: options.RequestTimeout,
			IdleConnTimeout:     30 * time.Second,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 2,
			Proxy:               nil,
		},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start browser network proxy: %w", err)
	}
	proxy.listener = listener
	proxy.server = &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		_ = proxy.server.Serve(listener)
	}()
	proxy.resetBudget()
	return proxy, nil
}

func (p *browserProxy) URL() string {
	return "http://" + p.listener.Addr().String()
}

func (p *browserProxy) resetBudget() {
	p.remaining.Store(browserNetworkBudget)
}

func (p *browserProxy) Close() error {
	if err := p.server.Close(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	p.transport.CloseIdleConnections()
	return nil
}

func (p *browserProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.serveTunnel(w, r)
		return
	}
	p.serveHTTP(w, r)
}

func (p *browserProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || r.URL.Host == "" {
		http.Error(w, "proxy requires an absolute HTTP URL", http.StatusBadRequest)
		return
	}
	target, err := normalizedHTTPURL(r.URL, p.dialer.testHosts)
	if err != nil {
		http.Error(w, "destination is not allowed", http.StatusForbidden)
		return
	}
	request := r.Clone(r.Context())
	request.URL = target
	request.RequestURI = ""
	request.Host = target.Host
	request.Header.Del("Proxy-Authorization")
	request.Header.Del("Proxy-Connection")
	response, err := p.transport.RoundTrip(request)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	for name, values := range response.Header {
		if isHopByHopHeader(name) {
			continue
		}
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(&budgetWriter{writer: w, proxy: p}, response.Body)
}

func (p *browserProxy) serveTunnel(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "invalid tunnel destination", http.StatusBadRequest)
		return
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		http.Error(w, "invalid tunnel port", http.StatusBadRequest)
		return
	}
	testHost := false
	_, testHost = p.dialer.testHosts[strings.ToLower(strings.TrimSuffix(host, "."))]
	if number != 443 && !testHost {
		http.Error(w, "tunnel port is not allowed", http.StatusForbidden)
		return
	}
	if _, err := normalizedHTTPURL(&url.URL{
		Scheme: "https",
		Host:   net.JoinHostPort(host, port),
	}, p.dialer.testHosts); err != nil {
		http.Error(w, "destination is not allowed", http.StatusForbidden)
		return
	}
	upstream, err := p.dialer.DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		http.Error(w, "upstream connection failed", http.StatusBadGateway)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "tunneling is unavailable", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = upstream.Close()
		_ = client.Close()
		return
	}
	if err := buffered.Flush(); err != nil {
		_ = upstream.Close()
		_ = client.Close()
		return
	}
	clientConn := bufferedConn{Conn: client, reader: buffered.Reader, writer: buffered.Writer}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&budgetWriter{writer: upstream, proxy: p}, clientConn)
		_ = upstream.Close()
		close(done)
	}()
	_, _ = io.Copy(&budgetWriter{writer: clientConn, proxy: p}, upstream)
	_ = client.Close()
	_ = upstream.Close()
	<-done
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
	writer *bufio.Writer
}

func (c bufferedConn) Read(buffer []byte) (int, error) {
	return c.reader.Read(buffer)
}

func (c bufferedConn) Write(buffer []byte) (int, error) {
	n, err := c.writer.Write(buffer)
	if err != nil {
		return n, err
	}
	if err := c.writer.Flush(); err != nil {
		return n, err
	}
	return n, nil
}

type budgetWriter struct {
	writer io.Writer
	proxy  *browserProxy
}

func (w *budgetWriter) Write(buffer []byte) (int, error) {
	for {
		remaining := w.proxy.remaining.Load()
		if remaining <= 0 {
			return 0, errors.New("browser network budget exceeded")
		}
		n := len(buffer)
		if int64(n) > remaining {
			n = int(remaining)
		}
		if !w.proxy.remaining.CompareAndSwap(remaining, remaining-int64(n)) {
			continue
		}
		written, err := w.writer.Write(buffer[:n])
		if err != nil {
			return written, err
		}
		if written != n {
			return written, io.ErrShortWrite
		}
		if n < len(buffer) {
			return n, errors.New("browser network budget exceeded")
		}
		return n, nil
	}
}

func isHopByHopHeader(name string) bool {
	switch strings.ToLower(name) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailers", "transfer-encoding", "upgrade":
		return true
	default:
		return false
	}
}
