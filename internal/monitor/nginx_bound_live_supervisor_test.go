package monitor

// Only this disposable fixture has an enforced single writer: Docker sets up
// an otherwise unused UID with private configuration directories. Tester has
// no direct access, sudo, or signal rights in the tested path. The broker runs
// as that UID and accepts only fixed stage verbs and predetermined fixture
// data. Its serial dispatcher is the only way an external edit or HUP can
// occur. The trusted Nginx binary and canned configuration are not arbitrary
// code, and nothing in the fixture can exec in an existing master. Docker
// control and container root are trusted provisioning, not in the model.
const boundLiveSupervisor = `
import hashlib
import pwd
import re
import socket
import stat
import struct


UID = 45037

def drop():
    os.setgroups([])
    os.setgid(UID)
    os.setuid(UID)
    assert os.getresuid() == (UID, UID, UID)
    assert os.getresgid() == (UID, UID, UID)


def identity(file):
    with open(file, 'rb', opener=lambda name, flags: os.open(name, flags | os.O_NOFOLLOW)) as inp:
        s = os.fstat(inp.fileno())
        assert stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and s.st_uid == UID
        return dict(ID=[s.st_dev, s.st_ino], Hash=hashlib.sha256(inp.read()).hexdigest())


def proc_info(pid, exe, parent=None):
    p = Path('/proc') / str(pid)
    info = (p / 'stat').read_text().rsplit(') ', 1)[1].split()
    assert info[0] != 'Z' and os.readlink(p / 'exe') == exe
    if parent is not None:
        assert [int(n) for n in info[1:3]] == [parent, parent]
        assert (p / 'cmdline').read_bytes().startswith(b'nginx: worker process')
    return dict(PID=pid, Ticks=int(info[19]))


class Fixture:
    def __init__(self, fields):
        self.prefix, self.exe, self.main, self.site, self.pidfile, self.marker, self.main_text, self.site_text = fields
        self.args = [self.exe, '-p', self.prefix, '-c', self.main, '-e', 'stderr']

    def launch(self, running):
        self.master = subprocess.Popen(self.args, stdin=subprocess.DEVNULL, stdout=sys.stderr, start_new_session=True)
        running.callback(stop, self.master)
        self.start = identify(self.master, self.exe, self.pidfile)['StartTicks']
        self.fd = os.pidfd_open(self.master.pid)
        running.callback(os.close, self.fd)
        self.exe_id = Path(self.exe).stat()
        assert not self.exe_id.st_mode & 0o222 and self.exe_id.st_uid == 0
        self.context = self.execution_context()
        self.wait_worker()

    def execution_context(self):
        proc = Path('/proc') / str(self.master.pid)
        assert os.path.samestat(self.exe_id, (proc / 'exe').stat())
        assert os.path.samestat(self.exe_id, Path(self.exe).stat())
        assert (proc / 'cmdline').read_bytes().startswith(b'nginx: master process ')
        creds = tuple(line for line in (proc / 'status').read_text().splitlines() if line.startswith(('Uid:', 'Gid:')))
        assert len(creds) == 2 and all(line.split()[1:] == [str(UID)] * 4 for line in creds)
        return tuple(os.readlink(proc / name) for name in ('ns/pid', 'ns/mnt', 'root', 'cwd'))

    def runtime(self):
        pid = self.master.pid
        assert not select.select([self.fd], [], [], 0)[0]
        master = proc_info(pid, self.exe)
        assert master['Ticks'] == self.start and self.execution_context() == self.context
        children = (Path('/proc') / str(pid) / 'task' / str(pid) / 'children').read_text().split()
        if len(children) != 1:
            raise FileNotFoundError('fixture does not yet have one worker')
        worker = proc_info(int(children[0]), self.exe, pid)
        return dict(Master=master, Worker=worker)

    def wait_worker(self, old=None):
        deadline = time.monotonic() + 4
        while time.monotonic() < deadline:
            try:
                worker = self.runtime()['Worker']
                if worker != old:
                    return
            except FileNotFoundError:
                pass
            time.sleep(0.025)
        raise RuntimeError('expected fixture worker did not become ready')

    def snapshot(self):
        return dict(Main=identity(self.main), Site=identity(self.site), PIDFile=identity(self.pidfile), **self.runtime())


# Create one immutable validation view before either master runs. The private
# bind mount keeps the original absolute paths and arguments. The executable
# has the same inode on both sides. -t runs as the same non-root UID and may
# only touch scratch equivalents of A's runtime files. This is only valid for
# the fixed two-file, one-absolute-include fixtures below.
VALIDATOR = '''import hashlib, os, subprocess, sys
from pathlib import Path
uid, shadow, prefix, live_ns, dev, ino, main_hash, candidate_hash, original_hash, *command = sys.argv[1:]
uid = int(uid)
assert os.readlink('/proc/self/ns/mnt') != live_ns
subprocess.run(['/usr/bin/mount', '--bind', shadow, prefix], check=True, stdout=sys.stderr)
os.setgroups([])
os.setgid(uid)
os.setuid(uid)
assert os.getresuid() == (uid, uid, uid) and os.getresgid() == (uid, uid, uid)
exe = Path(command[0]).stat()
assert (exe.st_dev, exe.st_ino) == (int(dev), int(ino))
assert os.path.samefile(shadow, prefix)
print('mounted', flush=True)
for line in sys.stdin:
    site_hash = line.strip()
    assert site_hash in (candidate_hash, original_hash)
    assert hashlib.sha256(Path(command[4]).read_bytes()).hexdigest() == main_hash
    assert hashlib.sha256((Path(prefix) / 'site.conf').read_bytes()).hexdigest() == site_hash
    result = subprocess.run(command + ['-t'], stdout=sys.stderr, timeout=4)
    print('valid' if result.returncode == 0 else 'invalid', flush=True)
'''


def own(file):
    os.chown(file, UID, UID)


def sync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def write_synced(path, data):
    with Path(path).open('xb') as out:
        out.write(data)
        out.flush()
        os.fsync(out.fileno())


def write_receipt(path, record, update=False):
    staged = path.with_suffix('.pending') if update else path
    write_synced(staged, json.dumps(record).encode('ascii'))
    if update:
        os.replace(staged, path)
    sync_dir(path.parent)


def child_cleanup(child):
    child.stdin.close()
    try:
        child.wait(timeout=4)
    except subprocess.TimeoutExpired:
        child.kill()
        child.wait(timeout=2)


def expect_line(child, expected):
    if not select.select([child.stdout], [], [], 5)[0] or child.stdout.readline().strip() != expected:
        raise RuntimeError('isolated validator did not produce its expected outcome')


def validate_leaf(checker, site_hash):
    checker.stdin.write(site_hash + '\n')
    checker.stdin.flush()
    expect_line(checker, 'valid')


def install_leaf(fixture, data, expected_hash, audit):
    staged = Path(fixture.prefix) / '.staged'
    write_synced(staged, data)
    assert identity(staged)['Hash'] == expected_hash
    os.replace(staged, fixture.site)
    audit['Commits'] += 1
    sync_dir(fixture.prefix)
    return fixture.snapshot()


os.umask(0o077)
assert os.getuid() == 0
try:
    pwd.getpwuid(UID)
except KeyError:
    pass
else:
    raise RuntimeError('fixture UID is not reserved for the broker')
for p in Path('/proc').glob('[0-9]*/status'):
    try:
        credentials = next(s for s in p.read_text().splitlines() if s.startswith('Uid:'))
        assert str(UID) not in credentials.split()[1:]
    except FileNotFoundError:
        pass

tester = pwd.getpwnam('tester').pw_uid
assert tester not in (0, UID)
root = Path(sys.argv[1])
a, b = (Fixture(sys.argv[i:i+8]) for i in (2, 10))
with ExitStack() as running:
    root.mkdir(mode=0o711)
    running.callback(remove_root, root, root.lstat())
    own(root)
    root.chmod(0o711)
    for f in (a, b):
        Path(f.prefix).mkdir()
        own(f.prefix)
        shutil.copy('/usr/sbin/nginx', f.exe)
        # The immutable executable remains root-owned but usable by the fixture.
        os.chmod(f.exe, 0o555)
        for path, text in ((f.main, f.main_text), (f.site, f.site_text)):
            Path(path).write_text(text, encoding='ascii')
            own(path)
    candidate = a.site_text.replace('return 200 ' + a.marker + ';', 'return 200 ' + a.marker + '-new;')
    assert candidate != a.site_text
    shadow = root / 'shadow'
    shadow.mkdir()
    own(shadow)
    os.link(a.exe, shadow / 'nginx')
    for path, text in ((shadow / 'nginx.conf', a.main_text), (shadow / 'site.conf', candidate)):
        path.write_text(text, encoding='ascii')
        own(path)
    digest = lambda text: hashlib.sha256(text.encode('ascii')).hexdigest()
    exe = Path(a.exe).stat()
    checker = subprocess.Popen(['/usr/bin/unshare', '--mount', '--propagation', 'private', 'python3', '-I', '-c',
                                VALIDATOR, str(UID), str(shadow), a.prefix, os.readlink('/proc/self/ns/mnt'),
                                str(exe.st_dev), str(exe.st_ino), digest(a.main_text), digest(candidate), digest(a.site_text), *a.args],
                               stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    running.callback(child_cleanup, checker)
    expect_line(checker, 'mounted')

    drop()
    for f in (a, b):
        f.launch(running)
    snapshot = lambda: [f.snapshot() for f in (a, b)]
    listener = running.enter_context(socket.socket(socket.AF_UNIX))
    control = root / 'control'
    listener.bind(str(control))
    control.chmod(0o666)
    listener.listen(4)
    phase = 'open'
    original = snapshot()[0]
    backup = root / 'backup'
    backup_id = None
    installed = None
    active_id = None
    restore = None
    old_worker = None
    audit = dict(Commits=0, HUPs=0)
    print('ready', flush=True)
    while True:
        readable = select.select([sys.stdin, listener], [], [], 24)[0]
        if sys.stdin in readable:
            assert sys.stdin.buffer.read(1) == b''
            break
        if listener not in readable:
            raise RuntimeError('fixture dispatcher timed out')
        conn, _ = listener.accept()
        with conn:
            conn.settimeout(3)
            _, peer_uid, _ = struct.unpack('3i', conn.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
            assert peer_uid == tester
            with conn.makefile('rb') as stream:
                verb = stream.readline(96)
            reply = dict(Status='denied')
            command = re.fullmatch(rb'(commit_receipt|commit_for_reload|observe_receipt|reload_receipt|commit_restore) ([A-Z2-7]{26})\n', verb)
            prepare = re.fullmatch(rb'prepare_restore ([A-Z2-7]{26}) ([A-Z2-7]{26})\n', verb)
            op = command[1] if command else None
            op_id = command[2].decode('ascii') if command else None
            receipt = root / ('receipt.' + op_id) if command else None
            if op == b'observe_receipt':
                # Re-open the restricted file by the caller's exact ID. No
                # mutations occur along this path, including when it is missing.
                try:
                    record = json.loads(receipt.read_bytes())
                except FileNotFoundError:
                    reply = dict(Status='missing')
                else:
                    assert record['ID'] == op_id
                    observed_backup = root / ('backup.' + op_id) if record.get('Source') else backup
                    if record.get('SignalSent') and active_id == op_id:
                        a.wait_worker(record['Target']['Worker'])
                    reply = dict(Status='recorded', Receipt=record, Backup=identity(observed_backup), Pair=snapshot(), Audit=audit)
            elif verb == b'snapshot\n':
                reply = dict(Status='snapshot', Pair=snapshot(), Audit=audit)
            elif verb == b'validate\n' and phase == 'open' and snapshot()[0] == original:
                write_synced(backup, Path(a.site).read_bytes())
                sync_dir(root)
                backup_id = identity(backup)
                assert backup_id['Hash'] == original['Site']['Hash']
                validate_leaf(checker, digest(candidate))
                phase = 'validated'
                reply = dict(Status='validated', Backup=backup_id)
            elif verb in (b'external_content\n', b'same_bytes_new_inode\n') and phase == 'validated':
                if verb == b'same_bytes_new_inode\n':
                    edit = Path(a.prefix) / '.edit'
                    with edit.open('x', encoding='ascii') as out:
                        out.write(a.site_text)
                    os.replace(edit, a.site)
                else:
                    text = a.site_text.replace('return 200 ' + a.marker + ';', 'return 200 external;')
                    # Keep the inode: an inode-only guard must fail this case.
                    Path(a.site).write_text(text, encoding='ascii')
                reply = dict(Status='external', Pair=snapshot())
            elif (verb == b'commit\n' or op in (b'commit_receipt', b'commit_for_reload')) and phase == 'validated':
                # Atomic only in this fixture: the private directories and
                # serial dispatcher exclude every other unprivileged writer.
                if a.snapshot() != original or identity(backup) != backup_id:
                    phase = 'conflict'
                    reply = dict(Status='changed')
                else:
                    installed = install_leaf(a, candidate.encode('ascii'), digest(candidate), audit)
                    phase = 'installed'
                    reply = dict(Status='installed')
                    if op:
                        active_id = op_id
                        record = dict(ID=op_id, Target=installed, Backup=backup_id)
                        write_receipt(receipt, record)
                        if op == b'commit_receipt':
                            phase = 'installed_without_reload'
                        reply['Receipt'] = record
            elif verb in (b'restore_external_target_content\n', b'restore_external_target_inode\n', b'restore_external_backup_content\n') and active_id and phase in ('signaled', 'restore_validated'):
                if verb == b'restore_external_target_inode\n':
                    edit = Path(a.prefix) / '.edit'
                    write_synced(edit, Path(a.site).read_bytes())
                    os.replace(edit, a.site)
                elif verb == b'restore_external_backup_content\n':
                    backup.write_bytes(b'external backup')
                else:
                    text = a.site_text.replace('return 200 ' + a.marker + ';', 'return 200 external;')
                    Path(a.site).write_text(text, encoding='ascii')
                reply = dict(Status='external')
            elif prepare and phase == 'signaled' and restore is None:
                source_id, restore_id = (field.decode('ascii') for field in prepare.groups())
                planned_receipt = root / ('receipt.' + restore_id)
                if source_id == active_id and not planned_receipt.exists():
                    source = json.loads((root / ('receipt.' + source_id)).read_bytes())
                    current = a.snapshot()
                    if (source['ID'] == source_id and source.get('SignalSent') and
                            current['Worker'] != source['Target']['Worker'] and
                            current == dict(source['Target'], Worker=current['Worker']) and
                            identity(backup) == source['Backup']):
                        undo = root / ('backup.' + restore_id)
                        write_synced(undo, Path(a.site).read_bytes())
                        sync_dir(root)
                        undo_id = identity(undo)
                        assert undo_id['Hash'] == current['Site']['Hash']
                        (shadow / 'site.conf').write_bytes(backup.read_bytes())
                        validate_leaf(checker, source['Backup']['Hash'])
                        restore = dict(ID=restore_id, Source=source_id, Current=current,
                                       OriginalBackup=source['Backup'], Undo=undo_id)
                        phase = 'restore_validated'
                        reply = dict(Status='prepared', Backup=undo_id)
                    else:
                        reply = dict(Status='changed')
            elif op == b'commit_restore' and phase == 'restore_validated' and op_id == restore['ID']:
                undo = root / ('backup.' + op_id)
                if a.snapshot() != restore['Current'] or identity(backup) != restore['OriginalBackup'] or identity(undo) != restore['Undo']:
                    phase = 'conflict'
                    reply = dict(Status='changed')
                else:
                    installed = install_leaf(a, backup.read_bytes(), restore['OriginalBackup']['Hash'], audit)
                    active_id = op_id
                    record = dict(ID=op_id, Source=restore['Source'], Target=installed, Backup=restore['Undo'])
                    write_receipt(receipt, record)
                    phase = 'installed'
                    reply = dict(Status='installed', Receipt=record)
            elif ((verb == b'reload\n' and active_id is None) or (op == b'reload_receipt' and active_id == op_id)) and phase == 'installed' and a.snapshot() == installed:
                # Master cannot exec in this fixture: reserved UID with no
                # login, no arbitrary configuration/commands, no USR2 path.
                # Check its generation above, then send only on its pidfd.
                old_worker = installed['Worker']
                signal.pidfd_send_signal(a.fd, signal.SIGHUP)
                audit['HUPs'] += 1
                phase = 'signaled'
                reply = dict(Status='signaled')
                if op:
                    record = json.loads(receipt.read_bytes())
                    assert record['ID'] == op_id and record['Target'] == installed
                    record['SignalSent'] = True
                    write_receipt(receipt, record, update=True)
                    reply['Receipt'] = record
            elif verb == b'await_new_worker\n' and phase == 'signaled':
                a.wait_worker(old_worker)
                reply = dict(Status='observed', Pair=snapshot(), Audit=audit)
            conn.sendall((json.dumps(reply) + '\n').encode('ascii'))
`
