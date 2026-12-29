// Command dev is this site's task runner. Run it from the site's root folder:
//
//	go run ./cmd/dev run      start the site with live reload
//	go run ./cmd/dev build    build one production binary into bin/
//	go run ./cmd/dev test     run go vet and the tests
//	go run ./cmd/dev doctor   check this machine and say how to fix what is wrong
//
// All of the logic lives in Keel's devkit package, so every site behaves the
// same and gets the same pinned tool versions.
package main

import "github.com/freddiehdxd/keel/devkit"

func main() {
	devkit.Main(devkit.Site{Name: "keel-starter"})
}
