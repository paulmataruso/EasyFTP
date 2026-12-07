// Shared helpers: login once in setup(), then every VU reuses the session cookie + CSRF token.
import http from 'k6/http';
import encoding from 'k6/encoding';

export const BASE = __ENV.BASE || 'http://127.0.0.1:56400';
export const ADMIN_USER = __ENV.ADMIN_USER || 'admin';
export const ADMIN_PASS = __ENV.ADMIN_PASS || 'admin'; // throwaway test credential of the perf stack

export function login(user, pass) {
  const r = http.post(`${BASE}/api/v1/auth/login`, JSON.stringify({ username: user || ADMIN_USER, password: pass || ADMIN_PASS }),
    { headers: { 'Content-Type': 'application/json', Origin: BASE } });
  if (r.status !== 200) throw new Error(`login failed: ${r.status} ${r.body}`);
  return { cookie: r.cookies['ef_session'][0].value, csrf: r.json('csrf_token') };
}
export function hdrs(s, extra) {
  return Object.assign({ Cookie: `ef_session=${s.cookie}`, 'X-CSRF-Token': s.csrf, Origin: BASE, 'Content-Type': 'application/json' }, extra || {});
}
export function api(s, method, path, body, tags) {
  return http.request(method, `${BASE}/api/v1${path}`, body ? JSON.stringify(body) : null, { headers: hdrs(s), tags });
}
export function reauth(s, pass) { return api(s, 'POST', '/auth/reauth', { password: pass || ADMIN_PASS }); }

const meta = (o) => Object.entries(o).map(([k, v]) => `${k} ${encoding.b64encode(String(v))}`).join(',');

// Create + upload one file over tus. data is an ArrayBuffer; chunk is the PATCH size in bytes.
export function tusUpload(s, project, filename, data, chunk, extraMeta) {
  const total = data.byteLength;
  const th = { Cookie: `ef_session=${s.cookie}`, 'X-CSRF-Token': s.csrf, Origin: BASE, 'Tus-Resumable': '1.0.0' };
  const c = http.post(`${BASE}/uploads/`, null, { headers: Object.assign({ 'Upload-Length': String(total),
    'Upload-Metadata': meta(Object.assign({ project_id: project, filename, conflict: 'keep_both' }, extraMeta || {})) }, th), tags: { name: 'tus_create' } });
  if (c.status !== 201) return { ok: false, status: c.status, step: 'create' };
  const loc = c.headers['Location'];
  const url = loc.startsWith('http') ? loc : `${BASE}${loc}`;
  let off = 0, last;
  while (off < total) {
    const end = Math.min(total, off + chunk);
    last = http.patch(url, data.slice(off, end), { headers: Object.assign({ 'Upload-Offset': String(off), 'Content-Type': 'application/offset+octet-stream' }, th),
      tags: { name: 'tus_patch' }, timeout: '300s' });
    if (last.status !== 204) return { ok: false, status: last.status, step: 'patch', loc };
    off = parseInt(last.headers['Upload-Offset']);
  }
  return { ok: true, loc, status: last.status };
}

export function nodeByPath(s, project, path) {
  const r = api(s, 'GET', `/projects/${project}/nodes/by-path?path=${encodeURIComponent(path)}`, null, { name: 'by_path' });
  return r.status === 200 ? r.json() : null;
}
