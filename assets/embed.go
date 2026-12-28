// Package assets embeds the compact ops icon assets into the static binary
// so HTTP icon endpoints and MCP serverInfo icons work without runtime disk reads.
package assets

import _ "embed"

//go:embed favicon.ico
var FaviconICO []byte

//go:embed favicon.svg
var FaviconSVG []byte

//go:embed ops-icon-256.png
var Icon256PNG []byte
