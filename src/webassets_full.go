//go:build !lite

package main

import "embed"

//go:embed web/index.html
var webFS embed.FS

const indexFile = "web/index.html"
