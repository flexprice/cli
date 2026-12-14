// Command syncspec prepares the published OpenAPI spec for embedding. It reads
// the spec on stdin and writes spec/openapi.json without the code samples and
// Speakeasy name overrides the CLI never reads, keeping only the servers of
// live regions: the published spec can list regions ahead of their launch, and
// every server listed becomes a choice in `flexprice login`.
//
// make sync-cli-spec pipes the published spec into it.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

var dropKeys = map[string]bool{"x-codeSamples": true, "x-speakeasy-name-override": true}

func main() {
	out := flag.String("out", "spec/openapi.json", "file to write")
	servers := flag.String("servers", "", "comma-separated server URLs of the live regions; every other server is dropped")
	flag.Parse()

	in, err := io.ReadAll(os.Stdin)
	if err == nil {
		var spec []byte
		if spec, err = prepare(in, splitList(*servers)); err == nil {
			err = os.WriteFile(*out, spec, 0o644)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "syncspec:", err)
		os.Exit(1)
	}
}

func prepare(in []byte, live []string) ([]byte, error) {
	if len(live) == 0 {
		return nil, errors.New("no live servers given (-servers)")
	}
	dec := json.NewDecoder(bytes.NewReader(in))
	dec.UseNumber() // numbers stay exactly as published
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("not a JSON object: %w", err)
	}
	if _, ok := doc["openapi"]; !ok {
		return nil, errors.New(`not an OpenAPI document (no "openapi" field)`)
	}
	if _, ok := doc["paths"]; !ok {
		return nil, errors.New(`not an OpenAPI document (no "paths" field)`)
	}

	servers, err := liveServers(doc["servers"], live)
	if err != nil {
		return nil, err
	}
	doc["servers"] = servers

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(strip(doc)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// liveServers keeps the servers whose url is listed, in the published order,
// and fails if a listed one is missing: a renamed live URL must not silently
// drop a region.
func liveServers(raw any, live []string) ([]any, error) {
	list, _ := raw.([]any)
	want := map[string]bool{}
	for _, u := range live {
		want[u] = true
	}
	var kept []any
	for _, s := range list {
		if m, ok := s.(map[string]any); ok {
			if u, _ := m["url"].(string); want[u] {
				kept = append(kept, s)
				delete(want, u)
			}
		}
	}
	if len(want) > 0 {
		missing := make([]string, 0, len(want))
		for _, u := range live {
			if want[u] {
				missing = append(missing, u)
			}
		}
		return nil, fmt.Errorf("live server(s) not in the published spec: %s", strings.Join(missing, ", "))
	}
	return kept, nil
}

func strip(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if dropKeys[k] {
				delete(t, k)
				continue
			}
			t[k] = strip(child)
		}
	case []any:
		for i, child := range t {
			t[i] = strip(child)
		}
	}
	return v
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
