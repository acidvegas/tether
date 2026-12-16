// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// docs/embed.go

// Package docs holds the website's documentation page, which the web UI shows as well.
package docs

import _ "embed"

//go:embed docs.html
var HTML string
