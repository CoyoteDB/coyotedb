import { beforeEach, describe, expect, it } from 'vitest';
import { containerName, containerOnlyName, containerRef, coyoteCmd, dockerCopyCa, outsideHosts, rememberContainer, rememberedContainer, rememberedContainerId, splitHostPort } from '../../src/lib/docker';
import { moveBesideCommand, sourceDatabase } from '../../src/lib/migrate';
import { isContainerId, startName } from '../../src/lib/words';

describe('commands for a computer whose CoyoteDB runs in Docker', () => {
  it('uses the container names of the Docker lines CoyoteDB prints (paste.go dockerPasteName)', () => {
    expect(containerName('data')).toBe('coyote');
    expect(containerName(null)).toBe('coyote');
    expect(containerName('witness')).toBe('coyote-witness');
    expect(coyoteCmd('dashboard', true)).toBe('docker exec coyote coyote dashboard');
    expect(coyoteCmd('dashboard', false)).toBe('coyote dashboard');
    expect(coyoteCmd('status', true, containerRef(null, 'witness'))).toBe('docker exec coyote-witness coyote status');
    // D89: the container's ID when the agent knows it.
    expect(containerRef('3f9c1a2b7d4e', 'witness')).toBe('3f9c1a2b7d4e');
    expect(coyoteCmd('conninfo', true, '3f9c1a2b7d4e')).toBe('docker exec 3f9c1a2b7d4e coyote conninfo');
    expect(dockerCopyCa('/data/coyote/ca.crt', '3f9c1a2b7d4e')).toBe('docker cp 3f9c1a2b7d4e:/data/coyote/ca.crt ./coyote-ca.crt');
    expect(moveBesideCommand('postgresql://u:p@h/wiki', true, '3f9c1a2b7d4e')).toBe('docker exec -it 3f9c1a2b7d4e coyote migrate --database wiki');
    expect(coyoteCmd('migrate --database shop', true, null, true)).toBe('docker exec -it coyote coyote migrate --database shop');
    expect(coyoteCmd('migrate --database shop', false, null, true)).toBe('coyote migrate --database shop');
    expect(dockerCopyCa('/data/coyote/ca.crt')).toBe('docker cp coyote:/data/coyote/ca.crt ./coyote-ca.crt');
  });
  it('spots names an app outside Docker likely cannot use (the try-it compose file: node1)', () => {
    for (const h of ['node1', 'node2', 'coyote-try-node1-1', 'witness']) expect(containerOnlyName(h)).toBe(true);
    for (const h of ['192.168.1.10', '100.64.0.2', '127.0.0.1', 'localhost', 'db.example.com', 'mini.example.ts.net', '[fd00::1]', '::1', '1234']) {
      expect(containerOnlyName(h)).toBe(false);
    }
  });
  describe('remembers for the sign-in page whether it runs in Docker', () => {
    const mem = new Map<string, string>();
    beforeEach(() => {
      mem.clear();
      (globalThis as { localStorage?: unknown }).localStorage = {
        getItem: (k: string) => mem.get(k) ?? null,
        setItem: (k: string, v: string) => void mem.set(k, v),
        removeItem: (k: string) => void mem.delete(k),
      };
    });
    it('unknown, then yes, then no', () => {
      expect(rememberedContainer()).toBeNull();
      rememberContainer('docker');
      expect(rememberedContainer()).toBe(true);
      rememberContainer(undefined);
      expect(rememberedContainer()).toBe(false);
    });
    it('and the container ID (D89), forgotten when not in a container', () => {
      expect(rememberedContainerId()).toBeNull();
      rememberContainer('docker', '3f9c1a2b7d4e');
      expect(rememberedContainerId()).toBe('3f9c1a2b7d4e');
      rememberContainer('docker');
      expect(rememberedContainerId()).toBeNull();
      rememberContainer('docker', 'not-an-id');
      expect(rememberedContainerId()).toBeNull();
      rememberContainer('docker', '3f9c1a2b7d4e');
      rememberContainer(undefined);
      expect(rememberedContainerId()).toBeNull();
    });
    it('storage that throws (private window): unknown', () => {
      (globalThis as { localStorage?: unknown }).localStorage = {
        getItem: () => {
          throw new Error('denied');
        },
        setItem: () => {
          throw new Error('denied');
        },
      };
      expect(() => rememberContainer('docker')).not.toThrow();
      expect(rememberedContainer()).toBeNull();
    });
  });
  it('the addresses an app outside the container uses (GET /v1/connection outside, D89)', () => {
    expect(splitHostPort('127.0.0.1:25432')).toEqual({ host: '127.0.0.1', port: 25432 });
    expect(splitHostPort('[fd7a:115c:a1e0::1]:5432')).toEqual({ host: 'fd7a:115c:a1e0::1', port: 5432 });
    expect(splitHostPort('db.example.com:5432')).toEqual({ host: 'db.example.com', port: 5432 });
    for (const bad of ['127.0.0.1', ':5432', 'h:0', 'h:99999', 'fd00::1:5432']) expect(splitHostPort(bad)).toBeNull();
    expect(outsideHosts(undefined)).toBeNull();
    expect(outsideHosts({ hosts: [] })).toBeNull();
    expect(outsideHosts({ hosts: ['127.0.0.1:25432', '127.0.0.1:25433'] })).toEqual([
      { node: '', host: '127.0.0.1', port: 25432, this: false, reachable: true },
      { node: '', host: '127.0.0.1', port: 25433, this: false, reachable: true },
    ]);
  });
  it('setup name: a container ID is not offered as the computer’s name', () => {
    expect(isContainerId('3f9c1a2b7d4e')).toBe(true);
    expect(isContainerId('office-mini')).toBe(false);
    expect(startName('3f9c1a2b7d4e', true)).toBe('');
    expect(startName('3f9c1a2b7d4e', false)).toBe('3f9c1a2b7d4e');
    expect(startName('alex-macbook', true)).toBe('alex-macbook');
    expect(startName('', false)).toBe('node');
  });
  it('move in next to app: the source’s database name in the command line way', () => {
    expect(sourceDatabase('postgresql://wiki:p@ss@host.docker.internal:55433/wiki?sslmode=disable')).toBe('wiki');
    expect(sourceDatabase('postgres://u@h/my_shop')).toBe('my_shop');
    expect(sourceDatabase('host=db.example.com dbname=orders user=x password=y')).toBe('orders');
    expect(sourceDatabase('postgresql://u:p@h:5432')).toBeNull();
    expect(sourceDatabase('postgresql://u:p@h:5432/app')).toBeNull(); // that is the one that is not empty
    expect(sourceDatabase('postgresql://u:p@h:5432/a%20b')).toBeNull(); // not plain to type
    expect(moveBesideCommand('postgresql://u:p@h/wiki', true)).toBe('docker exec -it coyote coyote migrate --database wiki');
    expect(moveBesideCommand('postgresql://u:p@h/', false)).toBe('coyote migrate --database NEWNAME');
  });
});
