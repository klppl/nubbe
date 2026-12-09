package main

import (
	// Compiled-in plugins enabled in this build.
	_ "github.com/klppl/nubbe/plugins/autoop"
	_ "github.com/klppl/nubbe/plugins/autoreply"
	_ "github.com/klppl/nubbe/plugins/clientnotify"
	_ "github.com/klppl/nubbe/plugins/fail2ban"
	_ "github.com/klppl/nubbe/plugins/fish"
	_ "github.com/klppl/nubbe/plugins/flooddetach"
	_ "github.com/klppl/nubbe/plugins/highlight"
	_ "github.com/klppl/nubbe/plugins/ignore"
	_ "github.com/klppl/nubbe/plugins/kickrejoin"
	_ "github.com/klppl/nubbe/plugins/nickserv"
	_ "github.com/klppl/nubbe/plugins/qauth"
	_ "github.com/klppl/nubbe/plugins/watch"
	_ "github.com/klppl/nubbe/plugins/webhook"
)
