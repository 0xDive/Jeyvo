package main

import "testing"

func TestEntryPointSeparatesTrayAndConsoleModes(t *testing.T) {
	cases := []struct {
		args         []string
		cli, console bool
	}{
		{nil, false, false},
		{[]string{"--tray"}, false, false},
		{[]string{"--tray=false"}, true, false},
		{[]string{"--console"}, true, true},
		{[]string{"--help"}, true, false},
		{[]string{"--backup-export", "backup.zip"}, true, false},
		{[]string{"--port", "8765"}, false, false},
		{[]string{"--version"}, true, false},
	}
	for _, c := range cases {
		if wantsCLIOutput(c.args) != c.cli || wantsConsole(c.args) != c.console {
			t.Errorf("args %v: CLI=%v console=%v", c.args, wantsCLIOutput(c.args), wantsConsole(c.args))
		}
	}
}
