package spec

import (
	"testing"
)

func TestPageInfo_ReadsListResponseEnvelope(t *testing.T) {
	raw := []byte(`{"items":[{"id":"a"},{"id":"b"}],"pagination":{"total":1204,"limit":2,"offset":0}}`)

	info, err := PageInfo(raw)
	if err != nil {
		t.Fatalf("PageInfo: %v", err)
	}
	if info.Total != 1204 {
		t.Errorf("Total = %d, want 1204", info.Total)
	}
	if info.Count != 2 {
		t.Errorf("Count = %d, want 2", info.Count)
	}
}

// Older endpoints (environments) use a named array and top-level pagination.
func TestPageInfo_HandlesLegacyEnvelope(t *testing.T) {
	raw := []byte(`{"environments":[{"id":"e1"}],"total":1,"offset":0,"limit":50}`)

	info, err := PageInfo(raw)
	if err != nil {
		t.Fatalf("PageInfo: %v", err)
	}
	if info.Total != 1 || info.Count != 1 {
		t.Errorf("info = %+v, want Total 1 Count 1", info)
	}
}

func TestPageInfo_NonListResponseIsNotAnError(t *testing.T) {
	info, err := PageInfo([]byte(`{"id":"cust_1"}`))
	if err != nil {
		t.Fatalf("PageInfo on a single object: %v", err)
	}
	if info.Total != 0 || info.Count != 0 {
		t.Errorf("info = %+v, want zeroes for a single object", info)
	}
}

// An invoice's string "total" ("150") parses cleanly with Atoi, so a naive
// reader mistakes one invoice for a 150-record list.
func TestPageInfo_InvoiceLikeResponseIsNotMisreadAsPaginated(t *testing.T) {
	raw := []byte(`{"id":"inv_1","total":"150","currency":"usd","line_items":[{"id":"li_1"},{"id":"li_2"}]}`)

	info, err := PageInfo(raw)
	if err != nil {
		t.Fatalf("PageInfo: %v", err)
	}
	if info != (Page{}) {
		t.Errorf("info = %+v, want zero value (not treated as a paginated envelope)", info)
	}
}

// Selection among multiple array fields must be deterministic, not dependent
// on Go's randomized map order.
func TestPageInfo_CountIsDeterministicAcrossMultipleArrayFields(t *testing.T) {
	raw := []byte(`{"total":5,"limit":10,"offset":0,"alpha_items":[{"id":"a"}],"beta_items":[{"id":"b"},{"id":"c"}]}`)

	var first int
	for i := 0; i < 20; i++ {
		info, err := PageInfo(raw)
		if err != nil {
			t.Fatalf("PageInfo: %v", err)
		}
		if i == 0 {
			first = info.Count
			continue
		}
		if info.Count != first {
			t.Fatalf("Count is nondeterministic: iteration %d got %d, want %d", i, info.Count, first)
		}
	}
}

// A truncated response must surface as an error, so a failed page is
// distinguishable from a completed pagination run.
func TestPageInfo_MalformedJSONIsAnError(t *testing.T) {
	_, err := PageInfo([]byte(`{"total":1,"items":[{"id":"a"}`))
	if err == nil {
		t.Fatal("PageInfo on truncated JSON: want error, got nil")
	}
}

func TestApplyPaging_SetsQueryForGET(t *testing.T) {
	reg := testRegistry(t)
	cmd, ok := reg.Lookup("customers", "retrieve")
	if !ok {
		t.Skip("customers retrieve not registered")
	}

	req := Request{Method: "GET", Path: "/customers", Query: map[string][]string{}}
	ApplyPaging(&req, cmd, Paging{Limit: 20, Offset: 40})

	if got := req.Query.Get("limit"); got != "20" {
		t.Errorf("query limit = %q, want 20", got)
	}
	if got := req.Query.Get("offset"); got != "40" {
		t.Errorf("query offset = %q, want 40", got)
	}
}

func TestApplyPaging_SetsBodyForSearchOperations(t *testing.T) {
	reg := testRegistry(t)
	cmd, _ := reg.Lookup("customers", "list") // POST /customers/search

	req := Request{Method: "POST", Path: "/customers/search", Body: map[string]any{}}
	ApplyPaging(&req, cmd, Paging{Limit: 20, Offset: 40})

	body, ok := req.Body.(map[string]any)
	if !ok {
		t.Fatalf("Body = %T, want map", req.Body)
	}
	if body["limit"] != 20 || body["offset"] != 40 {
		t.Errorf("body = %v, want limit 20 offset 40", body)
	}
}

// A user-supplied limit is never overwritten by the default.
func TestApplyPaging_DoesNotOverrideAnExplicitValue(t *testing.T) {
	reg := testRegistry(t)
	cmd, _ := reg.Lookup("customers", "list")

	req := Request{Method: "POST", Path: "/customers/search", Body: map[string]any{"limit": 5}}
	ApplyPaging(&req, cmd, Paging{Limit: 20, Offset: 0})

	if got := req.Body.(map[string]any)["limit"]; got != 5 {
		t.Errorf("limit = %v, want the caller value 5 preserved", got)
	}
}

// A column that isn't a field of the list response is always blank.
func TestColumns_AreFieldsOfTheListResponse(t *testing.T) {
	reg := testRegistry(t)
	for _, resource := range reg.Resources() {
		cols := reg.Columns(resource)
		cmd, ok := reg.Lookup(resource, "list")
		if len(cols) == 0 || !ok {
			continue
		}
		resp := cmd.Operation.Op.Responses.Value("200")
		if resp == nil || resp.Value == nil || resp.Value.Content.Get("application/json") == nil {
			t.Errorf("%s list: no JSON 200 response", resource)
			continue
		}
		items := resp.Value.Content.Get("application/json").Schema.Value.Properties["items"]
		if items == nil || items.Value.Items == nil {
			continue // not an items envelope; the table falls back to its own columns
		}
		props := items.Value.Items.Value.Properties
		for _, c := range cols {
			if _, ok := props[c]; !ok {
				t.Errorf("%s columns: %q is not a field of the list response", resource, c)
			}
		}
	}
}
