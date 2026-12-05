// Product wording that is not health: activity lines, setup steps, names.
import type { ActivityEvent, Role, Step, StepId } from '../api/types';
import { bytes } from './format';

/** Kinds whose sentence names a computer; without one, the agent's own sentence is used (B4). */
const NAMED = new Set<ActivityEvent['kind']>([
  'cluster_created', 'member_joined', 'member_left', 'member_removed', 'member_renamed', 'node_unreachable', 'node_back', 'switch_started', 'switch_failed',
  'main_changed', 'forced_promote', 'one_copy_started', 'copy_started', 'copy_finished', 'needs_reclone', 'agent_started',
]);

export function eventText(e: ActivityEvent): string {
  const n = e.node ?? '';
  if (!n && NAMED.has(e.kind)) return e.message.replace(/\.$/, '');
  switch (e.kind) {
    case 'cluster_created':
      return `${n} started a new database`;
    case 'member_joined':
      return e.role === 'witness' ? `${n} joined as a witness` : `${n} joined and is copying the data`;
    case 'member_left':
      return `${n} left the database`;
    case 'member_removed':
      return `${n} was removed from the database`;
    case 'member_renamed':
      return e.from ? `${e.from} is now called ${n}` : `A computer is now called ${n}`;
    case 'node_unreachable':
      return `${n} stopped responding`;
    case 'node_back':
      return `${n} is responding again`;
    case 'switch_started':
      return e.from ? `Switch-over started: ${e.from} → ${n}` : `Switch-over to ${n} started`;
    case 'switch_failed':
      return `Switch-over to ${n} did not happen; nothing changed`;
    case 'main_changed': {
      const why =
        e.reason === 'planned' ? ' (planned switch-over)' : e.reason === 'automatic' ? (e.from ? ` (${e.from} stopped responding)` : ' (took over by itself)') : e.reason === 'forced' ? ' (forced by you)' : '';
      return `${n} became the main computer${why}`;
    }
    case 'forced_promote':
      return `${n} was made the main computer by hand`;
    case 'one_copy_started':
      return `Running on one copy: data is only on ${n}`;
    case 'one_copy_ended':
      return n ? `Back to more than one copy: ${n} caught up` : 'Back to more than one copy: writes are saved on more than one computer again';
    case 'writes_blocked':
      return `Writes are waiting for a copy`;
    case 'writes_resumed':
      return `Writes are flowing again`;
    case 'copy_started':
      return `${n} started copying the data`;
    case 'copy_finished':
      return `${n} finished copying and is following live`;
    case 'needs_reclone':
      return `${n} was away too long and will copy the data again`;
    case 'invite_created':
      return e.role === 'witness' ? 'An invite code for a witness was made' : 'An invite code was made';
    case 'invite_cancelled':
      return 'An invite code was cancelled';
    case 'settings_changed':
      return 'Settings were changed';
    case 'agent_started':
      return `CoyoteDB started on ${n}`;
  }
  return e.message;
}

const STEP_LABEL: Record<StepId, string> = {
  contact: 'Contacting your other computers',
  download: 'Downloading PostgreSQL',
  verify: 'Checking the download',
  prepare: 'Preparing the database',
  start: 'Starting',
  copy: 'Copying the data',
  follow: 'Following live',
};

/** inImage: PostgreSQL is part of the container image, nothing is downloaded (D68). */
export function stepLabel(s: Step, role: Role, inImage = false): string {
  if (inImage && s.id === 'download') return 'PostgreSQL 18';
  if (inImage && s.id === 'verify') return 'Checking the program files';
  if (s.id === 'start' && role === 'witness') return 'Joining as a witness';
  if (s.id === 'start') return 'Starting the database';
  return STEP_LABEL[s.id] ?? s.id;
}

export function stepDetail(s: Step, inImage = false): string {
  if (s.state === 'skipped') return s.id === 'download' ? (inImage ? 'Part of the image, nothing to download' : 'Already on this computer') : 'Not needed';
  if (s.detail) return s.detail;
  if (s.state === 'active' && s.bytes_total) {
    const pct = s.percent ?? Math.floor(((s.bytes_done ?? 0) / s.bytes_total) * 100);
    return `${pct}% · ${bytes(s.bytes_done ?? 0)} of ${bytes(s.bytes_total)}`;
  }
  if (s.state === 'active' && s.percent != null) return `${s.percent}%`;
  if (s.state === 'done' && s.bytes_total && s.id === 'download') return bytes(s.bytes_total);
  return '';
}

/** Same rule as pg.ValidName: 1–48 of a-z, 0-9 and inner '-'. */
export function nameProblem(s: string): string | null {
  if (s === '') return 'Give this computer a name.';
  if (s.length > 48) return 'Use at most 48 characters.';
  if (/[A-Z]/.test(s)) return 'Use lowercase letters.';
  if (!/^[a-z0-9-]+$/.test(s)) return 'Use only letters a–z, digits and dashes.';
  if (s.startsWith('-') || s.endsWith('-')) return 'Start and end with a letter or digit.';
  return null;
}

/**
 * The name the setup page starts with. In a container the agent suggests
 * its host name, which Docker sets to the container's ID (12 hex digits)
 * unless the container was started with --hostname: then the field starts
 * empty, for a name the person will recognise.
 */
export function startName(suggested: string, inContainer: boolean): string {
  if (inContainer && isContainerId(suggested)) return '';
  return suggested || 'node';
}

/** Docker's default host name for a container: the first 12 hex digits of its ID. */
export function isContainerId(s: string): boolean {
  return /^[0-9a-f]{12}$/.test(s);
}

/** Turn anything typed into a valid name, as pg.SanitizeName does. */
export function sanitizeName(s: string): string {
  const out = s
    .toLowerCase()
    .split('.')[0]!
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48)
    .replace(/-+$/, '');
  return out || 'node';
}

export const ROLE_WORD: Record<'main' | 'copy' | 'witness', string> = { main: 'Main computer', copy: 'Copy', witness: 'Witness' };

/** Plain explanation of a word, shown on first use. */
export const GLOSSARY = {
  main: 'The main computer is the one that takes the writes right now. Any data computer can become it.',
  copy: 'A copy is a computer that follows the main computer live, so it can take over.',
  witness: 'A witness holds no data; it only helps the others agree, so a copy can take over by itself.',
  invite: 'An invite code lets one more computer join. It works once and expires.',
  switch: 'A switch-over moves the main role to another computer.',
} as const;

/** A blip shorter than this (stopped and back, waiting and flowing) is left out of Activity. */
export const BLIP_MS = 10_000;

/**
 * Activity without blips: a computer that stopped responding and was back
 * within BLIP_MS, and writes that waited for less than that (a joining copy
 * reconnecting, for example). Order is kept.
 */
export function withoutBlips(events: ActivityEvent[]): ActivityEvent[] {
  const pairs: [string, string, (e: ActivityEvent) => string][] = [
    ['node_unreachable', 'node_back', (e) => e.node ?? ''],
    ['writes_blocked', 'writes_resumed', () => ''],
  ];
  const hide = new Set<string>();
  const byTime = [...events].sort((a, b) => Date.parse(a.at) - Date.parse(b.at) || (a.id < b.id ? -1 : 1));
  for (const [down, up, key] of pairs) {
    const open = new Map<string, ActivityEvent>();
    for (const e of byTime) {
      if (e.kind === down) open.set(key(e), e);
      else if (e.kind === up) {
        const d = open.get(key(e));
        open.delete(key(e));
        if (d && Date.parse(e.at) - Date.parse(d.at) < BLIP_MS) {
          hide.add(d.id);
          hide.add(e.id);
        }
      }
    }
  }
  return events.filter((e) => !hide.has(e.id));
}
