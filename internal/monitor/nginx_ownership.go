package monitor

import "strings"

// NginxOwnership describes configuration ownership evidence, not authority to edit.
type NginxOwnership string

const (
	NginxOwnershipUnknown NginxOwnership = "unknown"
	NginxOwnershipBaoTa   NginxOwnership = "baota"
)

// NginxOwnershipFor classifies the selected configuration tree. activeFiles
// must contain only files actually referenced by that tree, not files merely
// present on disk. A BaoTa result says that the tree contains a panel fragment,
// not that the instance or all of its sites are managed by the panel, nor that
// the configuration has been loaded by a running process.
func NginxOwnershipFor(panelVerified bool, activeFiles []string) NginxOwnership {
	if !panelVerified {
		return NginxOwnershipUnknown
	}
	const panelNginxSiteDir = "/www/server/panel/vhost/nginx/"
	for _, file := range activeFiles {
		if strings.HasPrefix(file, panelNginxSiteDir) && strings.HasSuffix(file, ".conf") && ValidNginxPath(file) {
			return NginxOwnershipBaoTa
		}
	}
	return NginxOwnershipUnknown
}
