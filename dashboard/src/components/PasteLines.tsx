// One line to paste on the new computer (POST /v1/invites `paste`, internal/agent/paste.go):
// the line installs the background service and joins with the code, which travels through
// a pipe (`echo CODE | coyote witness`), never as a command's argument (D50).
import { useState } from 'preact/hooks';
import type { Paste, Role } from '../api/types';
import { lineFor, PLACES, type PlaceId } from '../lib/paste';
import { CodeBlock } from './ui';

export function PasteLines({ paste, role, inDocker }: { paste: Paste; role: Role; inDocker: boolean }) {
  const [place, setPlace] = useState<PlaceId>(inDocker ? 'docker' : 'unix');
  const witness = role === 'witness';
  const line = lineFor(paste, place);
  const places = PLACES.filter((s) => s.id !== 'desktop' || !!paste.docker_desktop);
  return (
    <div>
      <p class="ink2" style={{ margin: '0 0 12px' }}>
        Paste one line in a terminal there. It {witness ? 'joins' : 'joins, copies the data'} and starts again by itself after a restart.
      </p>
      <div class="tabs" role="tablist" aria-label="Kind of computer">
        {places.map((s) => (
          <button
            key={s.id}
            role="tab"
            type="button"
            id={`place-${s.id}`}
            aria-selected={s.id === place}
            aria-controls="paste-line"
            tabIndex={s.id === place ? 0 : -1}
            onClick={() => setPlace(s.id)}
            onKeyDown={(e) => {
              const i = places.findIndex((x) => x.id === place);
              if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
                const n = places[(i + (e.key === 'ArrowRight' ? 1 : places.length - 1)) % places.length]!;
                setPlace(n.id);
                document.getElementById(`place-${n.id}`)?.focus();
              }
            }}
          >
            {s.label}
          </button>
        ))}
      </div>
      <div id="paste-line" role="tabpanel" aria-labelledby={`place-${place}`}>
        <CodeBlock
          title={place === 'desktop' ? 'Mac Terminal, or PowerShell on Windows' : 'Terminal'}
          code={line}
          what="line"
        >
          <span class="prompt">$ </span>
          {line}
        </CodeBlock>
        <p class="muted small" style={{ margin: '10px 0 0' }}>
          {place === 'unix' && 'CoyoteDB must be installed there first. The line asks for that computer’s password: installing the background service needs administrator rights.'}
          {place === 'unix' && (
            <>
              <br />
              {paste.docker_desktop
                ? 'On a Mac or Windows: use the Docker Desktop line, or the window-only line below.'
                : 'On a Mac or Windows: use the window-only line below.'}
            </>
          )}
          {place === 'docker' &&
            'Needs Docker on Linux (64-bit Intel/AMD or ARM). Nothing else to install. On a Mac or Windows with Docker Desktop, use the Docker Desktop line.'}
          {place === 'desktop' &&
            'For Docker Desktop on a Mac or Windows: paste it in the Mac Terminal, or in PowerShell on Windows (not cmd). Port 7481 of that computer must be free and reachable from your other computers; your database finds the address it sees that computer at, and the container takes that computer’s name, so there is nothing to fill in.'}
        </p>
        {(place === 'docker' || place === 'desktop') && (
          <>
            <p class="small" style={{ margin: '10px 0 0' }}>
              <strong>Run it on the other computer, not on this one.</strong> Two on one computer do not keep you up: if it stops, both stop. And where this CoyoteDB
              publishes {witness ? 'port 7481' : 'ports 5432 and 7481'}, as CoyoteDB’s Docker lines do, the line stops with “port is already allocated”.
            </p>
          </>
        )}
      </div>
      {(place === 'docker' || place === 'desktop') && (
          <>
            {paste.docker_name && (
              <details style={{ marginTop: '10px' }}>
                <summary class="linkish">If it did not work</summary>
                <p class="muted small" style={{ margin: '8px 0' }}>
                  When the line stops with an error (for example “port is already allocated”), Docker can leave a container behind that never started, and the next try
                  stops with “name is already in use”. Remove it on that computer, then paste the line again:
                </p>
                <CodeBlock title="Terminal" code={`docker rm ${paste.docker_name}`} what="command">
                  <span class="prompt">$ </span>
                  docker rm {paste.docker_name}
                </CodeBlock>
                <p class="muted small" style={{ margin: '8px 0 0' }}>
                  Without <code>-f</code>, Docker removes only a container that is not running, so it cannot remove a CoyoteDB that runs. Its data volume is kept.
                </p>
              </details>
            )}
          </>
      )}
      {place !== 'docker' && (
        <details style={{ marginTop: '12px' }}>
          <summary class="linkish">Mac, Windows or Linux, in that window only (no administrator rights needed)</summary>
          <p class="muted small" style={{ margin: '8px 0' }}>
            CoyoteDB must be installed there first. Paste it in Terminal, PowerShell or cmd. It stops when the window closes
            {paste.docker_desktop ? '; on a Mac or Windows, the Docker Desktop line is the way to have it start again by itself.' : ' and does not start again after a restart.'}
          </p>
          <CodeBlock title="Terminal, PowerShell or cmd" code={paste.window} what="line">
            <span class="prompt">$ </span>
            {paste.window}
          </CodeBlock>
        </details>
      )}
    </div>
  );
}

/** Where a witness can run: the three realistic places, and which line fits each. */
export function WitnessPlaces() {
  return (
    <div>
      <ul class="consequences" style={{ margin: '6px 0 0' }}>
        <li>
          <strong>The computer your app runs on</strong>, when it is not one of your data computers. It is often on all the time anyway. Use its line: Linux, Docker on Linux,
          or Docker Desktop (on a Mac or Windows: the Docker Desktop line, or the window-only line).
        </li>
        <li>
          <strong>A small always-on computer</strong> at home or in the office: a mini PC, a home server or a NAS that runs Docker. Use the Linux or Docker line.
        </li>
        <li>
          <strong>A cheap rented server</strong>: the smallest size of any provider is enough, and it can be with a different provider than your data computers. Use the Docker line (or
          the Linux one).
        </li>
      </ul>
      <p class="muted small" style={{ margin: '8px 0 0' }}>
        It needs little memory and almost no disk. It must reach your data computers on port 7481, and they must reach it on its own port 7481.
      </p>
    </div>
  );
}
