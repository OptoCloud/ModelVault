// Package web embeds the SvelteKit build (adapter-static) into the binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:build
var build embed.FS

func FS() fs.FS {
	sub, err := fs.Sub(build, "build")
	if err != nil {
		panic(err)
	}
	return sub
}
