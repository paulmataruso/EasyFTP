// API p95 < 300 ms at 25 VUs: folder listing (project with 2,000 files), search, GET /auth/session, admin dashboard.
//   k6 run -e BASE=http://127.0.0.1:PORT -e PROJECT=<uuid with 2000 files> api_load.js   (seed with seed_files.js first)
import { check, sleep } from 'k6';
import { login, api } from './lib.js';
export const options = {
  scenarios: { mix: { executor: 'constant-vus', vus: 25, duration: __ENV.DUR || '60s' } },
  summaryTrendStats: ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    'http_req_duration{name:listing_default}': ['p(95)<300'], 'http_req_duration{name:listing_500}': ['p(95)<300'],
    'http_req_duration{name:search}': ['p(95)<300'], 'http_req_duration{name:session}': ['p(95)<300'],
    'http_req_duration{name:dashboard}': ['p(95)<300'], http_req_failed: ['rate<0.001'],
  },
};
export function setup() { return login(); }
const words = ['survey', 'report', 'site', '00042', 'report-01'];
export default function (s) {
  const P = __ENV.PROJECT;
  const only = __ENV.ONLY; // optional: listing | search | session | dashboard (isolate one endpoint)
  if (only === 'dashboard') { check(api(s, 'GET', '/admin/dashboard', null, { name: 'dashboard' }), { ok: (x) => x.status === 200 }); return; }
  if (only === 'session') { check(api(s, 'GET', '/auth/session', null, { name: 'session' }), { ok: (x) => x.status === 200 }); return; }
  if (only === 'search') { check(api(s, 'GET', `/search?q=${words[__ITER % words.length]}&limit=50`, null, { name: 'search' }), { ok: (x) => x.status === 200 }); return; }
  let r = api(s, 'GET', `/projects/${P}/nodes`, null, { name: 'listing_default' });          // first page, 100 entries
  check(r, { 'listing 200': (x) => x.status === 200 });
  r = api(s, 'GET', `/projects/${P}/nodes?limit=500`, null, { name: 'listing_500' });          // largest page
  check(r, { 'listing500 200': (x) => x.status === 200 });
  const cur = r.json('next_cursor');
  if (cur) api(s, 'GET', `/projects/${P}/nodes?limit=500&cursor=${encodeURIComponent(cur)}`, null, { name: 'listing_500' });
  r = api(s, 'GET', `/search?q=${words[__ITER % words.length]}&limit=50`, null, { name: 'search' });
  check(r, { 'search 200': (x) => x.status === 200 });
  r = api(s, 'GET', '/auth/session', null, { name: 'session' });
  check(r, { 'session 200': (x) => x.status === 200 });
  r = api(s, 'GET', '/admin/dashboard', null, { name: 'dashboard' });
  check(r, { 'dashboard 200': (x) => x.status === 200 });
  if (__ENV.THINK) sleep(parseFloat(__ENV.THINK)); // optional think time (seconds); default 0 = closed-loop worst case
}
