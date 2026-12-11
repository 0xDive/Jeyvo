// Jeyvo is a single binary containing the server, Windows tray and an
// independently invokable media-processing command.
package main

import (
	"os"
	"strings"

	"github.com/0xDive/jeyvo/internal/app"
	"github.com/0xDive/jeyvo/internal/mediacli"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "media" {
		prepareCLIOutput(false)
		os.Exit(mediacli.Run(os.Args[2:], version, os.Stdout, os.Stderr))
	}
	if wantsCLIOutput(os.Args[1:]) {
		prepareCLIOutput(wantsConsole(os.Args[1:]))
	}
	app.Run(version)
}

func wantsConsole(args []string) bool {
	for _, a := range args {
		if a == "--console" || a == "-console" || a == "--console=true" || a == "-console=true" {
			return true
		}
	}
	return false
}

// Standalone server utilities (--backup-export, --remux etc.) also need stdout
// when launched from a GUI-subsystem Windows binary. Normal GUI/tray starts do
// not attach or allocate any console.
func wantsCLIOutput(args []string) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
		switch name {
		case "console", "help", "h", "version", "paths", "backup-export", "backup-restore",
			"media-backup", "media-restore", "media-fetch-webdav", "remux", "repair-ts",
			"repair-mp4", "merge-existing":
			return true
		case "tray":
			if arg == "--tray=false" || arg == "-tray=false" {
				return true
			}
		}
	}
	return false
}
