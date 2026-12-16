package web

import "embed"

// DistFS embeds the compiled React 19 SPA from web/dist.
//
//go:embed all:dist
var DistFS embed.FS
