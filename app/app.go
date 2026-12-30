// Package app has what herdctrl shows: its page, the look that it shares with herdctrl's site, and its version.
package app

import "embed"

//go:embed page.html
var Page []byte

// Kit is the look that the app and herdctrl's site have in common: its styles, letters and pictures.
//
//go:embed kit
var Kit embed.FS

//go:embed VERSION
var Version string
