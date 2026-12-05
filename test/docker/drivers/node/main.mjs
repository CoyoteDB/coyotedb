// The Node.js · pg app TestDockerDrivers runs in its own container,
// outside the cluster's containers: snippet.mjs is the Connect page's code
// (gen.mjs), and this app uses its query() for one numbered insert every
// 200 ms. A failed write is logged and the loop goes on. Log lines: see
// ../pgxapp.
import fs from 'node:fs';
import { query } from './snippet.mjs';

const log = (s) => fs.appendFileSync(process.env.LOG, s + '\n');
const r = await query('SELECT ssl::text AS s FROM pg_stat_ssl WHERE pid = pg_backend_pid()');
log('tls ' + r.rows[0].s);
for (let n = 1; ; n++) {
  try {
    await query('INSERT INTO drv (snippet, n) VALUES ($1, $2)', [process.env.SNIPPET, n]);
    log(`ack ${n} ${Date.now()}`);
  } catch (e) {
    log(`err ${n} ${Date.now()} ${String(e.message).replace(/\n/g, ' ')}`);
  }
  await new Promise((res) => setTimeout(res, 200));
}
