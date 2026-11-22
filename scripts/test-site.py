#!/usr/bin/env python3
"""Run the website browser checks against the built Pages artifact."""
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
from threading import Thread

root = Path(__file__).resolve().parent.parent
site = root / '.build' / 'site'
if not (site / 'index.html').is_file():
    raise SystemExit('Build the website with python3 scripts/build-site.py first.')

with TemporaryDirectory() as preview:
    (Path(preview) / 'ssh-gateway').symlink_to(site, target_is_directory=True)
    handler = partial(SimpleHTTPRequestHandler, directory=preview)
    with ThreadingHTTPServer(('127.0.0.1', 0), handler) as server:
        thread = Thread(target=server.serve_forever)
        thread.start()
        try:
            url = f'http://127.0.0.1:{server.server_port}/ssh-gateway'
            for test in sorted((root / 'site/tests').glob('*.mjs')):
                subprocess.run(['node', test], cwd=root, check=True,
                               env={**os.environ, 'GATEWAY_SITE_URL': url})
        finally:
            server.shutdown()
            thread.join()
