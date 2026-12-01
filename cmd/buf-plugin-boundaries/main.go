// Command buf-plugin-boundaries runs the PACKAGE_BOUNDARY Buf lint plugin.
package main

import (
	"buf.build/go/bufplugin/check"
	boundaries "github.com/sudorandom/buf-plugin-boundaries"
)

func main() {
	check.Main(boundaries.Spec)
}
