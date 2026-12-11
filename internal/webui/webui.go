// Package webui embeds the built web dashboard (web/ builds into dist/).
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built frontend, and whether it has been built.
func FS() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	_, err = fs.Stat(sub, "index.html")
	return sub, err == nil
}

// NotBuilt is served when the frontend has not been built into the binary.
const NotBuilt = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Forge</title>
<style>body{font:15px/1.5 -apple-system,system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#222}
code{background:#f2f2f2;padding:.1rem .3rem;border-radius:3px}@media(prefers-color-scheme:dark){body{background:#111;color:#ddd}code{background:#222}}</style>
</head><body><h1>Forge dashboard</h1>
<p>This forge binary was built without the web frontend. The local API is running.</p>
<p>To build the frontend: <code>cd web &amp;&amp; npm install &amp;&amp; npm run build</code>, then rebuild forge.</p>
</body></html>`
