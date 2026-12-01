"""One SSH invocation; no installed executable and no arbitrary Docker command."""
import base64
import contextlib
import fcntl
import hashlib
import http.client
import ipaddress
import json
import os
from pathlib import Path
import pwd
import re
import select
import socket
import stat
import subprocess
import sys
import tempfile
import time

FRAME = 'FINALLYSHELL_NGINX_DOCKER_V1\n'
SOCKET = '/var/run/docker.sock'
VOLUME = 'finallyshell-nginx-site-data'
LABEL = 'io.finallyshell.nginx.deployment'
CONFIG = '/etc/nginx/finallyshell.conf'
DATA = '/srv/finallyshell/nginx/sites'
HEALTH_PATH = '/_finallyshell_nginx_health'
HEALTH_HOST = 'finallyshell-health.invalid'
LIMIT = 256 * 1024
CONFIRMATION_TTL = 120
ENGINE = re.compile(r'[A-Za-z0-9][A-Za-z0-9:-]{2,95}\Z')
DOCKER = next((p for p in ('/usr/bin/docker', '/usr/local/bin/docker', '/bin/docker') if os.access(p, os.X_OK)), '')


class Refused(Exception):
    """A known pre-dispatch rejection or verified restoration."""


class Uncertain(Exception):
    """Keep the admitted operation pending; no blind replay or cleanup."""


def valid_hex(value, size):
    return isinstance(value, str) and len(value) == size and value.strip('0') and re.fullmatch('[0-9a-f]+', value)


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def canonical(value):
    return json.dumps(value, ensure_ascii=True, sort_keys=True, separators=(',', ':')).encode('ascii')


def docker(*args, timeout=20, check=True, include_stderr=False):
    if not DOCKER:
        raise Uncertain()
    # Explicit host and an empty client config; never honor Docker contexts,
    # credential helpers, aliases or environment-provided proxy settings.
    result = subprocess.run((DOCKER, '--config', '/dev/null', '--host', 'unix://' + SOCKET, *args),
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT if include_stderr else subprocess.DEVNULL,
                            timeout=timeout, check=False)
    if len(result.stdout) > LIMIT or check and result.returncode != 0:
        raise Uncertain()
    return result


def inspect(kind, object_id):
    return json.loads(docker(kind, 'inspect', '--format', '{{json .}}', '--', object_id).stdout)


def engine():
    try:
        info = os.stat(SOCKET)
        if not DOCKER or not stat.S_ISSOCK(info.st_mode) or info.st_uid != 0:
            return 'unavailable', '', ''
        raw = docker('info', '--format', '{{.ID}}|{{.ServerVersion}}|{{.OSType}}|{{.Architecture}}').stdout
        eng, version, platform, arch = raw.decode('ascii').strip().split('|')
        arch = {'x86_64': 'amd64', 'amd64': 'amd64', 'aarch64': 'arm64', 'arm64': 'arm64'}.get(arch, '')
        if platform != 'linux' or not arch or not ENGINE.fullmatch(eng) or not re.fullmatch(r'\d+\.\d+\.\d+', version) or int(version.split('.')[0]) < 28:
            return 'incompatible', '', ''
        return 'ok', eng, arch
    except (OSError, ValueError, Uncertain, subprocess.TimeoutExpired):
        return 'unavailable', '', ''


def path_for(eng):
    home = Path(pwd.getpwuid(os.getuid()).pw_dir)
    if not home.is_absolute() or home.resolve(strict=True) != home or home.stat().st_uid != os.getuid():
        raise Uncertain()
    return home / '.local' / 'share' / 'finallyshell' / 'nginx-docker' / sha(eng.encode('ascii'))


def private_dir(path, create=False):
    if create and not path.exists():
        if path.parent.resolve() != path.parent:
            raise Uncertain()
        path.mkdir(mode=0o700, parents=True, exist_ok=True)
    if not path.exists():
        return False
    metadata = path.lstat()
    if path.resolve(strict=True) != path or not stat.S_ISDIR(metadata.st_mode) or metadata.st_uid != os.getuid() or metadata.st_mode & 0o077:
        raise Uncertain()
    return True


def sync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def read_regular(path, public=False):
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except FileNotFoundError:
        return None
    with os.fdopen(fd, 'rb') as stream:
        meta = os.fstat(stream.fileno())
        if not stat.S_ISREG(meta.st_mode) or meta.st_uid != os.getuid() or meta.st_nlink != 1 or meta.st_size > LIMIT:
            raise Uncertain()
        if meta.st_mode & (0o022 if public else 0o077):
            raise Uncertain()
        raw = stream.read(LIMIT + 1)
        end = os.fstat(stream.fileno())
        if len(raw) != meta.st_size or (end.st_size, end.st_ctime_ns, end.st_mtime_ns) != (meta.st_size, meta.st_ctime_ns, meta.st_mtime_ns):
            raise Uncertain()
        return raw


def read_json(path):
    raw = read_regular(path)
    return None if raw is None else json.loads(raw)


def write_atomic(path, raw, mode=0o600):
    if len(raw) > LIMIT:
        raise Uncertain()
    fd, name = tempfile.mkstemp(prefix='.write-', dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            os.fchmod(stream.fileno(), mode)
            stream.write(raw)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
        sync_dir(path.parent)
    finally:
        with contextlib.suppress(FileNotFoundError):
            os.unlink(name)


def write_json(path, value):
    write_atomic(path, canonical(value))


@contextlib.contextmanager
def hold(path):
    fd = os.open(path / 'lock', os.O_CREAT | os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
    try:
        meta = os.fstat(fd)
        if not stat.S_ISREG(meta.st_mode) or meta.st_uid != os.getuid() or meta.st_nlink != 1 or meta.st_mode & 0o077:
            raise Uncertain()
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def volume_exists():
    names = docker('volume', 'ls', '--format', '{{.Name}}').stdout.decode('ascii').splitlines()
    return VOLUME in names


def check_volume(deploy):
    volume = inspect('volume', VOLUME)
    if volume.get('Name') != VOLUME or volume.get('Driver') != 'local' or volume.get('Options') or (volume.get('Labels') or {}) != {LABEL: deploy}:
        raise Uncertain()


def network_name(deploy):
    return 'finallyshell-nginx-' + deploy


def check_network(deploy, network_id):
    net = inspect('network', network_id)
    if net.get('Id') != network_id or net.get('Name') != network_name(deploy) or net.get('Driver') != 'bridge' or (net.get('Labels') or {}) != {LABEL: deploy}:
        raise Uncertain()


def config_path(path, revision):
    if not valid_hex(revision, 64):
        raise Uncertain()
    return path / ('config-' + revision + '.conf')


def check_config(path, revision):
    file = config_path(path, revision)
    raw = read_regular(file, public=True)
    if raw is None or sha(raw) != revision:
        raise Uncertain()
    return file


def stage_config(path, revision, text):
    raw = text.encode('utf-8')
    if sha(raw) != revision:
        raise Refused('invalid_config')
    target = config_path(path, revision)
    old = read_regular(target, public=True)
    if old is None:
        write_atomic(target, raw, 0o644)
    elif old != raw:
        raise Refused('stale')
    return target


def bound(addr):
    host, number = addr.rsplit(':', 1)
    ip, port = ipaddress.IPv4Address(host), int(number)
    if str(ip) != host or str(port) != number or not 1024 <= port <= 65535 or ip.is_unspecified or ip.is_multicast or ip == ipaddress.IPv4Address('255.255.255.255'):
        raise Refused('conflict')
    return host, port


def published_conflict(addr, except_id=''):
    host, port = bound(addr)
    ids = docker('container', 'ls', '-q', '--no-trunc').stdout.decode('ascii').splitlines()
    own_running = False
    for container_id in ids:
        if not valid_hex(container_id, 64):
            raise Uncertain()
        obj = inspect('container', container_id)
        if obj.get('Id') != container_id:
            raise Uncertain()
        if container_id == except_id:
            own_running = obj['State']['Running'] is True
            continue
        for bindings in (obj['HostConfig'].get('PortBindings') or {}).values():
            if any(str(port) == pub.get('HostPort') for pub in bindings or []):
                raise Refused('conflict')
    for name, family in (('tcp', socket.AF_INET), ('tcp6', socket.AF_INET6)):
        with open('/proc/net/' + name, 'rt', encoding='ascii') as stream:
            next(stream)
            for line in stream:
                fields = line.split()
                address, number = fields[1].split(':')
                if fields[3] != '0A' or int(number, 16) != port:
                    continue
                raw = bytes.fromhex(address)
                if sys.byteorder == 'little':
                    raw = b''.join(raw[i:i + 4][::-1] for i in range(0, len(raw), 4))
                if not (own_running and socket.inet_ntop(family, raw) == host):
                    raise Refused('conflict')


def docker_image(release, arch, phase):
    image_id = release['image_id']
    manifest = release['manifest']
    if release['architecture'] != arch or any(not value.startswith('sha256:') or not valid_hex(value[7:], 64) for value in (image_id, manifest)):
        raise Refused('incompatible')
    ref = 'docker.io/library/nginx@' + manifest
    pull = docker('image', 'inspect', '--format', '{{.Id}}', '--', image_id, check=False)
    if pull.returncode != 0:
        phase('pull')
        docker('image', 'pull', '--platform', 'linux/' + arch, '--', ref, timeout=120)
    obj = inspect('image', image_id)
    if obj.get('Id') != image_id or obj.get('Os') != 'linux' or obj.get('Architecture') != arch:
        raise Refused('incompatible')
    if 'NGINX_VERSION=' + release['version'] not in (obj.get('Config') or {}).get('Env', []):
        raise Refused('incompatible')
    return image_id


def settings(image_id, file, deploy, name, *, attach_data=True):
    args = ('--name', name, '--label', LABEL + '=' + deploy, '--user', '101:101', '--read-only', '--cap-drop', 'ALL',
            '--security-opt', 'no-new-privileges', '--pids-limit', '128', '--log-driver', 'local', '--entrypoint', '/usr/sbin/nginx',
            '--tmpfs', '/tmp:rw,nodev,nosuid,noexec,uid=101,gid=101,mode=0700',
            '--tmpfs', '/var/cache/nginx:rw,nodev,nosuid,noexec,uid=101,gid=101,mode=0700',
            '--mount', 'type=bind,src=' + str(file) + ',dst=' + CONFIG + ',readonly')
    if attach_data:
        args += ('--mount', 'type=volume,src=' + VOLUME + ',dst=' + DATA + ',readonly,volume-nocopy')
    return args, (image_id, '-c', CONFIG, '-g', 'daemon off;')


def signature(obj):
    conf, host, net = obj['Config'], obj['HostConfig'], obj['NetworkSettings']
    # Docker builds the observed mounts from a map; ordering is not identity.
    mounts = sorted(obj.get('Mounts') or [], key=canonical)
    return sha(canonical({
        'image': obj['Image'], 'path': obj['Path'], 'args': obj['Args'], 'labels': conf.get('Labels'),
        'user': conf.get('User'), 'mounts': mounts, 'binds': host.get('Binds'),
        'mount_options': host.get('Mounts'), 'ports': host.get('PortBindings'), 'security': host.get('SecurityOpt'),
        'network': sorted((net.get('Networks') or {}).keys()),
        'namespace': [host.get('NetworkMode'), host.get('PidMode'), host.get('IpcMode')],
        'read_only': host.get('ReadonlyRootfs'), 'privileged': host.get('Privileged'), 'tmpfs': host.get('Tmpfs'),
        'cap_drop': host.get('CapDrop'), 'cap_add': host.get('CapAdd'),
    }))


def verify_current(path, state, current):
    binding = current['binding']
    if (binding['engine_id'], binding['deployment_id']) != (state['engine'], state['deployment']) or not valid_hex(binding['container_id'], 64):
        raise Uncertain()
    check_config(path, binding['revision'])
    check_volume(state['deployment'])
    check_network(state['deployment'], state['network'])
    obj = inspect('container', binding['container_id'])
    if obj.get('Id') != binding['container_id'] or obj.get('Image') != binding['image_id'] or signature(obj) != current['signature']:
        raise Uncertain()
    actual = dict(binding, running=obj['State']['Running'] is True)
    return obj, actual


def http_healthy(binding, token):
    host, port = bound(binding['bind'])
    for _ in range(16):
        conn = http.client.HTTPConnection(host, port, timeout=1)
        try:
            conn.request('GET', HEALTH_PATH, headers={'Host': HEALTH_HOST, 'Connection': 'close'})
            response = conn.getresponse()
            if response.status == 200 and response.read(128) == token.encode('ascii'):
                return True
        except (OSError, http.client.HTTPException):
            pass
        finally:
            conn.close()
        time.sleep(0.25)
    return False


def receipt_path(path, operation):
    if not valid_hex(operation, 32):
        raise Uncertain()
    return path / ('receipt-' + operation + '.json')


def pending_operation(path, state):
    pending = state.get('pending')
    if not pending:
        return ''
    result = read_json(receipt_path(path, pending))
    if result is not None and result.get('state') in ('succeeded', 'failed'):
        return ''
    return pending


def state_generation(state):
    generation = state.get('generation', 1)
    if type(generation) is not int or generation < 1:
        raise Uncertain()
    return generation


def clearly_stopped(obj):
    actual = obj['State']
    return (actual.get('Status') in ('created', 'exited') and actual.get('Running') is False
            and all(actual.get(field) is False for field in ('Restarting', 'Dead', 'Paused')))


def previous_binding(path, state):
    previous = state.get('previous')
    if previous is not None:
        try:
            obj, binding = verify_current(path, state, previous)
            if clearly_stopped(obj):
                return binding
        except (OSError, ValueError, KeyError, TypeError, Uncertain, subprocess.TimeoutExpired):
            # Previous is optional. Its loss must not taint a verified active
            # container or create an unresolved operation before any switch.
            pass
    return None


def overview(eng, arch, path):
    status = {'engine_id': eng, 'architecture': arch, 'generation': 1}
    try:
        state = read_json(path / 'state.json') if private_dir(path) else None
        if state is None:
            return dict(status, code='drifted' if volume_exists() else 'not_installed')
        if state['engine'] != eng:
            return dict(status, code='drifted')
        status['generation'] = state_generation(state)
        pending = pending_operation(path, state)
        if pending:
            return dict(status, code='blocked', pending=pending)
        current = state.get('active')
        if current is None:
            return dict(status, code='drifted' if volume_exists() else 'not_installed')
        _, binding = verify_current(path, state, current)
        return dict(status, code='ok', binding=binding, version=current['version'],
                    sites=current.get('sites', []), can_rollback=previous_binding(path, state) is not None)
    except (OSError, ValueError, KeyError, TypeError, Uncertain, subprocess.TimeoutExpired):
        return dict(status, code='drifted')


def validate_candidate(phase, state, path, build, check_name):
    phase('validate')
    old_binding = None
    if state.get('active') is not None:
        _, old_binding = verify_current(path, state, state['active'])
    file = check_config(path, build['revision'])
    # Docker would implicitly create an absent named volume for this probe.
    # A first install has no sites, so validate without the formal data mount.
    args, cmd = settings(build['image_id'], file, state['deployment'], check_name, attach_data=old_binding is not None)
    test = docker('container', 'run', '--rm', '--network', 'none', *args, *cmd, '-t', timeout=25, check=False)
    if test.returncode != 0:
        raise Refused('invalid_config')
    if old_binding is not None and old_binding != verify_current(path, state, state['active'])[1]:
        raise Refused('stale')


def replacement(phase, path, state, request, arch, old_obj, old, replacing_sites=False):
    action, op = request['action'], request['id']
    install = action == 'install'
    if action == 'rollback':
        previous = state.get('previous')
        pb = previous_binding(path, state)
        if pb is None:
            raise Refused('stale')
    if install:
        addr = request['bind']
        published_conflict(addr)
        if volume_exists():
            raise Refused('stale')
    else:
        addr = old['binding']['bind']
        published_conflict(addr, old['binding']['container_id'])
    if install or replacing_sites:
        revision = request['new_revision']
        stage_config(path, revision, request['config'])
        new = {'revision': revision, 'health': request['health'], 'sites': request.get('sites', [])}
    else:
        new = dict(revision=old['binding']['revision'], health=old['health'], sites=old.get('sites', []))
    if install or action == 'update':
        release = request['release']
        new['image_id'] = docker_image(release, arch, phase)
        new['version'] = release['version']
    elif action == 'rollback':
        new = dict(revision=pb['revision'], image_id=pb['image_id'], health=previous['health'], version=previous['version'], sites=previous.get('sites', []))
    else:
        new.update(image_id=old['binding']['image_id'], version=old['version'])
    prefix = 'finallyshell-nginx-' + op
    validate_candidate(phase, state, path, new, prefix + '-check')
    if action == 'rollback' and previous_binding(path, state) != pb:
        raise Refused('stale')
    if install:
        if volume_exists():
            raise Refused('stale')
        published_conflict(addr)
        deploy = state['deployment']
        phase('reserve')
        docker('volume', 'create', '--driver', 'local', '--label', LABEL + '=' + deploy, '--', VOLUME)
        check_volume(deploy)
        network_id = docker('network', 'create', '--driver', 'bridge', '--label', LABEL + '=' + deploy, '--', network_name(deploy)).stdout.decode('ascii').strip()
        if not valid_hex(network_id, 64):
            raise Uncertain()
        check_network(deploy, network_id)
        state['network'] = network_id
        write_json(path / 'state.json', state)
    file = check_config(path, new['revision'])
    args, cmd = settings(new['image_id'], file, state['deployment'], prefix)
    do_start = install or old_obj['State']['Running'] is True
    phase('create_candidate')
    container_id = docker('container', 'create', '--restart', 'no', '--network', state['network'], '--publish', addr + ':8080/tcp', *args, *cmd).stdout.decode('ascii').strip()
    if not valid_hex(container_id, 64):
        raise Uncertain()
    created = inspect('container', container_id)
    name_ok = created.get('Name') == '/' + prefix
    if created.get('Id') != container_id or not name_ok or created.get('Image') != new['image_id'] or created['Config']['Labels'].get(LABEL) != state['deployment'] or created['State']['Running'] is not False:
        raise Uncertain()
    candidate = {'binding': {'engine_id': state['engine'], 'deployment_id': state['deployment'],
                 'container_id': container_id, 'image_id': new['image_id'], 'revision': new['revision'],
                 'bind': addr, 'running': False}, 'health': new['health'], 'sites': new['sites'], 'version': new['version'],
                 'signature': signature(created)}
    # Persist enough identity before any service switch. The reference is
    # never used to authorize a repeat after loss of the original connection.
    state['candidate'] = candidate
    write_json(path / 'state.json', state)
    if do_start:
        if not install:
            if verify_current(path, state, old)[0]['State'] != old_obj['State']:
                raise Uncertain()
            phase('stop_previous')
            docker('container', 'stop', '--time', '10', '--', old['binding']['container_id'])
            old_stopped = verify_stopped(path, state, old)
        phase('recheck_ports')
        clear_ports_for_switch(addr, [container_id] if install else [container_id, old['binding']['container_id']])
        phase('start_candidate')
        started = docker('container', 'start', '--', container_id, check=False)
        if started.returncode != 0:
            if install or started.returncode < 0:
                raise Uncertain()
            restore_previous(phase, path, state, old, old_stopped, candidate)
        _, active_binding = verify_current(path, state, candidate)
        if not active_binding['running'] or not http_healthy(active_binding, candidate['health']):
            if not install:
                restore_previous(phase, path, state, old, old_stopped, candidate, stop_unhealthy=True)
            if active_binding['running']:
                require_recovery_connection(state)
                docker('container', 'stop', '--time', '10', '--', container_id)
            raise Uncertain()
        phase('enable_restart')
        docker('container', 'update', '--restart', 'unless-stopped', '--', container_id)
        _, candidate['binding'] = verify_current(path, state, candidate)
        if not candidate['binding']['running']:
            raise Uncertain()
    else:
        clear_ports_for_switch(addr, [container_id, old['binding']['container_id']])
        if verify_stopped(path, state, old) != old_obj['State'] or verify_stopped(path, state, candidate) != created['State']:
            raise Uncertain()
    # Preserve the original running/stopped state and its files for recovery.
    state['previous'] = old
    state['active'] = candidate
    state.pop('candidate', None)
    write_json(path / 'state.json', state)


def verify_stopped(path, state, record):
    obj, _ = verify_current(path, state, record)
    if not clearly_stopped(obj):
        raise Uncertain()
    return obj['State']


def connection_alive():
    # Check the original SSH command's output channel without adding bytes to
    # the framed reply. A closed peer reports HUP/ERR, not plain writability.
    fd = sys.stdout.fileno()
    mode = os.fstat(fd).st_mode
    if not (stat.S_ISFIFO(mode) or stat.S_ISSOCK(mode)):
        return False
    watcher = select.poll()
    watcher.register(fd, select.POLLOUT)
    return watcher.poll(0) == [(fd, select.POLLOUT)]


def require_recovery_connection(state):
    if engine()[:2] != ('ok', state['engine']) or not connection_alive():
        raise Uncertain()


def restore_previous(phase, path, state, old, old_stopped, candidate, *, stop_unhealthy=False):
    require_recovery_connection(state)
    phase('restore_previous')
    old_id, candidate_id = old['binding']['container_id'], candidate['binding']['container_id']
    if stop_unhealthy:
        if verify_stopped(path, state, old) != old_stopped:
            raise Uncertain()
        _, binding = verify_current(path, state, candidate)
        if binding['running']:
            if not connection_alive():
                raise Uncertain()
            docker('container', 'stop', '--time', '10', '--', candidate_id)
            require_recovery_connection(state)
    verify_stopped(path, state, candidate)
    if verify_stopped(path, state, old) != old_stopped:
        raise Uncertain()
    clear_ports_for_switch(old['binding']['bind'], [candidate_id, old_id])
    if not connection_alive():
        raise Uncertain()
    docker('container', 'start', '--', old_id)
    if not verify_current(path, state, old)[1]['running'] or not http_healthy(old['binding'], old['health']):
        raise Uncertain()
    state.pop('candidate')
    write_json(path / 'state.json', state)
    raise Refused('restored')


def clear_ports_for_switch(addr, own_ids):
    # Only verified stopped product IDs are safe to exclude from the switch.
    for cid in own_ids:
        obj = inspect('container', cid)
        if obj.get('Id') != cid or not clearly_stopped(obj):
            raise Uncertain()
    published_conflict(addr)


def lifecycle(phase, path, state, request, old_obj, old):
    action, binding = request['action'], old['binding']
    container_id = binding['container_id']
    was_running = old_obj['State']['Running'] is True
    if action == 'stop' and not was_running or action == 'start' and was_running or action == 'restart' and not was_running:
        raise Refused('not_running')
    if action != 'stop':
        published_conflict(binding['bind'], container_id)
    phase(action)
    if action == 'restart':
        docker('container', 'stop', '--time', '10', '--', container_id)
        clear_ports_for_switch(binding['bind'], [container_id])
        docker('container', 'start', '--', container_id)
    elif action == 'stop':
        docker('container', 'stop', '--time', '10', '--', container_id)
    else:
        docker('container', 'start', '--', container_id)
    obj, active = verify_current(path, state, old)
    if active['running'] != (action != 'stop') or action != 'stop' and not http_healthy(active, old['health']):
        raise Uncertain()
    if action == 'restart' and obj['State']['StartedAt'] == old_obj['State']['StartedAt']:
        raise Uncertain()
    if action != 'stop':
        docker('container', 'update', '--restart', 'unless-stopped', '--', container_id)
    old['binding'] = active
    write_json(path / 'state.json', state)


def execute(eng, arch, path, raw):
    req = json.loads(raw)
    operation = req['id']
    digest = sha(raw)
    if req['engine_id'] != eng or not valid_hex(operation, 32) or not valid_hex(req['deployment_id'], 32):
        raise Uncertain()
    key = receipt_path(path, operation)
    out = dict(id=operation, engine_id=eng, digest=digest, state='pending', code='unknown')
    private_dir(path, create=True)
    try:
        with hold(path):
            existing = read_json(key)
            if existing is not None:
                if (existing.get('id'), existing.get('engine_id'), existing.get('digest')) != (operation, eng, digest):
                    raise Uncertain()
                return existing
            state = read_json(path / 'state.json')
            if state is None:
                state = {'engine': eng, 'deployment': req['deployment_id'], 'active': None}
            if state['engine'] != eng:
                return out
            pending = pending_operation(path, state)
            if pending == operation:
                # A crash can leave the admission durable but no receipt.
                # Do not turn this already-accepted operation into stale.
                return out
            generation = state_generation(state)
            confirmed, deadline = req.get('generation'), req.get('not_after')
            now = int(time.time())
            if (type(confirmed) is not int or confirmed != generation or type(deadline) is not int
                    or not now < deadline <= now + CONFIRMATION_TTL):
                out.update(state='failed', code='stale')
                write_json(key, out)
                return out
            if pending:
                return out
            active = state.get('active')
            # Consume the confirmation once, with the pending ID in the same
            # durable write, before any phase or operation side effect.
            state.update(generation=generation + 1, pending=operation)
            write_json(path / 'state.json', state)

            def phase(name):
                out.update(state='pending', code='pending', phase=name)
                write_json(key, out)

            phase('admitted')
            try:
                action = req['action']
                # Docker parses --mount as CSV even though argv is not a shell.
                if action in ('install', 'sites', 'update', 'rollback') and re.search(r'[,"\x00-\x1f\x7f]', str(path)):
                    raise Refused('incompatible')
                if action == 'install':
                    if active is not None or volume_exists():
                        raise Refused('stale')
                    state['deployment'] = req['deployment_id']
                    replacement(phase, path, state, req, arch, None, None)
                else:
                    if active is None:
                        raise Refused('stale')
                    obj, binding = verify_current(path, state, active)
                    if any(req.get(field) != binding[field] for field in ('container_id', 'deployment_id', 'image_id', 'revision', 'running')):
                        raise Refused('stale')
                    if action in ('start', 'stop', 'restart'):
                        lifecycle(phase, path, state, req, obj, active)
                    elif action in ('sites', 'update', 'rollback'):
                        replacement(phase, path, state, req, arch, obj, active, action == 'sites')
                    else:
                        raise Refused('incompatible')
                out.update(state='succeeded', code='ok')
            except Refused as exc:
                if state.get('candidate') is not None:
                    raise Uncertain() from exc
                out.update(state='failed', code=str(exc))
            write_json(key, out)
            return out
    except BlockingIOError:
        return out


def main():
    mode = sys.argv[1]
    # Sample before Docker probing so its duration does not inflate the clock offset.
    server_time = int(time.time()) if mode == 'inspect' else None
    code, eng, arch = engine()
    if code != 'ok':
        if mode == 'inspect':
            return dict(code=code, server_time=server_time)
        raise Uncertain()
    path = path_for(eng)
    if mode == 'inspect' and len(sys.argv) == 2:
        return dict(overview(eng, arch, path), server_time=server_time)
    if mode == 'logs' and len(sys.argv) == 6:
        expected, deployment, container, generation = sys.argv[2:]
        if eng != expected or not valid_hex(deployment, 32) or not valid_hex(container, 64) or not generation.isdecimal():
            raise Uncertain()
        before = overview(eng, arch, path)
        active = before.get('binding', {})
        if (before['code'] != 'ok' or before['generation'] != int(generation) or
                active.get('deployment_id') != deployment or active.get('container_id') != container):
            raise Uncertain()
        result = docker('container', 'logs', '--tail', '100', '--timestamps', '--', container, include_stderr=True)
        if overview(eng, arch, path) != before:
            raise Uncertain()
        return dict(container_id=container, generation=before['generation'], logs=result.stdout[-24576:].decode('utf-8', 'replace'))
    if mode == 'receipt' and len(sys.argv) == 5:
        expected, op, digest = sys.argv[2:]
        if eng != expected or not valid_hex(digest, 64):
            raise Uncertain()
        key = receipt_path(path, op)
        value = read_json(key) if private_dir(path) else None
        if value is None:
            return dict(id=op, engine_id=eng, digest=digest, state='pending', code='unknown')
        if value.get('digest') != digest or value.get('engine_id') != eng or value.get('id') != op:
            raise Uncertain()
        return value
    if mode == 'execute' and len(sys.argv) == 3:
        raw = base64.b64decode(sys.argv[2], validate=True)
        if len(raw) > 65536:
            raise Uncertain()
        return execute(eng, arch, path, raw)
    raise Uncertain()


if __name__ == '__main__':
    try:
        print(FRAME + canonical(main()).decode('ascii'))
    except (OSError, ValueError, KeyError, TypeError, Uncertain, subprocess.TimeoutExpired):
        # Do not expose remote paths, site data, engine output or credentials.
        sys.exit(1)
