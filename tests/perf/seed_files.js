// Seeds N small files (default 2000) into one project root over tus, 20 in parallel.
//   k6 run -e BASE=http://127.0.0.1:PORT -e PROJECT=<uuid> -e N=2000 seed_files.js
import { check } from 'k6';
import { login, tusUpload } from './lib.js';
const N = parseInt(__ENV.N || '2000');
export const options = { scenarios: { seed: { executor: 'shared-iterations', vus: 20, iterations: N, maxDuration: '15m' } } };
export function setup() { return login(); }
export default function (s) {
  const i = __ITER + 1;
  const body = new Uint8Array(1024 + (i % 7) * 100).fill(65 + (i % 26)).buffer;
  const r = tusUpload(s, __ENV.PROJECT, `report-${String(i).padStart(5, '0')}-site-survey.txt`, body, 1 << 20);
  check(r, { 'upload ok': (x) => x.ok });
}
