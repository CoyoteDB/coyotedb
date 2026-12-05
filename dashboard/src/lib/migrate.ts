// "Move a database in" (API.md §13a, D72): the words this page shares with
// `coyote migrate`. The Go side holds the same sentences in
// internal/migrate/words.go, and its TestWordsMatchDashboard reads this file
// and fails when they drift apart: keep each shared sentence below as ONE
// single-line string literal, word for word. Change both files together.
import type { MigrateCheck, MigrateJob, MigrateLive } from '../api/types';
import { coyoteCmd } from './docker';
import { bytes } from './format';

// ---- shared with internal/migrate/words.go ----

export const MODE_ONCE_TITLE = 'Copy once (app paused)';
export const MODE_ONCE_LINE = 'Stop your app, copy everything in one go, then point your app at CoyoteDB. Simplest; your app is offline while it copies.';
export const MODE_LIVE_TITLE = 'Keep in sync, switch when ready';
export const MODE_LIVE_LINE = 'Your app keeps running on the old database while CoyoteDB follows every change; when you are ready, the switch takes seconds.';

/** Phase id → the CLI's own progress line (words.go phaseTexts). */
export const PHASE_TEXT: Record<string, string> = {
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

export const NOT_CARRIED = 'Users, roles and permissions of the old server: on CoyoteDB your app logs in as its own user, who can do everything in its database.';

export const LEFT_NOTHING = 'Nothing: the unfinished copy was removed and the old database was not changed.';
export const LEFT_NOTHING_LIVE =
  'Nothing: the live copy, its subscription and the publication and replication slot on the old database were removed. Both databases are as they were.';
export const NEXT_MAIN_CHANGED = 'Wait until the Overview shows a healthy main computer, then start the move again.';
export const NEXT_NOT_MATCHED = "Fix what is listed on the old database, then start the move again. Your CoyoteDB database was not changed.";
export const NEXT_NOT_MATCHED_CUT = 'Something is probably still writing to the old database. Stop it, then press Switch again. Nothing was changed; the live copy keeps running.';
export const NEXT_NOT_CAUGHT_UP = 'Check that CoyoteDB can reach the old database, then press Switch again. Nothing was changed.';
export const NEXT_RETRY = "Check the message above, then try again. Your CoyoteDB database was not changed.";
export const APP_STEP = 'Change your app to use this connection string, then start it again.';
export const LIVE_FOLLOWING = 'Every change on the old database reaches CoyoteDB within seconds.';
export const LIVE_COPYING = 'Copying the rows. Your app can keep using the old database.';
export const LIVE_STOPPED = 'The live copy is paused. Switching starts it again first.';
export const LIVE_PENDING = 'A switch stopped partway after the copy was checked. Switch again to finish it, or cancel.';

/** words.go NotMainLine. */
export function notMainLine(main: string): string {
  if (!main) return 'No computer is the main one right now. Wait until the Overview shows one, then try again.';
  return `Open the control panel on ${main}, the main computer, to do this. A live copy is started, followed and switched there, because only that computer may change the database's settings.`;
}

/** words.go LiveElsewhere. */
export function liveElsewhere(main: string): string {
  return `The live copy runs on ${main}, the main computer. Open the control panel on ${main} to follow it or switch.`;
}

// ---- page-only words ----

export const PAGE_TITLE = 'Move a database in';
export const PAGE_LEDE =
  'Bring a PostgreSQL database you already have (Supabase, Neon, Amazon RDS, another server, a laptop) into CoyoteDB. The old database is only read, never changed, and the copy is checked table by table before it is used.';
export const HOME_LINE = 'Have a database somewhere else? Move it in';
export const HOME_TEXT = 'Paste its connection string; CoyoteDB checks it, copies it and tells you what to change in your app.';
export const SOURCE_SAFE = 'The connection string goes only to CoyoteDB on this computer, for this move. It is not saved in the browser or in any log.';
export const CANCEL_TITLE = 'Stop the move?';
export const STOPPED_APP = 'My app is stopped (and its workers and scheduled jobs)';
export const LIVE_CANCEL_PENDING = 'A cancel stopped partway. Press Cancel again to finish removing the live copy.';
export const WITNESS_TEXT = 'This computer is a witness: it holds no data, so it cannot take a database in. Open the control panel on one of your data computers.';

/** Where to find the connection string, per provider (text only). */
export const PROVIDERS: { id: string; name: string; steps: string[] }[] = [
  {
    id: 'supabase',
    name: 'Supabase',
    steps: [
      'Open your project, then Project Settings → Database → Connection string.',
      'Pick "Direct connection" (port 5432), not the pooler on port 6543.',
      'Put your database password in place of [YOUR-PASSWORD].',
    ],
  },
  {
    id: 'neon',
    name: 'Neon',
    steps: ['On the project dashboard, open Connection Details.', 'Turn off "Pooled connection", then copy the string.'],
  },
  {
    id: 'rds',
    name: 'Amazon RDS',
    steps: [
      'In the RDS console, open the database: Connectivity & security shows the endpoint and port.',
      'Use the user name and password you set when you made it.',
      'Write it as postgresql://user:password@endpoint:5432/dbname?sslmode=require',
    ],
  },
  {
    id: 'plain',
    name: 'Your own server or laptop',
    steps: ['postgresql://user:password@host:5432/dbname', 'The computer must accept connections from this one (listen_addresses and pg_hba.conf).'],
  },
];

// ---- helpers ----

/**
 * Shows a connection string with its password hidden:
 * postgresql://user:••••@host:5432/db. Never returns the password, also
 * for key=value strings and odd input. "" when nothing was typed.
 */
/**
 * The source's database name, to suggest as the name of a new database
 * here (URL or key=value form); null when there is none or it is not a
 * plain name a person can type on a command line.
 */
export function sourceDatabase(s: string): string | null {
  const t = s.trim();
  let name: string;
  const uri = /^postgres(?:ql)?:\/\/(.*)$/i.exec(t);
  if (uri) {
    const rest = uri[1] ?? '';
    const q = rest.indexOf('?');
    const before = q >= 0 ? rest.slice(0, q) : rest;
    const afterHost = before.slice(before.lastIndexOf('@') + 1);
    const slash = afterHost.indexOf('/');
    if (slash < 0) return null;
    try {
      name = decodeURIComponent(afterHost.slice(slash + 1));
    } catch {
      return null;
    }
  } else {
    name = /(?:^|\s)dbname\s*=\s*(\S+)/i.exec(t)?.[1] ?? '';
  }
  return /^[a-z_][a-z0-9_-]{0,62}$/i.test(name) && name !== 'app' ? name : null;
}

/** The command line way to move a database in next to `app`, under its own name (the panel moves only into `app`). */
export function moveBesideCommand(source: string, inDocker: boolean, ref?: string | null): string {
  return coyoteCmd(`migrate --database ${sourceDatabase(source) ?? 'NEWNAME'}`, inDocker, ref, true);
}

export function maskSource(s: string): string {
  const t = s.trim();
  if (!t) return '';
  const uri = /^(postgres(?:ql)?:\/\/)(.*)$/i.exec(t);
  if (uri) {
    const scheme = uri[1] ?? '';
    const rest = uri[2] ?? '';
    // A pasted password may hold '@', '/' or ':' when it is not
    // percent-encoded: the host comes after the LAST '@' before the query.
    const q = rest.indexOf('?');
    const beforeQuery = q >= 0 ? rest.slice(0, q) : rest;
    const at = beforeQuery.lastIndexOf('@');
    let head = '';
    let tail = rest;
    if (at >= 0) {
      const auth = rest.slice(0, at);
      const i = auth.indexOf(':');
      head = (i >= 0 ? auth.slice(0, i) + ':••••' : auth) + '@';
      tail = rest.slice(at + 1);
    }
    tail = tail.replace(/([?&])password=[^&]*/gi, '$1password=••••');
    return scheme + head + tail;
  }
  // key=value form: hide the password's value (quoted or not).
  return t.replace(/(password\s*=\s*)('(?:\\.|[^'])*'|\S+)/gi, '$1••••');
}

/** Very rough first look so the button can say what is wrong before asking the agent. */
export function sourceShapeProblem(s: string): string {
  const t = s.trim();
  if (!t) return '';
  if (/^postgres(ql)?:\/\//i.test(t) || /\b(host|dbname|user)\s*=/.test(t)) return '';
  return 'That does not look like a connection string. It starts with postgresql:// (or postgres://).';
}

export function modeTitle(mode: 'once' | 'live'): string {
  return mode === 'live' ? MODE_LIVE_TITLE : MODE_ONCE_TITLE;
}

/** The "Recommended" tag goes on this mode, with this reason. */
export function recommendation(c: MigrateCheck): {
  mode: 'once' | 'live';
  why: string;
} {
  const mode = c.recommended === 'live' && c.live?.possible ? 'live' : 'once';
  return { mode, why: c.recommended_why ?? '' };
}

/** "3 of 12 tables · 10.0 MB of 50.0 MB" */
export function progressText(j: Pick<MigrateJob, 'tables_done' | 'tables_total' | 'bytes_done' | 'bytes_total'>): string {
  const parts: string[] = [];
  if (j.tables_total) parts.push(`${j.tables_done ?? 0} of ${j.tables_total} ${j.tables_total === 1 ? 'table' : 'tables'}`);
  if (j.bytes_total) parts.push(`${bytes(j.bytes_done ?? 0)} of ${bytes(j.bytes_total)}`);
  else if (j.bytes_done) parts.push(`${bytes(j.bytes_done)} so far`);
  return parts.join(' · ');
}

/** 0–100, or null when there is nothing to measure. */
export function progressPct(j: Pick<MigrateJob, 'tables_done' | 'tables_total' | 'bytes_done' | 'bytes_total'>): number | null {
  if (j.bytes_total) return Math.max(0, Math.min(100, Math.round(((j.bytes_done ?? 0) / j.bytes_total) * 100)));
  if (j.tables_total) return Math.max(0, Math.min(100, Math.round(((j.tables_done ?? 0) / j.tables_total) * 100)));
  return null;
}

export function phaseText(j: Pick<MigrateJob, 'phase' | 'phase_text'>): string {
  return j.phase_text || (j.phase ? PHASE_TEXT[j.phase] : '') || 'Working';
}

/** What to do after a failed job: the agent's `next`, else ours by code. */
export function nextStep(j: Pick<MigrateJob, 'kind' | 'error'>): string {
  if (j.error?.next) return j.error.next;
  switch (j.error?.code) {
    case 'main_changed':
      return NEXT_MAIN_CHANGED;
    case 'not_matched':
      return j.kind === 'cutover' ? NEXT_NOT_MATCHED_CUT : NEXT_NOT_MATCHED;
    case 'not_caught_up':
      return NEXT_NOT_CAUGHT_UP;
    default:
      return NEXT_RETRY;
  }
}

/** The live copy's state in a few words. */
export function liveHeadline(l: MigrateLive): string {
  switch (l.state) {
    case 'copying':
      return 'Copying the rows';
    case 'following':
      return 'In sync, ready to switch';
    case 'stopped':
      return 'Live copy paused';
    case 'cutover_pending':
      return 'A switch stopped partway';
    case 'cancel_pending':
      return 'A cancel stopped partway';
  }
  return 'Live copy';
}

export function liveMessage(l: MigrateLive): string {
  if (!l.here) return l.message || liveElsewhere(l.main_node);
  if (l.message) return l.message;
  switch (l.state) {
    case 'copying':
      return LIVE_COPYING;
    case 'stopped':
      return LIVE_STOPPED;
    case 'cutover_pending':
      return LIVE_PENDING;
    case 'cancel_pending':
      return LIVE_CANCEL_PENDING;
  }
  return LIVE_FOLLOWING;
}

/** "nothing: caught up" / "1.2 MB of changes" / "unknown". */
export function behindText(b: number | null | undefined): string {
  if (b == null) return 'unknown';
  if (b <= 0) return 'nothing: caught up';
  return `${bytes(b)} of changes`;
}

export function jobTitle(j: MigrateJob): string {
  const run = j.state === 'running';
  switch (j.kind) {
    case 'once':
      if (run && j.cancelling) return 'Stopping the move…';
      return run
        ? 'Moving your database in…'
        : j.state === 'done'
          ? 'Your database is in CoyoteDB'
          : j.state === 'cancelled'
            ? 'The move was stopped'
            : 'The move did not finish';
    case 'live':
      if (run && j.cancelling) return 'Stopping the live copy…';
      return run
        ? 'Starting the live copy…'
        : j.state === 'done'
          ? 'The live copy is running'
          : j.state === 'cancelled'
            ? 'The live copy was stopped'
            : 'The live copy did not start';
    case 'cutover':
      return run
        ? 'Switching to CoyoteDB…'
        : j.state === 'done'
          ? 'Your database is in CoyoteDB'
          : j.state === 'cancelled'
            ? 'The switch was stopped'
            : 'The switch did not finish';
    case 'cancel':
      return run ? 'Stopping and removing the live copy…' : j.state === 'done' ? 'The live copy was stopped and removed' : 'Stopping the live copy did not finish';
  }
  return 'Move';
}
