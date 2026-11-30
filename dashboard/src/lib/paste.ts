// The one-paste lines per place (POST /v1/invites `paste`, internal/agent/paste.go).
import type { Paste } from '../api/types';

export type PlaceId = 'unix' | 'docker' | 'desktop';

export const PLACES: { id: PlaceId; label: string }[] = [
  { id: 'unix', label: 'Linux' },
  { id: 'docker', label: 'Docker on Linux' },
  { id: 'desktop', label: 'Docker Desktop' },
];

/** The line for a place. */
export function lineFor(p: Paste, place: PlaceId): string {
  if (place === 'desktop') return p.docker_desktop ?? '';
  return place === 'unix' ? p.service : p.docker;
}
