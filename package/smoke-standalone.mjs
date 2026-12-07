import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { DatabaseSync } from 'node:sqlite';
import { setTimeout as delay } from 'node:timers/promises';

const binary = resolve(process.argv[2]);
const fixture = mkdtempSync(join(tmpdir(), 'nas-tools-package-'));
const windows = process.platform === 'win32';
const executable = join(fixture, windows ? 'nas-tools.exe' : 'nas-tools');
const scratch = join(fixture, 'temp');
const cwd = join(fixture, 'empty-working-directory');
const env = {
  PATH: cwd, HOME: fixture, TMPDIR: scratch,
  NASTOOL_DISABLE_LEGACY: 'false', NASTOOL_LEGACY_URL: 'http://127.0.0.1:1',
};
if (windows) Object.assign(env, {
  SystemRoot: process.env.SystemRoot, TEMP: scratch, TMP: scratch, USERPROFILE: fixture,
});

function command(arg) {
  return spawnSync(executable, [arg], { cwd, env, encoding: 'utf8', timeout: 30000 });
}

function scalar(filename, sql) {
  const db = new DatabaseSync(filename, { readOnly: true });
  try {
    return Object.values(db.prepare(sql).get())[0];
  } finally {
    db.close();
  }
}

async function verifyServer(username, password) {
  const probe = createServer().listen(0, '127.0.0.1');
  await once(probe, 'listening');
  env.NASTOOL_GO_ADDRESS = '127.0.0.1:' + probe.address().port;
  await new Promise(resolve => probe.close(resolve));
  const origin = 'http://' + env.NASTOOL_GO_ADDRESS;
  const child = spawn(executable, [], { cwd, env, stdio: ['ignore', 'ignore', 'inherit'] });
  const ended = once(child, 'exit');
  try {
    let ready = false;
    for (let i = 0; i < 100 && child.exitCode === null; ++i) {
      if (command('healthcheck').status === 0) { ready = true; break; }
      await delay(100);
    }
    assert.ok(ready, 'packaged server health check');
    const html = await (await fetch(origin)).text();
    assert.match(html, /<!doctype html/i);
    const script = html.match(/<script[^>]+src="([^"]+)"/)[1];
    const js = await fetch(new URL(script, origin));
    assert.equal(js.status, 200);
    assert.match(js.headers.get('content-type'), /javascript/);
    assert.ok((await js.arrayBuffer()).byteLength > 0, 'download the React bundle before closing the server');
    const docs = await fetch(origin + '/api/v1/swagger.json');
    assert.ok(Object.keys((await docs.json()).paths).length > 0);
    const response = await fetch(origin + '/api/v1/user/login', {
      method: 'POST', body: new URLSearchParams({ username, password })
    });
    assert.ok((await response.json()).data?.token, 'login using persisted credentials');
  } finally {
    const timeout = setTimeout(() => child.kill('SIGKILL'), 20000);
    try {
      if (child.exitCode === null && windows) {
        const close = spawnSync(join(env.SystemRoot, 'System32/WindowsPowerShell/v1.0/powershell.exe'),
          ['-NoProfile', '-NonInteractive', '-File', fileURLToPath(new URL('close-tray.ps1', import.meta.url)), String(child.pid)],
          { encoding: 'utf8', timeout: 10000 });
        if (close.status !== 0) child.kill('SIGKILL');
        await ended;
        assert.equal(close.status, 0, close.stderr);
      } else if (child.exitCode === null) {
        child.kill('SIGTERM');
      }
      const [code] = await ended;
      assert.equal(code, 0, 'graceful shutdown');
    } finally {
      clearTimeout(timeout);
    }
  }
  assert.deepEqual(readdirSync(scratch).filter(name => name.startsWith('nas-tools-release-')), []);
}

try {
  mkdirSync(cwd);
  mkdirSync(scratch);
  copyFileSync(binary, executable);
  chmodSync(executable, 0o755);
  const version = command('--version');
  assert.equal(version.status, 0, version.stderr);
  assert.equal(version.stdout.trim(), 'v' + readFileSync(new URL('../VERSION', import.meta.url), 'utf8').trim());
  const fresh = join(fixture, 'config');
  for (let i = 0; i < 2; i++) {
    const init = command('--init-db');
    assert.equal(init.status, 0, init.stderr);
  }
  assert.equal(scalar(join(fresh, 'user.db'), 'SELECT count(*) FROM GO_INITIAL_DATA_SCRIPTS'), 8);
  assert.equal(scalar(join(fresh, 'media.db'), 'PRAGMA quick_check'), 'ok');
  const password = readFileSync(join(fresh, 'config.yaml.initial-password'), 'utf8').trim();
  await verifyServer('admin', password);
  await verifyServer('admin', password);
  if (windows) assert.match(readFileSync(join(fresh, 'logs/nas-tools.log'), 'utf8'), /Go server started/);

  const old = join(fixture, 'existing installation');
  mkdirSync(old);
  env.NASTOOL_CONFIG = join(old, 'config.yaml');
  writeFileSync(env.NASTOOL_CONFIG, 'app: {login_user: old-user, login_password: fixture-password}\ncustom_key: preserved\n');
  for (const name of ['user.db', 'media.db']) {
    const db = new DatabaseSync(join(old, name));
    db.exec("CREATE TABLE fixture_history(title TEXT); INSERT INTO fixture_history VALUES ('original');");
    db.close();
  }
  await verifyServer('old-user', 'fixture-password');
  await verifyServer('old-user', 'fixture-password');
  assert.match(readFileSync(env.NASTOOL_CONFIG, 'utf8'), /custom_key: preserved/);
  for (const name of ['user.db', 'media.db', 'user.db.pre-go.bak', 'media.db.pre-go.bak']) {
    assert.equal(scalar(join(old, name), 'SELECT title FROM fixture_history'), 'original');
    assert.equal(scalar(join(old, name), 'PRAGMA quick_check'), 'ok');
  }
  assert.deepEqual(readdirSync(cwd), []);
  console.log('Verified single-file startup, embedded React assets, login, restart and legacy database backups.');
} finally {
  rmSync(fixture, { recursive: true, force: true });
}
