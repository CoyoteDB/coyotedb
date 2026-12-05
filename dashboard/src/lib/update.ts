// Updating CoyoteDB (GET /v1/update, §15a). In Docker one line, the same on
// every computer, is pasted once per computer in a safe order: the copies
// (data computers that are not the main computer) first, then the
// witnesses, the main computer last. On the main computer the line refuses
// while another computer still runs the older version; once all are updated
// it switches the main computer over to an updated copy by itself, then
// updates. The panel never asks the internet which version is newest: the
// person types it, or it is the highest one a computer already runs.
//
// A computer on a release before 0.3.3 reports no version
// (`nodes[].agent_version` absent): "an earlier version".
import type { MemberView, Status, UpdateInfo } from '../api/types';

export type UpdateRole = 'copy' | 'witness' | 'main';

export interface UpdateRow {
  id: string;
  name: string;
  role: UpdateRole;
  /** This computer (the one whose control panel this is). */
  this: boolean;
  reachable: boolean;
  /** The version it reports; '' when it reports none (an earlier release) or does not answer. */
  version: string;
  /** "0.3.3", "an earlier version" or "not answering". */
  versionText: string;
  /** Runs the target version. */
  done: boolean;
  /** The next computer to update. */
  next: boolean;
}

/** Why the line would refuse right now: the person waits. */
export interface UpdateWait {
  kind: 'not_answering' | 'not_following' | 'switching';
  /** The computer it is about ('' for a switch-over). */
  name: string;
}

export interface UpdatePlan {
  /** The version being updated to; '' when none is known yet. */
  target: string;
  /** Every computer in the order to update. */
  rows: UpdateRow[];
  next: UpdateRow | null;
  /** Every computer runs the target. */
  allDone: boolean;
  wait: UpdateWait | null;
  /**
   * The main computer is next, reports no version and every other computer
   * is on the target: it cannot see what the others run, so its line needs
   * `--yes` (the person's word that the others are updated).
   */
  confirmYes: boolean;
  /** One data computer holds the database alone: it is down while that computer restarts. */
  alone: boolean;
  /** The main computer already runs the target while a copy does not (updated out of order). */
  wrongOrder: { main: string; copy: string } | null;
  /** There are copies, so the main computer's line first switches over to one of them. */
  hasCopies: boolean;
}

// ---- versions ----

const VERSION_RE = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z][0-9A-Za-z.-]*))?$/;

interface Parsed {
  nums: [number, number, number];
  pre: string[];
}

function parse(v: string): Parsed | null {
  const m = VERSION_RE.exec(v);
  if (!m) return null;
  return { nums: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] ? m[4].split('.') : [] };
}

/** True for a version the line's image tag can be: 0.3.3, 0.3.3-test. */
export function isVersion(v: string): boolean {
  return parse(v) !== null;
}

/**
 * What the person typed, as a version: spaces and a leading "v" (as in a
 * release's tag, v0.3.3) taken off. null when it is not a version.
 */
export function cleanVersion(input: string): string | null {
  const v = input.trim().replace(/^v(?=\d)/i, '');
  return isVersion(v) ? v : null;
}

function comparePre(a: string[], b: string[]): number {
  // A release is newer than any of its pre-releases (0.3.3 > 0.3.3-test).
  if (a.length === 0 || b.length === 0) return b.length - a.length;
  for (let i = 0; i < Math.min(a.length, b.length); i++) {
    const x = a[i]!;
    const y = b[i]!;
    const xn = /^\d+$/.test(x);
    const yn = /^\d+$/.test(y);
    if (xn && yn) {
      const d = Number(x) - Number(y);
      if (d !== 0) return Math.sign(d);
    } else if (xn !== yn) return xn ? -1 : 1;
    else if (x !== y) return x < y ? -1 : 1;
  }
  return Math.sign(a.length - b.length);
}

/**
 * Orders two versions: negative when a is older. '' (a computer that
 * reports none: an earlier release) is older than every version; a text
 * that is not a version (a developer build's "dev") sits between.
 */
export function compareVersions(a: string, b: string): number {
  const rank = (v: string) => (v === '' ? 0 : parse(v) ? 2 : 1);
  const ra = rank(a);
  const rb = rank(b);
  if (ra !== rb) return Math.sign(ra - rb);
  if (ra === 0) return 0;
  if (ra === 1) return a === b ? 0 : a < b ? -1 : 1;
  const pa = parse(a)!;
  const pb = parse(b)!;
  for (let i = 0; i < 3; i++) {
    const d = pa.nums[i]! - pb.nums[i]!;
    if (d !== 0) return Math.sign(d);
  }
  return comparePre(pa.pre, pb.pre);
}

/** What a member runs, in words. */
export function versionText(m: Pick<MemberView, 'reachable' | 'agent_version'>): string {
  if (!m.reachable) return 'not answering';
  return m.agent_version || 'an earlier version';
}

// ---- which version ----

/** The versions the answering computers run; '' stands for "an earlier version". */
function answeringVersions(status: Status): string[] {
  return status.nodes.filter((n) => n.reachable).map((n) => n.agent_version ?? '');
}

/**
 * The answering computers do not all run the same version (an earlier
 * version, which reports none, counts as one value of its own): an update
 * is not finished. The Overview's notice.
 */
export function versionsDiffer(status: Status): boolean {
  return new Set(answeringVersions(status)).size > 1;
}

/**
 * The version an unfinished update goes to, without asking anyone: the
 * highest version a computer already runs, when the computers run different
 * ones. null when they all run the same, or none reports one.
 */
export function inferTarget(status: Status): { version: string; from: string } | null {
  if (!versionsDiffer(status)) return null;
  let best: MemberView | null = null;
  for (const n of status.nodes) {
    if (!n.reachable || !n.agent_version || !isVersion(n.agent_version)) continue;
    if (!best || compareVersions(n.agent_version, best.agent_version!) > 0) best = n;
  }
  return best ? { version: best.agent_version!, from: best.name } : null;
}

/** The one version every computer runs, when all answer and report the same one; else null. */
export function commonVersion(status: Status): string | null {
  if (status.nodes.length === 0 || status.nodes.some((n) => !n.reachable)) return null;
  const v = new Set(status.nodes.map((n) => n.agent_version ?? ''));
  const only = [...v][0];
  return v.size === 1 && only ? only : null;
}

/** A computer already runs a newer version than the one typed: its name and version. */
export function newerThan(status: Status, target: string): { name: string; version: string } | null {
  for (const n of status.nodes) {
    if (n.reachable && n.agent_version && isVersion(n.agent_version) && compareVersions(n.agent_version, target) > 0) return { name: n.name, version: n.agent_version };
  }
  return null;
}

// ---- the order ----

const byName = (a: MemberView, b: MemberView) => a.name.localeCompare(b.name);

/** The update order: copies (by name), witnesses (by name), the main computer last. */
export function updateOrder(status: Status): { member: MemberView; role: UpdateRole }[] {
  const copies = status.nodes.filter((n) => n.role === 'data' && !n.primary).sort(byName);
  const witnesses = status.nodes.filter((n) => n.role === 'witness').sort(byName);
  const main = status.nodes.filter((n) => n.role === 'data' && n.primary);
  return [
    ...copies.map((member) => ({ member, role: 'copy' as const })),
    ...witnesses.map((member) => ({ member, role: 'witness' as const })),
    ...main.map((member) => ({ member, role: 'main' as const })),
  ];
}

/** Where the update stands for the target version ('' when none is known yet). */
export function planUpdate(status: Status, target: string): UpdatePlan {
  const order = updateOrder(status);
  const rows: UpdateRow[] = order.map(({ member: m, role }) => ({
    id: m.id,
    name: m.name,
    role,
    this: m.this,
    reachable: m.reachable,
    version: m.reachable ? (m.agent_version ?? '') : '',
    versionText: versionText(m),
    done: !!target && m.reachable && !!m.agent_version && compareVersions(m.agent_version, target) >= 0,
    next: false,
  }));
  const next = target ? (rows.find((r) => !r.done) ?? null) : null;
  if (next) next.next = true;
  const main = rows.find((r) => r.role === 'main') ?? null;
  const copies = rows.filter((r) => r.role === 'copy');

  let wait: UpdateWait | null = null;
  if (status.health.switching) wait = { kind: 'switching', name: '' };
  else {
    const gone = rows.find((r) => !r.reachable);
    if (gone) wait = { kind: 'not_answering', name: gone.name };
    else if (main) {
      const lagging = status.nodes
        .filter((n) => n.role === 'data' && !n.primary && !(n.replication ?? '').startsWith('streaming'))
        .sort(byName)[0];
      if (lagging) wait = { kind: 'not_following', name: lagging.name };
    }
  }

  const others = rows.filter((r) => r.role !== 'main');
  const confirmYes = !!next && next.role === 'main' && next.reachable && next.version === '' && others.every((r) => r.done);
  const firstCopyLeft = copies.find((r) => !r.done);
  return {
    target,
    rows,
    next,
    allDone: !!target && rows.length > 0 && rows.every((r) => r.done),
    wait: next ? wait : null,
    confirmYes,
    alone: status.nodes.filter((n) => n.role === 'data').length === 1,
    wrongOrder: main?.done && firstCopyLeft ? { main: main.name, copy: firstCopyLeft.name } : null,
    hasCopies: copies.length > 0,
  };
}

/** The line to paste, with the version in it (and `--yes` when the main computer needs it). */
export function updateLine(info: UpdateInfo, target: string, yes: boolean): string {
  const line = info.placeholder ? info.line.split(info.placeholder).join(target) : info.line;
  return yes ? `${line} --yes` : line;
}
