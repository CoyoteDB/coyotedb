// Coding agents (D71): `coyote mcp` over stdio, set up per project folder
// with `coyote agent-setup`. Nothing to switch on here and no keys: the
// coding tool starts the server on a computer of this database, which
// reads its access from the data folder like every coyote command. This
// page only explains, so it calls no API.
import { Fragment, type ComponentChildren } from 'preact';
import { ContainerNote } from '../components/ContainerNote';
import { A, CodeBlock, Notice } from '../components/ui';
import { containerRef, dockerCopyCa } from '../lib/docker';
import { hasFeature } from '../lib/features';
import { useStore } from '../lib/store';
import { store } from '../state';
import { Later } from './Backups';

/** The tools `coyote agent-setup` writes for, and where (cmd/coyote/agentsetup.go). */
const TOOLS: { name: string; files: string[]; note: string }[] = [
  { name: 'Claude Code', files: ['.mcp.json'], note: 'asks you once to allow it' },
  { name: 'Codex', files: ['.codex/config.toml'], note: 'read in projects Codex trusts' },
  { name: 'Cursor', files: ['.cursor/mcp.json'], note: 'turn it on when Cursor asks' },
  // One entry for two tools (D85): each reads only its own file, so both are written.
  {
    name: 'Antigravity / Gemini CLI',
    files: ['.agents/mcp_config.json', '.gemini/settings.json'],
    note: 'the first for Antigravity (agy), the second for Gemini CLI; allow the tools when it asks',
  },
  { name: 'Grok Build', files: ['.grok/config.toml'], note: 'read in folders Grok trusts' },
  { name: 'OpenCode', files: ['opencode.json'], note: 'OpenCode 2 or newer' },
  { name: 'VS Code (Copilot)', files: ['.mcp.json'], note: 'the same file as Claude Code; with --tools vscode' },
  { name: 'Instructions', files: ['AGENTS.md'], note: 'also CLAUDE.md or GEMINI.md where those tools read it' },
];

/** The container name of the Docker commands this program prints (container.go dockerJoin). */
const DOCKER_EXEC = 'docker exec -i coyote coyote mcp';

function Cmd({ code, title = 'Terminal, in your project folder' }: { code: string; title?: string }) {
  return (
    <CodeBlock title={title} code={code} what="command">
      <span class="prompt">$ </span>
      {code}
    </CodeBlock>
  );
}

function Step({ n, title, children }: { n: number; title: string; children: ComponentChildren }) {
  return (
    <section class="section panel" aria-labelledby={`ag-${n}`}>
      <h2 id={`ag-${n}`} class="section-title">
        <span class="muted">{n}.</span> {title}
      </h2>
      {children}
    </section>
  );
}

export function Agents() {
  const version = useStore(store, (st) => st.version);
  const head = (
    <div class="page-head">
      <h1>Coding agents</h1>
      <p>
        Let AI coding tools such as Claude Code, Codex or Cursor use this database while they build your app: see whether it is healthy, look at the tables and ask
        read-only questions. The tool talks to CoyoteDB on one of your computers; no key or password goes into your project.
      </p>
    </div>
  );
  if (!version) return <>{head}<div class="skeleton" style={{ height: '200px' }} aria-label="Loading" /></>;
  if (!hasFeature(version, 'agents')) {
    return (
      <>
        {head}
        <Later what="Coding agents">
          <p class="ink2" style={{ margin: 0 }}>
            This version of CoyoteDB does not include it. Until then, give your agent the connection details from <A href="/connect">Connect your app</A>.
          </p>
        </Later>
      </>
    );
  }
  return version.container ? <InDocker head={head} containerId={version.container_id ?? null} /> : <OnComputer head={head} />;
}

function OnComputer({ head }: { head: ComponentChildren }) {
  return (
    <>
      {head}
      <Step n={1} title="Run one command in your project folder">
        <p class="ink2">On a computer that runs CoyoteDB for this database, open a terminal in the folder of your app’s code and run:</p>
        <Cmd code="coyote agent-setup" />
        <p class="ink2" style={{ marginTop: '12px', marginBottom: 0 }}>
          It writes the settings for the coding tools it finds in that folder, and asks whether they may make changes. Then restart the coding tool there. Run{' '}
          <code>coyote agent-setup --dry-run</code> first to see exactly what it would write.
        </p>
      </Step>

      <Step n={2} title="Read only, unless you say yes">
        <p class="ink2">
          Out of the box a coding tool can only look: status, tables, read-only questions and the connection string. To let it create databases and users and change
          tables, answer yes when it asks, or run:
        </p>
        <Cmd code="coyote agent-setup --allow-writes" />
        <p class="ink2" style={{ marginTop: '12px' }}>Deleting data always needs your yes, even then. To make it read only again:</p>
        <Cmd code="coyote agent-setup --read-only" />
      </Step>

      <Step n={3} title="Which tools">
        <Tools />
        <p class="muted small" style={{ marginBottom: 0 }}>
          Only CoyoteDB’s own entry in each file is written; the rest stays as it is. No password or connection string goes into them.
        </p>
        <p class="muted small" style={{ marginBottom: 0 }}>
          Another tool? Run <code>coyote agent-setup --print</code>: it shows the command and arguments to give any tool that speaks MCP.
        </p>
      </Step>

      <Step n={4} title="Undo">
        <p class="ink2">In the same folder, this takes CoyoteDB’s entries out of those files again. Restart the coding tools afterwards.</p>
        <Cmd code="coyote agent-setup --remove" />
      </Step>
    </>
  );
}

// In Docker (D68) the program runs in the container, so `agent-setup` cannot
// write into the project folder on the host (it says so and writes nothing):
// the coding tool starts the server inside the container instead. Checked
// end to end by test/docker TestDockerMCP.
const DOCKER_ARGS = DOCKER_EXEC.split(' ').slice(1);
const CURSOR_JSON = `{
  "mcpServers": {
    "coyotedb": { "command": "docker", "args": ${JSON.stringify(DOCKER_ARGS).replaceAll(',', ', ')} }
  }
}`;
// The coding tool keeps the command above in its settings, so it names the
// container by its name: an ID changes when the container is made again
// (D89). A one-time copy line can use the ID.

function InDocker({ head, containerId }: { head: ComponentChildren; containerId: string | null }) {
  return (
    <>
      {head}
      <Notice kind="info" title="CoyoteDB runs in Docker here">
        <p>
          The coding tool starts the server inside the container, so you add it to the tool yourself instead of running <code>coyote agent-setup</code>. Do this on a
          computer whose container runs CoyoteDB for this database. The commands below name the container <code>coyote</code>, as CoyoteDB’s Docker commands do. If
          yours has another name (for example <code>coyote-try-node1-1</code>), put that name in place of <code>coyote</code>:{' '}
          <code>docker ps</code> shows it.
        </p>
      </Notice>
      <Step n={1} title="Add it to your coding tool">
        <p class="ink2">For Claude Code, in the folder of your app’s code:</p>
        <Cmd code={`claude mcp add coyotedb -- ${DOCKER_EXEC}`} />
        <p class="ink2" style={{ marginTop: '12px' }}>For Codex:</p>
        <Cmd code={`codex mcp add coyotedb -- ${DOCKER_EXEC}`} title="Terminal" />
        <p class="ink2" style={{ marginTop: '12px' }}>
          For Cursor, add this to <code>.cursor/mcp.json</code> in the folder of your app’s code (keep any other servers in it):
        </p>
        <CodeBlock title=".cursor/mcp.json" code={CURSOR_JSON} what="settings" />
        <p class="ink2" style={{ marginTop: '12px', marginBottom: 0 }}>
          For other tools, add an MCP server named <code>coyotedb</code> that starts the command <code>docker</code> with the arguments{' '}
          <code>{DOCKER_ARGS.join(' ')}</code>. Then restart the tool.
        </p>
      </Step>
      <Step n={2} title="Read only, unless you say yes">
        <p class="ink2">
          Out of the box a coding tool can only look: status, tables, read-only questions and the connection string. To let it create databases and users and change
          tables, add <code>--allow-writes</code> at the end of the command (<code>{DOCKER_EXEC} --allow-writes</code>). For Claude Code, take the old entry out first:
        </p>
        <Cmd code="claude mcp remove coyotedb" />
        <div style={{ marginTop: '8px' }}>
          <Cmd code={`claude mcp add coyotedb -- ${DOCKER_EXEC} --allow-writes`} />
        </div>
        <p class="ink2" style={{ marginTop: '12px', marginBottom: 0 }}>
          Deleting data always needs your yes, even then. New database users can only be made through the main computer’s container.
        </p>
      </Step>
      <Step n={3} title="Your app needs the certificate">
        <p class="ink2">
          Your app runs outside the container, so it needs its own copy of this database’s certificate (it is not a secret). The coding tool gets it with the
          connection string and can save it in your project. To copy it yourself:
        </p>
        <Cmd code={dockerCopyCa('/data/coyote/ca.crt', containerRef(containerId))} />
        <p class="ink2" style={{ marginTop: '12px', marginBottom: 0 }}>
          Then set <code>sslrootcert</code> in the connection string to that file. <ContainerNote id={containerId} />
        </p>
      </Step>
      <Step n={4} title="Undo">
        <p class="ink2">For Claude Code:</p>
        <Cmd code="claude mcp remove coyotedb" />
        <p class="ink2" style={{ marginTop: '12px', marginBottom: 0 }}>
          For other tools, delete the <code>coyotedb</code> server from their MCP settings.
        </p>
      </Step>
    </>
  );
}

function Tools() {
  return (
    <ul class="timeline" aria-label="Tools coyote agent-setup sets up">
      {TOOLS.map((t) => (
        <li key={t.name}>
          <span class="t-icon info" aria-hidden="true" />
          <div>
            <strong>{t.name}</strong>
            <div class="muted small">
              {t.files.map((f, i) => (
                <Fragment key={f}>
                  {i > 0 && ' and '}
                  <code>{f}</code>
                </Fragment>
              ))}
              {t.note && ` · ${t.note}`}
            </div>
          </div>
        </li>
      ))}
    </ul>
  );
}
