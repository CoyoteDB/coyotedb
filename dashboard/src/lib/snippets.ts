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

// Each form below was checked against what the driver accepts (its
// source or docs; pg 8.23, postgres.js, psycopg 3.2 and SQLAlchemy 2.0
// also run against a real cluster, 2026-11-26):
// node-postgres and Prisma 7 (through node-postgres) cannot parse a URL
// with several hosts ("Invalid URL") and ignore connect_timeout, so they get
// one host and connectionTimeoutMillis; Rails cannot parse it either
// (URI::InvalidURIError); SQLAlchemy reads several hosts only as host=
// query arguments; libpq (psql, psycopg, Django), pgx and postgres.js take
// the URL as it is.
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
    { id: 'env', label: '.env file', note: 'Most frameworks read DATABASE_URL', lang: 'ini', code: `DATABASE_URL="${multi}"` },
    { id: 'psql', label: 'psql', note: 'The Postgres command line', lang: 'sh', code: `psql "${multi}"` },
    {
      id: 'node-pg',
      label: 'Node.js · pg',
      note: 'node-postgres reads the certificate (sslrootcert) from the string, but takes one host and needs the timeout in code',
      lang: 'js',
      code: `// .env: DATABASE_URL="${one}"\nimport pg from 'pg';\n\nconst pool = new pg.Pool({\n  connectionString: process.env.DATABASE_URL,\n  connectionTimeoutMillis: ${ms},\n});\nconst { rows } = await pool.query('select now()');`,
      singleHostOnly: true,
    },
    {
      id: 'postgres-js',
      label: 'Node.js · postgres',
      note: 'postgres.js, also used by Drizzle: reads every setting from the string, all hosts included',
      lang: 'js',
      code: `import postgres from 'postgres';\n\nconst sql = postgres(process.env.DATABASE_URL);\nconst rows = await sql\`select now()\`;`,
    },
    {
      id: 'prisma',
      label: 'Prisma',
      note: 'Prisma 7 connects through node-postgres (@prisma/adapter-pg): one host, timeout in code',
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
      note: 'settings.py',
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
      note: 'config/database.yml; Rails reads one host from a URL',
      lang: 'yaml',
      code: `# DATABASE_URL="${one}"\nproduction:\n  adapter: postgresql\n  url: <%= ENV["DATABASE_URL"] %>`,
      singleHostOnly: true,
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
      ? `- node-postgres (pg), Prisma and Rails cannot read a string with several hosts: give them one host, ${hostPort(singleHost(p))}, with the same settings.`
      : '',
    `- During a switch-over, open connections are closed. Use a connection pool and retry a failed query once.`,
    `- Do not change server settings (ALTER SYSTEM), replication or roles named coyote_*: CoyoteDB manages them.`,
  ];
  return lines.filter((l, i) => l !== '' || i === 3).join('\n');
}
