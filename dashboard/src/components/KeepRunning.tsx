// "Keep it running": what stops the database on this computer, and the one
// command or Docker fact that keeps it running (audit #4). Shared by the
// setup page's last step and Settings → This computer.
import type { NodeInfo } from '../api/types';
import { CodeBlock } from './ui';

/** Home folders, which the background service cannot use (internal/svc homeLike). */
export function inHomeFolder(dir: string): boolean {
  return ['/home/', '/root/', '/Users/', '/run/user/'].some((p) => dir.startsWith(p));
}

/** A folder for a command line: quoted (works in sh, PowerShell and cmd). */
const q = (dir: string) => `"${dir}"`;

/** The short answer for "Runs in the background". */
export function backgroundWord(node: Pick<NodeInfo, 'service'>, container?: string): string {
  if (node.service) return 'Yes, it starts with the computer';
  if (container) return 'While its container runs';
  return 'No: it stops when you close the window it was started in';
}

export function KeepRunning({ node, container }: { node: Pick<NodeInfo, 'service' | 'data_dir'>; container?: string }) {
  if (node.service) {
    return <p class="ink2" style={{ margin: 0 }}>CoyoteDB runs in the background here and starts with the computer. Nothing to do.</p>;
  }
  if (container) {
    return (
      <p class="ink2" style={{ margin: 0 }}>
        The database runs while its container runs. Started with <code>--restart unless-stopped</code>, as in the Docker commands CoyoteDB gives, Docker starts it again
        after a restart, as long as Docker itself starts with the computer.
      </p>
    );
  }
  const up = `coyote up --data-dir ${q(node.data_dir)}`;
  return (
    <div class="stack" style={{ '--gap': '10px' }}>
      <p class="ink2" style={{ margin: 0 }}>
        CoyoteDB runs in the terminal window it was started in: closing that window, logging out or restarting the computer stops the database here. After that, start
        it again with:
      </p>
      <CodeBlock title="Terminal" code={up} what="start command">
        <span class="prompt">$ </span>
        {up}
      </CodeBlock>
      {inHomeFolder(node.data_dir) ? (
        <p class="muted small" style={{ margin: 0 }}>
          Starting by itself with the computer needs the background service (<code>coyote service install</code>), which cannot use a data folder inside your home
          folder like this one.
        </p>
      ) : (
        <>
          <p class="ink2" style={{ margin: 0 }}>To have it start with the computer instead, stop it in its window first, then run this in a terminal with administrator rights:</p>
          <CodeBlock title="Terminal (administrator)" code={`coyote service install --data-dir ${q(node.data_dir)}`} what="service command">
            <span class="prompt">$ </span>
            {`coyote service install --data-dir ${q(node.data_dir)}`}
          </CodeBlock>
        </>
      )}
    </div>
  );
}
