# EasyFTP performance acceptance tests

k6 scripts and helpers that check the targets in `RESULTS.md` against a running compose stack. Nothing here touches the
database directly; fixtures are created through the admin API and uploads go through tus or SFTP. Read-only checks
(usage, audit counts, EXPLAIN) use the `easyftp_readonly` role.

| File | What it measures |
|---|---|
| `setup.sh` | Fixture: client "Perf Client", projects `LIST`, `SHARED`, `DL`, `S01`..`S20`, client user `uone` (2 projects, SFTP) |
| `hooks.js`, `run-hooks.sh` | SFTPGo hook latency (auth, connect/disconnect, pre-/post-upload, pre-/post-download), p99 < 50 ms, run inside the compose `backend` network against `app:8081` |
| `sftp_e2e.sh` | 20 parallel SFTP sessions: login + ls (timed), then login + ls + put of 1 MB; login p95 < 1 s |
| `seed_files.js` | Uploads 2,000 small files into one project over tus (used for the listing test) |
| `api_load.js` | 25 VUs: folder listing (2,000 files), search, `GET /auth/session`, admin dashboard; p95 < 300 ms |
| `tus_load.js` | 20 concurrent 20 MB tus uploads (`MODE=shared` into one project, `MODE=separate` into 20), re-download and sha256 check |
| `download_load.js` | 50 concurrent 50 MB downloads with sha256 check; sample `docker stats` while it runs |
| `lib.js` | login/CSRF/tus helpers |

## Prerequisites

* A stack from `deploy/` (`easyftp init`, `docker compose up -d --wait`, `easyftp admin bootstrap`), HTTP mode on loopback.
  Put `EASYFTP_DATA_ROOT` on a real disk with more than the SFTPGo/app free-space floor free (default floor: 5 % free, `storage` settings; a
  host disk that is 90 % full makes every upload fail with 507) and NOT on tmpfs (tmpfs pages are charged to the
  container's memory cgroup and cause bogus OOM kills). A loop-mounted ext4 image works.
* Docker; k6 is run as `grafana/k6` (hooks inside the backend network, the rest with `--network host`).
* `sshpass` and `sftp` for `sftp_e2e.sh`.
* If several stacks share a host, set `EASYFTP_BACKEND_SUBNET` (the default `172.30.77.0/24` is fixed in the compose file).

## Running

```sh
T=tests/perf; BASE=http://127.0.0.1:56400
COMPOSE="docker compose -p efacc-perf --env-file /path/.env -f deploy/docker-compose.yml"
BASE=$BASE COMPOSE="$COMPOSE" OUT=/tmp/perf $T/setup.sh            # writes /tmp/perf/projects.txt (code id)
K="docker run --rm --network host -v $PWD/$T:/s:ro grafana/k6 run -q -e BASE=$BASE"
LIST=$(awk '$1=="LIST"{print $2}' /tmp/perf/projects.txt)

$K -e PROJECT=$LIST -e N=2000 /s/seed_files.js                      # 2,000 files
$K -e PROJECT=$LIST /s/api_load.js                                   # add -e THINK=2 for a realistic think time
$K -e PROJECT=$(awk '$1=="SHARED"{print $2}' /tmp/perf/projects.txt) -e MODE=shared /s/tus_load.js
$K -e PROJECTS=$(awk '$1 ~ /^S[0-9][0-9]$/{print $2}' /tmp/perf/projects.txt | paste -sd,) -e MODE=separate /s/tus_load.js
$K -e PROJECT=$(awk '$1=="DL"{print $2}' /tmp/perf/projects.txt) -e VUS=50 /s/download_load.js

# hooks: the shared secret is mounted from its file (never an env var); --user 0 because it is 0440 root:1000
KEY=$($COMPOSE exec -T postgres sh -c '...select storage_key from app.projects where code='"'"'S01'"'"'...')   # see setup.sh for the psql call
$T/run-hooks.sh efacc-perf /path/config/secrets/hook_shared_secret "$KEY" '/Perf Client/perf S01' \
   -e DUR=30s -e RATE=10 -e USER=uone -e PASS='Perf-Test-Pass-9731!'   # RATE per scenario; -e NOCOLD=1 drops the argon2 cold-miss scenario

SSHPASS='Perf-Test-Pass-9731!' $T/sftp_e2e.sh 127.0.0.1 56401 uone "/perf S01" 20 out.txt
```

A member sees a project as `/<project name>` over SFTP; a user with all-project access sees `/<client name>/<project name>`.
The test credentials are throwaway values of the perf stack; do not reuse them.

Sample the containers during `tus_load.js` and `download_load.js`:
`while sleep 1; do docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' <project>-app-1 <project>-web-1; done`.

## Cross-checks after the tus runs (read-only)

```sql
-- usage must equal 20 x 20 MiB in SHARED (419430400) and 20 MiB in each S01..S20
select p.code, u.live_bytes, u.live_files from app.project_usage u join app.projects p on p.id=u.project_id where p.code in ('SHARED','S01');
-- one file.upload.completed per upload
select count(*), count(distinct object_name) from audit.events where event_type='file.upload.completed' and object_name like 'tus-%';
```

## Notes on method

* `api_load.js` is a closed loop with no think time (the strict reading of "25 virtual users"); `THINK=2` models staff.
* `hooks.js` primes the credential cache in `setup()` so `auth_warm` measures cache hits; `auth_cold` sends unknown
  usernames, which always run a full argon2id verification (about 200 ms by design, so it is informational, not a p99 target).
* The hook endpoints are called with the payload shapes SFTPGo sends; `timestamp` must be a real nanosecond time.
* `sftp -b` disables password authentication, so `sftp_e2e.sh` feeds commands on stdin and greps the output for errors
  (the sftp exit code is 0 even when a command fails).
