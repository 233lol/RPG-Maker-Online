package main

import (
	"embed"
	"io/fs"
)

//go:embed all:web/admin/dist web/runtime/dist
var embeddedFS embed.FS

func adminDistFS() fs.FS {
	sub, err := fs.Sub(embeddedFS, "web/admin/dist")
	if err != nil {
		panic(err)
	}
	return sub
}

func runtimeJS() []byte {
	b, err := embeddedFS.ReadFile("web/runtime/dist/runtime.js")
	if err != nil {
		panic(err)
	}
	return b
}
