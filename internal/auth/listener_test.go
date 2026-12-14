package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type waitResult struct {
	cb  Callback
	err error
}

func startWait(t *testing.T, ctx context.Context, state string) (*Listener, <-chan waitResult) {
	t.Helper()
	return startWaitAt(t, ctx, state, "")
}

func startWaitAt(t *testing.T, ctx context.Context, state, consoleURL string) (*Listener, <-chan waitResult) {
	t.Helper()
	l, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan waitResult, 1)
	go func() {
		cb, err := l.Wait(ctx, state, consoleURL)
		ch <- waitResult{cb, err}
	}()
	return l, ch
}

func get(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String(), resp.Header
}

func expectResult(t *testing.T, ch <-chan waitResult) waitResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return")
		return waitResult{}
	}
}

func expectPending(t *testing.T, ch <-chan waitResult) {
	t.Helper()
	select {
	case r := <-ch:
		t.Fatalf("Wait returned early: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestListen_BindsLoopbackOnly(t *testing.T) {
	l, err := Listen(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	host, port, err := net.SplitHostPort(strings.TrimSuffix(strings.TrimPrefix(l.RedirectURI(), "http://"), "/callback"))
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("RedirectURI = %q", l.RedirectURI())
	}
	if !strings.HasSuffix(l.RedirectURI(), "/callback") {
		t.Fatalf("RedirectURI = %q", l.RedirectURI())
	}

	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.To4() == nil {
			continue
		}
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(ipn.IP.String(), port), time.Second)
		if err == nil {
			conn.Close()
			t.Fatalf("listener reachable on non-loopback address %s", ipn.IP)
		}
		return
	}
	t.Skip("no non-loopback IPv4 interface")
}

func TestWait_ReturnsCodeFromCallback(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	status, body, hdr := get(t, l.RedirectURI()+"?code=c&state=s")
	if status != http.StatusOK || !strings.Contains(body, "Flexprice CLI authorized") ||
		!strings.Contains(body, "You can close this tab.") {
		t.Fatalf("status %d body %q", status, body)
	}
	if hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", hdr.Get("Cache-Control"))
	}
	if r := expectResult(t, ch); r.err != nil || r.cb.Code != "c" {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_ReturnsEnvironmentID(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	get(t, l.RedirectURI()+"?code=c&state=s&environment_id=env_9")
	if r := expectResult(t, ch); r.err != nil || r.cb != (Callback{Code: "c", EnvironmentID: "env_9"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_IgnoresInvalidEnvironmentID(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	get(t, l.RedirectURI()+"?code=c&state=s&environment_id=bad%20id")
	if r := expectResult(t, ch); r.err != nil || r.cb != (Callback{Code: "c"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_IgnoresOtherPaths(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	base := strings.TrimSuffix(l.RedirectURI(), "/callback")

	status, _, hdr := get(t, base+"/favicon.ico")
	if status != http.StatusNotFound || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q", status, hdr.Get("Cache-Control"))
	}
	get(t, base+"/?code=x&state=s")
	expectPending(t, ch)

	get(t, l.RedirectURI()+"?code=c&state=s")
	if r := expectResult(t, ch); r.err != nil || r.cb.Code != "c" {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_NonGETDoesNotCount(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	resp, err := http.Post(l.RedirectURI()+"?code=x&state=s", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("POST got status %d", resp.StatusCode)
	}
	expectPending(t, ch)
}

func TestWait_WrongStateKeepsWaiting(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	status, _, _ := get(t, l.RedirectURI()+"?code=x&state=bad")
	if status != http.StatusBadRequest {
		t.Fatalf("status %d", status)
	}
	expectPending(t, ch)

	get(t, l.RedirectURI()+"?code=c&state=s")
	if r := expectResult(t, ch); r.err != nil || r.cb.Code != "c" {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_DeniedEndsWithErrDenied(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	status, _, _ := get(t, l.RedirectURI()+"?error=access_denied&state=s")
	if status == http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if r := expectResult(t, ch); !errors.Is(r.err, ErrDenied) {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_MissingCodeEndsWithErrNoCode(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	get(t, l.RedirectURI()+"?state=s")
	if r := expectResult(t, ch); !errors.Is(r.err, ErrNoCode) {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_OnlyFirstResultIsDelivered(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	get(t, l.RedirectURI()+"?code=first&state=s")
	get(t, l.RedirectURI()+"?code=second&state=s")
	if r := expectResult(t, ch); r.cb.Code != "first" {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, ch := startWait(t, ctx, "s")
	expectPending(t, ch)
	cancel()
	if r := expectResult(t, ch); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("got %+v", r)
	}
}

func TestListen_SkipsBusyPortAndNamesAllWhenFull(t *testing.T) {
	a, b := freePort(t), freePort(t)
	for a == b {
		b = freePort(t)
	}
	busyA, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", a))
	if err != nil {
		t.Fatal(err)
	}
	defer busyA.Close()

	l, err := Listen([]int{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("http://127.0.0.1:%d/callback", b); l.RedirectURI() != want {
		t.Fatalf("RedirectURI = %q, want %q", l.RedirectURI(), want)
	}
	l.Close()

	busyB, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", b))
	if err != nil {
		t.Fatal(err)
	}
	defer busyB.Close()

	_, err = Listen([]int{a, b})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(a)) || !strings.Contains(err.Error(), fmt.Sprint(b)) {
		t.Fatalf("err = %v", err)
	}
}

func TestClose_AfterWaitDeliversFullResponse(t *testing.T) {
	for i := 0; i < 200; i++ {
		l, err := Listen(nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan waitResult, 1)
		go func() {
			cb, err := l.Wait(context.Background(), "s", "")
			l.Close()
			done <- waitResult{cb, err}
		}()

		client := &http.Client{Transport: &http.Transport{}}
		resp, err := client.Get(l.RedirectURI() + "?error=access_denied&state=s")
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		client.CloseIdleConnections()
		if err != nil || !strings.HasSuffix(string(body), "flexprice login\n") {
			t.Fatalf("iteration %d: truncated response %q, err %v", i, body, err)
		}
		if r := expectResult(t, done); !errors.Is(r.err, ErrDenied) {
			t.Fatalf("iteration %d: got %+v", i, r)
		}
	}
}

func TestFallback_IsPlainText(t *testing.T) {
	l, ch := startWait(t, context.Background(), "s")
	_, body, hdr := get(t, l.RedirectURI()+"?code=c&state=s")
	expectResult(t, ch)

	if ct := hdr.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("headers = %v", hdr)
	}
	if strings.Contains(body, "<") {
		t.Errorf("fallback contains markup:\n%s", body)
	}
}

func TestFallback_States(t *testing.T) {
	tests := []struct {
		name, query string
		status      int
		want        []string
	}{
		{"cancelled", "?error=access_denied&state=s", http.StatusBadRequest, []string{"Sign-in cancelled", "flexprice login"}},
		{"wrong link", "?code=x&state=other", http.StatusBadRequest, []string{"current sign-in", "flexprice login"}},
		{"failed", "?error=server_error&error_description=token+store+down&state=s", http.StatusBadRequest,
			[]string{"Sign-in didn't finish", "flexprice login", "Login failed: token store down"}},
		{"no code", "?state=s", http.StatusBadRequest, []string{"Sign-in didn't finish", "The browser redirect had no login code"}},
		{"markup in the detail stays text", "?error=server_error&error_description=%3Cb%3Ex%3C%2Fb%3E&state=s", http.StatusBadRequest,
			[]string{"Login failed: <b>x</b>"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l, _ := startWait(t, context.Background(), "s")
			status, body, hdr := get(t, l.RedirectURI()+tc.query)
			if status != tc.status || hdr.Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Errorf("status = %d, Content-Type = %q", status, hdr.Get("Content-Type"))
			}
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("reply missing %q:\n%s", w, body)
				}
			}
		})
	}
}

// noRedirect reads a response as it is, instead of following its Location.
func noRedirect(t *testing.T, url string) *http.Response {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestWait_RedirectsToTheConsoleDonePage(t *testing.T) {
	tests := []struct {
		name, query string
		wantResult  func(waitResult) bool
		wantTo      string
	}{
		{"authorized", "?code=c&state=s", func(r waitResult) bool { return r.err == nil && r.cb.Code == "c" },
			"http://localhost:3000/cli/authorized"},
		{"cancelled", "?error=access_denied&state=s", func(r waitResult) bool { return errors.Is(r.err, ErrDenied) },
			"http://localhost:3000/cli/authorized?status=cancelled"},
		{"failed", "?error=server_error&error_description=boom&state=s", func(r waitResult) bool { return r.err != nil },
			"http://localhost:3000/cli/authorized?status=failed"},
		{"no code", "?state=s", func(r waitResult) bool { return errors.Is(r.err, ErrNoCode) },
			"http://localhost:3000/cli/authorized?status=failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l, ch := startWaitAt(t, context.Background(), "s", "http://localhost:3000")
			resp := noRedirect(t, l.RedirectURI()+tc.query)
			if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != tc.wantTo {
				t.Fatalf("status %d, Location %q, want 303 to %q", resp.StatusCode, resp.Header.Get("Location"), tc.wantTo)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q", resp.Header.Get("Cache-Control"))
			}
			if r := expectResult(t, ch); !tc.wantResult(r) {
				t.Fatalf("got %+v", r)
			}
		})
	}
}

func TestWait_WrongStateRedirectsAndKeepsWaiting(t *testing.T) {
	l, ch := startWaitAt(t, context.Background(), "s", "http://localhost:3000")
	resp := noRedirect(t, l.RedirectURI()+"?code=x&state=bad")
	if resp.StatusCode != http.StatusSeeOther ||
		resp.Header.Get("Location") != "http://localhost:3000/cli/authorized?status=wrong-link" {
		t.Fatalf("status %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	expectPending(t, ch)

	noRedirect(t, l.RedirectURI()+"?code=c&state=s")
	if r := expectResult(t, ch); r.err != nil || r.cb.Code != "c" {
		t.Fatalf("got %+v", r)
	}
}

func TestWait_ConsoleURLShapes(t *testing.T) {
	tests := []struct{ console, want string }{
		{"https://console.example.com", "https://console.example.com/cli/authorized"},
		{"https://console.example.com/", "https://console.example.com/cli/authorized"},
		{"http://localhost:3000///", "http://localhost:3000/cli/authorized"},
		{"https://example.com/app/", "https://example.com/app/cli/authorized"},
		{"https://example.com/?x=1#f", "https://example.com/cli/authorized"},
	}
	for _, tc := range tests {
		t.Run(tc.console, func(t *testing.T) {
			l, _ := startWaitAt(t, context.Background(), "s", tc.console)
			resp := noRedirect(t, l.RedirectURI()+"?code=c&state=s")
			if got := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || got != tc.want {
				t.Fatalf("status %d, Location %q, want %q", resp.StatusCode, got, tc.want)
			}
		})
	}
}

func TestWait_UnusableConsoleURLServesThePlainTextFallback(t *testing.T) {
	for _, console := range []string{"", "localhost:3000", "/relative", "javascript:alert(1)", "ftp://example.com", "https://", "http://[bad"} {
		t.Run(console, func(t *testing.T) {
			l, ch := startWaitAt(t, context.Background(), "s", console)
			resp := noRedirect(t, l.RedirectURI()+"?code=c&state=s")
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Location") != "" ||
				!strings.Contains(string(body), "Flexprice CLI authorized") {
				t.Fatalf("status %d, Location %q, body %q", resp.StatusCode, resp.Header.Get("Location"), body)
			}
			if r := expectResult(t, ch); r.err != nil || r.cb.Code != "c" {
				t.Fatalf("got %+v", r)
			}
		})
	}
}

func TestWait_RedirectCarriesNothingFromTheRequest(t *testing.T) {
	l, _ := startWaitAt(t, context.Background(), "s", "http://localhost:3000")
	resp := noRedirect(t, l.RedirectURI()+"?code=secret-code&state=s&environment_id=env_1&error_description=x&next=http://evil.example")
	loc := resp.Header.Get("Location")
	for _, leak := range []string{"secret-code", "env_1", "evil", "state"} {
		if strings.Contains(loc, leak) {
			t.Errorf("Location %q carries %q", loc, leak)
		}
	}
}
