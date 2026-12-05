// Mock "Move a database in" (dashboard/API.md §13a, D72): the check, a
// one-time move, a live copy and its switch, cancel, and the refusals the
// real agent gives (internal/agent/migrate*.go). Words follow
// internal/migrate/words.go and plan.go. The connection string's password
// is never kept, echoed or logged here: only the parsed host, port,
// database and user are.
//
// Source strings the mock understands (anything else is a healthy 50 MB
// database): password `wrong` → source_auth_failed; host `nowhere…` →
// source_unreachable; not postgresql:// → source_bad_string; host
// `new.example` or database `pg19` → source_too_new; database `postgis` →
// extension_missing (cleared by skip_extensions ["postgis"]); `nowal` →
// live_wal_level; `big` → 5 GB (a live copy is recommended); `slow` → the
// copy takes ten times longer; `mismatch` → the check of the copy fails.

const SPEED = Number(process.env.MOCK_SPEED || 1);
const MB = 1024 ** 2;
const GB = 1024 ** 3;
const iso = (t) => new Date(t).toISOString().replace(/\.\d{3}Z$/, 'Z');

export class MigrateError extends Error {
  constructor(status, code, message, details) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

// ---- words (internal/migrate/words.go) ----

const PHASE_TEXT = {
  check: 'Checking the source database',
  copy_out: 'Copying out of the source',
  copy_in: 'Copying into CoyoteDB',
  indexes: 'Building indexes and keys',
  verify: 'Checking the copy against the source',
  sequences: 'Moving sequences past the highest id in use',
  switch: 'Switching the copy in',
  schema: "Copying the tables' definitions out of the source",
  subscribe: 'Connecting CoyoteDB to the source',
  initial_copy: 'Copying the rows (the source stays in use)',
  catch_up: 'Waiting for the last changes to arrive',
  cleanup: 'Removing what the move made',
};
const NOT_CARRIED = 'Users, roles and permissions of the old server: on CoyoteDB your app logs in as its own user, who can do everything in its database.';
const LEFT_NOTHING = 'Nothing: the unfinished copy was removed and the old database was not changed.';
const APP_STEP = 'Change your app to use this connection string, then start it again.';
const LEFT_NOTHING_LIVE = 'Nothing: the live copy, its subscription and the publication and replication slot on the old database were removed. Both databases are as they were.';
const NEXT_MAIN_CHANGED = 'Wait until the Overview shows a healthy main computer, then start the move again.';
const NEXT_NOT_MATCHED = "Fix what is listed on the old database, then start the move again. Your CoyoteDB database was not changed.";
const LIVE_FOLLOWING = 'Every change on the old database reaches CoyoteDB within seconds.';
const LIVE_COPYING = 'Copying the rows. Your app can keep using the old database.';
const LIVE_PENDING = 'A switch stopped partway after the copy was checked. Switch again to finish it, or cancel.';
const notMainLine = (main) =>
  main
    ? `Open the control panel on ${main}, the main computer, to do this. A live copy is started, followed and switched there, because only that computer may change the database's settings.`
    : 'No computer is the main one right now. Wait until the Overview shows one, then try again.';
const liveElsewhere = (main) => `The live copy runs on ${main}, the main computer. Open the control panel on ${main} to follow it or switch.`;

function humanBytes(n) {
  if (n < 1024) return `${n} bytes`;
  const u = 'KMGTPE';
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(1)} ${u[i]}B`;
}

// ---- state ----

/** The migration state of a world. `kind` sets a scenario's starting point. */
export function makeMigrate(kind = 'none', o = {}) {
  const m = {
    job: null,
    live: null,
    busy: null,
    targetFull: false,
    self: o.self ?? 'node-a',
    main: o.main ?? 'node-a',
  };
  const now = Date.now();
  const src = {
    host: 'db.example.com',
    port: '5432',
    db: 'shop',
    user: 'postgres',
    flags: new Set(['slow']),
  };
  if (kind === 'running') {
    m.job = newJob('once', 'app', src, now - 40_000);
    m.job.slow = true;
    advanceTo(m.job, 'copy_in', 0.35);
  }
  if (kind === 'live' || kind === 'live-elsewhere' || kind === 'live-replace') m.live = newLive('app', src, 'following');
  if (kind === 'live-replace' || kind === 'full') m.targetFull = true;
  if (kind === 'look-failed') {
    // The first look at the cluster fails (as when its main node was busy).
    m.live = newLive('app', src, 'following');
    m.lookFailMs = 2500; // from the first look on
  }
  if (kind === 'cutover-pending') m.live = newLive('app', src, 'cutover_pending');
  if (kind === 'cancel-pending') m.live = newLive('app', src, 'cancel_pending');
  if (kind === 'done') {
    m.job = newJob('once', 'app', src, now - 5 * 60_000);
    finishOnce(m, m.job, now - 4 * 60_000);
  }
  if (kind === 'failed') {
    m.job = newJob('once', 'app', src, now - 3 * 60_000);
    advanceTo(m.job, 'copy_in', 0.6);
    m.job.lines.push("The cluster's main node changed during the copy (was node-a, now node-b).", 'Nothing was switched in: database app is unchanged.');
    fail(
      m.job,
      'main_changed',
      "The cluster's main node changed during the copy (was node-a, now node-b). Nothing was switched in: database app is unchanged.",
      NEXT_MAIN_CHANGED,
      now - 2 * 60_000,
    );
    m.job.left_behind = LEFT_NOTHING;
  }
  if (kind === 'busy') m.busy = { by: 'coyote migrate on node-a' };
  return m;
}

function parseSource(s) {
  const t = String(s ?? '').trim();
  if (!t) throw new MigrateError(400, 'bad_request', 'Paste the connection string of the database to move.');
  const m = /^postgres(?:ql)?:\/\/(.*)$/i.exec(t);
  if (!m) return { bad: true };
  let rest = m[1];
  const q = rest.indexOf('?');
  const before = q >= 0 ? rest.slice(0, q) : rest;
  const at = before.lastIndexOf('@');
  let user = '';
  let wrongPassword = false;
  if (at >= 0) {
    const auth = rest.slice(0, at);
    const i = auth.indexOf(':');
    user = decodeURIComponent(i >= 0 ? auth.slice(0, i) : auth);
    wrongPassword = i >= 0 && auth.slice(i + 1) === 'wrong';
    rest = rest.slice(at + 1);
  }
  const hostPart = rest.split(/[/?]/)[0] ?? '';
  const db = decodeURIComponent((rest.split('?')[0] ?? '').split('/')[1] ?? '') || user || 'postgres';
  const [host, port = '5432'] = hostPart.split(':');
  const flags = new Set();
  for (const f of ['pg19', 'postgis', 'nowal', 'big', 'slow', 'mismatch']) if (db === f || db.includes(f)) flags.add(f);
  if (host === 'new.example') flags.add('pg19');
  return {
    host: host || 'localhost',
    port,
    db,
    user: user || 'postgres',
    wrongPassword,
    flags,
  };
}

const describe = (src) => `${src.host}:${src.port}, database ${src.db}`;
const providerOf = (host) => (/supabase\.co$/.test(host) ? 'Supabase' : /neon\.tech$/.test(host) ? 'Neon' : /rds\.amazonaws\.com$/.test(host) ? 'Amazon RDS' : '');

// ---- check (POST /v1/migrate/check) ----

export function check(w, m, body) {
  const database = body.database || 'app';
  const src = parseSource(body.source);
  if (src.bad)
    return {
      ok: false,
      problem: {
        code: 'source_bad_string',
        message: 'That is not a connection string. It looks like postgresql://user:password@host:5432/dbname; copy it again from where your database is hosted.',
      },
    };
  if (src.host.startsWith('nowhere'))
    return {
      ok: false,
      problem: {
        code: 'source_unreachable',
        message: `Could not reach ${src.host}:${src.port} from this computer. Check the address and the port, and that the old database accepts connections from this computer.`,
      },
    };
  if (src.wrongPassword)
    return {
      ok: false,
      problem: {
        code: 'source_auth_failed',
        message: `The old database refused user ${src.user} with that password. Copy the connection string again (with the right password) from where your database is hosted, then check again.`,
      },
    };
  const host = providerOf(src.host);
  const size = src.flags.has('big') ? 5 * GB : 50 * MB;
  const version = src.flags.has('pg19') ? '19.1' : '16.4';
  const where = `PostgreSQL ${version} at ${describe(src)}${host ? ` (${host})` : ''}`;
  const blockers = [];
  const out = { ok: true, this_node: m.self };
  if (src.flags.has('pg19')) {
    blockers.push({
      code: 'source_too_new',
      message: `The source runs PostgreSQL ${version}, which is newer than CoyoteDB's PostgreSQL 18. A newer database cannot be moved into an older one.`,
    });
    return {
      ...out,
      ok: false,
      source: srcView(src, version, host, size),
      summary: [{ label: 'Source', text: where }],
      blockers,
      live: liveCheck(m, src, blockers, size),
      left_out: [],
      not_carried: [NOT_CARRIED],
      notes: [],
    };
  }
  const skip = new Set(body.skip_extensions ?? []);
  const exts = ['pg_trgm'];
  const leftOut = ['extension pg_stat_statements (query statistics only, holds none of your data)'];
  if (src.flags.has('postgis')) {
    if (skip.has('postgis')) leftOut.push('extension postgis (you chose to leave it out; anything that uses it will fail to copy)');
    else
      blockers.push({
        code: 'extension_missing',
        extension: 'postgis',
        message:
          "Extension postgis (version 3.5.2) is not part of CoyoteDB's PostgreSQL build, so tables and functions that use it cannot be moved. If your app does not use it, leave it out and check again.",
      });
  }
  if (host === 'Supabase')
    leftOut.push("schemas realtime, supabase_functions, graphql, vault (Supabase's own machinery (realtime, functions, API, key store): it holds none of your data)");
  const contents = m.targetFull && !body.replace;
  if (contents)
    blockers.push({
      code: 'target_not_empty',
      message: `Database ${database} on the cluster is not empty (table public.customers, table public.orders and 4 more). Nothing was copied. To replace its contents with the copy, choose "Replace what is there".`,
    });
  if (m.live || (m.job && m.job.state === 'running' && m.job.kind === 'live'))
    blockers.push({
      code: 'live_running',
      message: `A live copy into database ${database} is running. Switch to it or cancel it on this page first.`,
    });
  const tables = src.flags.has('big') ? 48 : 12;
  const rows = src.flags.has('big') ? 31_000_000 : 120_000;
  out.ok = blockers.length === 0;
  out.source = srcView(src, version, host, size, tables, rows);
  out.into = {
    database,
    main_node: m.main,
    exists: true,
    empty: !m.targetFull,
  };
  out.summary = [
    { label: 'Source', text: where },
    {
      label: 'Size',
      text: `${humanBytes(size)}, ${tables} tables, about ${rows >= 1e6 ? (rows / 1e6).toFixed(1) + ' million' : Math.round(rows / 1000) + ' thousand'} rows`,
    },
    { label: 'Text', text: 'UTF8; sorted by en_US.UTF-8 on the source' },
    { label: 'Extensions', text: exts.join(', ') },
    { label: 'Owner', text: 'everything will belong to the app role' },
    {
      label: 'Into',
      text: `database ${database} on the cluster, main node ${m.main}${m.targetFull ? (body.replace ? ' (its current contents will be deleted: table public.customers, table public.orders and 4 more)' : '') : ' (empty)'}`,
    },
  ];
  out.left_out = leftOut;
  out.not_carried = [NOT_CARRIED];
  out.notes = [
    'Text on the source sorts by en_US.UTF-8. CoyoteDB sorts text by character code (C.UTF-8) on every node, so copies on different computers stay identical. Your data is copied exactly; ORDER BY on text can return a different order (for example capital letters first).',
  ];
  out.blockers = blockers;
  out.live = liveCheck(m, src, blockers, size);
  if (out.live.possible && size > GB) {
    out.recommended = 'live';
    out.recommended_why = `Your database is large (${humanBytes(size)}): a live copy keeps your app running while it copies, and the stop at the end is only seconds.`;
  } else {
    out.recommended = 'once';
    out.recommended_why =
      size > GB
        ? 'A live copy is not possible here, so copy it once while your app is stopped.'
        : `Your database is small (${humanBytes(size)}), so a one-time copy takes only a short stop.`;
  }
  return out;
}

function srcView(src, version, host, size, tables = 0, rows = 0) {
  return {
    describe: describe(src),
    version,
    ...(host ? { host } : {}),
    size_bytes: size,
    tables,
    rows,
    large_objects: 0,
  };
}

function liveCheck(m, src, blockers, size) {
  const here = m.self === m.main;
  const lb = [];
  if (src.flags.has('nowal'))
    lb.push({
      code: 'live_wal_level',
      message:
        'Live copying needs the source to keep logical change records (wal_level = logical; it is replica). On Amazon RDS set rds.logical_replication = 1 in the parameter group; on Neon turn on logical replication in the project settings; on your own server set wal_level = logical and restart it. Or choose Copy once.',
    });
  if (!here) lb.push({ code: 'live_not_main', message: notMainLine(m.main) });
  void size;
  const notes = ["Changes to tables' definitions (a new column, a new table) are not copied while the live copy runs: make them after the switch."];
  return {
    possible: blockers.length === 0 && lb.length === 0,
    here,
    main_node: m.main,
    blockers: lb,
    notes,
  };
}

// ---- jobs ----

const PLANS = {
  once: [
    ['check', 1500],
    ['copy_out', 9000],
    ['copy_in', 9000],
    ['indexes', 1500],
    ['verify', 2500],
    ['sequences', 800],
    ['switch', 800],
  ],
  live: [
    ['check', 1500],
    ['schema', 2000],
    ['subscribe', 1500],
    ['initial_copy', 9000],
  ],
  cutover: [
    ['catch_up', 2500],
    ['verify', 2500],
    ['sequences', 800],
    ['switch', 800],
  ],
  cancel: [['cleanup', 2000]],
};
const COUNTED = new Set(['copy_out', 'copy_in', 'initial_copy']);

let lastId = '';
/** Like the agent's: 20261126T101500Z (a second later when taken). */
function jobId(at) {
  let t = Math.floor(at / 1000) * 1000;
  let id;
  do {
    id = new Date(t)
      .toISOString()
      .replace(/[-:]/g, '')
      .replace(/\.\d+Z$/, 'Z');
    t += 1000;
  } while (id <= lastId);
  lastId = id;
  return id;
}
function newJob(kind, database, src, at = Date.now()) {
  return {
    id: jobId(at),
    kind,
    state: 'running',
    database,
    source: describe(src),
    started_at: iso(at),
    lines: [],
    // private
    plan: PLANS[kind],
    step: -1,
    elapsed: 0,
    tables: src.flags?.has('big') ? 48 : 12,
    size: src.flags?.has('big') ? 5 * GB : 50 * MB,
    slow: !!src.flags?.has('slow'),
    mismatch: !!src.flags?.has('mismatch'),
    src,
  };
}

function enter(j, i) {
  j.step = i;
  j.elapsed = 0;
  const [phase] = j.plan[i];
  j.phase = phase;
  j.phase_text = PHASE_TEXT[phase];
  j.lines.push(PHASE_TEXT[phase] + '…');
  delete j.tables_done;
  delete j.tables_total;
  delete j.bytes_done;
  delete j.bytes_total;
  delete j.behind_bytes;
  if (phase === 'catch_up') j.behind_bytes = 48_000;
  if (COUNTED.has(phase)) {
    j.tables_done = 0;
    j.tables_total = j.tables;
    j.bytes_done = 0;
    j.bytes_total = j.size;
  }
}

function advanceTo(j, phase, frac) {
  const i = j.plan.findIndex(([p]) => p === phase);
  for (let k = 0; k <= i; k++) enter(j, k);
  j.elapsed = frac * dur(j, i);
  progress(j);
}

const dur = (j, i) => j.plan[i][1] * (j.slow && COUNTED.has(j.plan[i][0]) ? 10 : 1);

function progress(j) {
  const [phase] = j.plan[j.step];
  if (phase === 'catch_up') j.behind_bytes = Math.max(0, Math.round(48_000 * (1 - j.elapsed / dur(j, j.step))));
  if (!COUNTED.has(phase)) return;
  const f = Math.min(1, j.elapsed / dur(j, j.step));
  j.tables_done = Math.floor(f * j.tables);
  if (j.bytes_total) j.bytes_done = Math.round(f * j.size);
}

function fail(j, code, message, next, at = Date.now()) {
  j.state = 'failed';
  j.error = { code, message, next };
  j.finished_at = iso(at);
  j.took_ms = at - Date.parse(j.started_at);
}

function done(j, at = Date.now()) {
  j.state = 'done';
  j.finished_at = iso(at);
  j.took_ms = at - Date.parse(j.started_at);
  delete j.tables_done;
  delete j.bytes_done;
  delete j.behind_bytes;
}

function result(j) {
  return {
    database: j.database,
    tables: j.tables,
    rows: j.tables === 48 ? 31_000_000 : 120_000,
    sequences: 3,
    not_copied: [],
    left_out: ['extension pg_stat_statements (query statistics only, holds none of your data)'],
    not_carried: [NOT_CARRIED],
    notes: [],
    app_step: APP_STEP,
  };
}

function finishOnce(m, j, at) {
  if (j.step < 0) advanceTo(j, 'switch', 1);
  j.lines.push(
    `  ${j.tables} tables match the source (every row compared); 120 thousand rows.`,
    `Done. Database ${j.database} on the cluster now holds the copy, and the other nodes receive it as usual.`,
  );
  j.result = result(j);
  done(j, at);
  m.targetFull = true;
}

function newLive(database, src, state) {
  const tables = src.flags?.has('big') ? 48 : 12;
  return {
    database,
    state,
    source: describe(src),
    tables,
    tables_copied: state === 'copying' ? 0 : tables,
    behind_bytes: 0,
    connected: true,
    last_heard_ms: 800,
    apply_errors: 0,
    copy_errors: 0,
  };
}

/** Advance a running job. */
export function tickMigrate(w, m, dt, addEvent) {
  if (!m) return;
  // The main node is wherever the cluster's is now (a switch-over moves it).
  const main = w.nodes?.find((n) => n.id === w.primary);
  m.main = main ? main.name : '';
  if (m.live && m.live.state === 'following') {
    m.live.behind_bytes = Math.random() < 0.6 ? 0 : Math.round(2048 + Math.random() * 60_000);
    m.live.last_heard_ms = Math.round(200 + Math.random() * 1500);
  }
  const j = m.job;
  if (!j || j.state !== 'running') return;
  j.elapsed += dt * SPEED;
  if (j.cancelling) {
    if (j.elapsed >= 12_000) {
      j.state = 'cancelled';
      j.finished_at = iso(Date.now());
      j.took_ms = Date.now() - Date.parse(j.started_at);
      j.left_behind = j.kind === 'live' ? LEFT_NOTHING_LIVE : LEFT_NOTHING;
      j.lines.push('Stopped. ' + j.left_behind);
      m.live = null;
      addEvent('migrate_cancelled', 'info', {
        message: `The move into database ${j.database} was stopped; nothing was left behind.`,
      });
    }
    return;
  }
  if (j.step < 0) enter(j, 0);
  progress(j);
  if (j.kind === 'live' && j.phase === 'initial_copy' && m.live) m.live.tables_copied = j.tables_done ?? 0;
  if (j.elapsed < dur(j, j.step)) return;
  // phase finished
  const phase = j.phase;
  if (phase === 'verify' && j.mismatch) {
    j.lines.push('The copy does not match the source:', '  - public.orders: 80000 rows on the source, 79998 in the copy');
    if (j.kind === 'cutover') {
      fail(
        j,
        'not_matched',
        'The copy does not match the source yet: public.orders: 80000 rows on the source, 79998 in the copy.',
        'Something is probably still writing to the old database. Stop it, then press Switch again. Nothing was changed; the live copy keeps running.',
      );
      if (m.live) m.live.state = 'following';
    } else {
      fail(
        j,
        'not_matched',
        'The copy does not match the source: public.orders: 80000 rows on the source, 79998 in the copy. Nothing was switched in: database app is unchanged.',
        NEXT_NOT_MATCHED,
      );
      j.left_behind = LEFT_NOTHING;
    }
    addEvent('migrate_failed', 'problem', {
      message: `The move into database ${j.database} did not finish: the copy did not match the source.`,
    });
    return;
  }
  if (phase === 'subscribe') m.live = newLive(j.database, j.src, 'copying');
  if (j.step + 1 < j.plan.length) {
    enter(j, j.step + 1);
    return;
  }
  // last phase done
  if (j.kind === 'once') {
    finishOnce(m, j, Date.now());
    addEvent('migrate_done', 'good', {
      message: `Database ${j.database} was moved in from ${j.source}.`,
    });
  } else if (j.kind === 'live') {
    j.lines.push(`  all ${j.tables} tables copied; now following changes.`, 'The live copy is running: every change on the source reaches CoyoteDB within seconds.');
    done(j);
    if (m.live) {
      m.live.state = 'following';
      m.live.tables_copied = m.live.tables;
    }
    addEvent('live_copy_started', 'info', {
      message: `A live copy into database ${j.database} follows ${j.source}.`,
    });
  } else if (j.kind === 'cutover') {
    j.lines.push(`Done. Database ${j.database} on the cluster now holds the copy. Point your app at the connection string below and start it.`);
    j.result = result(j);
    done(j);
    m.live = null;
    m.targetFull = true;
    addEvent('live_copy_switched', 'good', {
      message: `Database ${j.database} was switched to the copy of ${j.source}.`,
    });
  } else if (j.kind === 'cancel') {
    j.left_behind = LEFT_NOTHING_LIVE;
    j.lines.push('The live copy was stopped and removed. Database app on the cluster was not touched; the old database is as it was.');
    done(j);
    m.live = null;
    addEvent('migrate_cancelled', 'info', {
      message: `The live copy into database ${j.database} was stopped and removed.`,
    });
  }
}

// ---- views and actions ----

const PUBLIC_JOB = [
  'id',
  'kind',
  'state',
  'database',
  'source',
  'started_at',
  'finished_at',
  'took_ms',
  'phase',
  'phase_text',
  'tables_done',
  'tables_total',
  'bytes_done',
  'bytes_total',
  'behind_bytes',
  'lines',
  'error',
  'result',
  'left_behind',
  'note',
  'cancelling',
];
function jobView(j) {
  if (!j) return null;
  const o = {};
  for (const k of PUBLIC_JOB) if (j[k] !== undefined) o[k] = k === 'lines' ? [...j.lines] : j[k];
  return o;
}

function liveView(m) {
  const l = m.live;
  if (!l) return null;
  const here = m.self === m.main;
  const message = !here
    ? liveElsewhere(m.main)
    : l.state === 'copying'
      ? LIVE_COPYING
      : l.state === 'cutover_pending'
        ? LIVE_PENDING
        : l.state === 'cancel_pending'
          ? 'A cancel stopped partway. Press Cancel again to finish removing the live copy.'
          : LIVE_FOLLOWING;
  if (!here)
    return {
      database: l.database,
      state: l.state,
      here,
      main_node: m.main,
      tables: l.tables,
      tables_copied: l.tables_copied,
      message,
    };
  const replaces = m.targetFull ? { replaces: ['table public.customers', 'table public.orders', 'and 4 more'] } : {};
  return { ...l, here, main_node: m.main, message, ...replaces };
}

export function view(m) {
  if (m.lookFailMs) m.lookFrom ??= Date.now();
  if (m.lookFailMs && Date.now() - m.lookFrom < m.lookFailMs) {
    return { job: jobView(m.job), live: null, live_error: 'Cannot look at the cluster right now (connect to the cluster\'s main node: timeout).', this_node: m.self, main_node: m.main };
  }
  return {
    job: jobView(m.job),
    live: liveView(m),
    ...(m.busy ? { busy: m.busy } : {}),
    this_node: m.self,
    main_node: m.main,
  };
}

function running(m) {
  if (m.busy) throw new MigrateError(409, 'migrate_running', `Another move is running on the cluster (${m.busy.by}). Wait for it to finish, then try again.`, { by: m.busy.by });
  if (m.job?.state === 'running')
    throw new MigrateError(409, 'migrate_running', 'A move is already running from this control panel. Wait for it to finish, or cancel it.', {
      by: `the control panel on ${m.self}`,
    });
}

export function start(w, m, body, addEvent) {
  if (body.mode !== 'once' && body.mode !== 'live') throw new MigrateError(400, 'bad_request', 'mode must be "once" or "live"');
  const database = body.database || 'app';
  if (body.replace && body.confirm_database !== database) throw new MigrateError(400, 'bad_request', `Type the database name (${database}) to confirm replacing what is in it.`);
  running(m);
  const c = check(w, m, body);
  if (!c.ok) {
    const code = c.problem?.code ?? c.blockers?.[0]?.code ?? 'failed';
    throw new MigrateError(400, code, c.problem?.message ?? c.blockers[0].message, { blockers: c.blockers ?? [] });
  }
  if (body.mode === 'live' && !c.live.possible) {
    if (!c.live.here)
      throw new MigrateError(409, 'live_not_main', notMainLine(m.main), {
        main_node: m.main,
      });
    throw new MigrateError(400, c.live.blockers[0].code, c.live.blockers[0].message, { blockers: c.live.blockers });
  }
  const src = parseSource(body.source);
  m.job = newJob(body.mode, database, src);
  enter(m.job, 0);
  addEvent('migrate_started', 'info', {
    message: `${body.mode === 'live' ? 'A live copy' : 'A move'} into database ${database} started from ${describe(src)}.`,
  });
  return jobView(m.job);
}

export function cutover(m, body) {
  if (body.app_stopped !== true)
    throw new MigrateError(400, 'bad_request', 'Stop your app first (and anything else that writes to the old database), then tick "My app is stopped".');
  running(m);
  if (!m.live) throw new MigrateError(409, 'no_live_copy', 'No live copy is running, so there is nothing to switch.');
  if (m.self !== m.main)
    throw new MigrateError(409, 'live_not_main', notMainLine(m.main), {
      main_node: m.main,
    });
  if (m.live.state === 'cancel_pending') throw new MigrateError(409, 'cancel_pending', 'A cancel stopped partway. Press Cancel again to finish removing the live copy.');
  if (m.live.state === 'copying')
    throw new MigrateError(409, 'live_copying', `The first copy is not finished yet (${m.live.tables_copied} of ${m.live.tables} tables). Switch once every table is copied.`);
  const src = {
    host: 'x',
    port: '',
    db: '',
    flags: new Set(m.mismatchNext ? ['mismatch'] : []),
  };
  const db = m.live.database;
  if (body.replace && body.confirm_database !== db) throw new MigrateError(400, 'bad_request', `Type the database's name (${db}) to confirm that its contents are replaced.`);
  m.job = newJob('cutover', db, src);
  m.job.source = m.live.source;
  m.job.tables = m.live.tables;
  if (m.targetFull && !body.replace) {
    // As the agent: the switch refuses a database that is not empty.
    m.job.lines.push(`Database ${db} on the cluster is not empty (table public.customers, table public.orders). Press Switch again, choose “Replace what is there” and type the database's name.`);
    fail(m.job, 'target_not_empty', `Database ${db} on the cluster is not empty, so the copy was not switched in.`, "Choose “Replace what is there” and type the database's name, then switch again.");
    return jobView(m.job);
  }
  enter(m.job, 0);
  return jobView(m.job);
}

export function cancel(m) {
  if (m.job?.state === 'running') {
    if (m.job.kind === 'cancel') return jobView(m.job);
    m.job.cancelling = true;
    m.job.elapsed = 0;
    m.job.phase = 'cleanup';
    m.job.phase_text = PHASE_TEXT.cleanup;
    m.job.lines.push(PHASE_TEXT.cleanup + '…');
    delete m.job.tables_done;
    delete m.job.tables_total;
    delete m.job.bytes_done;
    delete m.job.bytes_total;
    return jobView(m.job);
  }
  if (m.busy)
    throw new MigrateError(409, 'migrate_running', `Another move is running on the cluster (${m.busy.by}). It can only be stopped where it was started.`, { by: m.busy.by });
  if (m.live) {
    if (m.self !== m.main)
      throw new MigrateError(409, 'live_not_main', notMainLine(m.main), {
        main_node: m.main,
      });
    const src = { flags: new Set() };
    m.job = newJob('cancel', m.live.database, src);
    m.job.source = m.live.source;
    enter(m.job, 0);
    return jobView(m.job);
  }
  throw new MigrateError(409, 'nothing_to_cancel', 'No move is running and no live copy is set up, so there is nothing to cancel.');
}
