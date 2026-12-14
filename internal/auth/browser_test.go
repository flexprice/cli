package auth

import (
	"reflect"
	"testing"
)

func TestInSSH(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if !InSSH(env(map[string]string{"SSH_CONNECTION": "1.2.3.4 1 5.6.7.8 22"})) {
		t.Error("SSH_CONNECTION should be detected")
	}
	if !InSSH(env(map[string]string{"SSH_TTY": "/dev/pts/0"})) {
		t.Error("SSH_TTY should be detected")
	}
	if InSSH(env(nil)) {
		t.Error("no SSH variables should not be detected")
	}
}

func TestBrowserCommand_PerOS(t *testing.T) {
	const u = "https://example.com/a?b=c&d=e"
	cases := []struct {
		goos string
		name string
		args []string
	}{
		{"darwin", "open", []string{u}},
		{"linux", "xdg-open", []string{u}},
		{"windows", "rundll32", []string{"url.dll,FileProtocolHandler", u}},
	}
	for _, c := range cases {
		name, args := BrowserCommand(c.goos, u)
		if name != c.name || !reflect.DeepEqual(args, c.args) {
			t.Errorf("%s: got %q %v", c.goos, name, args)
		}
	}
}
