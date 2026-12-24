package main

import "rpgmaker-online/internal/app"

func main() {
	app.SetEmbeddedAssets(loadEmbeddedAssets())
	app.Main()
}
