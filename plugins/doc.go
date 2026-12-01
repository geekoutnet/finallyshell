// Package plugins holds the app's published plugins, one folder each, and
// tests them: every folder must load, and each plugin's behavior is tested
// through the runtime that runs it (internal/pluginhost).
//
// Publish a plugin with go run ./tools/plugins publish <id>.
package plugins
