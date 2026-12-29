// Command dev is the task runner for the Keel repository itself.
//
//	go run ./cmd/dev test
//	go run ./cmd/dev generate
package main

import "github.com/freddiehdxd/keel/devkit"

func main() { devkit.LibraryMain() }
