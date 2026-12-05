// The sentence under a docker exec / docker cp line: what the container's
// name in it is (D88, D89).
import { DOCKER_NAME } from '../lib/docker';

/** id: this container's ID when the agent knows it; the line then names it. */
export function ContainerNote({ id }: { id?: string | null }) {
  if (id)
    return (
      <>
        <code>{id}</code> is this container’s ID; its name works too (<code>docker ps</code> shows both).
      </>
    );
  return (
    <>
      <code>{DOCKER_NAME}</code> is the container’s name in the commands CoyoteDB gives; <code>docker ps</code> shows yours.
    </>
  );
}
