//go:build lite

package main

import "embed"

//go:embed web/index_lite.html
var webFS embed.FS

const indexFile = "web/index_lite.html"
