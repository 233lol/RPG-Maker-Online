package main

import (
	"rpgmaker-online/internal/app"
	"rpgmaker-online/internal/webassets"
)

func main() {
	webassets.SetEmbeddedAssets(loadEmbeddedAssets())
	app.Main()
}
