// Full-page states: loading, signed out, agent unreachable, left the cluster.
import { useEffect, useState } from 'preact/hooks';
import { api, errorMessage } from '../api/client';
import { CodeBlock, Logo, Notice } from '../components/ui';
import { ContainerNote } from '../components/ContainerNote';
import { containerRef, coyoteCmd, DOCKER_NAME, rememberContainer, rememberedContainer, rememberedContainerId } from '../lib/docker';
import { useStore } from '../lib/store';
import { refreshSetup, store } from '../state';

function Frame({ children }: { children: preact.ComponentChildren }) {
  return (
    <main class="state-page" id="main">
      <div class="state-card">
        <Logo />
        {children}
      </div>
    </main>
  );
}

export function LoadingPage() {
  return (
    <Frame>
      <h1 class="visually-hidden">Loading</h1>
      <div aria-busy="true" aria-live="polite" class="stack">
        <div class="skeleton" style={{ height: '44px', width: '70%' }} />
        <div class="skeleton" style={{ height: '18px', width: '90%' }} />
        <div class="skeleton" style={{ height: '18px', width: '60%' }} />
        <span class="visually-hidden">Loading the control panel…</span>
      </div>
    </Frame>
  );
}

export function SignInPage() {
  const conn = useStore(store, (s) => s.conn);
  const err = useStore(store, (s) => s.signinError);
  const hadSession = useStore(store, (s) => s.status !== null || s.setup !== null);
  return (
    <Frame>
      <h1>{conn === 'signin_failed' ? 'That link did not work' : hadSession ? 'Your session ended' : 'Open the control panel from CoyoteDB'}</h1>
      {conn === 'signin_failed' ? (
        <Notice kind="warn">
          <p>{err}</p>
        </Notice>
      ) : (
        <p class="lede">
          {hadSession
            ? 'For safety, a control panel session lasts at most a day, and ends when CoyoteDB restarts.'
            : 'For safety, the control panel only opens from a one-time link that CoyoteDB makes for you.'}
        </p>
      )}
      <SignInCommand />
    </Frame>
  );
}

interface DockerKnown {
  /** true: in Docker; false: not; null: not known. */
  docker: boolean | null;
  /** The container's ID, when known (D89). */
  id: string | null;
}

/** Whether this agent runs in Docker, and its container ID: from this session if there was one, else as remembered by this browser. */
function inDockerKnown(): DockerKnown {
  const v = store.get().version;
  if (v) return { docker: !!v.container, id: v.container_id ?? null };
  const docker = rememberedContainer();
  return { docker, id: docker ? rememberedContainerId() : null };
}

/**
 * inDockerKnown, after asking the agent: GET /v1/sign-in-help needs no
 * session (D89), so even a browser that never signed in gets the one
 * command this computer needs. Until it answers (or if it cannot), the
 * remembered answer.
 */
function useDockerKnown(): DockerKnown {
  const [help, setHelp] = useState<DockerKnown | null>(null);
  useEffect(() => {
    if (store.get().version) return;
    let live = true;
    api.signInHelp().then(
      (h) => {
        rememberContainer(h.container, h.container_id);
        if (live) setHelp({ docker: !!h.container, id: h.container_id ?? null });
      },
      () => {
        // Not answering: the remembered answer stays.
      },
    );
    return () => {
      live = false;
    };
  }, []);
  return help ?? inDockerKnown();
}

function Terminal({ cmd }: { cmd: string }) {
  return (
    <CodeBlock title="Terminal" code={cmd} what="command">
      <span class="prompt">$ </span>
      {cmd}
    </CodeBlock>
  );
}

/** The command that makes a new sign-in link, in the form this computer needs (D68: in Docker it runs inside the container). */
function SignInCommand() {
  const { docker, id } = useDockerKnown();
  const ref = containerRef(id);
  const name = <ContainerNote id={id} />;
  if (docker === true)
    return (
      <>
        <p style={{ marginTop: '24px' }}>CoyoteDB runs in Docker here. On the computer that runs the container, open a terminal and run:</p>
        <Terminal cmd={coyoteCmd('dashboard', true, ref)} />
        <p class="muted small" style={{ marginTop: '14px' }}>
          It prints a link: open it in a browser on that computer. Each link works once, for two minutes, so nobody else can reuse it. Setting it up for the first time? The
          first link is in <code>docker logs {ref}</code>. {name}
        </p>
      </>
    );
  return (
    <>
      <p style={{ marginTop: '24px' }}>On this computer, open a terminal and run:</p>
      <Terminal cmd={coyoteCmd('dashboard', false)} />
      <p class="muted small" style={{ marginTop: '14px' }}>
        It opens your browser signed in. Each link works once, for two minutes, so nobody else can reuse it.
      </p>
      {docker === null && (
        <>
          <p style={{ marginTop: '20px' }}>If CoyoteDB runs in Docker, run this instead, on the computer that runs the container, and open the link it prints:</p>
          <Terminal cmd={coyoteCmd('dashboard', true)} />
          <p class="muted small" style={{ marginTop: '14px' }}>
            The first time, the link is in <code>docker logs {DOCKER_NAME}</code>. {name}
          </p>
        </>
      )}
    </>
  );
}

export function UnreachablePage() {
  const { docker, id } = inDockerKnown();
  return (
    <Frame>
      <h1>CoyoteDB isn’t answering</h1>
      <p class="lede">This page comes from the CoyoteDB program on this computer, and it has stopped responding.</p>
      <div class="stack" style={{ '--gap': '12px', marginTop: '20px' }}>
        <p>Things to try:</p>
        <ul class="consequences">
          <li>Wait a moment: if it was restarting, this page reconnects by itself.</li>
          <li>
            Check that it is running: <code>{coyoteCmd('status', docker === true, containerRef(id))}</code>{docker === null && (
              <>
                {' '}(in Docker: <code>{coyoteCmd('status', true)}</code>)
              </>
            )}
          </li>
          <li>
            If you opened this on another device, check that the device can reach this computer (VPN on, same network).
          </li>
        </ul>
      </div>
      <p class="muted small" role="status">Trying again every few seconds…</p>
    </Frame>
  );
}

export function LeftPage() {
  const setup = useStore(store, (s) => s.setup);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const removed = setup?.state === 'removed';
  return (
    <Frame>
      <h1>{removed ? 'This computer was removed from its cluster' : 'This computer left its cluster'}</h1>
      <p class="lede">
        Its database is stopped. The data it had is still on this computer{setup?.removed_reason ? ` (${setup.removed_reason})` : ''}.
      </p>
      <p>You can set this computer up again: start a new database, or join one with an invite code. The old data is moved aside, not deleted.</p>
      {err && (
        <Notice kind="bad" role="alert">
          <p>{err}</p>
        </Notice>
      )}
      <div class="btn-row" style={{ marginTop: '20px' }}>
        <button
          type="button"
          class="btn"
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            setErr('');
            try {
              await api.resetSetup();
              await refreshSetup();
            } catch (e) {
              setErr(errorMessage(e));
            } finally {
              setBusy(false);
            }
          }}
        >
          Set up this computer again
        </button>
      </div>
    </Frame>
  );
}
