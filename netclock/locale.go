package netclock

import (
	"embed"

	"github.com/kario-os/kario/i18n"
)

//go:embed locale
var localeFS embed.FS

// tr translates the package's message (locale/zh-Hans.json).
var tr = i18n.New(localeFS)
