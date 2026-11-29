import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import type { MigrateCheck, MigrateJob, MigrateLive } from '../../src/api/types';
import {
  behindText,
  jobTitle,
  LIVE_FOLLOWING,
  liveElsewhere,
  liveMessage,
  maskSource,
  NEXT_MAIN_CHANGED,
  NEXT_NOT_CAUGHT_UP,
  NEXT_NOT_MATCHED,
  NEXT_NOT_MATCHED_CUT,
  NEXT_RETRY,
  nextStep,
  notMainLine,
  PHASE_TEXT,
  phaseText,
  progressPct,
  progressText,
  recommendation,
  sourceShapeProblem,
} from '../../src/lib/migrate';

const SECRET = 'Example:p@ss/w?rd';

describe('maskSource', () => {
  const cases: [string, string][] = [
    ['postgresql://postgres:hunter2@db.example.com:5432/shop', 'postgresql://postgres:••••@db.example.com:5432/shop'],
    ['postgres://u:pw@h/d?sslmode=require', 'postgres://u:••••@h/d?sslmode=require'],
    ['postgresql://u@h:5432/d', 'postgresql://u@h:5432/d'],
    ['postgresql://h:5432/d', 'postgresql://h:5432/d'],
    ['postgresql://u:a@b@h:5432/d', 'postgresql://u:••••@h:5432/d'],
    ['postgresql://u@h/d?password=abc&sslmode=require', 'postgresql://u@h/d?password=••••&sslmode=require'],
    ["host=h dbname=d user=u password='x y'", 'host=h dbname=d user=u password=••••'],
    ['host=h password=abc dbname=d', 'host=h password=•••• dbname=d'],
    ['   ', ''],
  ];
  for (const [inp, want] of cases) it(inp || '(blank)', () => expect(maskSource(inp)).toBe(want));

  it('never contains the password, whatever its characters', () => {
    const enc = encodeURIComponent(SECRET);
    for (const s of [
      `postgresql://postgres:${SECRET}@db.example.com:5432/shop`,
      `postgresql://postgres:${enc}@db.example.com:5432/shop?sslmode=require`,
      `postgres://postgres:${SECRET}@[::1]:5432/shop`,
      `host=db.example.com password='${SECRET}' dbname=shop`,
      `host=db.example.com password=${enc} dbname=shop`,
      `postgresql://db.example.com/shop?user=u&password=${enc}`,
    ]) {
      const m = maskSource(s);
      expect(m).not.toContain(SECRET);
      expect(m).not.toContain(enc);
      expect(m).not.toContain('p@ss');
    }
  });
});

describe('sourceShapeProblem', () => {
  it('accepts both libpq forms and blank', () => {
    expect(sourceShapeProblem('postgresql://u:p@h/d')).toBe('');
    expect(sourceShapeProblem('host=h dbname=d')).toBe('');
    expect(sourceShapeProblem('')).toBe('');
  });
  it('explains anything else', () => expect(sourceShapeProblem('mysql://u@h/d')).toMatch(/postgresql:\/\//));
});

describe('recommendation', () => {
  const base = { ok: true, live: { possible: true, here: true, main_node: 'node-a', blockers: [] } } as MigrateCheck;
  it('follows the agent', () => {
    expect(recommendation({ ...base, recommended: 'live', recommended_why: 'big' })).toEqual({ mode: 'live', why: 'big' });
    expect(recommendation({ ...base, recommended: 'once', recommended_why: 'small' })).toEqual({ mode: 'once', why: 'small' });
  });
  it('never recommends a live copy that is not possible', () => {
    expect(recommendation({ ...base, live: { ...base.live!, possible: false }, recommended: 'live' }).mode).toBe('once');
  });
});

describe('progress', () => {
  it('uses bytes when known, else tables', () => {
    expect(progressPct({ bytes_done: 25, bytes_total: 100, tables_done: 9, tables_total: 10 })).toBe(25);
    expect(progressPct({ tables_done: 3, tables_total: 12 })).toBe(25);
    expect(progressPct({})).toBeNull();
    expect(progressPct({ bytes_done: 500, bytes_total: 100 })).toBe(100);
  });
  it('says it in words', () => {
    expect(progressText({ tables_done: 3, tables_total: 12, bytes_done: 10 * 1024 ** 2, bytes_total: 50 * 1024 ** 2 })).toBe('3 of 12 tables · 10.0 MB of 50.0 MB');
    expect(progressText({ tables_done: 0, tables_total: 1 })).toBe('0 of 1 table');
    expect(progressText({ bytes_done: 2048 })).toBe('2.0 KB so far');
  });
  it('names the phase with the CLI words', () => {
    expect(phaseText({ phase: 'copy_in' })).toBe(PHASE_TEXT.copy_in);
    expect(phaseText({ phase: 'copy_in', phase_text: 'From Go' })).toBe('From Go');
    expect(phaseText({})).toBe('Working');
  });
});

describe('nextStep', () => {
  const j = (kind: MigrateJob['kind'], code: string, next?: string) => ({ kind, error: { code, message: 'x', ...(next ? { next } : {}) } });
  it('prefers the agent', () => expect(nextStep(j('once', 'main_changed', 'Do this.'))).toBe('Do this.'));
  it('maps the codes', () => {
    expect(nextStep(j('once', 'main_changed'))).toBe(NEXT_MAIN_CHANGED);
    expect(nextStep(j('once', 'not_matched'))).toBe(NEXT_NOT_MATCHED);
    expect(nextStep(j('cutover', 'not_matched'))).toBe(NEXT_NOT_MATCHED_CUT);
    expect(nextStep(j('cutover', 'not_caught_up'))).toBe(NEXT_NOT_CAUGHT_UP);
    expect(nextStep(j('once', 'source_auth_failed'))).toBe(NEXT_RETRY);
  });
});

describe('live words', () => {
  const l: MigrateLive = { database: 'app', state: 'following', here: true, main_node: 'node-a' };
  it('says where it runs', () => {
    expect(liveMessage({ ...l, here: false })).toBe(liveElsewhere('node-a'));
    expect(liveMessage(l)).toBe(LIVE_FOLLOWING);
    expect(notMainLine('node-a')).toContain('Open the control panel on node-a, the main computer');
    expect(notMainLine('')).toMatch(/No computer is the main one/);
  });
  it('behind', () => {
    expect(behindText(0)).toBe('nothing: caught up');
    expect(behindText(null)).toBe('unknown');
    expect(behindText(2048)).toBe('2.0 KB of changes');
  });
  it('titles every job state', () => {
    for (const kind of ['once', 'live', 'cutover', 'cancel'] as const)
      for (const state of ['running', 'done', 'failed', 'cancelled'] as const) expect(jobTitle({ kind, state } as MigrateJob)).not.toBe('');
  });
});

// The Go side reads this file too (TestWordsMatchDashboard); make sure each
// shared sentence is one plain single-quoted or double-quoted literal here.
describe('shared words with internal/migrate/words.go', () => {
  const ts = readFileSync(join(import.meta.dirname, '..', '..', 'src', 'lib', 'migrate.ts'), 'utf8');
  const go = readFileSync(join(import.meta.dirname, '..', '..', '..', 'internal', 'migrate', 'words.go'), 'utf8');
  it('every Go string constant appears verbatim in migrate.ts', () => {
    const lits = [...go.matchAll(/^\s*\w+\s*=\s*"((?:[^"\\]|\\.)*)"\s*$/gm), ...go.matchAll(/^\s*Phase\w+:\s*"((?:[^"\\]|\\.)*)",\s*$/gm)].map((m) => m[1]!.replace(/\\"/g, '"'));
    const sentences = lits.filter((s) => s.includes(' '));
    expect(sentences.length).toBeGreaterThan(20);
    for (const s of sentences) expect(ts, s).toContain(s);
  });
});
