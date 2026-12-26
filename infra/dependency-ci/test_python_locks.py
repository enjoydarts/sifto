"""Exercise the real pinned uv solver against stale and corrupted lock copies."""
from pathlib import Path
import json
import re
import shutil
import tempfile
import unittest
import subprocess
import sys
from unittest.mock import patch

from python_locks import COMMAND, compile_lock, check_directory, LockError
from dependency_updates.policy import python_lock, Refused
from dependency_updates.release_age import verify_python_release_age

ROOT = Path('/repository')


class PythonLocksTests(unittest.TestCase):
    def test_maintenance_lock_uses_its_runtime_through_temporary_verification(self):
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'Dockerfile').write_text('FROM python:3.15.2-slim-trixie\n')
            (target / 'requirements.in').write_text('ansible-core==2.22.0\n')
            compile_lock(target)
            lock = (target / 'requirements.txt').read_text()
            self.assertIn('--python-version=3.15 ', lock)
            pins = python_lock(lock, python_version='3.15')
            self.assertEqual(pins['ansible-core']['version'], '2.22.0')
            check_directory(target)
            with self.assertRaisesRegex(Refused, 'header changed'):
                python_lock(lock)
            (target / 'Dockerfile').write_text('FROM python:3.12-slim\n')
            with self.assertRaises(LockError):
                check_directory(target)

    def test_generation_preserves_the_existing_certifi_security_pin_before_cutoff(self):
        before = (ROOT / 'worker/requirements.txt').read_text()
        expected = python_lock(before)['certifi']['version']
        inputs = ['httpx==0.28.1'] + [
            line for line in (ROOT / 'worker/requirements.in').read_text().splitlines()
            if line.startswith('certifi==')]
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'requirements.in').write_text('\n'.join(inputs) + '\n')
            (target / 'requirements.txt').write_text(before)
            compile_lock(target, cutoff='2026-10-15T00:00:00Z')
            after = (target / 'requirements.txt').read_text()
            self.assertEqual(python_lock(after)['certifi']['version'], expected,
                             'Generation must retain the already adopted CA security fix')
            # Existing, unchanged security artifacts need no new age exception
            # at the independent approval gate.
            verify_python_release_age(before, after, '2026-10-15T00:00:00Z')
            check_directory(target)

    def test_new_certifi_security_artifacts_still_require_seven_days(self):
        after = (ROOT / 'worker/requirements.txt').read_text()
        before = after.replace('certifi==' + python_lock(after)['certifi']['version'],
                               'certifi==2026.7.22', 1)
        with self.assertRaisesRegex(Refused, 'seven-day publication policy'):
            verify_python_release_age(before, after, '2026-10-15T00:00:00Z')

    def test_generator_replaces_immature_transitive_preference_with_compatible_mature_pin(self):
        # Actual PR 34 at 305807ace06f3cad97a7ca7ca051e12b6a114d45:
        # boto3 1.43.108 was old enough; botocore 1.43.111 (Oct 9) was not.
        # Preserve that existing resolver preference to exercise regeneration.
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'requirements.in').write_text('boto3==1.43.108\n')
            (target / 'requirements.txt').write_text('botocore==1.43.111\n')
            with patch('python_locks.release_cutoff', return_value='2026-10-05T00:00:00Z', create=True):
                compile_lock(target)
            pins = python_lock((target / 'requirements.txt').read_text())
            self.assertEqual(pins['boto3']['version'], '1.43.108')
            self.assertEqual(pins['botocore']['version'], '1.43.108',
                             'Generator must enforce seven days for solver-selected transitives')
            self.assertTrue(all(pin['hashes'] for pin in pins.values()))

    def test_indirect_updates_do_not_force_incompatible_solver_versions(self):
        config = json.loads((ROOT / 'renovate.json').read_text())
        rules = [rule for rule in config['packageRules']
                 if 'pip-compile' in rule.get('matchManagers', [])
                 and 'indirect' in rule.get('matchDepTypes', [])]
        self.assertEqual(len(rules), 1)
        self.assertIs(rules[0]['enabled'], False)
        self.assertEqual(config['minimumReleaseAge'], '7 days')
        self.assertIs(config['pip-compile']['lockFileMaintenance']['enabled'], False)

    def test_generation_refreshes_compatible_transitives_and_check_keeps_preferences(self):
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'requirements.in').write_text('boto3==1.43.108\n')
            (target / 'requirements.txt').write_text('botocore==1.43.107\n')
            with patch('python_locks.release_cutoff', return_value='2026-10-05T00:00:00Z', create=True):
                compile_lock(target)
            self.assertEqual(python_lock((target / 'requirements.txt').read_text())['botocore']['version'], '1.43.108')
            check_directory(target)

    def test_verified_artifact_subset_remains_valid_after_index_adds_more_hashes(self):
        # exclude-newer legitimately omits newly uploaded wheels on an old
        # version. Existing graph and every supplied hash still need verification.
        # Actual immutable six 1.17.0 uploads: wheel at 17:35:26.475808Z,
        # sdist at 17:35:28.174320Z. Resolve between the uploads.
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'requirements.in').write_text('six==1.17.0\n')
            compile_lock(target, cutoff='2024-12-04T17:35:27Z')
            hashes = python_lock((target / 'requirements.txt').read_text())['six']['hashes']
            self.assertEqual(hashes, ['4721f391ed90541fddacab5acf947aa0d3dc7d27b2e1e8eda2be8970586c3274'])
            check_directory(target)

    def test_current_proposal_resolves_without_independent_transitive_pins(self):
        # Public PR 34 inputs at d8f8a9afa44a36c7c4c4c8636d3a1b08d5cf9c1d.
        # These reproduce Renovate run 38227994961 without modifying a Bot PR.
        inputs = '''fastapi==0.142.2
uvicorn[standard]==0.54.0
trafilatura==2.3.0
anthropic==0.125.0
httpx==0.28.1
httpcore==1.0.9
pydantic==2.13.5
redis==5.3.1
sentry-sdk[fastapi]==2.71.0
langfuse==3.15.0
json-repair==0.64.0
PyMuPDF==1.28.2
boto3==1.43.108
mutagen==1.48.1
google-auth==2.59.1
pytest==8.4.2
yt-dlp==2026.8.19
bgutil-ytdlp-pot-provider==1.3.2
'''
        forced = ['botocore==1.43.108', 'pydantic-core==2.49.0',
                  's3transfer==0.19.2', 'starlette==0.52.1']
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            (target / 'requirements.in').write_text(inputs)
            shutil.copyfile(ROOT / 'worker/requirements.txt', target / 'requirements.txt')
            result = subprocess.run([*COMMAND, *('--upgrade-package=' + pin for pin in forced)],
                                    cwd=target, capture_output=True, text=True, timeout=180)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('pydantic-core==2.49.0', result.stderr)
            self.assertIn('pydantic-core==2.46.5', result.stderr)
            result = subprocess.run(COMMAND, cwd=target, capture_output=True, text=True, timeout=180)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            pins = python_lock((target / 'requirements.txt').read_text())
            self.assertEqual(pins['pydantic']['version'], '2.13.5')
            self.assertEqual(pins['pydantic-core']['version'], '2.46.5')
            self.assertTrue(all(pin['hashes'] for pin in pins.values()))
            check_directory(target)

    def test_all_three_existing_locks_are_reproducible(self):
        for directory in ['worker', 'infra/maintenance', 'infra/audio-concat']:
            with self.subTest(directory=directory):
                check_directory(ROOT / directory)

    def test_changed_direct_pin_is_refused_with_published_versions(self):
        # Both versions exist: an unpublished future version would only test
        # solver failure instead of detecting a stale, otherwise valid lock.
        with tempfile.TemporaryDirectory() as temporary:
            target = Path(temporary)
            source = target / 'requirements.in'
            source.write_text('six==1.16.0\n')
            compile_lock(target)
            check_directory(target)
            source.write_text('six==1.17.0\n')
            with self.assertRaisesRegex(LockError, 'Python lock is stale'):
                check_directory(target)

    def test_invalid_hash_and_missing_transitive_are_refused(self):
        for failure in ['hash', 'transitive']:
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temporary:
                target = Path(temporary)
                # Keep a known dependency edge for six in this fixture. The
                # audio-concat lock follows boto3's current transitive graph,
                # which can stop including six when resolver metadata moves.
                (target / 'requirements.in').write_text('python-dateutil==2.8.2\n')
                compile_lock(target)
                lock = target / 'requirements.txt'
                self.assertIn('six', python_lock(lock.read_text()))
                text = lock.read_text()
                if failure == 'hash':
                    text = re.sub(r'sha256:[0-9a-f]{64}', 'sha256:' + '0' * 64, text, count=1)
                else:
                    start = text.index('six==')
                    end = text.find('\n', text.index('    # via', start))
                    text = text[:start] + text[end + 1:]
                lock.write_text(text)
                with self.assertRaises(LockError):
                    check_directory(target)

    def test_pip_require_hashes_rejects_a_tampered_artifact(self):
        with tempfile.TemporaryDirectory() as fixture:
            target = Path(fixture)
            (target / 'requirements.in').write_text('python-dateutil==2.8.2\n')
            compile_lock(target)
            lock = (target / 'requirements.txt').read_text()
        pin = re.search(r'(?m)^six==[^\n]+\n(?:    --hash[^\n]+\n)+', lock).group()
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'requirements.txt'
            command = [sys.executable, '-m', 'pip', 'install', '--disable-pip-version-check', '--no-deps', '--no-cache-dir', '--require-hashes', '--index-url', 'https://pypi.org/simple', '--target', temporary + '/packages', '-r', str(path)]
            path.write_text(pin)
            result = subprocess.run(command, capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            shutil.rmtree(temporary + '/packages')
            hashes = iter(['0' * 64, '1' * 64])
            path.write_text(re.sub(r'sha256:[0-9a-f]{64}', lambda _: 'sha256:' + next(hashes), pin))
            result = subprocess.run(command, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('DO NOT MATCH THE HASHES', result.stderr)


if __name__ == '__main__':
    unittest.main()
