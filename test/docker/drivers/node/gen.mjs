// Writes snippet.mjs: the Connect page's "Node.js · pg" code, made by the
// panel's own dashboard/src/lib/snippets.ts (copied next to this file by
// the test; its only import is a type, which Node strips) for the
// string `coyote conninfo` printed (DATABASE_URL). It first checks that the
// panel's url() for those parts is that string byte for byte (D89: the
// panel and the command line print the same outside string), so the code
// is what the page shows for "all addresses".
import fs from 'node:fs';
import { snippets, url } from './snippets.ts';

const u = process.env.DATABASE_URL;
const m = u.match(/^postgresql:\/\/([^:@]+):([^@]+)@([^/]+)\/([^?]+)\?(.*)$/);
if (!m) {
  console.error('DATABASE_URL has an unexpected form');
  process.exit(2);
}
const q = new URLSearchParams(m[5]);
const hosts = m[3].split(',').map((h) => {
  const i = h.lastIndexOf(':');
  return { host: h.slice(0, i), port: Number(h.slice(i + 1)) };
});
const parts = {
  user: decodeURIComponent(m[1]),
  password: decodeURIComponent(m[2]),
  database: decodeURIComponent(m[4]),
  sslmode: q.get('sslmode'),
  caPath: q.get('sslrootcert'),
  hosts,
  connectTimeout: Number(q.get('connect_timeout')),
  tcpUserTimeoutMs: Number(q.get('tcp_user_timeout')),
};
if (url(parts) !== u) {
  console.error('the panel would print another string than conninfo');
  process.exit(3);
}
const code = snippets(parts).find((s) => s.id === 'node-pg').code;
fs.writeFileSync(new URL('./snippet.mjs', import.meta.url), code + '\n');
