package mediacli

import (
	"bytes"
	"strings"
	"testing"
)

func TestMediaCLIStandaloneFlags(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		code      int
		output    string
		errOutput string
	}{
		{"version", []string{"--version"}, 0, "Jeyvo Media 4.40.0", ""},
		{"help", []string{"--help"}, 0, "", "Использование: Jeyvo media"},
		{"missing-input", nil, 2, "", "укажите входной файл"},
		{"unknown-flag", []string{"--not-real"}, 2, "", "flag provided but not defined"},
		{"extra-argument", []string{"--version", "stray"}, 2, "", "неожиданные аргументы"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			got := Run(tc.args, "4.40.0", &out, &stderr)
			if got != tc.code {
				t.Fatalf("exit %d want %d: %s", got, tc.code, stderr.String())
			}
			if tc.output != "" && !strings.Contains(out.String(), tc.output) {
				t.Errorf("stdout %q missing %q", out.String(), tc.output)
			}
			if tc.errOutput != "" && !strings.Contains(stderr.String(), tc.errOutput) {
				t.Errorf("stderr %q missing %q", stderr.String(), tc.errOutput)
			}
		})
	}
}
