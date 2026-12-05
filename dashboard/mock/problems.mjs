// Problems with a stable code (dashboard/API.md §5.1) for the mock: the
// same shape and the same kind of words the agent writes
// (internal/agent problems). The agent builds `markdown` the same way.

const ago = (ms) => new Date(Date.now() - ms);
const iso = (d) => new Date(d).toISOString().replace(/\.\d{3}Z$/, 'Z');
const host = (hp) => hp.replace(/:\d+$/, '').replace(/^\[|\]$/g, '');

/** Markdown for an AI agent: self-contained, never any secret. */
export function markdown(p) {
  const out = [`## CoyoteDB problem: \`${p.code}\`${p.node ? ` on ${p.node}` : ''}`, '', p.summary];
  if (p.fix) out.push('', `**What to do:** ${p.fix}`);
  out.push('', '### What happened', '', p.details);
  if (p.evidence?.length) out.push('', '### Evidence', '', ...p.evidence.map((e) => `- ${e}`));
  if (p.commands?.length) out.push('', '### Fix', '', '```sh', ...p.commands, '```');
  out.push('', `Run \`coyote explain ${p.code}\` for what this code means. This text was copied from the CoyoteDB dashboard; it never includes invite codes, passwords or keys.`);
  return out.join('\n');
}

function finish(p) {
  return { ...p, markdown: markdown(p) };
}

/** address_gone: the computer has a new address; the cluster still records the old one. */
export function addressGone(node, was, now, others, sinceMs = 4 * 60_000) {
  const since = ago(sinceMs);
  const w = host(was);
  const n = host(now);
  return finish({
    code: 'address_gone',
    severity: 'problem',
    node,
    summary: `${node}'s address changed: it was ${w}, it is now ${n}. The others still use ${w}, so they cannot reach it.`,
    fix: `Record the new address of ${node}, from any of your computers (it checks first that ${node} answers there).`,
    details:
      `${node} no longer has ${w}, the address the other computers use to reach it. It has ${n} now. ` +
      `CoyoteDB does not change a recorded address by itself: a computer that answers at a new address could be a different machine, so a person confirms it.\n\n` +
      `Likely causes: the home or office router gave ${node} a new address (DHCP), ${node} moved to another network, or a VPN was turned off. ` +
      `To stop it happening again, reserve the address in your router, or use Tailscale addresses, which do not change.`,
    evidence: [
      `Recorded for ${node}: ${was} (since ${iso(ago(3 * 86_400_000))})`,
      `${node} has now: ${now} (seen at ${iso(since)}, by ${node} itself)`,
      `${others.join(' and ')} cannot connect to ${was}: last contact ${iso(since)}`,
      `log on ${node}: level=WARN msg="this computer no longer has the address the cluster records for it" code=address_gone recorded=${was} now=${now}`,
    ],
    commands: [`coyote node set-address ${node} ${now}`],
    since: iso(since),
    address: { recorded: [was], now: [now], suggested: [now], unreachable_from: others },
  });
}

/** address_unreachable: it reaches the others, they cannot reach it (one way). */
export function addressUnreachable(node, addr, others, sinceMs = 90_000, utc = false) {
  const since = ago(sinceMs);
  // utc: as an agent in a container writes it (problems.go, "15:04:05 MST"), with since_text (D89).
  const p2 = (n) => String(n).padStart(2, '0');
  const clockText = utc ? `${p2(since.getUTCHours())}:${p2(since.getUTCMinutes())}:${p2(since.getUTCSeconds())} UTC` : since.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  return finish({
    code: 'address_unreachable',
    severity: 'problem',
    node,
    ...(utc ? { since_text: clockText } : {}),
    summary: `${others.join(' and ')} cannot connect to ${node} at ${host(addr)} since ${clockText}. ${node} can still connect to them, so only one direction works.`,
    fix: `Check that ${node} accepts connections on port ${addr.split(':').pop()} (firewall), and that ${host(addr)} is still its address.`,
    details:
      `${node} still has ${host(addr)} and connects out to the others, but nothing can connect in to it. ` +
      `If it is the main node it gives up its lease and another computer takes over, so no two computers act as the main node.\n\n` +
      `Likely causes: a firewall on ${node} or the network blocks incoming connections on the cluster port; a router forwards the port to another machine; or ${node} sits behind NAT and ${host(addr)} is not reachable from outside.`,
    evidence: [
      `Recorded for ${node}: ${addr}`,
      `${node} reaches ${others.join(', ')} (outgoing works)`,
      `${others.join(', ')}: no answer from ${addr} since ${iso(since)}`,
    ],
    commands: [`coyote status --details`],
    since: iso(since),
    address: { recorded: [addr], now: [addr], unreachable_from: others, one_way: true },
  });
}

/**
 * Two data computers, no witness, the main one stopped while it was also the
 * leader (audit B1): what the real agent lists on the survivor, in its order
 * (internal/agent status.go: address problems first, then no_leader,
 * main_unreachable).
 */
export function mainGoneTwo(main, self, mainAddr, sinceMs = 4 * 60_000) {
  const since = ago(sinceMs);
  return [
    finish({
      code: 'peers_unreachable',
      severity: 'problem',
      node: self,
      summary:
        'None of your other computers answer. If they are off, start them again. Only if they got new addresses (after a router restart, for example), tell each computer where the others are now: on each one run `coyote node set-address --local NAME NEWHOST:PORT` for each other computer.',
      fix: 'Start the other computers. If their addresses changed, run the commands below on each computer (with the other nodes\' new addresses); once a majority reach each other, the cluster runs again and each node shows the address to record for it. To avoid this, reserve each computer\'s address in your router, or use Tailscale.',
      details: 'This node cannot connect to any other node at the addresses it knows. Without a majority that reaches each other there is no leader, and nothing can change.',
      evidence: [`${main}: known at ${mainAddr}; no answer from here.`, `This node (${self}) started 6m0s ago and has had no leader since.`],
      commands: [`coyote node set-address --local ${main} NEWHOST:7481`],
      since: iso(since),
    }),
    finish({
      code: 'no_leader',
      severity: 'problem',
      summary: 'The computers cannot agree right now (no leader): not enough voting computers reach each other. Nothing can change until they do.',
      fix: 'Start the stopped computers or reconnect them. If addresses changed, use `node set-address --local` on each computer.',
      details: 'Not enough voting nodes reach each other to choose a leader. Nothing can change until they do: no failover, no new settings, no new addresses (except --local).',
      evidence: [`${main} (voter): no answer from ${self}.`],
      commands: ['coyote status --details'],
    }),
    finish({
      code: 'main_unreachable',
      severity: 'warning',
      node: main,
      summary: `${main}, the main computer, does not answer this computer.`,
      fix: 'Check the main node\'s computer. If it stays gone, the cluster fails over by itself where it can.',
      details: 'This node cannot get a report from the main node. Others may still reach it.',
      evidence: [`${self} could not get a status report from ${main} at ${mainAddr}.`],
      commands: ['coyote status --details'],
    }),
  ];
}

/** Clears the address problems a saved address fixes (POST /v1/members/{node}/addresses). */
/** The order the agent sends problems in (orderProblems, internal/agent/problems.go): the main computer being gone first, then problems, then warnings; "no other computer answers" last unless an address changed. */
const MAIN_FIRST = ['two_nodes', 'main_unreachable', 'no_main', 'no_eligible_copy', 'waiting_lease'];
export function orderProblems(ps) {
  const addressEvidence = ps.some((p) => p.code.startsWith('address_'));
  const rank = (p) => (MAIN_FIRST.includes(p.code) ? 0 : p.code === 'peers_unreachable' && !addressEvidence ? 3 : p.severity === 'problem' ? 1 : 2);
  return ps.map((p, i) => [p, i]).sort((a, b) => rank(a[0]) - rank(b[0]) || a[1] - b[1]).map(([p]) => p);
}

export function afterSetAddress(problems, nodeName, saved) {
  return (problems ?? []).filter((p) => !(p.node === nodeName && p.code === 'address_gone' && (p.address?.suggested ?? []).some((a) => saved.includes(a))));
}

/** Addresses that answer as nodeName in the mock even though the node looks unreachable. */
export function answersAt(problems, nodeName) {
  return (problems ?? []).filter((p) => p.node === nodeName).flatMap((p) => p.address?.suggested ?? []);
}

/** GET /v1/problem-codes: the static catalogue (`coyote explain CODE`). */
export const PROBLEM_CODES = [
  {
    code: 'address_gone',
    title: 'A computer no longer has its recorded address',
    meaning: 'This computer no longer has the address the other computers use to reach it. They cannot connect to it until the cluster records the new one.',
    causes: ['The router gave the computer a new address (DHCP).', 'The computer moved to another network.', 'A VPN or Tailscale was turned off.'],
    fix: 'Record the new address with `coyote node set-address NODE NEWHOST:PORT` (or press Use … in the dashboard). With no leader, run it with --local on each other computer.',
    commands: ['coyote node set-address NODE NEWHOST:PORT', 'coyote node set-address --local NODE NEWHOST:PORT'],
  },
  {
    code: 'address_unreachable',
    title: 'The others cannot connect to a computer',
    meaning: 'A computer connects out to the others, but they cannot connect in to it at its recorded address.',
    causes: ['A firewall blocks the cluster port.', 'NAT or port forwarding points elsewhere.', 'The recorded address is wrong.'],
    fix: 'Open the cluster port (7481 by default) on that computer, or record the right address with `coyote node set-address`.',
    commands: ['coyote status --details', 'coyote node set-address NODE HOST:PORT'],
  },
];
