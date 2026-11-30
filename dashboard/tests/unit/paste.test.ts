import { describe, expect, it } from 'vitest';
import { lineFor, PLACES } from '../../src/lib/paste';
import { pasteFor } from '../../mock/world.mjs';

describe('one-paste lines (easy add)', () => {
  it('each place has its line, the code only after echo, once', () => {
    const code = 'coyote-0123456789abcdefghijklmnopqrstuvwxyz';
    for (const role of ['data', 'witness'] as const) {
      const p = pasteFor(role, code);
      for (const { id } of PLACES) {
        const l = lineFor(p, id);
        expect(l.split(code).length - 1, `${role} ${id}`).toBe(1);
        expect(l).toContain(`echo ${code} | `);
        expect(l).not.toMatch(/COYOTE_INVITE|--advertise/);
      }
      expect(lineFor(p, 'desktop')).toMatch(/ -p 7481:7481 /);
      expect(lineFor(p, 'desktop')).not.toMatch(/--network host/);
      expect(lineFor(p, 'desktop')).toContain(' --hostname "$(hostname)" ');
      expect(lineFor(p, 'docker')).not.toContain('--hostname');
      expect(lineFor(p, 'docker')).toMatch(/--network host/);
    }
  });

  it('the service tab says Linux only (no Mac or Windows service line is offered)', () => {
    expect(PLACES.map((p) => p.label)).toEqual(['Linux', 'Docker on Linux', 'Docker Desktop']);
    expect(JSON.stringify(pasteFor('witness', 'coyote-x'))).not.toContain('service install;');
  });

  it('an agent without the Docker Desktop line gives an empty line (the tab is hidden)', () => {
    const p = { ...pasteFor('witness', 'coyote-x'), docker_desktop: undefined };
    expect(lineFor(p, 'desktop')).toBe('');
  });
});
