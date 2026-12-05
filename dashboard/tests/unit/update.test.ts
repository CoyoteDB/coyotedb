import { describe, expect, it } from 'vitest';
import type { Status, UpdateInfo } from '../../src/api/types';
import { cleanVersion, commonVersion, compareVersions, inferTarget, newerThan, planUpdate, updateLine, updateOrder, versionsDiffer, versionText } from '../../src/lib/update';
import { clone, scenarioStatus } from './fixtures';

const INFO: UpdateInfo = {
  line: 'docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:VERSION update',
  placeholder: 'VERSION',
  image: 'coyotedb/coyote',
  release_notes: 'https://github.com/CoyoteDB/coyotedb/releases',
  docs: 'https://coyotedb.com/docs/docker/#updating-to-a-new-version',
};

const node = (s: Status, name: string) => s.nodes.find((n) => n.name === name)!;
const names = (s: Status) => updateOrder(s).map((o) => `${o.member.name}:${o.role}`);

describe('versions', () => {
  it('orders numbers as numbers, a release after its pre-releases, an earlier version first', () => {
    expect(compareVersions('0.3.10', '0.3.9')).toBeGreaterThan(0);
    expect(compareVersions('0.3.3', '0.3.3-test')).toBeGreaterThan(0);
    expect(compareVersions('0.3.3-test', '0.3.2')).toBeGreaterThan(0);
    expect(compareVersions('0.3.2', '0.3.3-test')).toBeLessThan(0);
    expect(compareVersions('1.0.0', '0.99.99')).toBeGreaterThan(0);
    expect(compareVersions('0.3.3-rc.10', '0.3.3-rc.9')).toBeGreaterThan(0);
    expect(compareVersions('0.3.3', '0.3.3')).toBe(0);
    expect(compareVersions('', '0.0.1')).toBeLessThan(0);
    expect(compareVersions('0.0.1', '')).toBeGreaterThan(0);
    expect(compareVersions('', '')).toBe(0);
    // A developer build's "dev" is not a version: after an earlier one, before any real one.
    expect(compareVersions('dev', '')).toBeGreaterThan(0);
    expect(compareVersions('dev', '0.0.1')).toBeLessThan(0);
  });
  it('takes what is typed as a version, or refuses it', () => {
    expect(cleanVersion('0.3.3')).toBe('0.3.3');
    expect(cleanVersion(' v0.3.4 ')).toBe('0.3.4');
    expect(cleanVersion('0.3.3-test')).toBe('0.3.3-test');
    for (const bad of ['', '0.3', '0.3.x', 'latest', '0.3.3-', '0.3.3 update', '1.2.3.4']) expect(cleanVersion(bad)).toBeNull();
  });
  it('says what a computer runs', () => {
    expect(versionText({ reachable: true, agent_version: '0.3.3' })).toBe('0.3.3');
    expect(versionText({ reachable: true })).toBe('an earlier version');
    expect(versionText({ reachable: true, agent_version: '' })).toBe('an earlier version');
    expect(versionText({ reachable: false })).toBe('not answering');
  });
});

describe('the update order and the next computer', () => {
  it('copies by name, then witnesses, the main computer last', () => {
    expect(names(scenarioStatus('update-mixed'))).toEqual(['node-b:copy', 'node-c:copy', 'node-a:main']);
    expect(names(scenarioStatus('update-two-witness'))).toEqual(['node-b:copy', 'pi-witness:witness', 'node-a:main']);
    const s = clone(scenarioStatus('update-mixed'));
    s.nodes.reverse();
    expect(names(s)).toEqual(['node-b:copy', 'node-c:copy', 'node-a:main']);
  });
  it('mixed: the target is the highest version a computer runs; the next is the first not on it', () => {
    const s = scenarioStatus('update-mixed');
    expect(versionsDiffer(s)).toBe(true);
    expect(inferTarget(s)).toEqual({ version: '0.3.3', from: 'node-b' });
    const p = planUpdate(s, '0.3.3');
    expect(p.rows.map((r) => [r.name, r.done, r.versionText])).toEqual([
      ['node-b', true, '0.3.3'],
      ['node-c', false, 'an earlier version'],
      ['node-a', false, 'an earlier version'],
    ]);
    expect(p.next?.name).toBe('node-c');
    expect(p.wait).toBeNull();
    expect(p.confirmYes).toBe(false);
    expect(p.allDone).toBe(false);
    expect(p.alone).toBe(false);
    expect(p.wrongOrder).toBeNull();
    expect(updateLine(INFO, p.target, p.confirmYes)).toBe('docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:0.3.3 update');
  });
  it('the highest known version wins, also over a pre-release and a lower one', () => {
    const s = clone(scenarioStatus('update-mixed'));
    node(s, 'node-a').agent_version = '0.3.10';
    node(s, 'node-c').agent_version = '0.3.10-test';
    expect(inferTarget(s)).toEqual({ version: '0.3.10', from: 'node-a' });
  });
  it('witness after the copies', () => {
    const p = planUpdate(scenarioStatus('update-two-witness'), '0.3.3');
    expect(p.next?.name).toBe('pi-witness');
    expect(p.next?.role).toBe('witness');
    expect(p.hasCopies).toBe(true);
  });
  it('only the main computer left, on an earlier version: the line gets --yes', () => {
    const p = planUpdate(scenarioStatus('update-last'), '0.3.3');
    expect(p.next?.name).toBe('node-a');
    expect(p.next?.role).toBe('main');
    expect(p.confirmYes).toBe(true);
    expect(updateLine(INFO, p.target, p.confirmYes)).toMatch(/coyotedb\/coyote:0\.3\.3 update --yes$/);
  });
  it('only the main computer left, and it reports a version: no --yes', () => {
    const s = clone(scenarioStatus('update-last'));
    for (const n of s.nodes) n.agent_version = n.primary ? '0.3.3' : '0.3.4';
    const p = planUpdate(s, '0.3.4');
    expect(p.next?.name).toBe('node-a');
    expect(p.confirmYes).toBe(false);
  });
  it('done: every computer on the target', () => {
    const s = scenarioStatus('update-done');
    expect(versionsDiffer(s)).toBe(false);
    expect(inferTarget(s)).toBeNull();
    expect(commonVersion(s)).toBe('0.3.3');
    const p = planUpdate(s, '0.3.3');
    expect(p.allDone).toBe(true);
    expect(p.next).toBeNull();
    // A newer version typed: the copies first again.
    expect(planUpdate(s, '0.3.4').next?.name).toBe('node-b');
  });
  it('a version older than one a computer runs is noticed', () => {
    expect(newerThan(scenarioStatus('update-mixed'), '0.3.2')).toEqual({ name: 'node-b', version: '0.3.3' });
    expect(newerThan(scenarioStatus('update-mixed'), '0.3.3')).toBeNull();
  });
  it('no target yet: nothing is next', () => {
    const p = planUpdate(scenarioStatus('update-mixed'), '');
    expect(p.next).toBeNull();
    expect(p.rows.every((r) => !r.done)).toBe(true);
  });
});

describe('when the line refuses, or needs care', () => {
  it('a computer not answering: wait', () => {
    const s = clone(scenarioStatus('update-mixed'));
    const c = node(s, 'node-c');
    c.reachable = false;
    delete c.agent_version;
    delete c.report;
    const p = planUpdate(s, '0.3.3');
    expect(p.wait).toEqual({ kind: 'not_answering', name: 'node-c' });
    expect(p.rows.find((r) => r.name === 'node-c')?.versionText).toBe('not answering');
    expect(p.rows.find((r) => r.name === 'node-c')?.done).toBe(false);
  });
  it('a copy that is not following: wait', () => {
    const s = clone(scenarioStatus('update-mixed'));
    node(s, 'node-c').replication = 'not connected';
    expect(planUpdate(s, '0.3.3').wait).toEqual({ kind: 'not_following', name: 'node-c' });
  });
  it('a switch-over happening: wait', () => {
    const s = clone(scenarioStatus('update-mixed'));
    s.health.switching = { kind: 'planned', from: 'node-a', to: 'node-b', started_at: '2026-12-04T10:00:00Z', step: 'catching_up' };
    expect(planUpdate(s, '0.3.3').wait?.kind).toBe('switching');
  });
  it('wrong order: the main computer updated before a copy', () => {
    const s = clone(scenarioStatus('update-mixed'));
    node(s, 'node-a').agent_version = '0.3.3';
    const p = planUpdate(s, '0.3.3');
    expect(p.wrongOrder).toEqual({ main: 'node-a', copy: 'node-c' });
    expect(p.next?.name).toBe('node-c');
  });
  it('one data computer: the database is down while it restarts', () => {
    const s = scenarioStatus('update-single');
    expect(versionsDiffer(s)).toBe(false);
    const p = planUpdate(s, '0.3.4');
    expect(p.alone).toBe(true);
    expect(p.hasCopies).toBe(false);
    expect(p.next?.name).toBe('node-a');
    expect(p.confirmYes).toBe(false);
  });
  it('the Overview notice: different versions among the computers that answer only', () => {
    const s = clone(scenarioStatus('update-done'));
    expect(versionsDiffer(s)).toBe(false);
    const c = node(s, 'node-c');
    c.reachable = false;
    delete c.agent_version;
    expect(versionsDiffer(s)).toBe(false);
    node(s, 'node-b').agent_version = '';
    expect(versionsDiffer(s)).toBe(true);
    // The other scenarios: all the same version.
    for (const id of ['two-healthy', 'two-witness', 'three-healthy', 'two-copy-down', 'single']) expect(versionsDiffer(scenarioStatus(id)), id).toBe(false);
  });
});
