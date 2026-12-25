package herdr

import "testing"

func TestParseTerminalRecords(t *testing.T) {
	records, err := parseTerminalRecords([]byte(`{"jsonrpc":"2.0","method":"heartbeat"}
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
	for _, output := range []string{"", "not json", `{"id":0,"error":{"message":"denied"}}`, `{"id":0}`} {
		if _, err := parseTerminalRecords([]byte(output)); err == nil {
			t.Fatalf("expected an error for %q", output)
		}
	}
}
