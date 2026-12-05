// Backup words and small helpers, shared by the setup step, the Backups
// page and the overview card. The command line says the same things
// (cmd/coyote/backup_words.go): keep the two in step.
import type { BackupDestinationRequest, BackupS3, BackupSchedule, BackupStatus } from '../api/types';
import { parseGoDuration } from './format';

export type BackupTone = 'ok' | 'pending' | 'attention' | 'off';

export interface BackupHeadline {
  tone: BackupTone;
  /** "Backups are on and working." */
  title: string;
  /** Short form for the overview card: "Healthy", "Needs attention". */
  short: string;
}

/** The one-line summary (same as `coyote backup`). */
export function backupHeadline(s: BackupStatus | undefined | null, now: Date = new Date()): BackupHeadline {
  if (!s || !s.enabled) return { tone: 'off', title: 'Backups are off.', short: 'Off' };
  if (s.problem) return { tone: 'attention', title: 'Backups need attention.', short: 'Needs attention' };
  if (!s.last_backup && s.running) return { tone: 'pending', title: 'Backups are on. The first full backup is running now.', short: 'First backup running' };
  if (!s.last_backup) {
    const when = s.next_backup_at ? ` ${whenText(s.next_backup_at, now)}` : ' soon';
    return { tone: 'pending', title: `Backups are on. The first full backup is taken${when}.`, short: 'First backup soon' };
  }
  return { tone: 'ok', title: 'Backups are on and working.', short: 'Healthy' };
}

/** Backups need a look (backupHeadline "attention"), in one sentence with its date in the page's style. */
export function backupIssue(b: BackupStatus, now: Date = new Date()): string {
  const failing = b.archive?.failing_since;
  if (b.gap && !b.gap.closed) return `changes have not been saved since ${stamp(b.gap.at, now)}.`;
  if (failing) return `saving changes has failed since ${stamp(failing, now)}.`;
  const t = (b.problem ?? '').replace(/^Backups:\s*/, '').trim();
  if (!t) return 'the last backup step did not work.';
  return t.charAt(0).toLowerCase() + t.slice(1) + (/[.!?]$/.test(t) ? '' : '.');
}

/** What to do when backups need a look, for the kind of place they go. */
export function backupNextStep(b: BackupStatus): string {
  return b.destination?.kind === 's3'
    ? 'Check that this computer can reach the cloud storage and that its keys still work, or choose another place below.'
    : 'Check that the drive with the backup folder is plugged in and has free space, or choose another place below.';
}

/** What "off" costs, in one line (setup step, page, overview). */
export const OFF_CONSEQUENCE = 'Nothing is saved, so a deleted table or a bad change cannot be undone.';

export const SAME_DISK =
  'This folder is on the same disk as the database. It protects you from mistakes, like a deleted table, but not from this disk failing. Use another disk, a USB drive or a network drive if you can.';

export const ENCRYPTION_TEXT =
  'Cloud backups are always encrypted on this computer before they are sent, with a key only your cluster has. The storage company sees only scrambled data.';

export const KEY_WARNING =
  'Save this key somewhere that is not one of these computers: a password manager, or on paper. If every computer is lost and nobody has the key, nobody can read the backups, not even us.';

/** "at 14:05 today", "tomorrow at 03:00", "on Mon 17 Nov at 03:00". */
export function whenText(t: string | Date, now: Date = new Date()): string {
  const d = typeof t === 'string' ? new Date(t) : t;
  const hm = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const dd = Math.round((day(d) - day(now)) / 86_400_000);
  if (dd === 0) return `at ${hm} today`;
  if (dd === 1) return `tomorrow at ${hm}`;
  if (dd === -1) return `yesterday at ${hm}`;
  return `on ${d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })} at ${hm}`;
}

/** "today 14:05", "yesterday 03:00", "Mon 17 Nov 03:00": a cell or an end of a range. */
export function stamp(t: string | Date, now: Date = new Date()): string {
  const d = typeof t === 'string' ? new Date(t) : t;
  const hm = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const dd = Math.round((day(d) - day(now)) / 86_400_000);
  if (dd === 0) return `today ${hm}`;
  if (dd === -1) return `yesterday ${hm}`;
  if (dd === 1) return `tomorrow ${hm}`;
  return `${d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })} ${hm}`;
}

/** "1 minute", "day", "7 days", "12 hours" from a Go duration ("" when unknown). */
export function durWords(goDur: string, unitOnly = false): string {
  const ms = parseGoDuration(goDur);
  if (!Number.isFinite(ms)) return goDur;
  const day = 86_400_000;
  if (ms >= day && ms % day === 0) {
    const n = ms / day;
    if (n === 1) return unitOnly ? 'day' : '1 day';
    if (n === 7 && unitOnly) return 'week';
    return `${n} days`;
  }
  if (ms >= 3_600_000 && ms % 3_600_000 === 0) {
    const n = ms / 3_600_000;
    return n === 1 ? (unitOnly ? 'hour' : '1 hour') : `${n} hours`;
  }
  if (ms >= 60_000 && ms % 60_000 === 0) {
    const n = ms / 60_000;
    return n === 1 ? '1 minute' : `${n} minutes`;
  }
  const s = Math.round(ms / 1000);
  return s === 1 ? '1 second' : `${s} seconds`;
}

/** Days in a Go duration (0 when under a day). */
export function days(goDur: string): number {
  const ms = parseGoDuration(goDur);
  return Number.isFinite(ms) ? Math.floor(ms / 86_400_000) : 0;
}

/** Whole days between full copies (a daily or weekly schedule). */
function wholeDays(s: BackupSchedule): boolean {
  const ms = parseGoDuration(s.every);
  return Number.isFinite(ms) && ms > 0 && ms % 86_400_000 === 0;
}

/**
 * The schedule's time (`at`) in the browser's own time, as "21:00" (in the
 * browser's format), or null when it cannot be known.
 *
 * `at` is HH:MM on the clock of the computer that takes the backup, and the
 * API sends no time zone; in Docker that clock is the container's, which
 * is often not the person's. But once a full backup exists, the agent's
 * next_backup_at of a whole-day schedule is a scheduled slot: `at` on that
 * clock, at whole minutes, as a UTC instant (internal/agent/backup_api.go,
 * backup.Schedule.NextSlot). Before the first one it is the start plus 10
 * minutes instead, so that case, a time in the past, and anything not on a
 * whole minute or off by a time-zone step (15 minutes) give null.
 */
export function scheduleAtLocal(sc: BackupSchedule, st: Pick<BackupStatus, 'next_backup_at' | 'last_backup'>, now: Date = new Date()): string | null {
  return slotOf(sc, st, now)?.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }) ?? null;
}

/** Minutes to add to the backing-up computer's clock to get the browser's (0 to 1439), or null when unknown (see scheduleAtLocal). */
export function clockShift(sc: BackupSchedule, st: Pick<BackupStatus, 'next_backup_at' | 'last_backup'>, now: Date = new Date()): number | null {
  const t = slotOf(sc, st, now);
  const at = minutesOf(sc.at);
  if (!t || at == null) return null;
  return (((t.getHours() * 60 + t.getMinutes() - at) % 1440) + 1440) % 1440;
}

/** "03:00" shifted by `shift` minutes, as "HH:MM" (24-hour, like an <input type=time>). */
export function shiftClock(at: string, shift: number): string {
  const m = minutesOf(at);
  if (m == null) return at;
  const v = (((m + shift) % 1440) + 1440) % 1440;
  return `${String(Math.floor(v / 60)).padStart(2, '0')}:${String(v % 60).padStart(2, '0')}`;
}

/** "03:00" (24-hour, as the API and <input type=time> keep it) in the browser's own format, for example "03:00 AM". */
export function clockText(at: string): string {
  const m = minutesOf(at);
  if (m == null) return at;
  return new Date(2000, 0, 1, Math.floor(m / 60), m % 60).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}

function minutesOf(at: string): number | null {
  const m = /^(\d{1,2}):(\d{2})$/.exec(at);
  return m ? Number(m[1]) * 60 + Number(m[2]) : null;
}

/** next_backup_at when it is a scheduled slot of a whole-day schedule (see scheduleAtLocal). */
function slotOf(sc: BackupSchedule, st: Pick<BackupStatus, 'next_backup_at' | 'last_backup'>, now: Date): Date | null {
  const at = minutesOf(sc.at);
  if (at == null || !wholeDays(sc) || !st.next_backup_at || !st.last_backup) return null;
  const t = new Date(st.next_backup_at);
  if (!Number.isFinite(t.getTime()) || t.getTime() <= now.getTime()) return null;
  if (t.getUTCSeconds() !== 0 || t.getUTCMilliseconds() !== 0) return null;
  const utcMin = t.getUTCHours() * 60 + t.getUTCMinutes();
  return (((utcMin - at) % 15) + 15) % 15 === 0 ? t : null;
}

/**
 * "Every change is saved within 1 minute. A full copy is taken every day at 03:00 and kept 7 days."
 * `localAt` (scheduleAtLocal) is the time in the browser's own time; without it the time is said to be the backing-up computer's clock.
 */
export function scheduleSentence(s: BackupSchedule, localAt?: string | null, inContainer = false): string {
  const every = durWords(s.every, true);
  const at = !wholeDays(s) || !s.at ? '' : localAt ? ` at ${localAt}`: ` at ${clockText(s.at)} on ${inContainer ? 'the container’s clock' : 'that computer’s clock'}`;
  return `Every change is saved within ${durWords(s.archive_timeout)}. A full copy is taken every ${every}${at} and kept ${durWords(s.keep)}.`;
}

/** Choices offered for "a full copy every …". */
export const EVERY_CHOICES: { value: string; label: string }[] = [
  { value: '6h', label: 'Every 6 hours' },
  { value: '12h', label: 'Every 12 hours' },
  { value: '24h', label: 'Every day' },
  { value: '168h', label: 'Every week' },
];

/** Choices offered for "keep …". */
export const KEEP_CHOICES: { value: string; label: string }[] = [
  { value: '3d', label: '3 days' },
  { value: '7d', label: '7 days' },
  { value: '14d', label: '14 days' },
  { value: '30d', label: '30 days' },
  { value: '90d', label: '90 days' },
];

/** The choice value that matches a Go duration ("24h0m0s" → "24h"), or "" for a custom one. */
export function matchChoice(goDur: string, choices: { value: string }[]): string {
  const ms = parseGoDuration(goDur);
  for (const c of choices) {
    const v = c.value.endsWith('d') ? Number(c.value.slice(0, -1)) * 86_400_000 : parseGoDuration(c.value);
    if (v === ms) return c.value;
  }
  return '';
}

// ---- where backups go: the editor's model ----

export type DestChoice = 'default' | 'folder' | 's3' | 'off';
export type Provider = 'b2' | 's3' | 'r2' | 'other';

export interface DestDraft {
  choice: DestChoice;
  folder: string;
  encrypt: boolean;
  provider: Provider;
  endpoint: string;
  region: string;
  bucket: string;
  prefix: string;
  accessKey: string;
  secretKey: string;
}

export const EMPTY_DRAFT: DestDraft = {
  choice: 'default',
  folder: '',
  encrypt: false,
  provider: 'b2',
  endpoint: '',
  region: '',
  bucket: '',
  prefix: 'coyote',
  accessKey: '',
  secretKey: '',
};

export const PROVIDERS: Record<Provider, { name: string; endpoint: string; endpointHint: string; region: string; regionHint: string; keyHint: string }> = {
  b2: {
    name: 'Backblaze B2',
    endpoint: 'https://s3.us-west-004.backblazeb2.com',
    endpointHint: 'Shown on the bucket’s page as “Endpoint”. Add https:// in front.',
    region: '',
    regionHint: 'Leave empty: it is read from the address.',
    keyHint: 'Make an application key for this bucket only (App Keys → Add a New Application Key, read and write).',
  },
  s3: {
    name: 'Amazon S3',
    endpoint: 'https://s3.us-east-1.amazonaws.com',
    endpointHint: 'https://s3.REGION.amazonaws.com, with your bucket’s region.',
    region: 'us-east-1',
    regionHint: 'The bucket’s region, like eu-central-1.',
    keyHint: 'Make an IAM user whose policy allows only this bucket: list, read, write and delete.',
  },
  r2: {
    name: 'Cloudflare R2',
    endpoint: 'https://ACCOUNT-ID.r2.cloudflarestorage.com',
    endpointHint: 'Put your account ID in place of ACCOUNT-ID (R2 → Overview).',
    region: 'auto',
    regionHint: 'R2 uses “auto”.',
    keyHint: 'Make an R2 API token with “Object Read & Write” for this bucket.',
  },
  other: {
    name: 'Other S3-compatible',
    endpoint: 'https://',
    endpointHint: 'The storage’s S3 address, for example a MinIO server or Wasabi.',
    region: '',
    regionHint: 'Only if your storage asks for one.',
    keyHint: 'An access key that may list, read, write and delete in this bucket.',
  },
};

/** Guess the provider from a saved endpoint. */
export function providerOf(endpoint: string): Provider {
  if (/backblazeb2\.com/i.test(endpoint)) return 'b2';
  if (/amazonaws\.com/i.test(endpoint)) return 's3';
  if (/r2\.cloudflarestorage\.com/i.test(endpoint)) return 'r2';
  return 'other';
}

/** The request for a draft (null for "off"). `default` is a folder next to the data folder. */
export function draftRequest(d: DestDraft): BackupDestinationRequest | null {
  switch (d.choice) {
    case 'off':
      return null;
    case 'default':
      return { kind: 'folder', folder: '', encrypt: false };
    case 'folder':
      return { kind: 'folder', folder: d.folder.trim(), encrypt: d.encrypt };
    case 's3': {
      const s3: BackupS3 = {
        endpoint: d.endpoint.trim().replace(/\/+$/, ''),
        bucket: d.bucket.trim(),
        prefix: d.prefix.trim().replace(/^\/+|\/+$/g, ''),
        region: d.region.trim(),
        access_key: d.accessKey.trim(),
        secret_key: d.secretKey.trim(),
      };
      return { kind: 's3', s3 };
    }
  }
}

/** A key that changes whenever the request would (a check result belongs to one key). */
export function draftKey(d: DestDraft): string {
  return JSON.stringify([d.choice, draftRequest(d)]);
}

/** What the person typed in the S3 fields that looks wrong, before asking the agent. */
export function s3FieldProblem(d: DestDraft): string {
  const e = d.endpoint.trim();
  if (!e || e === 'https://') return 'Fill in the storage address.';
  if (!/^https?:\/\/[^/\s]+/i.test(e)) return 'The storage address starts with https://.';
  if (/ACCOUNT-ID/.test(e)) return 'Put your Cloudflare account ID in the address.';
  if (!d.bucket.trim()) return 'Fill in the bucket name.';
  if (!d.accessKey.trim()) return 'Fill in the access key ID.';
  if (!d.secretKey.trim()) return 'Fill in the secret key.';
  return '';
}

/** "/Users/sam/coyote/node-a-backups" → a short label for the card. */
export function whereShort(kind: string, label: string): string {
  if (kind === 's3') return label.replace(/\s*\(https?:\/\/[^)]*\)$/, '');
  return label;
}
