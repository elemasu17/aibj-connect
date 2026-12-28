"""Withdraw only the legacy Claude URLs once v0.3.6 is available via self-update."""
import json
import os
import re
import subprocess

PREFIX = 'claude-desktop/'
INDEX = PREFIX + 'latest.json'
ASSET = re.compile(r'claude-desktop/(?:darwin-universal-dmg/Claude-[a-f0-9]{40}\.dmg|win32-(?:arm64|x64)-msix/Claude-[a-f0-9]{40}\.msix)')
BUCKET = 'connect-aibj-cc'


def s3(operation, *args):
    endpoint = 'https://' + os.environ['CLOUDFLARE_ACCOUNT_ID'] + '.r2.cloudflarestorage.com'
    out = subprocess.check_output(['aws', 's3api', operation, '--bucket', BUCKET,
                                   '--endpoint-url', endpoint, '--output', 'json', *args])
    return json.loads(out or '{}')


def legacy_objects(api):
    objects = api('list-objects-v2', '--prefix', PREFIX).get('Contents', [])
    return {o['Key']: (o['ETag'], o['Size']) for o in objects
            if o['Key'] == INDEX or ASSET.fullmatch(o['Key'])}


def retire(api):
    # The old writer is disabled. Copy the entire set outside the Worker's
    # allowlist before removing even the index. Preserve earlier copies on retry.
    selected = legacy_objects(api)
    for key, (etag, size) in selected.items():
        if not re.fullmatch(r'"[a-f0-9]{32}(-[0-9]+)?"', etag) or size <= 0:
            raise RuntimeError('Unexpected source metadata')
        dest = 'retired/v0.3.6/' + etag.strip('"') + '/' + key
        copy = api('copy-object', '--key', dest, '--copy-source', BUCKET + '/' + key,
                   '--copy-source-if-match', etag)
        saved = api('head-object', '--key', dest)
        if saved['ContentLength'] != size or saved['ETag'] != copy['CopyObjectResult']['ETag']:
            raise RuntimeError('Cannot confirm private rollback copy')
    if legacy_objects(api) != selected:
        raise RuntimeError('Legacy mirror changed before retirement')
    for key in sorted(selected, key=lambda k: k != INDEX):
        source = api('head-object', '--key', key)
        if (source['ETag'], source['ContentLength']) != selected[key]:
            raise RuntimeError('Legacy mirror changed during retirement')
        api('delete-object', '--key', key)
    if legacy_objects(api):
        raise RuntimeError('Legacy Claude paths still present')
    print('Retired Claude mirror objects:', len(selected))


if __name__ == '__main__':
    if os.environ.get('TAG') != 'v0.3.6' or os.environ.get('GITHUB_ACTIONS') != 'true':
        raise SystemExit('Unexpected release or environment')
    retire(s3)
