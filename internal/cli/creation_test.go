package cli

import (
	"strings"
	"testing"
)

func TestCreationErrors(t *testing.T) {
	config, request := historyFiles(t, (&historyChain{}).serve(t), "")
	tests := []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"-request-file", request}, 2, "Usage: arbot creation"},
		{[]string{"-request-file", request, "0x1234"}, 2, `address "0x1234"`},
		{[]string{historyAlice.String()}, 2, "-request-file is required"},
	}
	for _, test := range tests {
		code, stdout, stderr := runArbot(t, append([]string{"-config", config, "creation"}, test.args...)...)
		if code != test.code || stdout != "" || !strings.Contains(stderr, test.stderr) {
			t.Errorf("creation %v: got status %d, stdout %q, stderr %q; want %d, no output, and stderr containing %q",
				test.args, code, stdout, stderr, test.code, test.stderr)
		}
	}
}
