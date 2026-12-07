// SFTPGo hook latency (p99 < 50 ms target, docs/architecture/file-transfer.md "Latency budget").
// Runs inside the compose backend network and calls the app's hook listener directly.
//   (--user 0 because the secret file is 0440 root:uid1000)
//   docker run --rm --user 0 --network <project>_backend -v $PWD:/s -v <config>/secrets/hook_shared_secret:/secret:ro \
//     -e BASE=http://app:8081 -e USER=admin -e PASS=admin -e PROJECT_KEY=<storage_key> -e VPATH='/Client/Project' \
//     grafana/k6 run /s/hooks.js
// The shared secret is read from a mounted file (never from an env var).
import http from 'k6/http';
import { check } from 'k6';
import { Trend, Counter } from 'k6/metrics';

const BASE = __ENV.BASE || 'http://app:8081';
const USER = __ENV.USER || 'admin';
const PASS = __ENV.PASS || 'admin';
const KEY = __ENV.PROJECT_KEY;
const VPATH = __ENV.VPATH;
const RATE = parseInt(__ENV.RATE || '10'); // per scenario; 4 scenarios, 20-40 hook calls/s in total is far above 50 active users
const DUR = __ENV.DUR || '30s';
const COLD = parseInt(__ENV.COLD_RATE || '1');
const SECRET = open('/secret').trim();
const H = { 'X-EasyFTP-Hook-Secret': SECRET, 'Content-Type': 'application/json' };

const names = ['auth_warm', 'auth_cold', 'connect', 'disconnect', 'pre_upload', 'upload', 'pre_download', 'download'];
const trends = {};
for (const n of names) trends[n] = new Trend('hook_' + n, true);
const bad = new Counter('hook_unexpected_status');

function sc(exec) {
  return { executor: 'constant-arrival-rate', rate: RATE, timeUnit: '1s', duration: DUR, preAllocatedVUs: 20, maxVUs: 100, exec };
}
export const options = {
  scenarios: Object.fromEntries(Object.entries({
    auth_warm: sc('authWarm'), connect: sc('connect'), uploads: sc('uploads'), downloads: sc('downloads'),
    // cold = cache miss: argon2id verify. Low rate, it is CPU bound by design.
    auth_cold: { executor: 'constant-arrival-rate', rate: COLD, timeUnit: '1s', duration: DUR, preAllocatedVUs: 10, exec: 'authCold' },
  }).filter(([k]) => !(__ENV.NOCOLD && k === 'auth_cold'))),
  thresholds: Object.fromEntries(names.map((n) => ['hook_' + n, ['p(99)<50']])),
};

// Prime the credential cache so auth_warm really measures cache hits.
export function setup() {
  http.post(BASE + '/internal/sftpgo/auth', JSON.stringify({ username: USER, password: PASS, ip: '10.9.9.9', protocol: 'SSH' }), { headers: H });
}

function post(path, body, name, expect) {
  const r = http.post(BASE + path, JSON.stringify(body), { headers: H, tags: { hook: name } });
  trends[name].add(r.timings.duration);
  if (!expect.includes(r.status)) bad.add(1, { hook: name, status: String(r.status) });
  return r;
}
const sid = () => `perf_${__VU}_${__ITER}_${Date.now()}`;

export function authWarm() {
  post('/internal/sftpgo/auth', { username: USER, password: PASS, ip: '10.9.9.9', protocol: 'SSH' }, 'auth_warm', [200]);
}
export function authCold() {
  // Unknown username: never cached, forces the full verify path (dummy argon2 compare). 403 is the correct answer.
  post('/internal/sftpgo/auth', { username: `nobody${__VU}x${__ITER}`, password: 'wrong-password-123', ip: '10.9.9.9', protocol: 'SSH' }, 'auth_cold', [403]);
}
export function connect() {
  const q = `?username=${USER}&protocol=SSH&ip=10.9.9.9`;
  let r = http.get(BASE + '/internal/sftpgo/connect' + q, { headers: H });
  trends.connect.add(r.timings.duration);
  if (r.status !== 200) bad.add(1, { hook: 'connect', status: String(r.status) });
  r = http.get(BASE + '/internal/sftpgo/disconnect' + q + '&connection_duration=1500', { headers: H });
  trends.disconnect.add(r.timings.duration);
  if (r.status !== 200) bad.add(1, { hook: 'disconnect', status: String(r.status) });
}
function act(action, file, status, name, extra) {
  const f = `hookprobe-${__VU}-${__ITER}.bin`;
  return post('/internal/sftpgo/action', Object.assign({
    action, username: USER, path: `/data/projects/${KEY}/files/${f}`, virtual_path: `${VPATH}/${f}`,
    file_size: 1048576, status, protocol: 'SFTP', ip: '10.9.9.9', session_id: file, timestamp: Date.now() * 1e6,
  }, extra || {}), name, [200]);
}
export function uploads() {
  const s = sid();
  act('pre-upload', s, 0, 'pre_upload', { open_flags: 577 });
  act('upload', s, 1, 'upload');
}
export function downloads() {
  const s = sid();
  act('pre-download', s, 0, 'pre_download');
  act('download', s, 1, 'download');
}
