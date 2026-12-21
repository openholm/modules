package blocks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"time"
)

// Script is one JS file a module ships with its block, served at /_m/<module>/<name>.<hash10>.js.
// The hash is the first 10 hex digits of the body's sha256, so a changed file gets a new address and the old
// one can be cached forever.
type Script struct {
	module, name string
	body         []byte
	hash         string
}

// NewScript describes the script name of module with the given body.
func NewScript(module, name string, body []byte) Script {
	sum := sha256.Sum256(body)
	return Script{module: module, name: name, body: body, hash: hex.EncodeToString(sum[:])[:10]}
}

// Path is the address the script is served at, e.g. "/_m/widget/widget.1a2b3c4d5e.js".
func (s Script) Path() string { return "/_m/" + s.module + "/" + s.name + "." + s.hash + ".js" }

// Route is the chi pattern and handler for module.Registrar.PublicRoute("GET", ...). The handler answers only
// the current hash; any other (an older build's) is 404.
func (s Script) Route() (pattern string, h http.HandlerFunc) {
	pattern = "/_m/" + s.module + "/" + s.name + ".{hash}.js"
	return pattern, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != s.Path() {
			http.NotFound(w, r)
			return
		}
		hd := w.Header()
		hd.Set("Content-Type", "text/javascript; charset=utf-8")
		hd.Set("Cache-Control", "public, max-age=31536000, immutable")
		hd.Set("ETag", `"`+s.hash+`"`)
		// ServeContent answers If-None-Match and HEAD; the zero time sends no Last-Modified.
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(s.body))
	}
}

// Tag is the script element for a block template, loaded without blocking the page.
func (s Script) Tag() template.HTML {
	return template.HTML(`<script src="` + template.HTMLEscapeString(s.Path()) + `" defer></script>`)
}
