// Package buildinfo holds build metadata that is overridden with -ldflags.
package buildinfo

// Version is the agent version reported in CLI output and in the WebSocket
// hello message. Release builds set it with:
//
//	-ldflags "-X github.com/MyUD-ru/agent/internal/buildinfo.Version=0.1.0"
var Version = "dev"
