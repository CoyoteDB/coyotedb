// Update CoyoteDB: every computer in the safe order (copies, witnesses, the
// main computer last), the version each runs, and for the next one the line
// to paste (GET /v1/update, §15a). Follows the live status, so a computer is
// ticked off when it comes back on the new version. The panel never checks
// the internet for a new version: the person types it.
import type { JSX } from 'preact';
import { useEffect, useMemo, useState } from 'preact/hooks';
import { api, errorMessage } from '../api/client';
import type { UpdateInfo } from '../api/types';
import * as I from '../components/icons';
import { CodeBlock, Notice } from '../components/ui';
import { useStore } from '../lib/store';
import { cleanVersion, commonVersion, inferTarget, newerThan, planUpdate, updateLine, type UpdatePlan, type UpdateRole, type UpdateRow, type UpdateWait } from '../lib/update';
import { store } from '../state';

const ROLE_WORD: Record<UpdateRole, string> = { copy: 'copy', witness: 'witness', main: 'main computer' };

function External({ href, children }: { href: string; children: string }) {
  return (
    <a href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

export function Update() {
  const status = useStore(store, (s) => s.status);
  const version = useStore(store, (s) => s.version);
  const inDocker = !!version?.container;
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [infoErr, setInfoErr] = useState('');
  /** What the person typed; null until they type (the field then shows the version found by itself). */
  const [typed, setTyped] = useState<string | null>(null);

  useEffect(() => {
    api.update().then(setInfo, (e) => setInfoErr(errorMessage(e)));
  }, []);

  const auto = useMemo(() => {
    if (!status) return null;
    const inferred = inferTarget(status);
    if (inferred) return { version: inferred.version, hint: `${inferred.from} already runs it.` };
    const common = commonVersion(status);
    return common ? { version: common, hint: '' } : null;
  }, [status]);

  const head = (
    <div class="page-head">
      <h1>Update CoyoteDB</h1>
      <p>
        One computer at a time, in this order: the copies, then the witnesses, the main computer last. Run too early on the main computer, the line refuses and says which
        computer is next.
      </p>
    </div>
  );
  if (!status) {
    return (
      <>
        {head}
        <div class="skeleton" style={{ height: '240px' }} aria-label="Loading" />
      </>
    );
  }

  const field = typed ?? auto?.version ?? '';
  const clean = field.trim() ? cleanVersion(field) : null;
  const newer = clean ? newerThan(status, clean) : null;
  const target = clean && !newer ? clean : '';
  let problem = '';
  if (field.trim() && !clean) problem = 'Type the version like this: 0.3.3';
  else if (newer) problem = `${newer.name} already runs ${newer.version}, which is newer. Type ${newer.version} or a newer version.`;
  const hint = typed === null && auto?.hint ? auto.hint : field.trim() ? '' : 'Type the version you are updating to.';

  const plan = planUpdate(status, target);

  return (
    <>
      {head}
      <section class="panel">
        <div class="field up-field">
          <h2 class="section-title">
            <label for="up-version">New version</label>
          </h2>
          <div class="up-version-row">
            <input
              id="up-version"
              class="input mono"
              value={field}
              placeholder="0.3.3"
              inputMode="decimal"
              autoComplete="off"
              autoCapitalize="off"
              spellcheck={false}
              aria-invalid={problem ? 'true' : undefined}
              aria-describedby="up-version-msg"
              onInput={(e) => setTyped(e.currentTarget.value)}
            />
            {info && <External href={info.release_notes}>Release notes</External>}
          </div>
          <div id="up-version-msg" aria-live="polite">
            {problem ? (
              <p class="error">
                <I.Warn />
                {problem}
              </p>
            ) : (
              hint && <p class="hint">{hint}</p>
            )}
          </div>
        </div>
        <p class="muted small" style={{ margin: '12px 0 0' }}>
          The control panel does not look on the internet for new versions. The release notes list them.
        </p>
      </section>

      {infoErr && (
        <div class="section">
          <Notice kind="bad" role="alert" title="Could not load the update line">
            <p>{infoErr}</p>
          </Notice>
        </div>
      )}

      <section class="section panel" aria-labelledby="up-order-h">
        <h2 id="up-order-h" class="section-title">
          Your computers, in order
        </h2>
        <Messages plan={plan} inDocker={inDocker} />
        <ol class="steps up-list">
          {plan.rows.map((r) => (
            <Row key={r.id} r={r} plan={plan} info={info} inDocker={inDocker} />
          ))}
        </ol>
        {!inDocker && info && (
          <p class="small" style={{ margin: '16px 0 0' }}>
            CoyoteDB does not run in Docker on this computer, so there is no line to paste here. <External href={info.docs}>The update steps</External> show how, for each
            kind of install. Use the same order.
          </p>
        )}
      </section>
    </>
  );
}

function waitText(w: UpdateWait): string {
  if (w.kind === 'switching') return 'Wait until the switch-over has finished: the line refuses while one is happening.';
  if (w.kind === 'not_following') return `Wait until every computer is back: the line refuses while ${w.name} is not following the main computer.`;
  return `Wait until every computer is back: the line refuses while ${w.name} is not answering.`;
}

/** The notices above the list: done, wait, out of order, one computer alone. */
function Messages({ plan, inDocker }: { plan: UpdatePlan; inDocker: boolean }) {
  const items: JSX.Element[] = [];
  if (plan.allDone) {
    items.push(
      <Notice key="done" kind="good" role="status">
        <p>Every computer runs {plan.target}.</p>
      </Notice>,
    );
  }
  if (plan.wait) {
    items.push(
      <Notice key="wait" kind="warn" role="status">
        <p>{waitText(plan.wait)}</p>
      </Notice>,
    );
  }
  if (plan.wrongOrder) {
    items.push(
      <Notice key="order" kind="warn">
        <p>
          {plan.wrongOrder.main}, the main computer, already runs {plan.target}, but {plan.wrongOrder.copy} does not. Update {plan.wrongOrder.copy} next.
        </p>
      </Notice>,
    );
  }
  if (plan.alone && plan.next) {
    const main = plan.rows.find((r) => r.role === 'main');
    items.push(
      <Notice key="alone" kind="warn">
        <p>
          {main?.name ?? 'Your data computer'} holds the database alone, so the database is down while it restarts (usually under a minute).
          {inDocker && ' The line stops once to ask you to confirm; run it again with --yes, as it says.'}
        </p>
      </Notice>,
    );
  }
  return items.length > 0 ? <div class="up-messages">{items}</div> : null;
}

function Row({ r, plan, info, inDocker }: { r: UpdateRow; plan: UpdatePlan; info: UpdateInfo | null; inDocker: boolean }) {
  const cls = r.done ? 'done' : r.next ? 'active' : 'pending';
  const showLine = r.next && inDocker && !!info && !plan.wait;
  const line = showLine ? updateLine(info, plan.target, plan.confirmYes) : '';
  return (
    <li class={cls} aria-current={r.next ? 'step' : undefined}>
      <span class="s-icon" aria-hidden="true">
        {r.done ? <I.Check /> : r.next ? <I.Arrow /> : <I.Pending />}
      </span>
      <div class="up-row">
        <div class="up-head">
          <span class="s-label">{r.name}</span>
          {r.this && <span class="tag neutral">This computer</span>}
          <span class="up-meta">
            {ROLE_WORD[r.role]} · {r.versionText}
            {r.done && <span class="visually-hidden"> (updated)</span>}
            {r.next && <span class="visually-hidden"> (next)</span>}
          </span>
        </div>
        {showLine && (
          <div class="up-next">
            <p class="up-say">On {r.name}, paste:</p>
            <CodeBlock title="Terminal" code={line} what="line">
              <span class="prompt">$ </span>
              {line}
            </CodeBlock>
            {r.role === 'main' && plan.hasCopies && <p class="small">It first switches the main computer over to an updated copy, by itself.</p>}
            {plan.confirmYes && (
              <p class="small">
                {r.name} runs a version that cannot see which version the others run, so the line asks you to confirm that you updated them; <code>--yes</code> is that
                confirmation.
              </p>
            )}
            <p class="muted small">
              More than one CoyoteDB container on that computer? Add <code>--name CONTAINER</code> (<code>docker ps</code> shows them).
            </p>
          </div>
        )}
      </div>
    </li>
  );
}
