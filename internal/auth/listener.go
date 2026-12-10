package auth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type loopbackResult struct {
	cb  Callback
	err error
}

// Listener receives the browser's redirect on a loopback port.
type Listener struct {
	ln   net.Listener
	srv  *http.Server
	port int

	mu         sync.Mutex
	state      string
	consoleURL string

	serveOnce sync.Once
	results   chan loopbackResult
}

// Listen binds 127.0.0.1 on the first free port in ports, or on any free port
// when ports is empty.
func Listen(ports []int) (*Listener, error) {
	candidates := ports
	if len(candidates) == 0 {
		candidates = []int{0}
	}
	for _, p := range candidates {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			continue
		}
		l := &Listener{
			ln:      ln,
			port:    ln.Addr().(*net.TCPAddr).Port,
			results: make(chan loopbackResult, 1),
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/callback", l.handleCallback)
		l.srv = &http.Server{
			Handler:           noStore(mux),
			ReadHeaderTimeout: 10 * time.Second,
		}
		return l, nil
	}

	names := make([]string, len(ports))
	for i, p := range ports {
		names[i] = fmt.Sprint(p)
	}
	return nil, fmt.Errorf("couldn't listen for the browser redirect: port(s) %s on 127.0.0.1 are all in use", strings.Join(names, ", "))
}

func (l *Listener) RedirectURI() string {
	return fmt.Sprintf("http://127.0.0.1:%d/callback", l.port)
}

// Wait serves the redirect endpoint until a callback with the matching state
// arrives or ctx is done. Requests that don't match are answered and ignored,
// so an unrelated local request can't end or hijack the login. Wait is meant
// to be called once.
//
// When consoleURL is an absolute http(s) address, the browser is sent on to
// its /cli/authorized page once the callback is handled; otherwise the
// built-in page is served.
func (l *Listener) Wait(ctx context.Context, state, consoleURL string) (Callback, error) {
	l.mu.Lock()
	l.state = state
	l.consoleURL = consoleURL
	l.mu.Unlock()
	l.serveOnce.Do(func() { go func() { _ = l.srv.Serve(l.ln) }() })

	select {
	case r := <-l.results:
		return r.cb, r.err
	case <-ctx.Done():
		return Callback{}, ctx.Err()
	}
}

// Close stops the server. It lets an in-flight response finish first (the
// result is delivered before the handler returns), then forces the rest.
func (l *Listener) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := l.srv.Shutdown(ctx)
	if err != nil {
		err = l.srv.Close()
	}
	if cerr := l.ln.Close(); cerr != nil && !errors.Is(cerr, net.ErrClosed) {
		return cerr
	}
	return err
}

func (l *Listener) handleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	l.mu.Lock()
	state, consoleURL := l.state, l.consoleURL
	l.mu.Unlock()

	cb, err := CodeFromQuery(r.URL.Query(), state)
	switch {
	case errors.Is(err, ErrStateMismatch):
		respond(w, r, consoleURL, http.StatusBadRequest, statusWrongLink, "")
		return
	case errors.Is(err, ErrDenied):
		respond(w, r, consoleURL, http.StatusBadRequest, statusCancelled, "")
	case err != nil:
		respond(w, r, consoleURL, http.StatusBadRequest, statusFailed, sentence(err.Error()))
	default:
		respond(w, r, consoleURL, http.StatusOK, statusAuthorized, "")
	}
	select {
	case l.results <- loopbackResult{cb, err}:
	default:
	}
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
