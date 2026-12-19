// Package web embeds the local, self-contained desktop interface.
package web

import (
	"embed"
	"net/http"
)

//go:embed index.html app.css app.js en.js
var files embed.FS

func Handler() http.Handler { return http.FileServer(http.FS(files)) }
