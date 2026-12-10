package auth

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/url"
)

var (
	ErrDenied        = errors.New("login cancelled in the browser")
	ErrStateMismatch = errors.New("that link doesn't match this login; run flexprice login again")
	ErrNoCode        = errors.New("the browser redirect had no login code")
)

// Callback is what a valid redirect carries.
type Callback struct {
	Code string
	// EnvironmentID is the environment the browser page chose, or empty. It is
	// only a preference: the caller checks it against the account's list.
	EnvironmentID string
}

// CodeFromQuery extracts the authorization code, and the optional
// environment_id preference, from callback parameters. State is checked first
// so a forged callback can't trigger any other outcome. A malformed
// environment_id is dropped, never an error.
func CodeFromQuery(q url.Values, wantState string) (Callback, error) {
	if wantState == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(wantState)) != 1 {
		return Callback{}, ErrStateMismatch
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return Callback{}, ErrDenied
		}
		if d := q.Get("error_description"); d != "" {
			return Callback{}, fmt.Errorf("login failed: %s", d)
		}
		return Callback{}, fmt.Errorf("login failed: %s", e)
	}
	code := q.Get("code")
	if code == "" {
		return Callback{}, ErrNoCode
	}
	cb := Callback{Code: code}
	if id := q.Get("environment_id"); environmentIDPattern.MatchString(id) {
		cb.EnvironmentID = id
	}
	return cb, nil
}
