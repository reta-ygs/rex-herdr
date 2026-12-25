package herdr

import "testing"

func TestParseTerminalRecords(t *testing.T) {
	records, err := parseTerminalRecords([]byte(`{"jsonrpc":"2.0","method":"heartbeat"}
{"jsonrpc":"2.0","id":7,"result":{"terminals":[{"address":"t9"}]}}
{"jsonrpc":"2.0","id":0,"result":{"terminals":[{"address":"t1","parent":"t0","created_ms":1790000000001,"labels":{"tree.parent":"lead"}},{"address":"t2","parent":null}]}}
`))
	if err != nil {
		t.Fatal(err)
	}
	first := records["t1"]
	if first.Labels["tree.parent"] != "lead" || first.Parent != "t0" || first.CreatedMS != 1790000000001 ||
		records["t2"].Parent != "" || len(records["t2"].Labels) != 0 || len(records) != 2 {
		t.Fatalf("unexpected records: %v", records)
	}
	if records, err := parseTerminalRecords([]byte(`{"id":0,"result":{"terminals":[]}}`)); err != nil || len(records) != 0 {
		t.Fatalf("expected an empty list, got %v, %v", records, err)
	}
	for _, output := range []string{"", "not json", `{"id":0,"error":{"message":"denied"}}`, `{"id":0}`, `{"id":0,"result":{}}`, `{"id":0,"result":{"terminals":null}}`, `{"id":7,"result":{"terminals":[]}}`} {
		if _, err := parseTerminalRecords([]byte(output)); err == nil {
			t.Fatalf("expected an error for %q", output)
		}
	}
}
