package webui

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var assets embed.FS

func Static() fs.FS {
	sub, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

func TrayICO() []byte {
	b, err := assets.ReadFile("static/tray.ico")
	if err != nil {
		panic(err)
	}
	return b
}
