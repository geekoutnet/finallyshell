package monitor

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestProbeBaoTaNginx(t *testing.T) {
	process := NginxProcess{PID: 42, StartTicks: 123, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[4026533000]"}
	for _, tc := range []struct {
		name, stdout, stderr string
		runErr               error
		invalid, verified    bool
	}{
		{name: "verified", stdout: "FINALLYSHELL_BAOTA_NGINX_V1\n", verified: true},
		{name: "unknown", stdout: ""},
		{name: "untrusted output", stdout: "FINALLYSHELL_BAOTA_NGINX_V1\nextra\n"},
		{name: "stderr", stdout: "FINALLYSHELL_BAOTA_NGINX_V1\n", stderr: "remote diagnostic"},
		{name: "unavailable", runErr: errors.New("remote diagnostic")},
		{name: "invalid selection", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected, calls := process, 0
			if tc.invalid {
				selected.StartTicks = 0
			}
			got, err := ProbeBaoTaNginx(context.Background(), func(_ context.Context, command string) (string, string, error) {
				calls++
				if !strings.Contains(command, "'/usr/bin/python3' '-I' '-B' '-S' '-c'") ||
					!strings.Contains(command, "'42' '123' '/www/server/nginx/sbin/nginx' 'mnt:[4026533000]'") {
					t.Fatal("probe did not run with isolated Python and the selected identity")
				}
				return tc.stdout, tc.stderr, tc.runErr
			}, selected)
			if got != tc.verified || (!got && !errors.Is(err, ErrBaoTaNginxUnknown)) || (got && err != nil) {
				t.Fatalf("probe = %v, %v; want verified = %v", got, err, tc.verified)
			}
			if (tc.invalid && calls != 0) || (!tc.invalid && calls != 1) {
				t.Fatalf("unexpected remote calls: %d", calls)
			}
		})
	}
}

func TestBaoTaNginxProbePolicy(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("local Python 3 unavailable")
	}
	cmd := exec.Command(python, "-I", "-B", "-S", "-")
	cmd.Stdin = strings.NewReader(`__name__ = "fixture"` + "\n" + nginxBaoTaInstanceScript + `
from contextlib import nullcontext
from copy import deepcopy

CID = "a" * 64
PIN = "sha256:d963ae839bb7f66dc6c8734e0e1078c12c582b713f2861362265ee49d89ec1f5"
SELECTED = (42, 123, "/www/server/nginx/sbin/nginx", "mnt:[4026533000]")
PY = "/www/server/panel/pyenv/bin/python3.12"
PANEL = "/www/server/panel/BT-Panel"
BASE = "/containers/" + CID
upper = "/var/lib/docker/overlay2/layer/diff"
work = "/var/lib/docker/overlay2/layer/work"
lower = "/var/lib/docker/overlay2/base/diff:/var/lib/docker/overlay2/parent/diff"


def fixture():
    global replies, states, files, titles, panel_pid, mount_row
    replies = {
        BASE + "/json": {"Id": CID, "Image": PIN, "State": {"Running": True, "Pid": 40, "StartedAt": "2026-11-30T11:58:49Z", "Status": "running"},
                         "GraphDriver": {"Name": "overlay2", "Data": {"UpperDir": upper, "WorkDir": work, "LowerDir": lower}},
                         "HostConfig": {"Privileged": False, "PidMode": "", "CapAdd": None}},
        "/images/" + PIN + "/json": {"Id": PIN, "Os": "linux", "Architecture": "amd64"},
        BASE + "/top?ps_args=-eo%20pid": {"Titles": ["PID"], "Processes": [["40"], ["41"], ["42"]]},
        BASE + "/changes": [{"Path": "/www", "Kind": 0}, {"Path": "/www/server/panel/logs/panel.pid", "Kind": 1}],
    }
    base = {"ticks": 100, "cgroup": ("0::/system.slice/docker-" + CID + ".scope\n").encode(),
            "namespaces": ("mnt:[4026533000]", "pid:[4026533001]"), "root": (1, 2, 10), "inner_pid": 1}
    states = {40: base, 41: dict(base, ticks=110, inner_pid=2), 42: dict(base, ticks=123, inner_pid=3)}
    files = {SELECTED[2]: (1, 42, 10), PY: (1, 41, 10), PANEL: (1, 44, 10),
             "/www/server/panel": (1, 45, 10)}
    titles = {42: b"nginx: master process /ignored\0", 41: b"/www/server/panel/pyenv/bin/python3\0" + PANEL.encode() + b"\0"}
    panel_pid = (2, (1, 46, 10, 0, 0))
    mount_row = ("10 9 0:1 / / rw - overlay overlay rw,lowerdir=" + lower + ",upperdir=" + upper + ",workdir=" + work + "\n").encode()
    expanded()

procdir = nullcontext
proc_state = lambda proc, pid: deepcopy(states[pid])
inner_pid = lambda proc, pid: states[pid]["inner_pid"]
exe = lambda proc: (SELECTED[2], files[SELECTED[2]]) if proc == 42 else (PY, files[PY])
cwd = lambda proc: files["/www/server/panel"]
root_file = lambda proc, name, mount, directory=False: require(files[name][2] == mount) or files[name]
live_pid_file = lambda proc, mount: require(panel_pid[1][2] == mount) or panel_pid
read_cmdline = lambda proc, limit: titles[proc][:limit]
mountinfo = lambda proc: mount_row
observer_namespaces = lambda: ("mnt:[9]", "pid:[8]")


def get(endpoint):
    return deepcopy(replies[endpoint])


def reject(name, mutate):
    fixture()
    mutate()
    try:
        verify(SELECTED)
    except (ValueError, OSError, KeyError):
        return
    raise AssertionError("accepted " + name)

# The pinned image expands a bundled tree into its writable layer on startup.
# Docker reports both pristine and subsequently edited extracted files as A.
from hashlib import sha256

runtime = PANEL_DIR + "/jobs_run_time.pl"
source = PANEL_DIR + "/class/public.py"
cache_dir = PANEL_DIR + "/class/__pycache__"
cache = cache_dir + "/public.cpython-37.pyc"
extracted = {
    "/www": ["d", ""],
    SELECTED[2]: ["f", sha256(b"nginx").hexdigest()],
    PANEL: ["f", sha256(b"panel").hexdigest()],
    PY: ["f", sha256(b"interpreter").hexdigest()],
    PANEL_DIR + "/pyenv/bin/python3": ["l", "python3.12"],
    runtime: ["r", ""],
    source: ["f", sha256(b"source").hexdigest()],
    cache_dir + "/sourceless.cpython-37.pyc": ["f", sha256(b"sourceless").hexdigest()],
    cache_dir: ["d", ""],
}
EXTRACTED_TREE = sha256(b"".join(json.dumps([name, *extracted[name]], ensure_ascii=True, separators=(",", ":")).encode("ascii") + b"\n" for name in sorted(extracted))).hexdigest()
EXTRACTED_NAMES = sha256(b"".join(json.dumps(name, ensure_ascii=True, separators=(",", ":")).encode("ascii") + b"\n" for name in sorted(extracted))).hexdigest()
EXTRACTED_COUNT = len(extracted)
EXTRACTED_BYTES = 0
extracted_entry = lambda proc, name, mount, budget, state=False: (extracted[name], 0)


def expanded():
    replies[BASE+"/changes"] = [{"Path": name, "Kind": 1} for name in reversed(extracted)]
    replies[BASE+"/changes"].append({"Path": PANEL_DIR + "/logs/panel.pid", "Kind": 1})


# The image ID, not a tag or RepoDigests, pins the official release.
extracted[cache] = ["r", ""]
fixture()
verify(SELECTED)
reject("missing extraction", lambda: replies[BASE+"/changes"].clear())
reject("missing extracted file", lambda: replies[BASE+"/changes"].remove({"Path": SELECTED[2], "Kind": 1}))
reject("new protected file beside official extraction", lambda: replies[BASE+"/changes"].append({"Path": PANEL_DIR + "/extra.py", "Kind": 1}))
reject("duplicate extracted path", lambda: replies[BASE+"/changes"].insert(0, replies[BASE+"/changes"][0]))
reject("startup cache replaced by a symlink", lambda: extracted.__setitem__(cache, ["l", "elsewhere"]))
extracted[cache] = ["r", ""]
original_binary = extracted[SELECTED[2]]
reject("changed contents still marked added by Docker", lambda: extracted.__setitem__(SELECTED[2], ["f", "0" * 64]))
extracted[SELECTED[2]] = original_binary
fixture()
verify(SELECTED)
reject("mutable look-alike tag", lambda: replies[BASE+"/json"].update(Image="sha256:" + "b"*64))
reject("wrong local image", lambda: replies["/images/"+PIN+"/json"].update(Id="sha256:" + "b"*64))
reject("wrong platform", lambda: replies["/images/"+PIN+"/json"].update(Architecture="arm64"))
reject("stopped container", lambda: replies[BASE+"/json"]["State"].update(Running=False))
reject("PID reuse", lambda: states[42].update(ticks=456))
reject("mount namespace changed", lambda: states[42].update(namespaces=("mnt:[7777]", "pid:[4026533001]")))
reject("same title but different executable", lambda: globals().update(exe=lambda proc: ("/usr/bin/python3", files[PY])))

exe = lambda proc: (SELECTED[2], files[SELECTED[2]]) if proc == 42 else (PY, files[PY])
reject("master absent from Docker top", lambda: replies[BASE+"/top?ps_args=-eo%20pid"]["Processes"].pop())
reject("panel outside container", lambda: states[41].update(cgroup=b"0::/not-docker\n"))
reject("panel outside PID namespace", lambda: states[41].update(namespaces=("mnt:[4026533000]", "pid:[9]")))
reject("stale PID file", lambda: globals().update(panel_pid=(33, panel_pid[1])))
reject("panel title alone", lambda: titles.update({41: b"BT-Panel\0"}))
reject("wrong panel script", lambda: titles.update({41: titles[41].replace(b"BT-Panel", b"other.py")}))
reject("mount covering the panel entry", lambda: files.update({PANEL: (1, 44, 11)}))
reject("mount covering the PID file", lambda: globals().update(panel_pid=(2, (1, 46, 11, 0, 0))))
reject("different root overlay", lambda: globals().update(mount_row=mount_row.replace(upper.encode(), b"/elsewhere")))
reject("reordered image lower layers", lambda: globals().update(mount_row=mount_row.replace(lower.encode(), b":".join(reversed(lower.encode().split(b":"))))))
for target in (SELECTED[2], PANEL, PY, "/www/server/panel/class/public.py", "/usr/local/lib/libnginx.so"):
    reject("writable layer replacement: " + target, lambda: replies[BASE+"/changes"].append({"Path": target, "Kind": 0}))
reject("mount covering panel code", lambda: globals().update(mount_row=mount_row + b"11 10 0:2 / /www/server/panel/class rw - tmpfs tmpfs rw\n"))
reject("broken writable layer evidence", lambda: replies.update({BASE+"/changes": {}}))
reject("permission denied", lambda: globals().update(mountinfo=lambda proc: (_ for _ in ()).throw(PermissionError())))
mountinfo = lambda proc: mount_row

first_get = get
count = 0

def get(endpoint):
    global count
    if endpoint == BASE + "/json":
        count += 1
        if count == 2:
            states[41]["ticks"] += 1
    return first_get(endpoint)

reject("panel drift on recheck", lambda: None)
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe policy: %v\n%s", err, out)
	}
}
