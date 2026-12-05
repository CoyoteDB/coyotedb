import { describe, expect, it } from 'vitest';
import type { Connection } from '../../src/api/types';
import { agentBlock, partsFor, queryValue, singleHostUrl, snippets, timeoutsOf, url } from '../../src/lib/snippets';
import { connection, SCENARIOS } from '../../mock/world.mjs';

const conn: Connection = {
  database: 'app',
  user: 'app',
  sslmode: 'verify-full',
  hosts: [
    { node: 'a', host: '100.64.0.41', port: 5432, this: true, reachable: true },
    { node: 'b', host: 'fd7a::2', port: 5432, this: false, reachable: true },
  ],
  local: { host: '127.0.0.1', port: 5432 },
  ca_file: '/Library/Application Support/CoyoteDB/ca.crt',
  connect_timeout: 45,
  tcp_user_timeout: 10000,
};
const T = 'connect_timeout=45&tcp_user_timeout=10000';

describe('connection strings', () => {
  it('multi-host with placeholders: verify-full, the CA certificate, read-write, the API\'s timeouts (D75)', () => {
    expect(url(partsFor(conn, conn.hosts, null, null))).toBe(
      `postgresql://app:YOUR_PASSWORD@100.64.0.41:5432,[fd7a::2]:5432/app?sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&target_session_attrs=read-write&${T}`,
    );
  });
  it('without timeouts from the API: D75\'s defaults; from a URL the agent made: its values', () => {
    const bare = { ...conn, connect_timeout: undefined, tcp_user_timeout: undefined };
    expect(url(partsFor(bare, conn.hosts, null, null))).toMatch(/&connect_timeout=30&tcp_user_timeout=10000$/);
    expect(timeoutsOf('postgresql://a:b@h:1/app?sslmode=verify-full&connect_timeout=60&tcp_user_timeout=10000')).toEqual({ connect_timeout: 60, tcp_user_timeout: 10000 });
    expect(timeoutsOf(undefined)).toEqual({});
  });
  it('this computer: the CA path is percent-encoded with %20, never +', () => {
    expect(url(partsFor(conn, [conn.local!], 'p@ss/w:rd', conn.ca_file!))).toBe(
      `postgresql://app:p%40ss%2Fw%3Ard@127.0.0.1:5432/app?sslmode=verify-full&sslrootcert=/Library/Application%20Support/CoyoteDB/ca.crt&${T}`,
    );
    expect(queryValue('C:\\ProgramData\\CoyoteDB\\ca.crt')).toBe('C:%5CProgramData%5CCoyoteDB%5Cca.crt');
    expect(queryValue('a+b&c=d#e')).toBe('a%2Bb%26c%3Dd%23e');
  });
  it('.env: quoted for dotenv, Compose and a shell; the line says docker run --env-file keeps quotes, and the string needs none there', () => {
    const p = partsFor(conn, conn.hosts, 'a b#c$d"e\\f\'g', 'C:\\My Files\\ca #1.crt');
    const env = snippets(p).find((s) => s.id === 'env')!;
    const m = /^DATABASE_URL="(.*)"$/.exec(env.code)!;
    expect(m[1]).toBe(url(p));
    // Nothing docker run --env-file, dotenv or Compose would read differently unquoted.
    expect(m[1]).not.toMatch(/[\s#$"`\\]/);
    expect(env.after).toContain('docker run --env-file, leave the quotes out');
  });
  it('single-host variant for one-address drivers: this computer\'s client port', () => {
    const fromB = conn.hosts.map((h) => ({ ...h, this: h.node === 'b' }));
    expect(singleHostUrl(partsFor(conn, conn.hosts, null, null))).toBe(
      `postgresql://app:YOUR_PASSWORD@100.64.0.41:5432/app?sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&${T}`,
    );
    expect(singleHostUrl(partsFor(conn, fromB, null, null))).toContain('@[fd7a::2]:5432/app?');
  });
  it('every snippet verifies the server, and none leaks a password before reveal', () => {
    const list = snippets(partsFor(conn, conn.hosts, null, null));
    expect(list.length).toBeGreaterThanOrEqual(10);
    expect(new Set(list.map((s) => s.id)).size).toBe(list.length);
    const jdbc = list.find((s) => s.id === 'jdbc')!;
    expect(jdbc.code).toBe(
      'jdbc:postgresql://100.64.0.41:5432,[fd7a::2]:5432/app?user=app&password=YOUR_PASSWORD&sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&connectTimeout=45&targetServerType=primary',
    );
    const code = (id: string) => list.find((s) => s.id === id)!.code;
    expect(code('npgsql')).toContain('SSL Mode=VerifyFull;Root Certificate=/path/to/coyote-ca.crt;Timeout=45');
    expect(code('django')).toContain('"HOST": "100.64.0.41,fd7a::2",\n        "PORT": "5432,5432"');
    expect(code('django')).toContain('"sslrootcert": "/path/to/coyote-ca.crt",\n            "connect_timeout": 45,\n            "tcp_user_timeout": 10000,');
    expect(code('postgres-js')).toContain('postgres(process.env.DATABASE_URL)');
    // Prisma 7 connects through node-postgres: one host, the timeout in code; only it is marked one-host.
    expect(code('prisma')).toContain(`DATABASE_URL="postgresql://app:YOUR_PASSWORD@100.64.0.41:5432/app?sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&${T}"`);
    expect(code('prisma')).toContain('connectionTimeoutMillis: 45000');
    expect(list.filter((s) => s.singleHostOnly).map((s) => s.id)).toEqual(['prisma']);
    expect(list.find((s) => s.id === 'prisma')!.note).toContain('one computer only');
    // Run 2026-12-05: Prisma carried on while another computer stopped and reconnected by itself after its own came back.
    expect(list.find((s) => s.id === 'prisma')!.note).toContain('When another computer stops, the main one included, your app carries on');
    // Run 2026-12-05: Rails 8.1 stops at boot when DATABASE_URL holds several hosts, even with the hash form.
    expect(list.find((s) => s.id === 'rails')!.note).toContain('Leave DATABASE_URL unset for this app');
    // node-postgres: the whole string, one pool per computer in turn, the timeout in code.
    expect(code('node-pg')).toContain(`DATABASE_URL="postgresql://app:YOUR_PASSWORD@100.64.0.41:5432,[fd7a::2]:5432/app?`);
    expect(code('node-pg')).toContain('connectionTimeoutMillis: 45000');
    // Rails: the hash form, every computer, the libpq keys.
    expect(code('rails')).toBe(
      [
        'production:',
        '  adapter: postgresql',
        '  host: "100.64.0.41,fd7a::2"',
        '  port: 5432',
        '  database: app',
        '  username: app',
        '  password: <%= ENV["DATABASE_PASSWORD"] %>',
        '  sslmode: verify-full',
        '  sslrootcert: "/path/to/coyote-ca.crt"',
        '  target_session_attrs: read-write',
        '  connect_timeout: 45',
        '  tcp_user_timeout: 10000',
      ].join('\n'),
    );
    // SQLAlchemy reads several hosts only as host= arguments.
    expect(code('sqlalchemy')).toContain(`postgresql+psycopg://app:YOUR_PASSWORD@/app?host=100.64.0.41:5432&host=[fd7a::2]:5432&sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&target_session_attrs=read-write&${T}`);
    // Every snippet either reads DATABASE_URL (which verifies) or names the certificate itself.
    for (const s of list) expect(s.code.includes('DATABASE_URL') || s.code.includes('coyote-ca.crt') || s.code.includes('sslrootcert')).toBe(true);
    expect(list.some((s) => /sslmode=disable|SSL Mode=Disable/.test(s.code))).toBe(false);
  });
  it('agent block names the facts an agent needs', () => {
    const t = agentBlock(partsFor(conn, conn.hosts, null, null), 'Bakery');
    expect(t).toContain('PostgreSQL 18 database run by CoyoteDB (Bakery)');
    expect(t).toContain('It runs on 2 computers. Any host in the connection string works');
    expect(t).toContain('DATABASE_URL');
    expect(t).toContain('sslrootcert');
    expect(t).toContain('node-postgres (pg) cannot read a string with several hosts: open its pool with one host at a time');
    expect(t).toContain('Prisma connects to one host only: 100.64.0.41:5432');
    expect(t).toContain('leave DATABASE_URL unset (Rails reads it first and cannot parse several hosts)');
    expect(t).not.toMatch(/\n\n\n/);
  });
  it('the node-postgres code, run as printed: tries each computer in turn on a failed connect, never resends a query, then gives up', async () => {
    const hosts3 = [...conn.hosts, { node: 'c', host: '100.64.0.43', port: 5433, this: false, reachable: true }];
    const code = snippets(partsFor(conn, hosts3, 'pw', null)).find((s) => s.id === 'node-pg')!.code;
    const envUrl = /^\/\/ \.env: DATABASE_URL="(.*)"$/m.exec(code)![1]!;
    // A stand-in for node-postgres: records each pool's connection string; `down` hosts refuse to connect.
    const down = new Set<string>();
    const opened: string[] = [];
    const sent: string[] = [];
    let failNextQuery = false;
    class Pool {
      host: string;
      constructor(o: { connectionString: string; connectionTimeoutMillis: number }) {
        expect(o.connectionTimeoutMillis).toBe(45000);
        this.host = /@([^/]+)\//.exec(o.connectionString)![1]!;
        expect(o.connectionString).toBe(envUrl.replace(/@[^/]+\//, `@${this.host}/`));
        opened.push(this.host);
      }
      on() {}
      end() {
        return Promise.resolve();
      }
      async connect() {
        if (down.has(this.host)) throw Object.assign(new Error('connect ECONNREFUSED'), { code: 'ECONNREFUSED' });
        return {
          query: async (text: string) => {
            sent.push(`${this.host} ${text}`);
            if (failNextQuery) {
              failNextQuery = false;
              throw new Error('Connection terminated unexpectedly');
            }
            return { rows: [{ via: this.host }] };
          },
          release() {},
        };
      }
    }
    const body = code.replace("import pg from 'pg';", '').replace('export async function', 'async function') + '\nreturn query;';
    const AsyncFn = Object.getPrototypeOf(async () => {}).constructor as new (...a: string[]) => (...a: unknown[]) => Promise<(t: string) => Promise<{ rows: { via: string }[] }>>;
    const query = await new AsyncFn('pg', 'process', body)({ Pool }, { env: { DATABASE_URL: envUrl } });
    expect(opened).toEqual(['100.64.0.41:5432']);
    // The first computer stops: the next query moves to the second, and stays there.
    down.add('100.64.0.41:5432');
    expect((await query('a')).rows[0]!.via).toBe('[fd7a::2]:5432');
    expect((await query('b')).rows[0]!.via).toBe('[fd7a::2]:5432');
    // A query whose connection broke is not sent again.
    failNextQuery = true;
    await expect(query('c')).rejects.toThrow('Connection terminated unexpectedly');
    expect(sent.filter((s) => s.endsWith(' c'))).toHaveLength(1);
    // Two down: it goes round to the one that answers.
    down.add('[fd7a::2]:5432');
    expect((await query('d')).rows[0]!.via).toBe('100.64.0.43:5433');
    // All down: one try per computer, then the error.
    down.add('100.64.0.43:5433');
    opened.length = 0;
    await expect(query('e')).rejects.toThrow('ECONNREFUSED');
    expect(opened).toEqual(['100.64.0.41:5432', '[fd7a::2]:5432']);
  });
  it('one computer: no list to choose from, the short forms', () => {
    const one = partsFor(conn, [conn.hosts[0]!], null, null);
    const list = snippets(one);
    const code = (id: string) => list.find((s) => s.id === id)!.code;
    expect(code('node-pg')).not.toContain('hosts');
    expect(code('node-pg')).toContain('connectionString: process.env.DATABASE_URL');
    expect(code('rails')).not.toContain('target_session_attrs');
    expect(url(one)).not.toContain('target_session_attrs');
    expect(agentBlock(one, 'x')).toContain('It runs on one computer.');
  });
  it('the mock serves the real agent’s connection shape', () => {
    const w = (SCENARIOS as { id: string; make: () => unknown }[]).find((s) => s.id === 'two-witness')!.make();
    const c = connection(w) as Connection;
    expect(c).toMatchObject({ database: 'app', user: 'app', sslmode: 'verify-full', ca_file: '/var/lib/coyote/ca.crt', connect_timeout: 30, tcp_user_timeout: 10000 });
    expect(c.ca_pem).toMatch(/^-----BEGIN CERTIFICATE-----\n[\s\S]+\n-----END CERTIFICATE-----\n$/);
    expect(c.hosts.map((h) => h.node)).toEqual(['node-a', 'node-b']); // data computers only, no witness
  });
});
