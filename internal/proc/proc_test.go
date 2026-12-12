package proc

import "testing"

func TestExtractHCAttachTarget(t *testing.T) {
	cases := []struct {
		name    string
		cmdline []string
		want    string
	}{
		{
			name:    "direct hc-rex-attach",
			cmdline: []string{"/usr/local/bin/hc-rex-attach", "t2g4"},
			want:    "t2g4",
		},
		{
			name:    "hc-rex-attach with flags",
			cmdline: []string{"hc-rex-attach", "--observe", "--history", "50", "t9"},
			want:    "t9",
		},
		{
			name:    "interpreter wrapped hc-rex-attach",
			cmdline: []string{"/usr/bin/python3", "/etc/profiles/per-user/u/bin/hc-rex-attach", "t12"},
			want:    "t12",
		},
		{
			name:    "hc-rex attach subcommand",
			cmdline: []string{"hc-rex", "attach", "--observe", "my-term"},
			want:    "my-term",
		},
		{
			name:    "hc attach direct",
			cmdline: []string{"hc", "--session", "dev", "attach", "--history=20", "t3"},
			want:    "t3",
		},
		{
			name:    "non-attach hc command",
			cmdline: []string{"hc", "events", "--json", "--terminal", "t2g4"},
			want:    "",
		},
		{
			name:    "regular shell",
			cmdline: []string{"-zsh"},
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractHCAttachTarget(tc.cmdline); got != tc.want {
				t.Fatalf("ExtractHCAttachTarget(%v) = %q, want %q", tc.cmdline, got, tc.want)
			}
		})
	}
}
