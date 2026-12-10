package auth

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestCodeFromQuery_ReturnsCode(t *testing.T) {
	got, err := CodeFromQuery(url.Values{"code": {"c"}, "state": {"s"}}, "s")
	if err != nil || got != (Callback{Code: "c"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCodeFromQuery_EnvironmentID(t *testing.T) {
	long := strings.Repeat("a", 129)
	tests := []struct{ name, id, want string }{
		{"valid", "env_1-A", "env_1-A"},
		{"max length", long[:128], long[:128]},
		{"too long", long, ""},
		{"empty", "", ""},
		{"slash", "env/1", ""},
		{"space", "env 1", ""},
		{"markup", "<b>", ""},
		{"newline", "env\n1", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{"code": {"c"}, "state": {"s"}, "environment_id": {tc.id}}
			got, err := CodeFromQuery(q, "s")
			if err != nil || got.Code != "c" || got.EnvironmentID != tc.want {
				t.Fatalf("got %+v, %v; want environment %q", got, err, tc.want)
			}
		})
	}
}

func TestCodeFromQuery_EnvironmentIDNeedsStateAndCode(t *testing.T) {
	if cb, err := CodeFromQuery(url.Values{"code": {"c"}, "state": {"x"}, "environment_id": {"env_1"}}, "s"); !errors.Is(err, ErrStateMismatch) || cb != (Callback{}) {
		t.Errorf("wrong state: got %+v, %v", cb, err)
	}
	if cb, err := CodeFromQuery(url.Values{"state": {"s"}, "environment_id": {"env_1"}}, "s"); !errors.Is(err, ErrNoCode) || cb != (Callback{}) {
		t.Errorf("no code: got %+v, %v", cb, err)
	}
	if cb, err := CodeFromQuery(url.Values{"error": {"access_denied"}, "state": {"s"}, "environment_id": {"env_1"}}, "s"); !errors.Is(err, ErrDenied) || cb != (Callback{}) {
		t.Errorf("denied: got %+v, %v", cb, err)
	}
}

func TestCodeFromQuery_StateMismatchWins(t *testing.T) {
	_, err := CodeFromQuery(url.Values{"error": {"access_denied"}, "state": {"x"}}, "s")
	if !errors.Is(err, ErrStateMismatch) {
		t.Fatalf("err = %v", err)
	}
}

func TestCodeFromQuery_DeniedIsErrDenied(t *testing.T) {
	_, err := CodeFromQuery(url.Values{"error": {"access_denied"}, "state": {"s"}}, "s")
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("err = %v", err)
	}
}

func TestCodeFromQuery_OtherErrorCarriesDescription(t *testing.T) {
	_, err := CodeFromQuery(url.Values{"error": {"server_error"}, "error_description": {"boom"}, "state": {"s"}}, "s")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestCodeFromQuery_MissingCodeIsErrNoCode(t *testing.T) {
	_, err := CodeFromQuery(url.Values{"state": {"s"}}, "s")
	if !errors.Is(err, ErrNoCode) {
		t.Fatalf("err = %v", err)
	}
}

func TestCodeFromQuery_EmptyWantStateFailsClosed(t *testing.T) {
	_, err := CodeFromQuery(url.Values{"code": {"c"}}, "")
	if !errors.Is(err, ErrStateMismatch) {
		t.Fatalf("err = %v", err)
	}
}
