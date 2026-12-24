package cli

import (
	"strings"
	"testing"
)

func TestEvalInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		stdin bool
		input string
		want  string
	}{
		{"positional", []string{"42"}, false, "ignored", "42"},
		{"stream", nil, true, "1 +\n2", "1 +\n2"},
		{"ambiguous", []string{"42"}, true, "secret", ""},
		{"missing", nil, false, "", ""},
		{"empty", nil, true, " \n", ""},
		{"oversize", nil, true, strings.Repeat("s", 1<<20+1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evalInput(tc.args, tc.stdin, strings.NewReader(tc.input))
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %d bytes and error %v", len(got), err)
			}
		})
	}
}
