"""Offline tests for the embedded runner: python -B nginx_docker_runner_test.py."""
import contextlib
import copy
import importlib.util
import io
import json
from pathlib import Path
import stat
import subprocess
import sys
import types
import unittest
from unittest.mock import patch


def load_runner():
    spec = importlib.util.spec_from_file_location('runner', Path(__file__).with_name('nginx_docker_runner.py'))
    runner = importlib.util.module_from_spec(spec)
    # The remote entry point is Linux-only; the unit tests replace its OS boundary.
    shims = {name: types.ModuleType(name) for name in ('fcntl', 'pwd')} if sys.platform == 'win32' else {}
    with patch.dict(sys.modules, shims):
        spec.loader.exec_module(runner)
    return runner


runner = load_runner()
ENGINE = 'engine-123'
DEPLOY = 'd' * 32
NETWORK = 'e' * 64
OLD, PREVIOUS, CANDIDATE = (c * 64 for c in 'abc')
IMAGE = 'sha256:' + 'f' * 64
ADDR = '127.0.0.1:8080'
NOW = 1_800_000_000


class SignatureTest(unittest.TestCase):
    def test_running_container_mount_order_is_not_identity(self):
        obj = {'Image': IMAGE, 'Path': '/usr/sbin/nginx', 'Args': [], 'Config': {},
               'HostConfig': {}, 'NetworkSettings': {}, 'Mounts': [
                   {'Type': 'bind', 'Source': '/config', 'Destination': '/etc/nginx/nginx.conf', 'RW': False},
                   {'Type': 'volume', 'Source': '/volume', 'Destination': '/srv/sites', 'RW': False},
               ]}
        original = runner.signature(obj)
        obj['Mounts'].reverse()
        self.assertEqual(runner.signature(obj), original)
        obj['Mounts'][0]['RW'] = True
        self.assertNotEqual(runner.signature(obj), original)


class RunnerTest(unittest.TestCase):
    def setUp(self):
        self.path = Path('/home/user/runner')
        self.files = {}
        self.containers = {}
        self.calls = []
        self.has_volume = False
        self.in_lock = False
        self.config_valid = True
        self.start_result = 0
        self.on_candidate_create = lambda: None
        self.on_candidate_start = lambda: None
        self.state_writes = []
        self.clock = NOW
        self.revision = runner.sha(b'config')
        patches = contextlib.ExitStack()
        self.addCleanup(patches.close)
        patches.enter_context(patch.multiple(
            runner, docker=self.docker, inspect=self.inspect, hold=self.hold,
            read_regular=lambda path, **_: self.files.get(path), write_atomic=self.write_atomic,
            private_dir=lambda *_args, **_kw: True, docker_image=lambda *_args: IMAGE,
            engine=lambda: ('ok', ENGINE, 'amd64'), http_healthy=lambda *_args: True,
        ))
        patches.enter_context(patch.object(runner, 'connection_alive', return_value=True, create=True))
        patches.enter_context(patch.object(runner.time, 'time', side_effect=lambda: self.clock))
        patches.enter_context(patch.object(runner, 'open', lambda *_args, **_kw: io.StringIO('header\n'), create=True))

    @contextlib.contextmanager
    def hold(self, _path):
        self.assertFalse(self.in_lock)
        self.in_lock = True
        try:
            yield
        finally:
            self.in_lock = False

    def write_atomic(self, path, raw, _mode=0o600):
        self.assertTrue(self.in_lock)
        self.files[path] = raw
        if path.name == 'state.json':
            self.state_writes.append(json.loads(raw))

    def container(self, cid, running=False, *, name='/test', addr=ADDR):
        return dict(Id=cid, Name=name, Image=IMAGE, Path='/usr/sbin/nginx', Args=[],
                    State=dict(Status='running' if running else 'exited', Running=running,
                               Restarting=False, Dead=False, Paused=False, StartedAt='original'),
                    Config=dict(Labels={runner.LABEL: DEPLOY}),
                    HostConfig=dict(PortBindings={'8080/tcp': [{'HostIp': addr.rsplit(':', 1)[0], 'HostPort': addr.rsplit(':', 1)[1]}]}),
                    NetworkSettings={})

    def inspect(self, kind, object_id):
        if kind == 'volume' and self.has_volume:
            return dict(Name=runner.VOLUME, Driver='local', Labels={runner.LABEL: DEPLOY})
        if kind == 'network' and object_id == NETWORK:
            return dict(Id=NETWORK, Name=runner.network_name(DEPLOY), Driver='bridge', Labels={runner.LABEL: DEPLOY})
        if kind == 'container' and object_id in self.containers:
            return copy.deepcopy(self.containers[object_id])
        raise runner.Uncertain()

    def docker(self, *args, timeout=20, check=True):
        self.calls.append(args)
        data, result = b'', 0
        kind, command = args[:2]
        if (kind, command) == ('volume', 'ls'):
            data = runner.VOLUME.encode() if self.has_volume else b''
        elif (kind, command) == ('volume', 'create'):
            self.has_volume = True
        elif (kind, command) == ('network', 'create'):
            data = NETWORK.encode()
        elif (kind, command) == ('container', 'ls'):
            data = '\n'.join(cid for cid, obj in self.containers.items() if obj['State']['Running']).encode()
        elif (kind, command) == ('container', 'run'):
            result = 0 if self.config_valid else 1
        elif (kind, command) == ('container', 'create'):
            self.containers[CANDIDATE] = self.container(CANDIDATE, name='/' + args[args.index('--name') + 1])
            self.containers[CANDIDATE]['State']['Status'] = 'created'
            self.on_candidate_create()
            data = CANDIDATE.encode()
        elif (kind, command) == ('container', 'start'):
            if args[-1] == CANDIDATE:
                self.on_candidate_start()
                if self.start_result == 'timeout':
                    raise subprocess.TimeoutExpired(args, timeout)
                result = self.start_result
            if not result:
                self.containers[args[-1]]['State'].update(Running=True, Status='running', StartedAt='new')
        elif (kind, command) == ('container', 'stop'):
            self.containers[args[-1]]['State'].update(Running=False, Status='exited')
        elif (kind, command) != ('container', 'update'):
            self.fail(f'unexpected Docker command: {args!r}')
        if result and check:
            raise runner.Uncertain()
        return subprocess.CompletedProcess(args, result, stdout=data)

    def save_installed(self, *, running=True, previous=False, generation=4):
        self.has_volume = True
        self.files[runner.config_path(self.path, self.revision)] = b'config'

        def record(cid, running):
            obj = self.containers[cid] = self.container(cid, running)
            binding = dict(engine_id=ENGINE, deployment_id=DEPLOY, container_id=cid, image_id=IMAGE,
                           revision=self.revision, bind=ADDR, running=running)
            return dict(binding=binding, signature=runner.signature(obj), health='health', version='1.0')

        state = dict(engine=ENGINE, deployment=DEPLOY, generation=generation, network=NETWORK,
                     active=record(OLD, running), previous=record(PREVIOUS, False) if previous else None)
        self.files[self.path / 'state.json'] = runner.canonical(state)
        return state

    def request(self, action, *, operation='1' * 32, **overrides):
        req = dict(id=operation, engine_id=ENGINE, deployment_id=DEPLOY, action=action,
                   generation=1 if action == 'install' else 4, not_after=NOW + 120)
        if action == 'install':
            req.update(bind=ADDR, config='config', new_revision=self.revision, health='health',
                       release={'version': '1.0'})
        else:
            req.update(container_id=OLD, image_id=IMAGE, revision=self.revision,
                       running=self.containers[OLD]['State']['Running'])
            if action == 'update':
                req['release'] = {'version': '2.0'}
        return runner.canonical(req | overrides)

    def execute(self, request):
        return runner.execute(ENGINE, 'amd64', self.path, request)

    def overview(self):
        return runner.overview(ENGINE, 'amd64', self.path)

    def receipt(self, request):
        op = json.loads(request)['id']
        with patch.object(sys, 'argv', ['', 'receipt', ENGINE, op, runner.sha(request)]), \
                patch.object(runner, 'path_for', return_value=self.path):
            return runner.main()

    def test_inspect_reports_server_clock_before_work(self):
        self.clock = NOW + 0.75

        def delayed_engine():
            self.clock += 5
            return 'ok', ENGINE, 'amd64'

        with patch.object(sys, 'argv', ['', 'inspect']), \
                patch.object(runner, 'path_for', return_value=self.path), \
                patch.object(runner, 'engine', side_effect=delayed_engine):
            result = runner.main()
        self.assertEqual(result['code'], 'not_installed')
        self.assertEqual(result.get('server_time'), NOW)
        self.assertIs(type(result.get('server_time')), int)

    def test_inspect_reports_server_clock_without_an_engine(self):
        for code in ('unavailable', 'incompatible'):
            with self.subTest(code=code), patch.object(sys, 'argv', ['', 'inspect']), \
                    patch.object(runner, 'engine', return_value=(code, '', '')):
                self.assertEqual(runner.main(), {'code': code, 'server_time': NOW})

    def test_install_rejects_invalid_config_before_formal_resources(self):
        self.config_valid = False
        outcome = self.execute(self.request('install'))
        self.assertEqual((outcome['state'], outcome['code']), ('failed', 'invalid_config'))
        self.assertFalse(self.has_volume)
        self.assertEqual([call[:2] for call in self.calls if call[1] == 'create'], [])
        probe = next(call for call in self.calls if call[:2] == ('container', 'run'))
        self.assertFalse(any('src=' + runner.VOLUME in arg for arg in probe))

    def test_install_validates_then_creates_formal_resources(self):
        self.assertEqual(self.execute(self.request('install'))['state'], 'succeeded')
        ops = [call[:2] for call in self.calls]
        self.assertLess(ops.index(('container', 'run')), ops.index(('volume', 'create')))
        self.assertLess(ops.index(('container', 'run')), ops.index(('network', 'create')))
        created = next(call for call in self.calls if call[:2] == ('container', 'create'))
        self.assertTrue(any('src=' + runner.VOLUME in arg for arg in created))

    def test_rejects_unsafe_mount_directory_before_docker(self):
        self.path = self.path.parent / 'runner,readonly'
        outcome = self.execute(self.request('install'))
        self.assertEqual((outcome['state'], outcome['code']), ('failed', 'incompatible'))
        self.assertEqual(self.calls, [])

    def test_known_candidate_start_failure_restores_old(self):
        self.save_installed()
        self.start_result = 1
        outcome = self.execute(self.request('update'))
        self.assertEqual((outcome['state'], outcome['code']), ('failed', 'restored'))
        self.assertIn(('container', 'start', '--', OLD), self.calls)
        self.assertEqual(self.overview()['binding']['container_id'], OLD)

    def test_unhealthy_candidate_is_stopped_before_restoring_old(self):
        self.save_installed()
        with patch.object(runner, 'http_healthy', side_effect=lambda binding, _: binding['container_id'] == OLD):
            self.assertEqual(self.execute(self.request('update'))['code'], 'restored')
        self.assertLess(self.calls.index(('container', 'stop', '--time', '10', '--', CANDIDATE)),
                        self.calls.index(('container', 'start', '--', OLD)))
        self.assertEqual(self.overview()['binding']['container_id'], OLD)

    def test_no_recovery_for_timeout(self):
        self.save_installed()
        self.start_result = 'timeout'
        with self.assertRaises(subprocess.TimeoutExpired):
            self.execute(self.request('update'))
        self.assertNotIn(('container', 'start', '--', OLD), self.calls)
        self.assertEqual(self.overview()['code'], 'blocked')

    def test_no_recovery_when_start_cli_is_killed(self):
        self.save_installed()
        self.start_result = -9
        with self.assertRaises(runner.Uncertain):
            self.execute(self.request('update'))
        self.assertNotIn(('container', 'start', '--', OLD), self.calls)
        self.assertEqual(self.overview()['code'], 'blocked')

    def test_no_recovery_without_connection_or_unambiguous_state(self):
        scenarios = {
            'ssh_lost': lambda: setattr(runner.connection_alive, 'return_value', False),
            'engine_lost': lambda: setattr(runner, 'engine', lambda: ('unavailable', '', '')),
            'candidate_running': lambda: self.containers[CANDIDATE]['State'].update(Running=True, Status='running'),
            'candidate_restarting': lambda: self.containers[CANDIDATE]['State'].update(Restarting=True, Status='restarting'),
            'same_port_different_ip': lambda: self.containers.update({PREVIOUS: self.container(PREVIOUS, True, addr='127.0.0.2:8080')}),
            'old_restarted': lambda: self.containers[OLD]['State'].update(StartedAt='externally restarted'),
            'old_identity_changed': lambda: self.containers[OLD]['Args'].append('unexpected'),
            'old_revision_changed': lambda: self.files.update({runner.config_path(self.path, self.revision): b'drift'}),
        }
        for reason, change in scenarios.items():
            with self.subTest(reason=reason):
                self.files.clear()
                self.calls.clear()
                self.containers.clear()
                self.save_installed()
                self.start_result = 1
                self.on_candidate_start = change
                with patch.object(runner, 'engine', return_value=('ok', ENGINE, 'amd64')):
                    with self.assertRaises(runner.Uncertain):
                        self.execute(self.request('update'))
                self.assertNotIn(('container', 'start', '--', OLD), self.calls)
                self.assertEqual(self.overview()['code'], 'blocked')
                runner.connection_alive.return_value = True

    def test_stopped_swap_never_starts_the_replacement(self):
        self.save_installed(running=False)
        self.assertEqual(self.execute(self.request('update'))['state'], 'succeeded')
        binding = self.overview()['binding']
        self.assertEqual(binding['container_id'], CANDIDATE)
        self.assertFalse(binding['running'])
        self.assertFalse(any(call[:2] == ('container', 'start') for call in self.calls))

    def test_stopped_swap_reverifies_old_before_commit(self):
        self.save_installed(running=False)
        self.on_candidate_create = lambda: self.containers[OLD]['State'].update(Running=True, Status='running')
        with self.assertRaises(runner.Uncertain):
            self.execute(self.request('update'))
        self.assertEqual(json.loads(self.files[self.path / 'state.json'])['active']['binding']['container_id'], OLD)

    def test_stopped_swap_reverifies_candidate_before_commit(self):
        self.save_installed(running=False)
        real_write = self.write_atomic

        def write(path, raw, mode=0o600):
            real_write(path, raw, mode)
            if path.name == 'state.json' and json.loads(raw).get('candidate'):
                self.containers[CANDIDATE]['State'].update(Running=True, Status='running')

        with patch.object(runner, 'write_atomic', side_effect=write):
            with self.assertRaises(runner.Uncertain):
                self.execute(self.request('update'))
        self.assertEqual(json.loads(self.files[self.path / 'state.json'])['active']['binding']['container_id'], OLD)

    def test_missing_previous_hides_rollback_without_marking_active_drifted(self):
        self.save_installed(previous=True)
        self.assertTrue(self.overview()['can_rollback'])
        del self.containers[PREVIOUS]
        overview = self.overview()
        self.assertEqual(overview['code'], 'ok')
        self.assertFalse(overview['can_rollback'])

    def test_missing_previous_is_terminal_not_blocking(self):
        self.save_installed(previous=True)
        del self.containers[PREVIOUS]
        request = self.request('rollback')
        outcome = self.execute(request)
        self.assertEqual((outcome['state'], outcome['code']), ('failed', 'stale'))
        self.assertEqual(self.receipt(request), outcome)
        self.assertEqual(self.overview()['code'], 'ok')
        self.assertEqual(self.calls, [])

    def test_overview_generation_defaults_and_persists_across_admission(self):
        self.assertEqual(self.overview().get('generation'), 1)
        self.save_installed()
        self.assertEqual(self.overview().get('generation'), 4)
        self.assertEqual(self.execute(self.request('stop'))['state'], 'succeeded')
        self.assertEqual(self.overview().get('generation'), 5)
        self.assertEqual({state.get('generation') for state in self.state_writes}, {5})

    def test_stale_confirmation_is_persisted_without_admission(self):
        invalid_fields = [dict(generation=3), dict(generation=True), dict(generation=4.0), dict(generation=0),
                          dict(not_after=NOW), dict(not_after=NOW + 121), dict(not_after=str(NOW + 1)),
                          dict(not_after=float(NOW + 1)), dict(not_after=True)]
        self.save_installed()
        for i, fields in enumerate(invalid_fields, start=1):
            with self.subTest(fields=fields):
                request = self.request('stop', operation=f'{i:032x}', **fields)
                outcome = self.execute(request)
                self.assertEqual((outcome['state'], outcome['code']), ('failed', 'stale'))
                self.assertEqual(self.receipt(request), outcome)
        self.assertEqual(self.overview().get('generation'), 4)
        self.assertEqual(self.calls, [])

    def test_existing_receipt_takes_precedence_over_generation_and_expiry(self):
        self.save_installed()
        request = self.request('stop')
        outcome = self.execute(request)
        self.clock += 200
        self.assertEqual(self.execute(request), outcome)
        with self.assertRaises(runner.Uncertain):
            self.execute(self.request('stop', not_after=self.clock + 50))
        self.assertEqual(self.overview().get('generation'), 5)
        self.assertEqual(self.calls.count(('container', 'stop', '--time', '10', '--', OLD)), 1)

    def test_acceptance_deadline_does_not_cancel_in_progress_action(self):
        self.save_installed()
        self.on_candidate_create = lambda: setattr(self, 'clock', NOW + 121)
        self.assertEqual(self.execute(self.request('update'))['state'], 'succeeded')
        self.assertEqual(self.overview().get('generation'), 5)

    def test_failed_admitted_operation_consumes_generation(self):
        self.config_valid = False
        self.assertEqual(self.execute(self.request('install'))['code'], 'invalid_config')
        self.config_valid = True
        later = self.request('install', operation='2' * 32)
        self.assertEqual((self.execute(later)['state'], self.receipt(later)['code']), ('failed', 'stale'))
        self.assertEqual(self.overview().get('generation'), 2)
        self.assertEqual(self.overview()['code'], 'not_installed')
        self.assertFalse(self.has_volume)

    def test_admission_state_write_survives_missing_receipt_without_replay(self):
        self.save_installed()
        request = self.request('stop')
        real_write = self.write_atomic

        def write(path, raw, mode=0o600):
            if path.name.startswith('receipt-'):
                raise OSError('simulated failure before receipt write')
            real_write(path, raw, mode)

        with patch.object(runner, 'write_atomic', side_effect=write):
            with self.assertRaises(OSError):
                self.execute(request)
        self.assertEqual(self.receipt(request)['code'], 'unknown')
        self.assertEqual(self.execute(request)['code'], 'unknown')
        self.assertEqual(self.overview()['code'], 'blocked')
        self.assertEqual(self.overview().get('generation'), 5)
        self.assertEqual(self.calls, [])

    def test_external_same_numeric_port_conflicts_before_install(self):
        self.containers[PREVIOUS] = self.container(PREVIOUS, True, addr='127.0.0.2:8080')
        self.assertEqual(self.execute(self.request('install'))['code'], 'conflict')
        self.assertFalse(self.has_volume)


class ConnectionTest(unittest.TestCase):
    def test_only_healthy_writable_channel_counts_as_connected(self):
        fd, writable, hangup, error = 9, 4, 16, 8
        watcher = types.SimpleNamespace(register=lambda *_: None)
        poller = types.SimpleNamespace(POLLOUT=writable, poll=lambda: watcher)
        with patch.object(runner, 'select', poller), patch.object(runner.sys.stdout, 'fileno', return_value=fd), \
                patch.object(runner.os, 'fstat', return_value=types.SimpleNamespace(st_mode=stat.S_IFIFO)):
            for flags, connected in ((writable, True), (hangup, False), (writable | error, False)):
                with self.subTest(flags=flags):
                    watcher.poll = lambda _: [(fd, flags)]
                    self.assertIs(runner.connection_alive(), connected)


if __name__ == '__main__':
    unittest.main()
