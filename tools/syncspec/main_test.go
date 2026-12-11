package main

import (
	"strings"
	"testing"
)

const live = "https://us.api.flexprice.io/v1"

func TestPrepare_DropsUnusedExtensionsAtAnyDepth(t *testing.T) {
	in := `{"openapi":"3.0.1","servers":[{"url":"` + live + `"}],
	  "paths":{"/c":{"get":{"operationId":"getC","x-codeSamples":[{"lang":"go"}],
	    "x-speakeasy-name-override":"Get","responses":{"200":{"x-codeSamples":[]}}}}}}`
	out, err := prepare([]byte(in), []string{live})
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"x-codeSamples", "x-speakeasy-name-override"} {
		if strings.Contains(string(out), gone) {
			t.Errorf("%s survived:\n%s", gone, out)
		}
	}
	if !strings.Contains(string(out), `"operationId": "getC"`) {
		t.Errorf("operation lost:\n%s", out)
	}
}

func TestPrepare_KeepsOnlyLiveServers(t *testing.T) {
	in := `{"openapi":"3.0.1","paths":{},"servers":[
	  {"url":"` + live + `","description":"US Region"},
	  {"url":"https://canada.api.flexprice.io/v1","description":"Canada Region"}]}`
	out, err := prepare([]byte(in), []string{live})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "canada") || !strings.Contains(string(out), live) {
		t.Errorf("servers not filtered to the live list:\n%s", out)
	}
}

func TestPrepare_FailsWhenALiveServerIsMissing(t *testing.T) {
	in := `{"openapi":"3.0.1","paths":{},"servers":[{"url":"https://other.example/v1"}]}`
	_, err := prepare([]byte(in), []string{live})
	if err == nil || !strings.Contains(err.Error(), live) {
		t.Fatalf("err = %v, want it to name the missing server", err)
	}
}

func TestPrepare_NeedsAtLeastOneLiveServer(t *testing.T) {
	if _, err := prepare([]byte(`{"openapi":"3.0.1","paths":{}}`), nil); err == nil {
		t.Fatal("no live servers accepted")
	}
}

func TestPrepare_RejectsSomethingThatIsNotASpec(t *testing.T) {
	for _, in := range []string{`<html>rate limited</html>`, `{"error":"not found"}`, `[]`} {
		if _, err := prepare([]byte(in), []string{live}); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestPrepare_KeepsNumbersAndMarkupExact(t *testing.T) {
	in := `{"openapi":"3.0.1","servers":[{"url":"` + live + `"}],
	  "paths":{},"x-example":{"big":12345678901234567890,"rate":0.10,"text":"a < b & c"}}`
	out, err := prepare([]byte(in), []string{live})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"12345678901234567890", "0.10", `"a < b & c"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(string(out), "}\n") {
		t.Error("output does not end with a newline")
	}
}
