package auth

import (
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The status the portal's done page understands. Authorized has none.
const (
	statusAuthorized = ""
	statusCancelled  = "cancelled"
	statusWrongLink  = "wrong-link"
	statusFailed     = "failed"
)

// doneURL is the portal page for status under consoleURL. ok is false unless
// consoleURL is an absolute http or https address. Only the status constant
// goes into the query: nothing from the request reaches the address.
func doneURL(consoleURL, status string) (string, bool) {
	base, err := url.Parse(consoleURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return "", false
	}
	u := base.JoinPath("cli", "authorized")
	u.RawQuery, u.Fragment = "", ""
	if status != statusAuthorized {
		u.RawQuery = url.Values{"status": {status}}.Encode()
	}
	return u.String(), true
}

// fallbackText is the plain reply when there is no portal to send the browser
// to, which only happens with the development override.
func fallbackText(status, detail string) string {
	var lines []string
	switch status {
	case statusAuthorized:
		lines = []string{"Flexprice CLI authorized.", "Your terminal is finishing sign-in. You can close this tab."}
	case statusCancelled:
		lines = []string{"Sign-in cancelled.", "Nothing was changed. To try again, run: flexprice login"}
	case statusWrongLink:
		lines = []string{"This link isn't for the current sign-in.", "Finish in the tab your terminal opened, or run: flexprice login"}
	default:
		lines = []string{"Sign-in didn't finish.", detail, "To try again, run: flexprice login"}
	}
	return strings.Join(lines, "\n") + "\n"
}

// respond sends the browser to the portal's done page, or answers in plain
// text when there is no usable console address. Plain text with nosniff can't
// be rendered as markup, whatever the error detail says.
func respond(w http.ResponseWriter, r *http.Request, consoleURL string, code int, status, detail string) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	if to, ok := doneURL(consoleURL, status); ok {
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(fallbackText(status, detail)))
}

func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return strings.TrimSuffix(string(unicode.ToUpper(r))+s[n:], ".") + "."
}
