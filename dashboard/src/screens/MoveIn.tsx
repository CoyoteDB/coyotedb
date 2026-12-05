// Move a database in (API.md §13a, D72): paste the old database's
// connection string, see what CoyoteDB found in plain words, pick "copy
// once" or "keep in sync", follow the copy, switch, and learn what to
// change in the app. The connection string lives only in this component's
// memory: never in the address bar, browser storage or a log.
import type { ComponentChildren } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { api, ApiError, errorMessage } from '../api/client';
import type { Connection, MigrateCheck, MigrateCode, MigrateJob, MigrateLive, MigrateView } from '../api/types';
import * as I from '../components/icons';
import { A, Busy, CodeBlock, ConfirmDialog, LinkButton, Notice, toast, useNow } from '../components/ui';
import { hasFeature } from '../lib/features';
import { ago, duration } from '../lib/format';
import {
  APP_STEP,
  behindText,
  CANCEL_TITLE,
  HOME_LINE,
  HOME_TEXT,
  jobTitle,
  LEFT_NOTHING,
  LEFT_NOTHING_LIVE,
  liveHeadline,
  liveMessage,
  maskSource,
  MODE_LIVE_LINE,
  MODE_LIVE_TITLE,
  MODE_ONCE_LINE,
  MODE_ONCE_TITLE,
  nextStep,
  NOT_CARRIED,
  notMainLine,
  PAGE_LEDE,
  PAGE_TITLE,
  phaseText,
  progressPct,
  progressText,
  PROVIDERS,
  recommendation,
  SOURCE_SAFE,
  moveBesideCommand,
  sourceShapeProblem,
  STOPPED_APP,
  WITNESS_TEXT,
} from '../lib/migrate';
import { partsFor, url } from '../lib/snippets';
import { useStore } from '../lib/store';
import { store } from '../state';

type Load = { state: 'loading' } | { state: 'ok'; data: MigrateView } | { state: 'witness'; text: string } | { state: 'later' } | { state: 'error'; error: string };

const POLL_MS = 1500;

function Head() {
  return (
    <div class="page-head">
      <h1>{PAGE_TITLE}</h1>
      <p>{PAGE_LEDE}</p>
    </div>
  );
}

export function MoveIn() {
  const version = useStore(store, (s) => s.version);
  const [load, setLoad] = useState<Load>({ state: 'loading' });
  // The old database's connection string: in memory only, for this page.
  const [source, setSource] = useState('');
  // A finished job the person has put aside ("Move another" / "Start over").
  const [dismissed, setDismissed] = useState('');
  const seq = useRef(0);

  const reload = async () => {
    if (version && !hasFeature(version, 'migrate')) {
      setLoad({ state: 'later' });
      return;
    }
    const n = ++seq.current;
    try {
      const d = await api.migrate();
      if (n === seq.current) setLoad({ state: 'ok', data: d });
    } catch (e) {
      if (n !== seq.current) return;
      if (e instanceof ApiError && e.code === 'not_data_node') setLoad({ state: 'witness', text: WITNESS_TEXT });
      else if (e instanceof ApiError && (e.code === 'not_yet_available' || e.status === 501)) setLoad({ state: 'later' });
      else setLoad((l) => (l.state === 'ok' ? l : { state: 'error', error: errorMessage(e) }));
    }
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => void reload(), [version]);
  // Poll while something runs, and after a failed look at the cluster
  // (the notice promises to try again by itself).
  const active = load.state === 'ok' && (load.data.job?.state === 'running' || !!load.data.live || !!load.data.busy || !!load.data.live_error);
  useEffect(() => {
    if (!active) return;
    const t = setInterval(() => void reload(), load.state === 'ok' && load.data.busy && !load.data.job && !load.data.live ? 5000 : POLL_MS);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, version]);
  // Forget the connection string when leaving the page.
  useEffect(() => () => setSource(''), []);

  if (load.state === 'loading')
    return (
      <div aria-busy="true">
        <Head />
        <div class="skeleton" style={{ height: '220px' }} />
        <span class="visually-hidden" role="status">
          Loading…
        </span>
      </div>
    );
  if (load.state === 'witness')
    return (
      <>
        <Head />
        <Notice kind="info" title="Not on this computer">
          <p>{load.text}</p>
        </Notice>
      </>
    );
  if (load.state === 'later')
    return (
      <>
        <Head />
        <p class="ink2">
          The version of CoyoteDB on this computer cannot move a database in from the control panel. Update it, or use <code>coyote migrate</code> in a terminal.
        </p>
      </>
    );
  if (load.state === 'error')
    return (
      <>
        <Head />
        <Notice kind="bad" title="Could not load this page" role="alert">
          <p>{load.error}</p>
          <button type="button" class="btn small ghost" onClick={() => void reload()}>
            Try again
          </button>
        </Notice>
      </>
    );

  const d = load.data;
  const job = d.job;
  const showJob = job && (job.state === 'running' || job.id !== dismissed) && !(job.kind === 'live' && job.state === 'done' && d.live);
  return (
    <>
      <Head />
      {d.busy && !(job && job.state === 'running') && (
        <div class="section">
          <Notice kind="warn" title="Another move is running" role="status">
            <p>Started by {d.busy.by}. Only one move into CoyoteDB runs at a time: wait for it to finish, then come back here. It can only be stopped where it was started.</p>
          </Notice>
        </div>
      )}
      {d.live_error && (
        <div class="section">
          <Notice kind="warn" title="Could not check CoyoteDB just now" role="status">
            <p>{d.live_error} This page tries again by itself.</p>
          </Notice>
        </div>
      )}
      {showJob && job ? (
        <JobPanel
          job={job}
          view={d}
          reload={reload}
          canRetry={!!source.trim() && (job.kind === 'once' || job.kind === 'live')}
          onDismiss={() => setDismissed(job.id)}
          onRetry={() => setDismissed(job.id)}
        />
      ) : d.live ? (
        <LivePanel live={d.live} reload={reload} />
      ) : (
        <Flow source={source} setSource={setSource} view={d} reload={reload} />
      )}
    </>
  );
}

// ---------------------------------------------------------------- the flow

function Flow({ source, setSource, view, reload }: { source: string; setSource: (s: string) => void; view: MigrateView; reload: () => Promise<void> }) {
  const [check, setCheck] = useState<MigrateCheck | null>(null);
  const [checkedFor, setCheckedFor] = useState('');
  const [checking, setChecking] = useState(false);
  const [checkErr, setCheckErr] = useState('');
  const [skip, setSkip] = useState<string[]>([]);
  const [replace, setReplace] = useState(false);
  const [mode, setMode] = useState<'once' | 'live' | null>(null);
  const [starting, setStarting] = useState(false);
  const [startErr, setStartErr] = useState<{
    title: string;
    text: string;
  } | null>(null);
  const [confirmReplace, setConfirmReplace] = useState(false);
  const version = useStore(store, (s) => s.version);
  const inDocker = !!version?.container;
  const shape = sourceShapeProblem(source);
  const editing = !check || checkedFor !== source;
  const masked = useMemo(() => maskSource(source), [source]);

  const edit = () => {
    setCheck(null);
    setCheckedFor('');
    setMode(null);
    setStartErr(null);
    requestAnimationFrame(() => document.getElementById('mi-src')?.focus());
  };

  const runCheck = async (o: { skip?: string[]; replace?: boolean } = {}) => {
    const sk = o.skip ?? skip;
    const rp = o.replace ?? replace;
    setChecking(true);
    setCheckErr('');
    setStartErr(null);
    try {
      const r = await api.checkMigrate({
        source,
        ...(sk.length ? { skip_extensions: sk } : {}),
        ...(rp ? { replace: true } : {}),
      });
      setCheck(r);
      setCheckedFor(source);
      if (r.ok) {
        const rec = recommendation(r);
        setMode((m) => (m === 'live' && !r.live?.possible ? 'once' : (m ?? rec.mode)));
      }
    } catch (e) {
      setCheckErr(errorMessage(e));
    } finally {
      setChecking(false);
    }
  };

  const start = async (confirm?: string) => {
    if (!mode) return;
    setStarting(true);
    setStartErr(null);
    try {
      await api.startMigrate({
        source,
        mode,
        ...(skip.length ? { skip_extensions: skip } : {}),
        ...(replace ? { replace: true, confirm_database: confirm ?? '' } : {}),
      });
      setConfirmReplace(false);
      await reload();
    } catch (e) {
      setConfirmReplace(false);
      if (e instanceof ApiError && e.code === 'live_not_main') {
        const main = typeof e.details?.main_node === 'string' ? e.details.main_node : view.main_node;
        setStartErr({ title: 'Not on this computer', text: notMainLine(main) });
      } else if (e instanceof ApiError && e.code === 'migrate_running') setStartErr({ title: 'Another move is running', text: e.message });
      else setStartErr({ title: 'The move did not start', text: errorMessage(e) });
      await reload();
    } finally {
      setStarting(false);
    }
  };

  return (
    <>
      <section class="panel" aria-labelledby="mi-src-h">
        <span class="label">Step 1</span>
        <h2 id="mi-src-h" class="section-title" style={{ marginTop: '6px' }}>
          The database to move
        </h2>
        {editing ? (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (source.trim() && !shape && !checking) void runCheck();
            }}
          >
            <div class="field">
              <label for="mi-src">Connection string of the old database</label>
              <textarea
                id="mi-src"
                class="textarea mi-src"
                rows={3}
                value={source}
                placeholder="postgresql://user:password@host:5432/dbname"
                autoComplete="off"
                autoCapitalize="off"
                autoCorrect="off"
                spellcheck={false}
                data-1p-ignore
                data-lpignore="true"
                aria-describedby="mi-src-hint mi-src-msg"
                aria-invalid={shape ? 'true' : undefined}
                onInput={(e) => setSource(e.currentTarget.value)}
              />
              <p id="mi-src-hint" class="hint">
                {SOURCE_SAFE}
                {inDocker && (
                  <>
                    {' '}CoyoteDB runs in Docker here: a database on this same computer is at <code>host.docker.internal</code> (Docker Desktop), not <code>localhost</code>.
                  </>
                )}
              </p>
              <div id="mi-src-msg" aria-live="polite">
                {shape ? (
                  <p class="error">
                    <I.Warn />
                    <span>{shape}</span>
                  </p>
                ) : masked ? (
                  <p class="hint mi-mask">
                    Will read from <code>{masked}</code>
                  </p>
                ) : null}
              </div>
            </div>
            <Where />
            {checkErr && (
              <div style={{ marginTop: '16px' }}>
                <Notice kind="bad" role="alert">
                  <p>{checkErr}</p>
                </Notice>
              </div>
            )}
            <div class="btn-row" style={{ marginTop: '20px' }}>
              <button type="submit" class="btn accent" disabled={!source.trim() || !!shape || checking}>
                <Busy busy={checking}>{checking ? 'Checking…' : 'Check it'}</Busy>
              </button>
              <span class="muted small">Nothing is copied or changed yet.</span>
            </div>
          </form>
        ) : (
          <div class="mi-picked">
            <code class="mi-mask">{masked}</code>
            <button type="button" class="btn small ghost" onClick={edit}>
              Change
            </button>
          </div>
        )}
      </section>

      {check && !editing && (
        <CheckResult
          check={check}
          checking={checking}
          skip={skip}
          setSkip={(s) => {
            setSkip(s);
            void runCheck({ skip: s });
          }}
          replace={replace}
          setReplace={(r) => {
            setReplace(r);
            void runCheck({ replace: r });
          }}
          recheck={() => void runCheck()}
          edit={edit}
          besideCmd={moveBesideCommand(source, inDocker, version?.container_id)}
        />
      )}

      {check && !editing && check.ok && (
        <section class="section panel" aria-labelledby="mi-mode-h">
          <span class="label">Step 2</span>
          <h2 id="mi-mode-h" class="section-title" style={{ marginTop: '6px' }}>
            How to move it
          </h2>
          <ModeChoice check={check} mode={mode} setMode={setMode} />
          {startErr && (
            <div style={{ marginTop: '16px' }}>
              <Notice kind="bad" title={startErr.title} role="alert">
                <p>{startErr.text}</p>
              </Notice>
            </div>
          )}
          <div class="btn-row" style={{ marginTop: '20px' }}>
            <button type="button" class="btn accent" disabled={!mode || starting || !!view.busy} onClick={() => (replace ? setConfirmReplace(true) : void start())}>
              <Busy busy={starting}>{mode === 'live' ? 'Start the live copy' : 'Start the move'}</Busy>
            </button>
            <span class="muted small">
              {mode === 'live' ? 'Your app keeps running. You switch later, on this page.' : 'Stop your app (and anything else that writes to the old database) first.'}
            </span>
          </div>
        </section>
      )}

      <ConfirmDialog
        open={confirmReplace}
        title={`Replace what is in ${check?.into?.database ?? 'app'}?`}
        confirmLabel="Replace and move in"
        cancelLabel="Go back"
        danger
        busy={starting}
        typeToConfirm={check?.into?.database ?? 'app'}
        onClose={() => setConfirmReplace(false)}
        onConfirm={() => void start(check?.into?.database ?? 'app')}
      >
        <p class="ink2">
          Everything now in database <code>{check?.into?.database ?? 'app'}</code> in CoyoteDB is deleted and the copy takes its place, once the copy has been checked. The old
          database is not changed.
        </p>
      </ConfirmDialog>
    </>
  );
}

/** Where to find the connection string, per provider. */
function Where() {
  const [open, setOpen] = useState(PROVIDERS[0]!.id);
  return (
    <details class="mi-where">
      <summary class="linkish">Where do I find it?</summary>
      <div class="panel quiet">
        <div class="mi-tabs" role="tablist" aria-label="Where your database is">
          {PROVIDERS.map((p) => (
            <button
              key={p.id}
              type="button"
              role="tab"
              id={`mi-tab-${p.id}`}
              aria-selected={open === p.id}
              aria-controls={`mi-panel-${p.id}`}
              class={`btn small ${open === p.id ? '' : 'ghost'}`}
              onClick={() => setOpen(p.id)}
            >
              {p.name}
            </button>
          ))}
        </div>
        {PROVIDERS.filter((p) => p.id === open).map((p) => (
          <div key={p.id} id={`mi-panel-${p.id}`} role="tabpanel" aria-labelledby={`mi-tab-${p.id}`}>
            <ol class="mi-steps">
              {p.steps.map((s) => (
                <li key={s}>{s}</li>
              ))}
            </ol>
          </div>
        ))}
      </div>
    </details>
  );
}

function CheckResult(p: {
  check: MigrateCheck;
  checking: boolean;
  skip: string[];
  setSkip: (s: string[]) => void;
  replace: boolean;
  setReplace: (r: boolean) => void;
  recheck: () => void;
  edit: () => void;
  /** The command line way to move it in next to `app`, under its own name. */
  besideCmd: string;
}) {
  const c = p.check;
  if (c.problem)
    return (
      <section class="section" aria-labelledby="mi-res-h">
        <h2 id="mi-res-h" class="visually-hidden">
          What CoyoteDB found
        </h2>
        <Notice kind="bad" title="Could not read the old database" role="alert">
          <p>{c.problem.message}</p>
          <div class="btn-row">
            <button type="button" class="btn small accent" onClick={p.edit}>
              Change the connection string
            </button>
            <button type="button" class="btn small ghost" onClick={p.recheck} disabled={p.checking}>
              <Busy busy={p.checking}>Check again</Busy>
            </button>
          </div>
        </Notice>
      </section>
    );
  const blockers = c.blockers ?? [];
  const extBlockers = blockers.filter((b) => b.extension);
  const notEmpty = blockers.some((b) => b.code === 'target_not_empty') || p.replace;
  return (
    <section class="section panel" aria-labelledby="mi-res-h" aria-busy={p.checking}>
      <div class="panel-head">
        <h2 id="mi-res-h" class={`section-title mi-verdict ${c.ok ? 't-ok' : 't-attention'}`}>
          {c.ok ? <I.CheckCircle /> : <I.Warn />}
          <span>{c.ok ? 'Ready to move' : 'Not ready to move yet'}</span>
        </h2>
        <button type="button" class="btn small ghost" onClick={p.recheck} disabled={p.checking}>
          <Busy busy={p.checking}>Check again</Busy>
        </button>
      </div>
      {blockers.length > 0 && (
        <div class="stack" style={{ marginBottom: '18px' }}>
          {blockers.map((b) => (
            <Notice key={b.code + (b.extension ?? '')} kind="warn" role="status">
              <p>{b.message}</p>
            </Notice>
          ))}
        </div>
      )}
      {(extBlockers.length > 0 || p.skip.length > 0 || notEmpty) && (
        <fieldset class="mi-fixes">
          <legend class="label">Fix it here</legend>
          {[...new Set([...extBlockers.map((b) => b.extension!), ...p.skip])].map((ext) => (
            <label key={ext} class="check-line">
              <input
                type="checkbox"
                checked={p.skip.includes(ext)}
                disabled={p.checking}
                onChange={(e) => p.setSkip(e.currentTarget.checked ? [...p.skip, ext] : p.skip.filter((x) => x !== ext))}
              />
              <span>
                Leave out <code>{ext}</code> (anything in your database that uses it will not copy)
              </span>
            </label>
          ))}
          {notEmpty && (
            <label class="check-line">
              <input type="checkbox" checked={p.replace} disabled={p.checking} onChange={(e) => p.setReplace(e.currentTarget.checked)} />
              <span>Replace what is there (you confirm by typing the database name before anything is deleted)</span>
            </label>
          )}
          {notEmpty && (
            <div>
              <p class="small" style={{ margin: '12px 0 8px' }}>
                To keep what is there, move this database in next to it, under its own name. This page moves only into <code>{c.into?.database ?? 'app'}</code>; the
                command line can do it. In a terminal on this computer, run this and paste the connection string when it asks:
              </p>
              <CodeBlock title="Terminal" code={p.besideCmd} what="command">
                <span class="prompt">$ </span>
                {p.besideCmd}
              </CodeBlock>
              <p class="muted small" style={{ margin: '8px 0 0' }}>
                It makes that database if it is missing. Your app then uses that name in place of <code>app</code> in its connection string.
              </p>
            </div>
          )}
        </fieldset>
      )}
      {c.summary && c.summary.length > 0 && (
        <dl class="kv">
          {c.summary.map((r) => (
            <Row key={r.label} k={r.label}>
              {r.text}
            </Row>
          ))}
        </dl>
      )}
      <List title="Left out on purpose" items={c.left_out} />
      <List title="Never moves" items={c.not_carried?.length ? c.not_carried : [NOT_CARRIED]} />
      <List title="Good to know" items={c.notes} />
    </section>
  );
}

function Row({ k, children }: { k: string; children: ComponentChildren }) {
  return (
    <>
      <dt>{k}</dt>
      <dd>{children}</dd>
    </>
  );
}

function List({ title, items }: { title: string; items?: string[] }) {
  if (!items || items.length === 0) return null;
  return (
    <div class="mi-list">
      <h3 class="label">{title}</h3>
      <ul class="consequences">
        {items.map((x) => (
          <li key={x}>{x}</li>
        ))}
      </ul>
    </div>
  );
}

function ModeChoice({ check, mode, setMode }: { check: MigrateCheck; mode: 'once' | 'live' | null; setMode: (m: 'once' | 'live') => void }) {
  const rec = recommendation(check);
  const live = check.live;
  const livePossible = !!live?.possible;
  const notMain = live?.blockers.find((b) => b.code === 'live_not_main');
  const other = (live?.blockers ?? []).filter((b) => b.code !== 'live_not_main');
  return (
    <fieldset>
      <legend class="visually-hidden">How to move it</legend>
      <div class="choices two">
        <label class="choice">
          <input type="radio" name="mi-mode" checked={mode === 'once'} onChange={() => setMode('once')} aria-describedby="mi-once-d" />
          <span class="c-title">
            {MODE_ONCE_TITLE}
            {rec.mode === 'once' && <span class="tag">Recommended</span>}
          </span>
          <div class="c-body" id="mi-once-d">
            {MODE_ONCE_LINE}
            {rec.mode === 'once' && rec.why && <p class="mi-why">{rec.why}</p>}
          </div>
        </label>
        <label class={`choice${livePossible ? '' : ' off'}`}>
          <input type="radio" name="mi-mode" checked={mode === 'live'} disabled={!livePossible} onChange={() => setMode('live')} aria-describedby="mi-live-d" />
          <span class="c-title">
            {MODE_LIVE_TITLE}
            {rec.mode === 'live' && <span class="tag">Recommended</span>}
            {!livePossible && <span class="tag neutral">Not possible here</span>}
          </span>
          <div class="c-body" id="mi-live-d">
            {MODE_LIVE_LINE}
            {rec.mode === 'live' && rec.why && <p class="mi-why">{rec.why}</p>}
            {livePossible && live?.notes && live.notes.length > 0 && (
              <ul class="mi-why-not">
                {live.notes.map((n) => (
                  <li key={n}>{n}</li>
                ))}
              </ul>
            )}
            {!livePossible && (other.length > 0 || notMain) && (
              <ul class="mi-why-not">
                {notMain && <li>{notMain.message}</li>}
                {other.map((b: MigrateCode) => (
                  <li key={b.code}>{b.message}</li>
                ))}
              </ul>
            )}
          </div>
        </label>
      </div>
      {notMain && (
        <p class="muted small" style={{ margin: '12px 0 0' }}>
          Or <A href="/switch">make this computer the main computer</A> (a planned switch-over, a few seconds), then come back here.
        </p>
      )}
    </fieldset>
  );
}

// ---------------------------------------------------------------- a job

function JobPanel(p: { job: MigrateJob; view: MigrateView; reload: () => Promise<void>; canRetry: boolean; onDismiss: () => void; onRetry: () => void }) {
  const { job } = p;
  const now = useNow(5000);
  const [askCancel, setAskCancel] = useState(false);
  const [cancelBusy, setCancelBusy] = useState(false);
  const [cancelErr, setCancelErr] = useState('');
  const running = job.state === 'running';
  const pct = progressPct(job);
  const prog = progressText(job);
  const liveKind = job.kind === 'live' || job.kind === 'cutover' || job.kind === 'cancel';
  const leaves = liveKind ? LEFT_NOTHING_LIVE : LEFT_NOTHING;
  const icon = running ? <I.Spinner class="spin" /> : job.state === 'done' ? <I.CheckCircle /> : job.state === 'cancelled' ? <I.Pending /> : <I.CrossCircle />;
  const tone = running ? '' : job.state === 'done' ? 't-ok' : job.state === 'cancelled' ? '' : 't-bad';

  return (
    <>
      <section class="panel" aria-labelledby="mi-job-h">
        <div class="panel-head">
          <h2 id="mi-job-h" class={`section-title mi-verdict ${tone}`}>
            {icon}
            <span>{jobTitle(job)}</span>
          </h2>
          <span class="muted small">{running ? `started ${ago(job.started_at, now)}` : job.finished_at ? ago(job.finished_at, now) : ''}</span>
        </div>
        {job.source && (
          <p class="ink2 small" style={{ marginTop: 0 }}>
            From {job.source}, into database <code>{job.database}</code>.
          </p>
        )}
        {running && (
          <div class="mi-progress" aria-live="polite">
            <p class="mi-phase">{phaseText(job)}…</p>
            {pct != null && (
              <div class="meter" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={phaseText(job)}>
                <i style={{ width: `${pct}%` }} />
              </div>
            )}
            {prog && <p class="muted small">{prog}</p>}
            {job.phase === 'catch_up' && job.behind_bytes !== undefined && <p class="muted small">Still to arrive: {behindText(job.behind_bytes)}</p>}
          </div>
        )}
        {job.note && (
          <Notice kind="info" role="status">
            <p>{job.note}</p>
          </Notice>
        )}
        {job.state === 'failed' && job.error && (
          <Notice kind="bad" role="alert">
            <p>{job.error.message}</p>
            <p>
              <strong>What to do:</strong> {nextStep(job)}
            </p>
          </Notice>
        )}
        {(job.state === 'failed' || job.state === 'cancelled' || (job.kind === 'cancel' && !!job.left_behind)) && (
          <p class="ink2" style={{ marginTop: '14px' }}>
            <strong>Left behind:</strong> {job.left_behind || (job.state === 'cancelled' ? leaves : 'Nothing was switched in.')}
          </p>
        )}
        {job.state === 'done' && job.result && <Result job={job} />}
        {job.lines.length > 0 && (
          <details class="said" style={{ marginTop: '14px' }}>
            <summary>Details</summary>
            <ul class="job-lines" style={{ marginTop: '8px' }}>
              {job.lines.map((l, i) => (
                <li key={i}>{l}</li>
              ))}
            </ul>
          </details>
        )}
        <div class="btn-row" style={{ marginTop: '18px' }}>
          {running && job.kind !== 'cancel' && !job.cancelling && (
            <button
              type="button"
              class="btn ghost"
              onClick={() => {
                setCancelErr('');
                setAskCancel(true);
              }}
            >
              Cancel
            </button>
          )}
          {running && job.kind !== 'cancel' && !job.cancelling && <span class="muted small">Cancel leaves nothing behind.</span>}
          {running && job.cancelling && <span class="muted small">Stopping and removing what the move made…</span>}
          {!running && job.state !== 'done' && (
            <button type="button" class="btn accent" onClick={p.canRetry ? p.onRetry : p.onDismiss}>
              {p.canRetry ? 'Try again' : job.kind === 'cutover' && p.view.live ? 'Back to the live copy' : 'Start over'}
            </button>
          )}
          {!running && job.state === 'done' && (
            <button type="button" class="btn ghost" onClick={p.onDismiss}>
              Move another database
            </button>
          )}
        </div>
      </section>
      {job.state === 'done' && job.result && <AppConnection database={job.result.database} step={job.result.app_step || APP_STEP} />}
      <ConfirmDialog
        open={askCancel}
        title={CANCEL_TITLE}
        confirmLabel="Stop and remove it"
        cancelLabel="Keep going"
        danger
        busy={cancelBusy}
        error={cancelErr}
        onClose={() => setAskCancel(false)}
        onConfirm={async () => {
          setCancelBusy(true);
          try {
            await api.cancelMigrate();
            setAskCancel(false);
            await p.reload();
          } catch (e) {
            setCancelErr(errorMessage(e));
          } finally {
            setCancelBusy(false);
          }
        }}
      >
        <p class="ink2">The copy stops now and everything it made is removed.</p>
        <p class="ink2">
          <strong>What it leaves behind:</strong> {leaves}
        </p>
      </ConfirmDialog>
    </>
  );
}

function Result({ job }: { job: MigrateJob }) {
  const r = job.result!;
  return (
    <>
      <p class="ink2">
        Every table was compared with the old database before the copy took the name <code>{r.database}</code>. The other computers receive it as usual.
      </p>
      <dl class="kv">
        <Row k="Tables">{r.tables}</Row>
        <Row k="Rows">{r.rows.toLocaleString()}</Row>
        <Row k="Sequences">{r.sequences ? `${r.sequences} moved past the highest id in use` : 'none needed changing'}</Row>
        {job.took_ms ? <Row k="Took">{duration(job.took_ms)}</Row> : null}
      </dl>
      <List title="Could not be created" items={r.not_copied} />
      <List title="Left out on purpose" items={r.left_out} />
      <List title="Never moves" items={r.not_carried?.length ? r.not_carried : [NOT_CARRIED]} />
      <List title="Good to know" items={r.notes} />
    </>
  );
}

/** "Change your app to use this": the cluster's own connection string. */
function AppConnection({ database, step }: { database: string; step: string }) {
  const [conn, setConn] = useState<Connection | null>(null);
  const [err, setErr] = useState('');
  const [password, setPassword] = useState<string | null>(null);
  const [revealing, setRevealing] = useState(false);
  useEffect(() => {
    api.connection().then(setConn, (e) => setErr(errorMessage(e)));
    return () => setPassword(null);
  }, []);
  const reveal = async () => {
    setRevealing(true);
    try {
      setPassword((await api.revealPassword()).password);
    } catch (e) {
      toast(errorMessage(e), 'bad');
    } finally {
      setRevealing(false);
    }
  };
  let code = '';
  if (conn && !conn.pending && conn.hosts.length) code = url(partsFor({ ...conn, database }, conn.hosts, password, null));
  return (
    <section class="section panel" aria-labelledby="mi-app-h">
      <span class="label">Last step</span>
      <h2 id="mi-app-h" class="section-title" style={{ marginTop: '6px' }}>
        Change your app to use this
      </h2>
      <p class="ink2">{step}</p>
      {err && (
        <Notice kind="bad">
          <p>{err}</p>
        </Notice>
      )}
      {!conn && !err && <div class="skeleton" style={{ height: '80px' }} aria-label="Loading" />}
      {code && (
        <>
          <div class="btn-row" style={{ marginBottom: '10px' }}>
            {password == null ? (
              <button type="button" class="btn small ghost" onClick={() => void reveal()} disabled={revealing}>
                <Busy busy={revealing}>
                  <I.Eye /> Show password
                </Busy>
              </button>
            ) : (
              <button type="button" class="btn small ghost" onClick={() => setPassword(null)}>
                <I.Lock /> Hide password
              </button>
            )}
          </div>
          <CodeBlock title="Connection string" code={code} what="connection string" />
          <p class="muted small" style={{ margin: '10px 0 0' }}>
            {conn && conn.hosts.length > 1
              ? 'Every address is listed, so your app keeps working when one computer stops.'
              : 'Your database runs on one computer, so it has one address.'}{' '}
            <A href="/connect">Code for your language and the certificate →</A>
          </p>
        </>
      )}
    </section>
  );
}

// ---------------------------------------------------------------- live copy

function LivePanel({ live, reload }: { live: MigrateLive; reload: () => Promise<void> }) {
  const [askSwitch, setAskSwitch] = useState(false);
  const [askCancel, setAskCancel] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const copying = live.state === 'copying';
  const replaces = live.replaces ?? [];
  const tablesLine = live.tables ? `${live.tables_copied ?? 0} of ${live.tables} tables copied` : '';
  const pct = live.tables ? Math.round(((live.tables_copied ?? 0) / live.tables) * 100) : null;
  const act = async (f: () => Promise<unknown>, close: () => void) => {
    setBusy(true);
    try {
      await f();
      close();
      await reload();
    } catch (e) {
      setErr(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <section class="panel" aria-labelledby="mi-live-h">
      <span class="label">Live copy · {MODE_LIVE_TITLE}</span>
      <h2 id="mi-live-h" class={`section-title mi-verdict ${live.state === 'following' ? 't-ok' : ''}`} style={{ marginTop: '6px' }}>
        {copying ? <I.Spinner class="spin" /> : live.state === 'following' ? <I.CheckCircle /> : <I.Warn />}
        <span>{liveHeadline(live)}</span>
      </h2>
      <p class="ink2" aria-live="polite">
        {liveMessage(live)}
      </p>
      {copying && pct != null && (
        <div class="meter" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="Tables copied">
          <i style={{ width: `${pct}%` }} />
        </div>
      )}
      <dl class="kv" style={{ marginTop: '14px' }}>
        {live.source && <Row k="From">{live.source}</Row>}
        <Row k="Into">
          database <code>{live.database}</code> in CoyoteDB ({live.main_node ? `main computer: ${live.main_node}` : 'no main computer right now'})
        </Row>
        {tablesLine && <Row k="Tables">{tablesLine}</Row>}
        {live.here && <Row k="Behind">{behindText(live.behind_bytes)}</Row>}
        {live.here && live.connected != null && (
          <Row k="Connection">
            {live.connected
              ? `connected${live.last_heard_ms != null ? `, last heard ${duration(live.last_heard_ms)} ago` : ''}`
              : 'not connected right now (it reconnects by itself)'}
          </Row>
        )}
        {live.here && (!!live.apply_errors || !!live.copy_errors) && (
          <Row k="Retries">
            {live.apply_errors ?? 0} while applying changes, {live.copy_errors ?? 0} while copying tables (retried by themselves)
          </Row>
        )}
      </dl>
      {live.here ? (
        <div class="btn-row" style={{ marginTop: '18px' }}>
          {live.state !== 'cancel_pending' && (
            <button
              type="button"
              class="btn accent"
              disabled={copying}
              onClick={() => {
                setErr('');
                setAskSwitch(true);
              }}
            >
              {live.state === 'cutover_pending' ? 'Finish the switch' : 'Switch now'}
            </button>
          )}
          <button
            type="button"
            class={`btn ${live.state === 'cancel_pending' ? 'accent' : 'ghost'}`}
            onClick={() => {
              setErr('');
              setAskCancel(true);
            }}
          >
            {live.state === 'cancel_pending' ? 'Cancel again' : 'Cancel'}
          </button>
          <span class="muted small">{copying ? 'Switch opens once every table is copied.' : 'Cancel leaves nothing behind.'}</span>
        </div>
      ) : (
        <p class="muted small" style={{ marginTop: '14px' }}>
          Nothing here needs you. To check it from this computer later, come back to this page.
        </p>
      )}
      <ConfirmDialog
        open={askSwitch}
        title="Switch to CoyoteDB?"
        confirmLabel={replaces.length ? 'Replace and switch' : 'Switch now'}
        cancelLabel="Not yet"
        danger={replaces.length > 0}
        busy={busy}
        error={err}
        acknowledge={STOPPED_APP}
        typeToConfirm={replaces.length ? live.database : undefined}
        onClose={() => setAskSwitch(false)}
        onConfirm={() =>
          void act(
            () =>
              api.cutoverMigrate({
                app_stopped: true,
                database: live.database,
                ...(replaces.length ? { replace: true, confirm_database: live.database } : {}),
              }),
            () => setAskSwitch(false),
          )
        }
      >
        <ul class="consequences">
          <li>First stop your app, and anything else that writes to the old database. A write after this would not reach CoyoteDB.</li>
          <li>CoyoteDB waits for the last changes, compares every table with the old database, and only then switches the copy in.</li>
          <li>If something does not match, nothing is switched and the live copy keeps running.</li>
        </ul>
        {replaces.length > 0 && (
          <p class="ink2">
            Database <code>{live.database}</code> in CoyoteDB is not empty ({replaces.join(', ')}). The switch deletes what is in it and puts the copy in its place.
          </p>
        )}
      </ConfirmDialog>
      <ConfirmDialog
        open={askCancel}
        title={CANCEL_TITLE}
        confirmLabel="Stop and remove it"
        cancelLabel="Keep it running"
        danger
        busy={busy}
        error={err}
        onClose={() => setAskCancel(false)}
        onConfirm={() =>
          void act(
            () => api.cancelMigrate(live.database),
            () => setAskCancel(false),
          )
        }
      >
        <p class="ink2">
          <strong>What it leaves behind:</strong> {LEFT_NOTHING_LIVE}
        </p>
      </ConfirmDialog>
    </section>
  );
}

/** The Overview's quiet way in: shown when nothing is being moved. */
export function MoveInCard() {
  const version = useStore(store, (s) => s.version);
  const [view, setView] = useState<MigrateView | null | 'none'>(null);
  const on = hasFeature(version, 'migrate');
  useEffect(() => {
    if (!on) return;
    let live = true;
    api.migrate().then(
      (v) => live && setView(v),
      () => live && setView('none'),
    );
    return () => {
      live = false;
    };
  }, [on]);
  if (!on || view === null || view === 'none') return null;
  const busy = view.job?.state === 'running' || !!view.live;
  return (
    <section class="section panel quiet mi-card" aria-labelledby="mi-card-h">
      <div>
        <span class="label">{busy ? 'Moving a database in' : 'Already have a database?'}</span>
        <h2 id="mi-card-h">{busy ? (view.live ? liveHeadline(view.live) : phaseText(view.job!)) : HOME_LINE}</h2>
        <p>{busy ? (view.live ? liveMessage(view.live) : 'A move is running. Follow it, or cancel it, on its page.') : HOME_TEXT}</p>
      </div>
      <LinkButton href="/move-in" kind="ghost">
        {busy ? 'Follow it' : 'Move it in'}
        <I.Arrow />
      </LinkButton>
    </section>
  );
}
