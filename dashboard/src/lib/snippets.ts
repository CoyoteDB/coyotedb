// Connection strings and driver snippets, built from GET /v1/connection.
// The password is a placeholder until the person reveals it. TLS is always
// on: apps verify the server against the cluster's CA certificate
// (sslmode=verify-full + sslrootcert), like the URL the CLI prints.
import type { Connection } from '../api/types';

export const PASSWORD_PLACEHOLDER = 'YOUR_PASSWORD';
/** Where the app's computer keeps the downloaded CA certificate. */
export const CA_PLACEHOLDER = '/path/to/coyote-ca.crt';
/** The file name the CA certificate downloads as. */
export const CA_FILENAME = 'coyote-ca.crt';

/**
 * The URL's timeouts when the agent does not send them (D75 with the
 * default 10 s lease): connect_timeout is the client port's hold
 * (proxy.HoldLeases × lease, in seconds), tcp_user_timeout is fixed.
 */
export const DEFAULT_CONNECT_TIMEOUT = 30;
export const DEFAULT_TCP_USER_TIMEOUT_MS = 10_000;

export interface ConnParts {
  user: string;
  password: string | null; // null: show placeholder
  database: string;
  sslmode: string;
  /** Path of the CA certificate on the app's computer; null: placeholder. */
  caPath: string | null;
  /** `this`: the computer this page runs on (the one-host drivers use it). */
  hosts: { host: string; port: number; this?: boolean }[];
  /** connect_timeout, seconds (the client port's hold, D75). */
  connectTimeout: number;
  /** tcp_user_timeout, milliseconds (D75). */
  tcpUserTimeoutMs: number;
}

export function hostPort(h: { host: string; port: number }): string {
  const host = h.host.includes(':') && !h.host.startsWith('[') ? `[${h.host}]` : h.host;
  return `${host}:${h.port}`;
}

/** The timeouts in a connection string the agent made (POST /v1/app-password's `url`), if it has them. */
export function timeoutsOf(u: string | undefined): { connect_timeout?: number; tcp_user_timeout?: number } {
  const q = u?.split('?')[1];
  if (!q) return {};
  const v = new URLSearchParams(q);
  const n = (k: string) => (/^\d+$/.test(v.get(k) ?? '') ? Number(v.get(k)) : undefined);
  return { connect_timeout: n('connect_timeout'), tcp_user_timeout: n('tcp_user_timeout') };
}

export function partsFor(
  c: Connection,
  hosts: { host: string; port: number; this?: boolean }[],
  password: string | null,
  caPath: string | null,
): ConnParts {
  return {
    user: c.user,
    password,
    database: c.database,
    sslmode: c.sslmode,
    caPath,
    hosts: hosts.map((h) => ({ host: h.host, port: h.port, this: !!h.this })),
    connectTimeout: c.connect_timeout || DEFAULT_CONNECT_TIMEOUT,
    tcpUserTimeoutMs: c.tcp_user_timeout || DEFAULT_TCP_USER_TIMEOUT_MS,
  };
}

const pw = (p: ConnParts) => (p.password == null ? PASSWORD_PLACEHOLDER : encodeURIComponent(p.password));
const ca = (p: ConnParts) => p.caPath ?? CA_PLACEHOLDER;

/**
 * A query value for libpq: percent-encoded (libpq decodes %XX but never
 * '+', so a space must be %20), with '/' and ':' left readable.
 */
export function queryValue(v: string): string {
  return encodeURIComponent(v).replace(/%2F/gi, '/').replace(/%3A/gi, ':');
}

/** The query of the libpq URL, in the agent's order (conninfo.go AppURL). */
function query(p: ConnParts, many = p.hosts.length > 1): string[] {
  const q = [`sslmode=${queryValue(p.sslmode)}`, `sslrootcert=${queryValue(ca(p))}`];
  if (many) q.push('target_session_attrs=read-write');
  q.push(`connect_timeout=${p.connectTimeout}`, `tcp_user_timeout=${p.tcpUserTimeoutMs}`);
  return q;
}

/** postgresql://user:pw@a:5432,b:5432/db?sslmode=verify-full&sslrootcert=…[&target_session_attrs=read-write]&connect_timeout=30&tcp_user_timeout=10000 */
export function url(p: ConnParts): string {
  return `postgresql://${encodeURIComponent(p.user)}:${pw(p)}@${p.hosts.map(hostPort).join(',')}/${encodeURIComponent(p.database)}?${query(p).join('&')}`;
}

export interface Snippet {
  id: string;
  label: string;
  /** What it is, in a few words. */
  note: string;
  lang: string;
  code: string;
  /** This driver cannot use several hosts; the snippet uses this computer's (or the first). */
  singleHostOnly?: boolean;
  /** One sentence shown under the code. */
  after?: string;
}

/** The one host for drivers that take one: this computer if it is listed, else the first. */
export function singleHost(p: ConnParts): { host: string; port: number } {
  return p.hosts.find((h) => h.this) ?? p.hosts[0] ?? { host: '127.0.0.1', port: 5432 };
}

function single(p: ConnParts): ConnParts {
  return { ...p, hosts: [singleHost(p)] };
}

/** Npgsql spells verify-full as VerifyFull. */
function npgsqlMode(m: string): string {
  return m
    .split('-')
    .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
    .join('');
}

/**
 * node-postgres takes one host per pool, so with several computers the
 * snippet keeps DATABASE_URL as it is (every computer in it, like the other
 * tabs) and, when a connection cannot be made, opens a new pool to the next
 * computer. Only a failed connect moves on: a query whose connection broke
 * is never sent again (it may have run); the app gets that error as usual.
 */
function nodePg(p: ConnParts, ms: number, multi: string): string {
  if (p.hosts.length < 2)
    return `// .env: DATABASE_URL="${multi}"\nimport pg from 'pg';\n\nconst pool = new pg.Pool({\n  connectionString: process.env.DATABASE_URL,\n  connectionTimeoutMillis: ${ms},\n});\nconst { rows } = await pool.query('select now()');`;
  return `// .env: DATABASE_URL="${multi}"
import pg from 'pg';

// node-postgres takes one host: try each computer in DATABASE_URL in turn.
const [, head, list, tail] = process.env.DATABASE_URL.match(/^([^@]+@)([^/]+)(\\/.*)$/);
const hosts = list.split(',');
let at = 0;
let pool = open();

function open() {
  const p = new pg.Pool({ connectionString: head + hosts[at] + tail, connectionTimeoutMillis: ${ms} });
  p.on('error', () => {}); // an idle connection was closed: the next query opens a new one
  return p;
}

export async function query(text, values) {
  for (let tried = 1; ; tried++) {
    const p = pool;
    let client;
    try {
      client = await p.connect();
    } catch (err) {
      if (tried >= hosts.length) throw err;
      if (p === pool) {
        at = (at + 1) % hosts.length;
        pool = open();
        p.end().catch(() => {});
      }
      continue;
    }
    try {
      return await client.query(text, values);
    } finally {
      client.release();
    }
  }
}

const { rows } = await query('select now()');`;
}

/** Rails' database.yml in its hash form: Rails hands host, port and the libpq keys to libpq as they are, so it can list every computer. */
function rails(p: ConnParts): string {
  const ports = [...new Set(p.hosts.map((h) => h.port))];
  // libpq uses one port for every host, or one per host.
  const port = ports.length === 1 ? String(ports[0]) : `"${p.hosts.map((h) => h.port).join(',')}"`;
  return [
    'production:',
    '  adapter: postgresql',
    `  host: "${p.hosts.map((h) => h.host).join(',')}"`,
    `  port: ${port}`,
    `  database: ${p.database}`,
    `  username: ${p.user}`,
    '  password: <%= ENV["DATABASE_PASSWORD"] %>',
    `  sslmode: ${p.sslmode}`,
    `  sslrootcert: ${JSON.stringify(ca(p))}`,
    ...(p.hosts.length > 1 ? ['  target_session_attrs: read-write'] : []),
    `  connect_timeout: ${p.connectTimeout}`,
    `  tcp_user_timeout: ${p.tcpUserTimeoutMs}`,
  ].join('\n');
}

// Each form below was run as the page prints it against a real 3-computer
// cluster in Docker, through a takeover of the main computer, with TLS
// verified (2026-12-05, D91: psql 18,
// pg 8.23, postgres.js 4.2, Prisma 7.10, psycopg 3.3, SQLAlchemy 2.1,
// Django 6.1, pgx 5.13, pgjdbc 42.7, Npgsql 11, Rails 8.1):
// - libpq (psql, psycopg; Django hands HOST, PORT and OPTIONS to it as they
//   are), pgx and postgres.js read every host, target_session_attrs and
//   sslrootcert from the URL.
// - SQLAlchemy reads several hosts only as host= query arguments.
// - pgjdbc and Npgsql have their own forms, both with several hosts.
// - node-postgres cannot parse a URL with several hosts ("Invalid URL") and
//   ignores connect_timeout: see nodePg.
// - Prisma 7 connects through node-postgres (@prisma/adapter-pg): one host
//   (its documentation). Run: another computer stopped, the main one
//   included: no error; its own computer stopped: "Can't reach database
//   server" until it was back, then it connected again by itself.
// - Rails cannot parse such a URL (URI::InvalidURIError), but its hash form
//   hands host and the libpq keys to libpq: see rails. With DATABASE_URL
//   set to such a URL, Rails 8.1 stops at boot even with the hash form (it
//   merges DATABASE_URL over database.yml), so the tab says to leave it unset.
export function snippets(p: ConnParts): Snippet[] {
  const multi = url(p);
  const one = url(single(p));
  const many = p.hosts.length > 1;
  const password = p.password ?? PASSWORD_PLACEHOLDER;
  const caPath = ca(p);
  const jsPath = JSON.stringify(caPath);
  const ms = p.connectTimeout * 1000;
  const npgHosts = p.hosts.map((h) => (h.port === 5432 ? h.host : hostPort(h))).join(',');
  const jdbcHosts = p.hosts.map(hostPort).join(',');
  const enc = encodeURIComponent;
  const saUrl = many
    ? `postgresql+psycopg://${enc(p.user)}:${pw(p)}@/${enc(p.database)}?${[...p.hosts.map((h) => `host=${hostPort(h)}`), ...query(p)].join('&')}`
    : multi.replace('postgresql://', 'postgresql+psycopg://');
  const out: Snippet[] = [
    {
      id: 'env',
      label: '.env file',
      note: many
        ? 'Most frameworks read DATABASE_URL. Drivers built on libpq, postgres.js and pgx use every computer in it; for node-postgres, Prisma and Rails see their tabs'
        : 'Most frameworks read DATABASE_URL',
      lang: 'ini',
      code: `DATABASE_URL="${multi}"`,
      // dotenv, Node's --env-file and Compose's env_file read the quotes
      // as quotes (and a shell's `source` needs them: the string has &);
      // docker run --env-file keeps them in the value (run 2026-12-05,
      // D93). The string is percent-encoded: no spaces, # or $, so it
      // needs no quotes there.
      after: 'For docker run --env-file, leave the quotes out: it keeps them as part of the string.',
    },
    { id: 'psql', label: 'psql', note: 'The Postgres command line', lang: 'sh', code: `psql "${multi}"` },
    {
      id: 'node-pg',
      label: 'Node.js · pg',
      note: many
        ? 'node-postgres reads the certificate (sslrootcert) from the string but takes one host, so this code tries each computer in turn when one does not answer. Use query() where you used pool.query()'
        : 'node-postgres reads the certificate (sslrootcert) from the string; the timeout goes in code',
      lang: 'js',
      code: nodePg(p, ms, multi),
    },
    {
      id: 'postgres-js',
      label: 'Node.js · postgres',
      note: 'postgres.js, also used by Drizzle: reads every setting from the string, all computers included',
      lang: 'js',
      code: `import postgres from 'postgres';\n\nconst sql = postgres(process.env.DATABASE_URL);\nconst rows = await sql\`select now()\`;`,
    },
    {
      id: 'prisma',
      label: 'Prisma',
      note: many
        ? 'Prisma 7 connects through node-postgres (@prisma/adapter-pg) to one computer only. When another computer stops, the main one included, your app carries on; while that one computer is stopped, your app cannot connect, and it connects again by itself once that computer is back'
        : 'Prisma 7 connects through node-postgres (@prisma/adapter-pg); the timeout goes in code',
      lang: 'ts',
      code: `// .env: DATABASE_URL="${one}"\nimport { PrismaPg } from '@prisma/adapter-pg';\nimport { PrismaClient } from './generated/prisma/client'; // your generator's output\n\nconst adapter = new PrismaPg({\n  connectionString: process.env.DATABASE_URL,\n  connectionTimeoutMillis: ${ms},\n});\nexport const prisma = new PrismaClient({ adapter });`,
      singleHostOnly: true,
    },
    {
      id: 'psycopg',
      label: 'Python · psycopg',
      note: 'psycopg 3 (libpq): takes the string as it is',
      lang: 'py',
      code: `import os, psycopg\n\nwith psycopg.connect(os.environ["DATABASE_URL"]) as conn:\n    print(conn.execute("select now()").fetchone())`,
    },
    {
      id: 'sqlalchemy',
      label: 'Python · SQLAlchemy',
      note: many ? 'with the psycopg driver; SQLAlchemy takes several hosts as host= arguments' : 'with the psycopg driver',
      lang: 'py',
      code: `from sqlalchemy import create_engine\n\nengine = create_engine("${saUrl}")`,
    },
    {
      id: 'django',
      label: 'Django',
      note: many ? 'settings.py; Django hands HOST and PORT to libpq, which tries each computer' : 'settings.py',
      lang: 'py',
      code: `DATABASES = {\n    "default": {\n        "ENGINE": "django.db.backends.postgresql",\n        "HOST": "${p.hosts.map((h) => h.host).join(',')}",\n        "PORT": "${p.hosts.map((h) => h.port).join(',')}",\n        "NAME": "${p.database}",\n        "USER": "${p.user}",\n        "PASSWORD": "${password}",\n        "OPTIONS": {\n            "sslmode": "${p.sslmode}",\n            "sslrootcert": ${jsPath},\n            "connect_timeout": ${p.connectTimeout},\n            "tcp_user_timeout": ${p.tcpUserTimeoutMs},${many ? '\n            "target_session_attrs": "read-write",' : ''}\n        },\n    }\n}`,
    },
    {
      id: 'pgx',
      label: 'Go · pgx',
      note: 'jackc/pgx v5: takes the string as it is',
      lang: 'go',
      code: `pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))\nif err != nil {\n\treturn err\n}\ndefer pool.Close()`,
    },
    {
      id: 'jdbc',
      label: 'Java · JDBC',
      note: 'PostgreSQL JDBC driver: its own form of the string',
      lang: 'properties',
      code: `jdbc:postgresql://${jdbcHosts}/${enc(p.database)}?user=${enc(p.user)}&password=${pw(p)}&sslmode=${p.sslmode}&sslrootcert=${queryValue(caPath)}&connectTimeout=${p.connectTimeout}${many ? '&targetServerType=primary' : ''}`,
    },
    {
      id: 'npgsql',
      label: '.NET · Npgsql',
      note: 'connection string',
      lang: 'ini',
      code: `Host=${npgHosts};Database=${p.database};Username=${p.user};Password=${password};SSL Mode=${npgsqlMode(p.sslmode)};Root Certificate=${caPath};Timeout=${p.connectTimeout}${many ? ';Target Session Attributes=read-write' : ''}`,
    },
    {
      id: 'rails',
      label: 'Ruby on Rails',
      note: many
        ? 'config/database.yml, the password in DATABASE_PASSWORD. Rails cannot read several hosts from a URL, so they are listed here. Leave DATABASE_URL unset for this app: Rails reads it before database.yml and stops on a string with several computers'
        : 'config/database.yml, the password in DATABASE_PASSWORD',
      lang: 'yaml',
      code: rails(p),
    },
  ];
  return out;
}

/** For drivers that take one host only: the same string with this computer's host (or the first). */
export function singleHostUrl(p: ConnParts): string {
  return url(single(p));
}

/** Text to paste into an AI coding agent's instructions or chat. */
export function agentBlock(p: ConnParts, clusterLabel: string): string {
  const lines = [
    `This project uses a PostgreSQL 18 database run by CoyoteDB (${clusterLabel}).`,
    `Connection string (keep it in the DATABASE_URL environment variable, never in code):`,
    `  ${url(p)}`,
    ``,
    `Facts about this database:`,
    `- It is regular PostgreSQL 18: use normal SQL, migrations and Postgres drivers.`,
    p.hosts.length > 1
      ? `- It runs on ${p.hosts.length} computers. Any host in the connection string works: each forwards to the current main computer. Keep all hosts in the string so the app survives one computer stopping.`
      : `- It runs on one computer.`,
    `- Connections use TLS and must verify the server (sslmode=${p.sslmode}) against the cluster's CA certificate at ${ca(p)} (sslrootcert). Do not turn verification off.`,
    p.hosts.length > 1
      ? `- node-postgres (pg) cannot read a string with several hosts: open its pool with one host at a time, and move to the next host when a connection cannot be made (never resend a query whose connection broke). Prisma connects to one host only: ${hostPort(singleHost(p))}, with the same settings. Rails: list the hosts in database.yml (host: "a,b" and target_session_attrs: read-write), not in a url, and leave DATABASE_URL unset (Rails reads it first and cannot parse several hosts).`
      : '',
    `- During a switch-over, open connections are closed. Use a connection pool and retry a failed query once.`,
    `- Do not change server settings (ALTER SYSTEM), replication or roles named coyote_*: CoyoteDB manages them.`,
  ];
  return lines.filter((l, i) => l !== '' || i === 3).join('\n');
}
