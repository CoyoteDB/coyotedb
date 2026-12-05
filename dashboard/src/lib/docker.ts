// Commands for a computer whose CoyoteDB runs in Docker (GET /v1/version
// `container`, D68). Such a command names this container by its ID when the
// agent knows it (`container_id`, D89: Docker accepts the 12-character ID
// wherever a name goes), else by the name the Docker commands CoyoteDB
// prints give it (internal/agent/paste.go dockerPasteName, docker.md):
// `coyote` for a data computer, `coyote-witness` for a witness. Someone who
// named theirs differently sees it in `docker ps`, which every page that
// prints one of these says.
import type { Role } from '../api/types';

export const DOCKER_NAME = 'coyote';
export const DOCKER_WITNESS_NAME = 'coyote-witness';

/** The container name the Docker commands give a computer of this role. */
export function containerName(role?: Role | null): string {
  return role === 'witness' ? DOCKER_WITNESS_NAME : DOCKER_NAME;
}

/** This container in a command: its ID when known (D89), else the name the Docker commands give it. */
export function containerRef(id?: string | null, role?: Role | null): string {
  return id || containerName(role);
}

/** `coyote ARGS` as typed on this computer: inside the container (named ref, see containerRef) when it runs in Docker. */
export function coyoteCmd(args: string, inDocker: boolean, ref?: string | null, interactive = false): string {
  return inDocker ? `docker exec${interactive ? ' -it' : ''} ${ref || DOCKER_NAME} coyote ${args}` : `coyote ${args}`;
}

/** Copies the cluster's CA certificate out of the container (named ref) into the current folder. */
export function dockerCopyCa(caFile: string, ref?: string | null): string {
  return `docker cp ${ref || DOCKER_NAME}:${caFile} ./coyote-ca.crt`;
}

/**
 * A host a computer outside Docker may not be able to use: a bare name with
 * no dot that is not an address, such as the try-it compose file's `node1`,
 * which only containers on that compose network know (seen 2026-12-04).
 */
export function containerOnlyName(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, '');
  if (h.includes('.') || h.includes(':') || h.toLowerCase() === 'localhost') return false;
  return /^[a-z0-9-]+$/i.test(h) && !/^\d+$/.test(h);
}

/** "127.0.0.1:5433" / "[fd00::1]:5432" as host and port (null when it is not HOST:PORT). */
export function splitHostPort(hp: string): { host: string; port: number } | null {
  const m = /^(?:\[([^\]]+)\]|([^:[\]]+)):(\d{1,5})$/.exec(hp.trim());
  if (!m) return null;
  const port = Number(m[3]);
  return port > 0 && port < 65536 ? { host: (m[1] ?? m[2])!, port } : null;
}

/**
 * The hosts an app outside the container uses (GET /v1/connection
 * `outside`, D89): the ones `coyote conninfo` prints. null when the page
 * should keep the cluster's own hosts: not in a container, or no address
 * outside is known here.
 */
export function outsideHosts(outside: { hosts: string[] } | undefined | null): { node: string; host: string; port: number; this: boolean; reachable: boolean }[] | null {
  if (!outside) return null;
  const out = outside.hosts.map(splitHostPort).filter((h) => h !== null).map((h) => ({ node: '', host: h.host, port: h.port, this: false, reachable: true }));
  return out.length > 0 ? out : null;
}

// The unreachable page has no agent to ask, so the last answer is kept
// here (the sign-in page asks GET /v1/sign-in-help, and falls back to this).
const KEY = 'coyote.container';
const ID_KEY = 'coyote.container_id';

/** Remembers whether this agent runs in a container, and its ID (called when the version or the sign-in help loads). */
export function rememberContainer(container: string | undefined, id?: string): void {
  try {
    localStorage.setItem(KEY, container ? container : 'none');
    if (container && id) localStorage.setItem(ID_KEY, id);
    else localStorage.removeItem(ID_KEY);
  } catch {
    // Storage off (private window): the sign-in page then shows both commands.
  }
}

/** true: in a container; false: not; null: not known (never signed in from this browser). */
export function rememberedContainer(): boolean | null {
  try {
    const v = localStorage.getItem(KEY);
    return v === null ? null : v !== 'none';
  } catch {
    return null;
  }
}

/** The remembered container ID, or null. */
export function rememberedContainerId(): string | null {
  try {
    const v = localStorage.getItem(ID_KEY);
    return v && /^[0-9a-f]{12}$/.test(v) ? v : null;
  } catch {
    return null;
  }
}
