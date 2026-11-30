package monitor

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NginxProcess is candidate evidence of a Linux master process. It does not
// establish which configuration is active or authorize executing its binary.
type NginxProcess struct {
	PID            int
	StartTicks     uint64
	Executable     string
	MountNamespace string
}

// NginxProcessScan contains candidates and whether any observed evidence was
// incomplete. A scan without observed gaps is not proof that every process
// was visible: permissions, namespaces and races can hide processes.
type NginxProcessScan struct {
	Processes  []NginxProcess
	Incomplete bool
}

// ParseNginxProcesses returns well-formed candidates, ordered by PID. Repeated
// PIDs are discarded, even if one of their process records is malformed.
func ParseNginxProcesses(text string) []NginxProcess {
	return ParseNginxProcessScan(text, "").Processes
}

// ParseNginxProcessScan marks diagnostics on stderr, invalid records and
// repeated PIDs as incomplete. Empty output without diagnostics means no
// candidates were found. The caller must separately account for command errors.
func ParseNginxProcessScan(stdout, stderr string) NginxProcessScan {
	scan := NginxProcessScan{Incomplete: stderr != ""}
	if stdout == "" {
		return scan
	}
	byPID := make(map[int]NginxProcess)
	for line := range strings.SplitSeq(strings.TrimSuffix(stdout, "\n"), "\n") {
		fields := strings.SplitN(line, "\t", 6)
		if len(fields) < 2 || fields[0] != "nginx-master" {
			scan.Incomplete = true
			continue
		}
		pidValue, err := strconv.ParseUint(fields[1], 10, strconv.IntSize-1)
		if err != nil || pidValue == 0 {
			scan.Incomplete = true
			continue
		}
		pid := int(pidValue)
		// Count every tagged record with a valid PID, even when its other fields are malformed.
		_, duplicate := byPID[pid]
		byPID[pid] = NginxProcess{}
		if duplicate || len(fields) != 5 {
			scan.Incomplete = true
			continue
		}
		ticks, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil || ticks == 0 {
			scan.Incomplete = true
			continue
		}
		exe := fields[3]
		if !path.IsAbs(exe) || exe == "/" || path.Clean(exe) != exe || strings.HasSuffix(exe, " (deleted)") ||
			!utf8.ValidString(exe) || strings.ContainsFunc(exe, unicode.IsControl) {
			scan.Incomplete = true
			continue
		}
		ns, okPrefix := strings.CutPrefix(fields[4], "mnt:[")
		id, okSuffix := strings.CutSuffix(ns, "]")
		inode, err := strconv.ParseUint(id, 10, 64)
		if !okPrefix || !okSuffix || err != nil || inode == 0 || id[0] == '0' {
			scan.Incomplete = true
			continue
		}
		byPID[pid] = NginxProcess{PID: pid, StartTicks: ticks, Executable: exe, MountNamespace: fields[4]}
	}
	for _, proc := range byPID {
		if proc.PID != 0 {
			scan.Processes = append(scan.Processes, proc)
		}
	}
	slices.SortFunc(scan.Processes, func(a, b NginxProcess) int { return cmp.Compare(a.PID, b.PID) })
	return scan
}

// NginxProcessesCommand only reads Linux procfs. It reports observed gaps on
// stderr but even a successful run without diagnostics is not a complete host
// inventory: processes may be hidden by procfs permissions or exit while read.
const NginxProcessesCommand = NginxToolPath + `export LC_ALL=C
proc_root=/proc
[ -r "$proc_root" ] && [ -x "$proc_root" ] && [ -r "$proc_root/self/stat" ] || exit 1
for tool in cat dd readlink tr; do
    command -v "$tool" >/dev/null 2>&1 || exit 1
done

# The marker preserves trailing newlines until the link text can be checked.
proc_link() { 'readlink' '-n' "$1" && 'printf' '.'; }
incomplete=0
for proc in "$proc_root"/[0-9]*; do
    pid=${proc##*/}
    case "$pid" in *[!0-9]*) continue;; esac
    (
        # Keep all reads relative to the same proc directory even if a PID is reused.
        CDPATH='' cd -P "$proc" 2>/dev/null || exit 1
        # Bound the read to the longest recognized prefix. Carry dd's status
        # through tr; a successful empty read is normal for some processes.
        title=$(
            if 'dd' 'bs=26' 'count=1' 2>/dev/null <./cmdline; then
                'printf' '1'
            else
                'printf' '0'
            fi | 'tr' '\n\000' '\r\n'
        ) || exit 1
        case "$title" in *1) title=${title%1};; *) exit 1;; esac
        # Only consider argv[0]; tr converted NUL (not literal LF) to LF.
        title=${title%%'
'*}
        case "$title" in
            'nginx: master process '*|'openresty: master process '*|'OpenResty: master process '*|'tengine: master process '*|'Tengine: master process '*) ;;
            *) exit 0;;
        esac
        exe=$(proc_link ./exe 2>/dev/null) || exit 1
        exe=${exe%.}
        case "$exe" in
            /|*[[:cntrl:]]*|*' (deleted)') exit 1;;
            /*) ;;
            *) exit 1;;
        esac
        ns=$(proc_link ./ns/mnt 2>/dev/null) || exit 1
        ns=${ns%.}
        case "$ns" in
            'mnt:['*']') inode=${ns#'mnt:['}; inode=${inode%']'};;
            *) exit 1;;
        esac
        case "$inode" in ''|0*|*[!0-9]*) exit 1;; esac
        stat=$('cat' ./stat 2>/dev/null) || exit 1
        case "$stat" in "$pid ("*') '*) ;; *) exit 1;; esac
        # comm can contain spaces and ')'. After the last ') ', field 22 is field 20.
        set -f
        IFS=' '
        set -- ${stat##*) }
        case "${1-}" in Z|X|x) exit 1;; esac
        ticks=${20}
        case "$ticks" in ''|0|*[!0-9]*) exit 1;; esac
        'printf' 'nginx-master\t%s\t%s\t%s\t%s\n' "$pid" "$ticks" "$exe" "$ns"
    ) || incomplete=1
done
if [ "$incomplete" = 1 ]; then
    'printf' '%s\n' 'nginx process evidence incomplete' >&2
fi
`
