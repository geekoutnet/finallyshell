package config

import "path/filepath"

// AppCatalogsDir holds application catalogs imported on this device.
func AppCatalogsDir() string { return filepath.Join(Dir(), "appstore") }
