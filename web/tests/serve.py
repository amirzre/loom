"""Playwright fixture: build and boot a real Loom instance against PostgreSQL."""
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time

root = Path(__file__).resolve().parents[2]
default_dsn = 'postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable'


def write_config(path: Path) -> None:
    """Write a minimal pooled configuration for browser tests."""
    path.write_text(
        """listen: '127.0.0.1:15432'
backend: {dsn: '${LOOM_E2E_BACKEND_DSN}'}
pool: {enabled: true, allow_unauthenticated_clients: true, max_size: 4}
admin:
  enabled: true
  listen: '127.0.0.1:18080'
  token_hash: '${LOOM_E2E_HASH}'
  allow_insecure_local_http: true
queries: {slow_threshold: 40ms, min_samples: 3, window: 32, max_keys: 128}
log: {level: warn}
"""
    )
    path.chmod(0o600)


with tempfile.TemporaryDirectory(prefix='loom-dashboard-e2e-') as directory:
    binary = Path(directory) / 'loom'
    subprocess.run(['go', 'build', '-o', str(binary), './cmd/loom'], cwd=root, check=True)

    token_hash = subprocess.run(
        [str(binary), 'hash-admin-token'],
        input='loom-browser-test-token\n',
        text=True,
        capture_output=True,
        check=True,
    ).stdout.strip()

    config = Path(directory) / 'config.yaml'
    write_config(config)

    backend_dsn = os.environ.get(
        'LOOM_E2E_BACKEND_DSN',
        os.environ.get('LOOM_TEST_POSTGRES_DSN', default_dsn),
    )
    env = dict(os.environ, LOOM_E2E_HASH=token_hash, LOOM_E2E_BACKEND_DSN=backend_dsn)

    restart_request = root / 'web/test-results/.restart-loom'
    restart_request.unlink(missing_ok=True)
    stopping = False
    process = subprocess.Popen([str(binary), 'run', '-config', str(config)], env=env)

    def stop(_signum, _frame):
        global stopping
        stopping = True
        if process.poll() is None:
            process.terminate()

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)

    try:
        while not stopping:
            if restart_request.exists():
                restart_request.unlink()
                process.terminate()
                process.wait(timeout=5)
                # Leave an observable restart interval for the browser assertion.
                time.sleep(1)
                if not stopping:
                    process = subprocess.Popen(
                        [str(binary), 'run', '-config', str(config)],
                        env=env,
                    )
            elif process.poll() is not None:
                raise SystemExit(process.returncode)
            time.sleep(0.05)
    finally:
        if process.poll() is None:
            process.terminate()
        process.wait(timeout=10)
        restart_request.unlink(missing_ok=True)
