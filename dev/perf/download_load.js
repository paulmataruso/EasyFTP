// 50 concurrent 50 MB downloads of one file (uploaded in setup over tus), each re-hashed with sha256.
// Sample `docker stats` of the app container while this runs to decide streaming vs buffering (see README).
//   k6 run -e BASE=... -e PROJECT=<uuid> download_load.js
import { check } from 'k6';
import http from 'k6/http';
import crypto from 'k6/crypto';
import { Counter, Trend } from 'k6/metrics';
import { login, hdrs, tusUpload, nodeByPath, BASE } from './lib.js';
const MB = 1024 * 1024, SIZE = parseInt(__ENV.SIZE_MB || '50') * MB, VUS = parseInt(__ENV.VUS || '50');
const bad = new Counter('download_bad'), s5xx = new Counter('status_5xx'), dl = new Trend('download_duration', true);
export const options = {
  scenarios: { dl: { executor: 'per-vu-iterations', vus: VUS, iterations: 1, maxDuration: '10m' } },
  summaryTrendStats: ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: { download_bad: ['count==0'], status_5xx: ['count==0'] },
};
export function setup() {
  const s = login();
  const data = crypto.randomBytes(SIZE), sha = crypto.sha256(data, 'hex');
  const name = `dl-${Date.now()}.bin`;
  const r = tusUpload(s, __ENV.PROJECT, name, data, 8 * MB);
  if (!r.ok) throw new Error('setup upload failed ' + JSON.stringify(r));
  let node = null;
  for (let i = 0; i < 20 && !node; i++) node = nodeByPath(s, __ENV.PROJECT, '/' + name);
  return { s, id: node.id || node.node?.id, sha };
}
export default function (d) {
  const t0 = Date.now();
  const r = http.get(`${BASE}/api/v1/files/${d.id}/content`, { headers: hdrs(d.s), responseType: 'binary', timeout: '300s', tags: { name: 'download' } });
  dl.add(Date.now() - t0);
  if (r.status >= 500) s5xx.add(1);
  const ok = r.status === 200 && r.body.byteLength === SIZE && crypto.sha256(r.body, 'hex') === d.sha;
  check(r, { 'full body, sha256 ok': () => ok });
  if (!ok) { bad.add(1); console.error(`bad download vu=${__VU} status=${r.status} err=${r.error} len=${r.body ? r.body.byteLength : -1}`); }
}
