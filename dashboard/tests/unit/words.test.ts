import { describe, expect, it } from 'vitest';
import type { ActivityEvent } from '../../src/api/types';
import { eventText, nameProblem, sanitizeName, stepDetail, stepLabel, withoutBlips } from '../../src/lib/words';

const ev = (p: Partial<ActivityEvent>): ActivityEvent => ({ id: '1', at: '2026-11-20T14:00:00Z', kind: 'x', severity: 'info', message: 'server words', ...p });

describe('activity wording', () => {
  it('reads like a sentence', () => {
    expect(eventText(ev({ kind: 'node_unreachable', node: 'node-b' }))).toBe('node-b stopped responding');
    expect(eventText(ev({ kind: 'main_changed', node: 'node-c', from: 'node-a', reason: 'automatic' }))).toBe('node-c became the main computer (node-a stopped responding)');
    expect(eventText(ev({ kind: 'main_changed', node: 'node-b', reason: 'planned' }))).toBe('node-b became the main computer (planned switch-over)');
    expect(eventText(ev({ kind: 'member_joined', node: 'pi', role: 'witness' }))).toBe('pi joined as a witness');
    expect(eventText(ev({ kind: 'something_new' }))).toBe('server words');
  });

  it('never writes "A computer" mid-sentence when the name is missing (B4)', () => {
    expect(eventText(ev({ kind: 'one_copy_ended', node: 'node-b' }))).toBe('Back to more than one copy: node-b caught up');
    expect(eventText(ev({ kind: 'one_copy_ended' }))).toBe('Back to more than one copy: writes are saved on more than one computer again');
    expect(eventText(ev({ kind: 'node_back', message: 'node-b is responding again.' }))).toBe('node-b is responding again');
    for (const kind of ['cluster_created', 'member_joined', 'node_unreachable', 'main_changed', 'copy_finished', 'agent_started']) {
      expect(eventText(ev({ kind }))).toBe('server words');
    }
  });

  it('leaves out blips shorter than 10 seconds', () => {
    const at = (s: number) => new Date(Date.UTC(2026, 10, 26, 10, 0, s)).toISOString();
    const list = [
      ev({ id: '6', kind: 'writes_resumed', at: at(40) }),
      ev({ id: '5', kind: 'node_back', node: 'node-b', at: at(39) }),
      ev({ id: '4', kind: 'writes_blocked', at: at(35) }),
      ev({ id: '3', kind: 'node_unreachable', node: 'node-b', at: at(34) }),
      ev({ id: '2', kind: 'node_back', node: 'node-c', at: at(30) }),
      ev({ id: '1', kind: 'node_unreachable', node: 'node-c', at: at(0) }),
    ];
    expect(withoutBlips(list).map((e) => e.id)).toEqual(['2', '1']);
  });
});

describe('names', () => {
  it('validates like pg.ValidName', () => {
    expect(nameProblem('node-b')).toBeNull();
    expect(nameProblem('')).toBe('Give this computer a name.');
    expect(nameProblem('Node')).toBe('Use lowercase letters.');
    expect(nameProblem('-a')).toBe('Start and end with a letter or digit.');
    expect(nameProblem('a_b')).toBe('Use only letters a–z, digits and dashes.');
    expect(nameProblem('a'.repeat(49))).toBe('Use at most 48 characters.');
  });
  it('sanitizes like pg.SanitizeName', () => {
    expect(sanitizeName("Alex's-MacBook.local")).toBe('alex-s-macbook');
    expect(sanitizeName('Office Mini!')).toBe('office-mini');
    expect(sanitizeName('!!!')).toBe('node');
  });
});

describe('setup steps', () => {
  it('labels and details', () => {
    expect(stepLabel({ id: 'start', state: 'active' }, 'witness')).toBe('Joining as a witness');
    expect(stepDetail({ id: 'copy', state: 'active', bytes_done: 1288490188, bytes_total: 3067833856, percent: 42 })).toBe('42% · 1.2 GB of 2.9 GB');
    expect(stepDetail({ id: 'download', state: 'skipped' })).toBe('Already on this computer');
  });
});
