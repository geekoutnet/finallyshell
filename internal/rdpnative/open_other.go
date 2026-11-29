//go:build !darwin && !(linux && (amd64 || arm64)) && !(windows && (amd64 || arm64))

package rdpnative

import "errors"

// Supported reports whether the platform can load the library.
const Supported = false

func open(string) (uintptr, error) { return 0, errors.ErrUnsupported }

func sym(uintptr, string) (uintptr, error) { return 0, errors.ErrUnsupported }
