package api

import (
	_ "embed"
)

// The PotPlayer bridge scripts are served so the browser can download them and
// the user can run them once on the playback machine.

//go:embed potplayerbridge/install-potplayer-bridge.ps1
var potplayerBridgeInstall []byte

//go:embed potplayerbridge/uninstall-potplayer-bridge.ps1
var potplayerBridgeUninstall []byte
