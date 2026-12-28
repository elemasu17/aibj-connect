"""Verify each official installer before sending it to the download site."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import xml.etree.ElementTree as ET
import zipfile

API = 'https://api.anthropic.com/api/desktop/'
BASE = 'https://dl.nfcshare.cn/claude-desktop/'
PUBLISHER = 'CN="Anthropic, PBC", O="Anthropic, PBC", L=San Francisco, S=California, C=US, SERIALNUMBER=4860621, OID.2.5.4.15=Private Organization, OID.1.3.6.1.4.1.311.60.2.1.2=Delaware, OID.1.3.6.1.4.1.311.60.2.1.3=US'
REQUIREMENT = 'anchor apple generic and identifier "com.anthropic.claudefordesktop" and certificate leaf[subject.OU] = "Q6L2SF6YDW"'
PLATFORMS = ('darwin/arm64/offline', 'win32/x64/offline', 'darwin/x64/offline',
             'win32/arm64/offline', 'darwin/universal/dmg', 'win32/x64/msix', 'win32/arm64/msix')


def resolve(platform):
    system, arch, kind = platform.split('/')
    suffix = '-offline' if kind == 'offline' else ''
    extension = 'dmg' if system == 'darwin' else 'msix'
    url = subprocess.check_output(['curl', '-fsS', '--retry', '3', '--max-time', '30',
                                   '-o', '/dev/null', '-w', '%{redirect_url}',
                                   API + platform + '/latest/redirect'], text=True)
    match = re.fullmatch(rf'https://downloads\.claude\.ai/releases{suffix}/{system}/{arch}/'
                         rf'(\d{{1,4}}\.\d{{1,6}}\.\d{{1,6}})/(Claude-[0-9a-f]{{40}}{suffix}\.{extension})', url)
    if not match:
        raise ValueError('Unexpected download location for ' + platform)
    return match[1], match[2], url


def verify_msix(path, arch, version, offline):
    with zipfile.ZipFile(path) as z:
        entries = [f for f in z.infolist() if f.filename == 'AppxManifest.xml']
        if len(entries) != 1 or entries[0].file_size > 2 << 20:
            raise ValueError('Unexpected MSIX manifest')
        root = ET.fromstring(z.read(entries[0]))
        identity, = root.findall('{*}Identity')
        expected = dict(Name='Claude', ProcessorArchitecture=arch, Publisher=PUBLISHER, Version=version+'.0')
        if any(identity.get(k) != v for k, v in expected.items()):
            raise ValueError('Unexpected MSIX identity')
        if offline and not any(n.lower().startswith('app/resources/preseed/claude-code/') for n in z.namelist()):
            raise ValueError('Missing MSIX runtime')


def verify_dmg(path, version, offline):
    with tempfile.TemporaryDirectory() as mount:
        subprocess.run(['hdiutil', 'attach', '-readonly', '-nobrowse', '-mountpoint', mount, path],
                       check=True, stdout=subprocess.DEVNULL)
        try:
            app = Path(mount) / 'Claude.app'
            subprocess.run(['codesign', '--verify', '--deep', '--strict', '-R='+REQUIREMENT, app], check=True)
            subprocess.run(['spctl', '--assess', '--type', 'execute', app], check=True)
            actual = subprocess.check_output(['/usr/bin/plutil', '-extract', 'CFBundleShortVersionString',
                                              'raw', app/'Contents/Info.plist'], text=True).strip()
            if actual != version:
                raise ValueError('Unexpected DMG version')
            if offline:
                preseed = app/'Contents/Resources/preseed'
                if not (preseed/'claude-code').is_dir():
                    raise ValueError('Missing DMG runtime')
                print('Verified Contents/Resources/preseed/claude-code', flush=True)
        finally:
            subprocess.run(['hdiutil', 'detach', mount], check=True)


def retry(command):
    for attempt in range(4):
        if subprocess.run(command).returncode == 0:
            return
        time.sleep(5)
    raise RuntimeError('Transfer failed')


def main(work):
    releases = {p: resolve(p) for p in PLATFORMS}
    version, = {r[0] for r in releases.values()}
    if os.getenv('FORCE') != 'true':
        raw = subprocess.check_output(['curl', '-sS', '--max-time', '30', '--retry', '3',
                                       '-w', '%{http_code}', BASE+'latest.json'])
        if raw[-3:] == b'200':
            current = subprocess.check_output(['go', 'run', './scripts/claudeindex', 'verify'],
                                              input=raw[:-3]).decode().strip()
            if current == version:
                print('Already current', version)
                return
        elif raw[-3:] != b'404':
            raise RuntimeError('Cannot check existing mirror')
    index = dict(purpose='claude-desktop-v1', version=version, files={})
    for platform, (_, name, url) in releases.items():
        path = work/name
        print('Downloading', version, platform, flush=True)
        retry(['curl', '-fsS', '--proto', '=https', '--connect-timeout', '30', '--speed-time', '60',
               '--speed-limit', '1024', '-C', '-', '-o', path, url])
        system, arch, kind = platform.split('/')
        if system == 'win32':
            verify_msix(path, arch, version, kind == 'offline')
        else:
            verify_dmg(path, version, kind == 'offline')
        h = hashlib.sha256()
        with path.open('rb') as f:
            for chunk in iter(lambda: f.read(1 << 20), b''):
                h.update(chunk)
        size = path.stat().st_size
        index['files'][platform] = dict(name=name, size=size, sha256=h.hexdigest())
        print('Uploading', platform, size, flush=True)
        start = time.monotonic()
        # Different architectures may use the same upstream basename.
        target = platform.replace('/', '-') + '-' + name
        retry(['rsync', '--partial', '--checksum', path, 'origin:'+target])
        print(f'Uploaded {platform} at {size*8/1e6/(time.monotonic()-start):.2f} Mbit/s', flush=True)
        path.unlink()
    (work/'index.json').write_text(json.dumps(index))
    with open(os.environ['GITHUB_OUTPUT'], 'a') as f:
        print('changed=true', file=f)


if __name__ == '__main__':
    main(Path(sys.argv[1]))
