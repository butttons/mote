// Package webui holds the viewer (apps/web) compiled into the binary.
//
// `./motex build` builds apps/web and copies its output into ./assets
// before `go build`. A plain `go build` leaves ./assets empty, in which case
// the daemon serves no viewer unless MOTE_WEB_DIST_DIR points at a built apps/web/dist.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:assets
var assets embed.FS

// FS returns the embedded viewer rooted at its index.html, or ok=false when this build didn't bundle one.
func FS() (fs.FS, bool) {
	sub, err := fs.Sub(assets, "assets")
	if err != nil {
		return nil, false
	}
	if info, err := fs.Stat(sub, "index.html"); err != nil || info.IsDir() {
		return nil, false
	}
	return sub, true
}
