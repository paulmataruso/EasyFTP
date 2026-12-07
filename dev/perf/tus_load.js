// 20 concurrent tus uploads of 20 MB each, then re-download and sha256-compare every file.
//   MODE=shared    : all 20 into one project (PROJECT)
//   MODE=separate  : one each into PROJECTS (comma separated, 20 uuids)
//   k6 run -e BASE=... -e MODE=shared -e PROJECT=<uuid> tus_load.js
// Prints one "RESULT <project> <name> <size> <sha256>" line per verified file for the audit/usage cross-checks.
import { check } from 'k6';
import http from 'k6/http';
import crypto from 'k6/crypto';
import { Counter, Trend } from 'k6/metrics';
import { login, api, hdrs, tusUpload, nodeByPath, BASE } from './lib.js';

const MB = 1024 * 1024;
const SIZE = parseInt(__ENV.SIZE_MB || '20') * MB;
const CHUNK = parseInt(__ENV.CHUNK_MB || '8') * MB;
const MODE = __ENV.MODE || 'shared';
const projects = (__ENV.PROJECTS || '').split(',').filter(Boolean);
const mismatch = new Counter('sha256_mismatch'), failed = new Counter('upload_failed'), s5xx = new Counter('status_5xx');
const upT = new Trend('upload_duration', true);

export const options = {
  scenarios: { tus: { executor: 'per-vu-iterations', vus: 20, iterations: 1, maxDuration: '15m' } },
  summaryTrendStats: ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: { sha256_mismatch: ['count==0'], upload_failed: ['count==0'], status_5xx: ['count==0'] },
};
export function setup() { return login(); }
export default function (s) {
  const project = MODE === 'shared' ? __ENV.PROJECT : projects[(__VU - 1) % projects.length];
  const name = `tus-${MODE}-vu${String(__VU).padStart(2, '0')}.bin`;
  const data = crypto.randomBytes(SIZE);
  const want = crypto.sha256(data, 'hex');
  const t0 = Date.now();
  const r = tusUpload(s, project, name, data, CHUNK);
  upT.add(Date.now() - t0);
  if (r.status >= 500) s5xx.add(1);
  if (!r.ok) { failed.add(1); console.error(`upload failed ${name} ${JSON.stringify(r)}`); return; }
  // finalize is synchronous with the last PATCH; give the index a moment, then look the file up by path
  let node = null;
  for (let i = 0; i < 20 && !node; i++) { node = nodeByPath(s, project, '/' + name); if (!node) http.get(`${BASE}/api/v1/meta`); }
  if (!node) { failed.add(1); console.error(`no node for ${name}`); return; }
  const d = http.get(`${BASE}/api/v1/files/${node.id || node.node?.id}/content`, { headers: hdrs(s), responseType: 'binary', tags: { name: 'verify_download' }, timeout: '300s' });
  if (d.status >= 500) s5xx.add(1);
  const got = d.status === 200 ? crypto.sha256(d.body, 'hex') : 'http-' + d.status;
  const ok = got === want && d.body.byteLength === SIZE;
  check(d, { 'sha256 matches': () => ok });
  if (!ok) { mismatch.add(1); console.error(`MISMATCH ${name} want=${want} got=${got}`); }
  console.log(`RESULT ${project} ${name} ${SIZE} ${want}`);
}
