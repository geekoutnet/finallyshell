//go:build darwin || (linux && (amd64 || arm64))

package rdpnative

import "github.com/ebitengine/purego"

// Supported reports whether the platform can load the library.
const Supported = true

func open(path string) (uintptr, error) {
	return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
}

func sym(h uintptr, name string) (uintptr, error) { return purego.Dlsym(h, name) }
